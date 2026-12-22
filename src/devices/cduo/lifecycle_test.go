package cduo

import (
	"OpenLinkHub/src/config"
	"OpenLinkHub/src/logger"
	"OpenLinkHub/src/rgb"
	"OpenLinkHub/src/temperatures"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type fakeHID struct {
	mu      sync.Mutex
	handoff int
	closes  int
	active  int
	bad     bool
	onWrite func([]byte) (int, error)
	onRead  func([]byte) (int, error)
}

func (f *fakeHID) enter() func() {
	f.mu.Lock()
	f.bad = f.bad || f.closes != 0 || f.active != 0
	f.active++
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		f.active--
		f.mu.Unlock()
	}
}

func (f *fakeHID) Write(report []byte) (int, error) {
	defer f.enter()()
	if bytes.Equal(report[headerSize:headerSize+len(cmdHardwareMode)], cmdHardwareMode) {
		f.mu.Lock()
		f.handoff++
		f.mu.Unlock()
	}
	if f.onWrite != nil {
		return f.onWrite(report)
	}
	return len(report), nil
}

func (f *fakeHID) ReadWithTimeout(reply []byte, _ time.Duration) (int, error) {
	defer f.enter()()
	if f.onRead != nil {
		return f.onRead(reply)
	}
	return len(reply), nil
}

func (f *fakeHID) GetMfrStr() (string, error)     { return "Corsair", nil }
func (f *fakeHID) GetProductStr() (string, error) { return "Commander Duo", nil }
func (f *fakeHID) GetSerialNbr() (string, error)  { return "test-duo", nil }

func (f *fakeHID) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bad = f.bad || f.closes != 0 || f.active != 0
	f.closes++
	return nil
}

func (f *fakeHID) verify(t *testing.T, closes, handoff int) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.bad || f.closes != closes || f.handoff != handoff {
		t.Fatalf("HID overlap or unexpected teardown: overlap=%t, closes=%d, handoffs=%d", f.bad, f.closes, f.handoff)
	}
}

type callGate struct {
	entered, released chan struct{}
	releaseOnce       sync.Once
}

func newCallGate(t *testing.T) *callGate {
	t.Helper()
	gate := &callGate{entered: make(chan struct{}), released: make(chan struct{})}
	t.Cleanup(gate.release)
	return gate
}

func (g *callGate) block() {
	close(g.entered)
	<-g.released
}

func (g *callGate) release() {
	g.releaseOnce.Do(func() { close(g.released) })
}

func await(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("synchronization deadline exceeded")
	}
}

