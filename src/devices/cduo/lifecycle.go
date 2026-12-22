package cduo

import (
	"OpenLinkHub/src/logger"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

const shutdownTimeout = 4 * time.Second

var errHIDStopping = errors.New("Commander Duo HID is shutting down")

// hidTransport is the handle owned by one controller. In particular, a native
// Write has no cancellation API and Close must never be used to interrupt it.
type hidTransport interface {
	Write([]byte) (int, error)
	ReadWithTimeout([]byte, time.Duration) (int, error)
	GetMfrStr() (string, error)
	GetProductStr() (string, error)
	GetSerialNbr() (string, error)
	Close() error
}

type hidLifecycle struct {
	dev         hidTransport
	hidSlot     chan struct{}
	stopRequest chan struct{}
	stopDone    chan struct{}
	stopErr     error
	software    bool // Changed during bootstrap, before the worker group drains.
	workerMu    sync.Mutex
	workers     sync.WaitGroup
}

func newHIDLifecycle() *hidLifecycle {
	slot := make(chan struct{}, 1)
	slot <- struct{}{}
	return &hidLifecycle{
		hidSlot: slot, stopRequest: make(chan struct{}), stopDone: make(chan struct{}),
	}
}

// Track opening and closing handles as well as published devices. A timed-out
// unplug remains reserved until its old handle is actually closed.
var commanderDuoHandles = struct {
	sync.Mutex
	stopping bool
	devices  map[string]*Device
}{devices: make(map[string]*Device)}

func (d *Device) ownHID(serial string) bool {
	commanderDuoHandles.Lock()
	defer commanderDuoHandles.Unlock()
	if commanderDuoHandles.stopping || commanderDuoHandles.devices[serial] != nil {
		return false
	}
	d.hidKey = serial
	d.workers.Add(1) // The bootstrap is admitted before publishing this owner.
	commanderDuoHandles.devices[serial] = d
	return true
}

// StopAllHID includes devices still in bootstrap. Call this before acquiring
// the shared device registry lock, which a request blocked in HID may hold.
func StopAllHID() error {
	commanderDuoHandles.Lock()
	commanderDuoHandles.stopping = true
	owners := make([]*Device, 0, len(commanderDuoHandles.devices))
	for _, d := range commanderDuoHandles.devices {
		owners = append(owners, d)
	}
	commanderDuoHandles.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	for _, d := range owners {
		d.beginShutdown(true)
	}
	var result error
	for _, d := range owners {
		result = errors.Join(result, d.waitShutdown(ctx))
	}
	return result
}

// StopDisconnected cancels native admission before the USB monitor enters the
// shared device registry. A hung request may still hold that registry lock.
func StopDisconnected(serial string) {
	commanderDuoHandles.Lock()
	d := commanderDuoHandles.devices[serial]
	commanderDuoHandles.Unlock()
	if d != nil {
		d.StopDirty()
	}
}

func (d *Device) startWorker(run func()) bool {
	d.workerMu.Lock()
	defer d.workerMu.Unlock()
	if d.stopping.Load() {
		return false
	}
	d.workers.Go(run)
	return true
}

func (d *Device) acquireHID() bool {
	select {
	case <-d.stopRequest:
		return false
	case <-d.hidSlot:
		if d.stopping.Load() {
			d.releaseHID()
			return false
		}
		return true
	}
}

func (d *Device) releaseHID() {
	d.hidSlot <- struct{}{}
}

func (d *Device) beginShutdown(handoff bool) {
	d.workerMu.Lock()
	defer d.workerMu.Unlock()
	if !d.stopping.CompareAndSwap(false, true) {
		return
	}
	d.coolingOnline.Store(false)
	close(d.stopRequest)
	go d.finishShutdown(handoff)
}

func (d *Device) finishShutdown(handoff bool) {
	d.workers.Wait()
	<-d.hidSlot // Drain any non-worker request already inside the native API.
	if d.dev != nil {
		if handoff && d.software {
			// This is the sole teardown write. The legacy handoff sends a
			// hardware-mode packet without waiting for a firmware reply.
			if err := writeHIDReport(d.dev, hidReport(cmdHardwareMode, nil)); err != nil {
				d.stopErr = fmt.Errorf("send hardware-mode command: %w", err)
			}
		}
		if err := d.dev.Close(); err != nil {
			d.stopErr = errors.Join(d.stopErr, fmt.Errorf("close HID: %w", err))
		} else {
			d.dev = nil
		}
	}

	commanderDuoHandles.Lock()
	if d.dev == nil && commanderDuoHandles.devices[d.hidKey] == d {
		delete(commanderDuoHandles.devices, d.hidKey)
	}
	commanderDuoHandles.Unlock()
	// No request needs the slot after stopRequest is closed.
	close(d.stopDone)
}

func (d *Device) waitShutdown(ctx context.Context) error {
	select {
	case <-d.stopDone:
		return d.stopErr
	default:
	}
	select {
	case <-d.stopDone:
		return d.stopErr
	case <-ctx.Done():
		// Native I/O keeps exclusive ownership. A late return permits normal
		// teardown. On process shutdown the OS reclaims a permanently stuck
		// handle, and the caller must skip global hid.Exit().
		return fmt.Errorf("Commander Duo %s HID shutdown did not finish: %w", d.hidKey, ctx.Err())
	}
}

func (d *Device) stopHID(handoff bool) {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	d.beginShutdown(handoff)
	if err := d.waitShutdown(ctx); err != nil {
		logger.Log(logger.Fields{"error": err, "serial": d.Serial}).Error("Commander Duo shutdown incomplete")
	}
}

func hidReport(endpoint, payload []byte) []byte {
	report := make([]byte, bufferSizeWrite)
	report[1] = 0x08
	copy(report[headerSize:], endpoint)
	copy(report[headerSize+len(endpoint):], payload)
	return report
}

func writeHIDReport(dev hidTransport, report []byte) error {
	n, err := dev.Write(report)
	if err == nil && n != len(report) {
		return io.ErrShortWrite
	}
	return err
}

func (d *Device) transfer(endpoint, payload []byte, _ string) ([]byte, error) {
	if !d.acquireHID() {
		return nil, errHIDStopping
	}
	defer d.releaseHID()
	if d.dev == nil {
		return nil, errors.New("Commander Duo HID handle unavailable")
	}
	if len(endpoint)+len(payload) > bufferSizeWrite-headerSize {
		return nil, errors.New("Commander Duo HID report exceeds output buffer")
	}
	if err := writeHIDReport(d.dev, hidReport(endpoint, payload)); err != nil {
		return nil, err
	}
	if d.stopping.Load() {
		return nil, errHIDStopping
	}
	reply := make([]byte, bufferSize)
	n, err := d.dev.ReadWithTimeout(reply, time.Second)
	if err != nil {
		return nil, err
	}
	if n < 3 || n > len(reply) {
		return nil, fmt.Errorf("invalid Commander Duo HID response size %d", n)
	}
	return reply[:n], nil
}
