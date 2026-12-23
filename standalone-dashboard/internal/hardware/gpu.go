package hardware

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	drmNode    = regexp.MustCompile(`^(card|renderD)[0-9]+$`)
	pciAddress = regexp.MustCompile(`^[0-9a-f]{4,8}:[0-9a-f]{2}:[0-9a-f]{2}\.[0-7]$`)
)

func (c collector) gpus(ctx context.Context, chips []hwmon) []GPU {
	drm := make(map[string]bool)
	for _, node := range glob(c.sys, "class/drm/*") {
		if !drmNode.MatchString(filepath.Base(node)) {
			continue
		}
		if device, err := filepath.EvalSymlinks(filepath.Join(node, "device")); err == nil {
			drm[device] = true
		}
	}

	gpus := []GPU{}
	smiDevices := make(map[string]bool)
	seenDevices := make(map[string]bool)
	suspendedNvidia := false
	for _, path := range glob(c.sys, "bus/pci/devices/*") {
		addr := filepath.Base(path)
		if !pciAddress.MatchString(addr) {
			continue
		}
		device, err := filepath.EvalSymlinks(path)
		if err != nil || seenDevices[device] {
			continue
		}
		class, _ := strconv.ParseUint(read(device, "class"), 0, 32)
		driver, _ := os.Readlink(filepath.Join(device, "driver"))
		if driver != "" {
			driver = filepath.Base(driver)
		}
		// 03 includes VGA, 3D and other display controllers, including headless GPUs.
		if class>>16 != 0x03 && !drm[device] && !isGPUDriver(driver) {
			continue
		}
		vendorID, deviceID := read(device, "vendor"), read(device, "device")
		if vendorID == "" || deviceID == "" {
			continue
		}
		gpu := GPU{
			PCIAddress: addr, VendorID: vendorID, DeviceID: deviceID, Driver: driver,
			Model: read(device, "product_name"),
		}
		if gpu.Model == "" {
			gpu.Model = c.pciNames[strings.TrimPrefix(vendorID, "0x")+":"+strings.TrimPrefix(deviceID, "0x")]
		}
		// Avoid sampling runtime-suspended hardware where the driver reports its state.
		suspended := runtimeSuspended(device)
		if !suspended {
			readGPU(&gpu, device, chips)
			if driver == "nvidia" {
				smiDevices[addr] = true
			}
		} else if driver == "nvidia" {
			suspendedNvidia = true
		}
		if _, err := os.Stat(path); err == nil {
			gpus = append(gpus, gpu)
			seenDevices[device] = true
		}
	}
	var vendorData map[string]GPU
	if len(smiDevices) > 0 && !suspendedNvidia && c.nvidiaSMI != "" {
		vendorData = queryNvidia(ctx, c.nvidiaSMI)
	}
	for i := range gpus {
		gpu := &gpus[i]
		if data, ok := vendorData[gpu.PCIAddress]; ok && smiDevices[gpu.PCIAddress] {
			fillNvidia(gpu, data)
		}
		if gpu.VRAMUsedBytes != nil && gpu.VRAMTotalBytes != nil && *gpu.VRAMUsedBytes > *gpu.VRAMTotalBytes {
			gpu.VRAMUsedBytes = nil
		}
		if gpu.Model == "" {
			gpu.Model = fmt.Sprintf("PCI GPU [%s:%s]", strings.TrimPrefix(gpu.VendorID, "0x"), strings.TrimPrefix(gpu.DeviceID, "0x"))
		}
	}
	return gpus
}

func isGPUDriver(driver string) bool {
	switch driver {
	case "amdgpu", "radeon", "nouveau", "nvidia", "i915", "xe":
		return true
	}
	return false
}