func assertStopped(t *testing.T, d *Device) {
	t.Helper()
	await(t, d.stopDone)
	if err := d.waitShutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func deviceWithFake(dev *fakeHID) *Device {
	d := &Device{hidLifecycle: newHIDLifecycle(), queue: make(chan []byte, 10)}
	d.dev = dev
	d.software = true
	return d
}

func TestHIDLifecycleStopDuringTransfer(t *testing.T) {
	for _, blockedOnWrite := range []bool{true, false} {
		name := "read"
		if blockedOnWrite {
			name = "write"
		}
		t.Run(name, func(t *testing.T) {
			gate := newCallGate(t)
			fake := &fakeHID{}
			d := deviceWithFake(fake)
			if blockedOnWrite {
				fake.onWrite = func(report []byte) (int, error) {
					if report[headerSize] == cmdGetFirmware[0] {
						gate.block()
					}
					return len(report), nil
				}
			} else {
				fake.onRead = func(reply []byte) (int, error) {
					gate.block()
					return len(reply), nil
				}
			}

			transaction := make(chan struct{})
			go func() {
				defer close(transaction)
				_, _ = d.transfer(cmdGetFirmware, nil, "test")
			}()
			await(t, gate.entered)
			d.beginShutdown(true)
			if _, err := d.transfer(cmdGetFirmware, nil, "test"); !errors.Is(err, errHIDStopping) {
				t.Fatalf("new operation was not rejected: %v", err)
			}
			fake.verify(t, 0, 0)
			gate.release()
			await(t, transaction)
			assertStopped(t, d)
			if _, err := d.transfer(cmdGetFirmware, nil, "test"); !errors.Is(err, errHIDStopping) {
				t.Fatalf("write after Close was not rejected: %v", err)
			}
			fake.verify(t, 1, 1)
		})
	}
}

func TestHIDLifecycleStopDuringRefreshAndQueue(t *testing.T) {
	for _, refresh := range []bool{true, false} {
		name := "queue"
		if refresh {
			name = "refresh"
		}
		t.Run(name, func(t *testing.T) {
			initLifecycleTestConfig(t)
			gate := newCallGate(t)
			fake := &fakeHID{onRead: func(reply []byte) (int, error) {
				gate.block()
				return len(reply), nil
			}}
			d := deviceWithFake(fake)
			if refresh {
				d.startWorker(d.getDeviceData)
			} else {
				d.DeviceProfile = &DeviceProfile{OpenRGBIntegration: true}
				d.startQueueWorker()
				d.writeColorEx([]byte{1, 2, 3}, 0)
			}

			await(t, gate.entered)
			d.beginShutdown(true)
			fake.verify(t, 0, 0)
			if !refresh {
				d.writeColorEx([]byte{1, 2, 3}, 0)
			}
			gate.release()
			assertStopped(t, d)
			if d.startWorker(func() {}) {
				t.Fatal("worker admitted after shutdown")
			}
			fake.verify(t, 1, 1)
		})
	}
}

func TestHIDLifecycleStopDuringPWM(t *testing.T) {
	initLifecycleTestConfig(t)
	gate := newCallGate(t)
	duty := make(chan byte, 1)
	fake := &fakeHID{onWrite: func(report []byte) (int, error) {
		if bytes.Equal(report[headerSize:headerSize+len(cmdWrite)], cmdWrite) {
			duty <- report[headerSize+len(cmdWrite)+headerWriteSize+len(dataTypeSetSpeed)+3]
			gate.block()
		}
		return len(report), nil
	}}
	d := deviceWithFake(fake)
	d.Devices = map[int]*Devices{0: {ChannelId: 0, HasSpeed: true}}
	result := make(chan uint8, 1)
	go func() { result <- d.UpdateDeviceSpeed(0, 40) }()
	await(t, gate.entered)
	if got := <-duty; got != 40 {
		t.Fatalf("PWM report contained %d, want 40", got)
	}
	d.beginShutdown(true)
	fake.verify(t, 0, 0)
	gate.release()
	select {
	case got := <-result:
		if got != 0 {
			t.Fatalf("interrupted PWM request reported success: %d", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("PWM update did not return")
	}
	assertStopped(t, d)
	fake.verify(t, 1, 1)
}

func TestHIDLifecycleStopDuringExternalSensorError(t *testing.T) {
	initLifecycleTestConfig(t)
	profile := temperatures.GetTemperatureProfile("ShutdownTest")
	deadline := time.Now().Add(2 * time.Second)
	for profile.PollExternalSensor().Failure != "not-found" {
		if time.Now().After(deadline) {
			t.Fatal("synthetic executable did not report not-found")
		}
		time.Sleep(time.Millisecond)
	}

	gate := newCallGate(t)
	duty := make(chan byte, 1)
	fake := &fakeHID{onWrite: func(report []byte) (int, error) {
		if bytes.Equal(report[headerSize:headerSize+len(cmdWrite)], cmdWrite) {
			duty <- report[headerSize+len(cmdWrite)+headerWriteSize+len(dataTypeSetSpeed)+3]
			gate.block()
		}
		return len(report), nil
	}}
	d := deviceWithFake(fake)
	d.Devices = map[int]*Devices{0: {ChannelId: 0, HasSpeed: true, Profile: "ShutdownTest"}}
	d.cooling = map[int]CoolingChannel{0: {Profile: "ShutdownTest"}}
	d.coolingOnline.Store(true)
	d.updateDeviceSpeed()

	await(t, gate.entered)
	channels := d.CoolingTelemetry()
	if got := <-duty; got != 100 || len(channels) != 1 || channels[0].External == nil ||
		!channels[0].External.FailSafe || channels[0].External.Failure != "not-found" {
		t.Fatalf("expected emergency PWM and a missing executable, PWM=%d, channels=%+v", got, channels)
	}
	d.beginShutdown(true)
	fake.verify(t, 0, 0)
	gate.release()
	assertStopped(t, d)
	fake.verify(t, 1, 1)
}

func TestHIDLifecycleConcurrentStop(t *testing.T) {
	fake := &fakeHID{}
	d := deviceWithFake(fake)
	start := make(chan struct{})
	var callers sync.WaitGroup
	for range 8 {
		callers.Go(func() {
			<-start
			d.Stop()
		})
	}
	close(start)
	callers.Wait()
	d.Stop()
	fake.verify(t, 1, 1)
}

func TestHIDLifecyclePartialInitialization(t *testing.T) {
	initLifecycleTestConfig(t)
	for _, switched := range []bool{false, true} {
		var replies int
		fake := &fakeHID{onRead: func(reply []byte) (int, error) {
			replies++
			if switched && replies == 1 {
				return len(reply), nil
			}
			return 2, nil
		}}
		if got := initDevice(0, 0, "test-duo", "fake", func(string) (hidTransport, error) {
			return fake, nil
		}); got != nil {
			t.Fatal("partially initialized device was published")
		}
		handoffs := 0
		if switched {
			handoffs = 1
		}
		fake.verify(t, 1, handoffs)
	}
}

func TestHIDLifecycleDisconnect(t *testing.T) {
	fake := &fakeHID{onRead: func([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }}
	d := deviceWithFake(fake)
	if _, err := d.transfer(cmdGetFirmware, nil, "test"); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("disconnected device unexpectedly replied: %v", err)
	}
	d.StopDirty()
	d.Stop()
	fake.verify(t, 1, 0)
}

func TestHIDLifecycleBlockedNativeCall(t *testing.T) {
	gate := newCallGate(t)
	fake := &fakeHID{onRead: func(reply []byte) (int, error) {
		gate.block()
		return len(reply), nil
	}}
	d := deviceWithFake(fake)
	if !d.ownHID("blocked-test-duo") {
		t.Fatal("could not reserve fixture handle")
	}
	d.workers.Done()
	d.startWorker(func() { _, _ = d.transfer(cmdGetFirmware, nil, "test") })
	await(t, gate.entered)
	d.beginShutdown(false)
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	if err := d.waitShutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked shutdown returned %v", err)
	}
	if deviceWithFake(&fakeHID{}).ownHID("blocked-test-duo") {
		t.Fatal("replacement admitted while a native operation still owned the handle")
	}
	fake.verify(t, 0, 0)
	gate.release()
	assertStopped(t, d)
	fake.verify(t, 1, 0)

	replacement := deviceWithFake(&fakeHID{})
	if !replacement.ownHID("blocked-test-duo") {
		t.Fatal("replacement not admitted after close")
	}
	replacement.workers.Done()
	replacement.StopDirty()
}

var testConfigDir string

func TestMain(m *testing.M) {
	status := m.Run()
	if testConfigDir != "" {
		if err := os.RemoveAll(testConfigDir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			status = 1
		}
	}
	os.Exit(status)
}

func initLifecycleTestConfig(t *testing.T) {
	t.Helper()
	if testConfigDir != "" {
		return
	}
	dir, err := os.MkdirTemp("", "cduo-fake-hid-")
	if err != nil {
		t.Fatal(err)
	}
	testConfigDir = dir
	t.Chdir(dir)
	profiles := filepath.Join(dir, "database", "temperatures")
	if err := os.MkdirAll(profiles, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "database", "rgb"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "database", "profiles"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("config.json", []byte(`{"LogLevel":"silent","LogFile":"-","GraphProfiles":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("database/rgb.json", []byte(`{"profiles":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "missing-sensor")
	encodedPath, err := json.Marshal(path)
	if err != nil {
		t.Fatal(err)
	}
	profile := fmt.Appendf(nil, `{"sensor":7,"device":%s,"emergencyPwm":100,"profiles":[{"min":0,"max":100,"fans":35,"pump":70}]}`, encodedPath)
	if err := os.WriteFile(filepath.Join(profiles, "ShutdownTest.json"), profile, 0600); err != nil {
		t.Fatal(err)
	}
	config.Init()
	logger.Init()
	rgb.Init()
	temperatures.Init()
}
