// Package hardware collects read-only Linux hardware telemetry for display.
package hardware

import (
	"context"
	"github.com/garanews/OpenLinkHub/standalone-dashboard/internal/memory"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	sampleInterval  = 5 * time.Second
	storageInterval = time.Minute
)

type CPU struct {
	PackageID         int      `json:"packageId"`
	LoadPercent       *float64 `json:"loadPercent,omitempty"`
	Model             string   `json:"model,omitempty"`
	PackageCelsius    *float64 `json:"packageCelsius,omitempty"`
	MaxCoreCelsius    *float64 `json:"maxCoreCelsius,omitempty"`
	TctlCelsius       *float64 `json:"tctlCelsius,omitempty"`
	MaxCCDCelsius     *float64 `json:"maxCcdCelsius,omitempty"`
	ConfiguredCelsius *float64 `json:"configuredCelsius,omitempty"`
}

type GPU struct {
	PCIAddress     string   `json:"pciAddress"`
	VendorID       string   `json:"vendorId"`
	DeviceID       string   `json:"deviceId"`
	Model          string   `json:"model"`
	Driver         string   `json:"driver,omitempty"`
	CoreCelsius    *float64 `json:"coreCelsius,omitempty"`
	HotspotCelsius *float64 `json:"hotspotCelsius,omitempty"`
	MemoryCelsius  *float64 `json:"memoryCelsius,omitempty"`
	LoadPercent    *float64 `json:"loadPercent,omitempty"`
	VRAMTotalBytes *uint64  `json:"vramTotalBytes,omitempty"`
	VRAMUsedBytes  *uint64  `json:"vramUsedBytes,omitempty"`
	PowerWatts     *float64 `json:"powerWatts,omitempty"`
	PowerCapWatts  *float64 `json:"powerCapWatts,omitempty"`
	PowerLabel     string   `json:"powerLabel,omitempty"`
	LinkSpeed      string   `json:"linkSpeed,omitempty"`
	LinkWidth      *uint64  `json:"linkWidth,omitempty"`
	FanRPM         *uint64  `json:"fanRpm,omitempty"`
}

type Storage struct {
	ID      string   `json:"id"`
	Model   string   `json:"model,omitempty"`
	Driver  string   `json:"driver,omitempty"`
	Kind    string   `json:"kind,omitempty"`
	Celsius *float64 `json:"celsius,omitempty"`
}

type RAM struct {
	TotalBytes     uint64  `json:"totalBytes"`
	UsedBytes      uint64  `json:"usedBytes"`
	AvailableBytes uint64  `json:"availableBytes"`
	PageCacheBytes *uint64 `json:"pageCacheBytes,omitempty"`
}

type Snapshot struct {
	CPUs    []CPU     `json:"cpus"`
	GPUs    []GPU     `json:"gpus"`
	Storage []Storage `json:"storage"`
	RAM     *RAM      `json:"ram,omitempty"`
}

type Options struct {
	CPUChip      string
	CPUFile      string
	CPUOffset    int
	UseNvidiaSMI bool
}

type collector struct {
	sys, proc string
	options   Options
	nvidiaSMI string
	pciNames  map[string]string
}

var latest atomic.Pointer[Snapshot]

// Current returns the latest snapshot. Its slices and fields are read-only.
func Current() Snapshot {
	if snapshot := latest.Load(); snapshot != nil {
		return *snapshot
	}
	return Snapshot{CPUs: []CPU{}, GPUs: []GPU{}, Storage: []Storage{}}
}

// Run refreshes the snapshot until ctx is canceled. Call it once at startup.
func Run(ctx context.Context, options Options) {
	c := collector{
		sys: "/sys", proc: "/proc", options: options,
		pciNames: loadPCINames("/usr/share/hwdata/pci.ids", "/usr/share/misc/pci.ids", "/usr/share/pci.ids"),
	}
	if options.UseNvidiaSMI {
		c.nvidiaSMI, _ = exec.LookPath("nvidia-smi")
	}
	c.run(ctx, sampleInterval, storageInterval)
}

func (c collector) run(ctx context.Context, interval, diskInterval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var diskSample time.Time
	var disks []Storage
	var cpuPrevious packageTimes
	for ctx.Err() == nil {
		now := time.Now()
		chips := c.hwmon()
		if now.Sub(diskSample) >= diskInterval {
			disks = c.storage(chips)
			diskSample = now
		}
		logical := c.cpuTopology()
		cpus := c.cpus(chips, logical)
		cpuCurrent := c.cpuTimes(logical)
		for i := range cpus {
			pkg := cpus[i].PackageID
			cpus[i].LoadPercent = cpuLoad(cpuPrevious[pkg], cpuCurrent[pkg])
		}
		cpuPrevious = cpuCurrent
		snapshot := Snapshot{CPUs: cpus, GPUs: c.gpus(ctx, chips), Storage: disks, RAM: c.ram()}
		latest.Store(&snapshot)

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type hwmon struct {
	dir, name, device string
}

func (c collector) hwmon() []hwmon {
	var chips []hwmon
	for _, path := range glob(c.sys, "class/hwmon/hwmon*") {
		dir, err := filepath.EvalSymlinks(path)
		if err != nil {
			continue
		}
		name := read(dir, "name")
		if name == "" {
			continue
		}
		device, err := filepath.EvalSymlinks(filepath.Join(dir, "device"))
		if err != nil && filepath.Base(filepath.Dir(dir)) == "hwmon" {
			device = filepath.Dir(filepath.Dir(dir))
		}
		chips = append(chips, hwmon{dir, name, device})
	}
	return chips
}

type thermalReading struct {
	file, label string
	celsius     float64
}

var tempFile = regexp.MustCompile(`^temp[0-9]+_input$`)

func (chip hwmon) temperatures() []thermalReading {
	var readings []thermalReading
	for _, path := range glob(chip.dir, "temp*_input") {
		file := filepath.Base(path)
		if !tempFile.MatchString(file) {
			continue
		}
		value := temperature(chip.dir, file)
		if value != nil {
			label := read(chip.dir, strings.TrimSuffix(file, "_input")+"_label")
			readings = append(readings, thermalReading{file, label, *value})
		}
	}
	return readings
}

func temperature(dir, file string) *float64 {
	value, err := strconv.ParseInt(read(dir, file), 10, 32)
	if err != nil || value < -273150 {
		return nil
	}
	celsius := float64(value) / 1000
	return &celsius
}

func unsigned(dir, file string) *uint64 {
	value, err := strconv.ParseUint(read(dir, file), 10, 64)
	if err != nil {
		return nil
	}
	return &value
}

func read(dir, file string) string {
	data, _ := os.ReadFile(filepath.Join(dir, file))
	return strings.TrimSpace(string(data))
}

func glob(dir, pattern string) []string {
	paths, _ := filepath.Glob(filepath.Join(dir, pattern))
	return paths
}

func keepMax(dst **float64, value float64) {
	if *dst == nil || value > **dst {
		*dst = &value
	}
}

func (c collector) ram() *RAM {
	file, err := os.Open(filepath.Join(c.proc, "meminfo"))
	if err != nil {
		return nil
	}
	defer file.Close()
	memory, err := memory.ParseMemoryUsage(file)
	if err != nil {
		return nil
	}
	return &RAM{TotalBytes: memory.Total, UsedBytes: memory.Used, AvailableBytes: memory.Available, PageCacheBytes: memory.Cached}
}

// A runtime suspend transition should not trigger fresh sensor polling.
func runtimeSuspended(device string) bool {
	state := read(device, "power/runtime_status")
	return state == "suspended" || state == "suspending"
}