func readGPU(gpu *GPU, device string, chips []hwmon) {
	speed := read(device, "current_link_speed")
	if speed != "" && speed != "Unknown" {
		gpu.LinkSpeed = speed
	}
	if width := unsigned(device, "current_link_width"); width != nil && *width > 0 {
		gpu.LinkWidth = width
	}
	if gpu.Driver == "amdgpu" {
		if load := unsigned(device, "gpu_busy_percent"); load != nil && *load <= 100 {
			value := float64(*load)
			gpu.LoadPercent = &value
		}
		gpu.VRAMTotalBytes = unsigned(device, "mem_info_vram_total")
		gpu.VRAMUsedBytes = unsigned(device, "mem_info_vram_used")
	}

	var unlabeledCore *float64
	for _, chip := range chips {
		if chip.device != device {
			continue
		}
		for _, reading := range chip.temperatures() {
			switch strings.ToLower(reading.label) {
			case "edge", "core", "gpu core", "gpu temperature":
				keepMax(&gpu.CoreCelsius, reading.celsius)
			case "junction", "hotspot", "hot spot":
				keepMax(&gpu.HotspotCelsius, reading.celsius)
			case "mem", "memory", "vram", "memory junction":
				keepMax(&gpu.MemoryCelsius, reading.celsius)
			case "":
				// Only these drivers document an unlabeled first die/core reading.
				if reading.file == "temp1_input" && (chip.name == "amdgpu" || chip.name == "nouveau" || chip.name == "radeon") {
					keepMax(&unlabeledCore, reading.celsius)
				}
			}
		}
		if gpu.FanRPM == nil {
			gpu.FanRPM = unsigned(chip.dir, "fan1_input")
		}
		if gpu.PowerWatts == nil && gpu.PowerCapWatts == nil {
			gpu.PowerWatts = watts(chip.dir, "power1_input")
			measurement := "instantaneous"
			if gpu.PowerWatts == nil {
				gpu.PowerWatts = watts(chip.dir, "power1_average")
				measurement = "average"
			}
			gpu.PowerCapWatts = watts(chip.dir, "power1_cap")
			if gpu.PowerWatts != nil || gpu.PowerCapWatts != nil {
				gpu.PowerLabel = read(chip.dir, "power1_label")
				if gpu.PowerLabel == "" {
					gpu.PowerLabel = chip.name + " power1"
				}
				if gpu.PowerWatts != nil {
					gpu.PowerLabel += " (" + measurement + ")"
				}
			}
		}
	}
	if gpu.CoreCelsius == nil {
		gpu.CoreCelsius = unlabeledCore
	}
}

func watts(dir, file string) *float64 {
	raw := unsigned(dir, file)
	if raw == nil {
		return nil
	}
	value := float64(*raw) / 1e6
	return &value
}

func queryNvidia(ctx context.Context, executable string) map[string]GPU {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable,
		"--query-gpu=pci.bus_id,name,temperature.gpu,utilization.gpu,memory.total,memory.used,power.draw,power.limit",
		"--format=csv,noheader,nounits")
	cmd.WaitDelay = 100 * time.Millisecond
	data, err := cmd.Output()
	if err != nil {
		return nil
	}
	return parseNvidia(data)
}

func parseNvidia(data []byte) map[string]GPU {
	result := make(map[string]GPU)
	reader := csv.NewReader(bytes.NewReader(data))
	reader.FieldsPerRecord = 8
	for {
		row, err := reader.Read()
		if row == nil {
			return result
		}
		if err != nil {
			continue
		}
		address := strings.ToLower(strings.TrimSpace(row[0]))
		if !pciAddress.MatchString(address) {
			continue
		}
		domain, rest, _ := strings.Cut(address, ":")
		for len(domain) > 4 && domain[0] == '0' {
			domain = domain[1:]
		}
		result[domain+":"+rest] = GPU{
			Model:          strings.TrimSpace(row[1]),
			CoreCelsius:    number(row[2], -273.15, 1000),
			LoadPercent:    number(row[3], 0, 100),
			VRAMTotalBytes: mibToBytes(row[4]),
			VRAMUsedBytes:  mibToBytes(row[5]),
			PowerWatts:     number(row[6], 0, math.MaxFloat64),
			PowerCapWatts:  number(row[7], 0, math.MaxFloat64),
			PowerLabel:     "NVIDIA power.draw",
		}
	}
}

func number(s string, min, max float64) *float64 {
	value, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(value) || value < min || value > max {
		return nil
	}
	return &value
}

func mibToBytes(s string) *uint64 {
	const mib = 1 << 20
	value, err := strconv.ParseUint(strings.TrimSpace(s), 10, 64)
	if err != nil || value > math.MaxUint64/mib {
		return nil
	}
	size := value * mib
	return &size
}

func fillNvidia(gpu *GPU, data GPU) {
	if data.Model != "" && data.Model != "[N/A]" && data.Model != "N/A" {
		gpu.Model = data.Model
	}
	if gpu.CoreCelsius == nil {
		gpu.CoreCelsius = data.CoreCelsius
	}
	gpu.LoadPercent = data.LoadPercent
	gpu.VRAMTotalBytes, gpu.VRAMUsedBytes = data.VRAMTotalBytes, data.VRAMUsedBytes
	if gpu.PowerWatts == nil && gpu.PowerCapWatts == nil && (data.PowerWatts != nil || data.PowerCapWatts != nil) {
		gpu.PowerWatts, gpu.PowerCapWatts, gpu.PowerLabel = data.PowerWatts, data.PowerCapWatts, data.PowerLabel
	}
}

func loadPCINames(paths ...string) map[string]string {
	for _, path := range paths {
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		names := make(map[string]string)
		vendor := ""
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			line := scanner.Text()
			if len(line) < 6 || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "\t\t") {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			if !strings.HasPrefix(line, "\t") {
				vendor = fields[0]
			} else if len(vendor) == 4 && len(fields[0]) == 4 {
				names[vendor+":"+fields[0]] = strings.TrimSpace(line[5:])
			}
		}
		file.Close()
		return names
	}
	return nil
}
