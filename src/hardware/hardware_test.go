package hardware

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

type fixture struct {
	t *testing.T
	collector
}

func newFixture(t *testing.T) fixture {
	root := t.TempDir()
	return fixture{t, collector{sys: filepath.Join(root, "sys"), proc: filepath.Join(root, "proc")}}
}

func write(t *testing.T, path, value string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(value), mode); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) attrs(dir string, attributes map[string]string) {
	f.t.Helper()
	for file, value := range attributes {
		write(f.t, filepath.Join(dir, file), value, 0644)
	}
}

func (f fixture) chip(device, dir, name string, attributes map[string]string) string {
	f.t.Helper()
	chip := filepath.Join(device, "hwmon", dir)
	f.attrs(chip, attributes)
	write(f.t, filepath.Join(chip, "name"), name, 0644)
	symlink(f.t, device, filepath.Join(chip, "device"))
	symlink(f.t, chip, filepath.Join(f.sys, "class/hwmon", dir))
	return chip
}

func (f fixture) cpu(logical, pkg int, model string) {
	f.t.Helper()
	infoPath := filepath.Join(f.proc, "cpuinfo")
	info, _ := os.ReadFile(infoPath)
	write(f.t, infoPath, string(info)+fmt.Sprintf("processor : %d\nmodel name : %s\n\n", logical, model), 0644)
	dir := filepath.Join(f.sys, "devices/system/cpu", fmt.Sprintf("cpu%d", logical))
	f.attrs(dir, map[string]string{"topology/physical_package_id": fmt.Sprint(pkg)})
}

func (f fixture) pci(addr, class, vendor, id, driver string) string {
	f.t.Helper()
	device := filepath.Join(f.sys, "devices/pci0000:00", addr)
	f.attrs(device, map[string]string{"class": class, "vendor": vendor, "device": id})
	if driver != "" {
		symlink(f.t, filepath.Join(f.sys, "bus/pci/drivers", driver), filepath.Join(device, "driver"))
	}
	symlink(f.t, device, filepath.Join(f.sys, "bus/pci/devices", addr))
	return device
}

func value[T comparable](t *testing.T, actual *T, want T) {
	t.Helper()
	if actual == nil {
		t.Fatalf("missing value, want %v", want)
	}
	if *actual != want {
		t.Fatalf("got %v, want %v", *actual, want)
	}
}

func TestIntelPackages(t *testing.T) {
	for _, sockets := range []int{1, 2} {
		t.Run(fmt.Sprint(sockets), func(t *testing.T) {
			f := newFixture(t)
			f.options.CPUOffset = 1
			for i := 0; i < sockets; i++ {
				id := 2 * i
				f.cpu(2*i, id, fmt.Sprintf("Intel CPU %d", id))
				f.cpu(2*i+1, id, fmt.Sprintf("Intel CPU %d", id))
				f.chip(filepath.Join(f.sys, "devices/platform", fmt.Sprintf("coretemp.%d", i)),
					fmt.Sprintf("hwmon%d", 9-i), "coretemp", map[string]string{
						"temp7_input": fmt.Sprint(41000 + 1000*i), "temp7_label": fmt.Sprintf("Package id %d", id),
						"temp1_input": "35000", "temp1_label": "Core 0",
						"temp4_input": fmt.Sprint(39000 + 1000*i), "temp4_label": "Core 3",
					})
			}
			cpus := f.cpus(f.hwmon(), f.cpuTopology())
			if len(cpus) != sockets {
				t.Fatalf("got %v", cpus)
			}
			for i, cpu := range cpus {
				if cpu.PackageID != i*2 || cpu.Model != fmt.Sprintf("Intel CPU %d", i*2) {
					t.Fatalf("bad package identity: %+v", cpu)
				}
				value(t, cpu.PackageCelsius, float64(42+i))
				value(t, cpu.MaxCoreCelsius, float64(40+i))
			}
		})
	}
}

func TestK10tempSocketAssociationAndSemantics(t *testing.T) {
	f := newFixture(t)
	f.cpu(0, 0, "AMD CPU A")
	f.cpu(8, 2, "AMD CPU B")
	f.cpu(9, 2, "AMD CPU B")
	f.attrs(filepath.Join(f.sys, "devices/system/node/node4"), map[string]string{"cpulist": "8-9"})
	a := f.pci("0000:00:18.3", "0x060000", "0x1022", "0x1463", "k10temp")
	b := f.pci("0000:20:18.3", "0x060000", "0x1022", "0x1463", "k10temp")
	f.attrs(a, map[string]string{"local_cpulist": "0"})
	f.attrs(b, map[string]string{"numa_node": "4", "local_cpulist": "0,8-9"})
	f.chip(a, "hwmon9", "k10temp", map[string]string{"temp1_input": "52000"})
	f.chip(b, "hwmon1", "k10temp", map[string]string{
		"temp1_label": "Tctl", "temp1_input": "65000",
		"temp2_label": "Tdie", "temp2_input": "55000",
		"temp3_label": "Tccd1", "temp3_input": "50000",
		"temp4_label": "Tccd2", "temp4_input": "56000",
	})
	ambiguous := f.pci("0000:80:18.3", "0x060000", "0x1022", "0x1463", "k10temp")
	f.attrs(ambiguous, map[string]string{"local_cpulist": "0,8-9"})
	f.chip(ambiguous, "hwmon5", "k10temp", map[string]string{"temp2_label": "Tdie", "temp2_input": "91000"})

	cpus := f.cpus(f.hwmon(), f.cpuTopology())
	if len(cpus) != 2 || cpus[0].PackageID != 0 || cpus[1].PackageID != 2 {
		t.Fatalf("bad packages: %+v", cpus)
	}
	if cpus[0].PackageCelsius != nil || cpus[1].MaxCoreCelsius != nil {
		t.Fatalf("Tctl/CCD must retain their own semantics: %+v", cpus)
	}
	value(t, cpus[0].TctlCelsius, 52.0)
	value(t, cpus[1].TctlCelsius, 65.0)
	value(t, cpus[1].PackageCelsius, 55.0)
	value(t, cpus[1].MaxCCDCelsius, 56.0)
}

func TestCPUWithoutTemperatureAndConfiguredSensor(t *testing.T) {
	f := newFixture(t)
	f.cpu(0, 0, "CPU with no coretemp")
	cpus := f.cpus(nil, f.cpuTopology())
	if len(cpus) != 1 || cpus[0].PackageCelsius != nil {
		t.Fatalf("topology should be available without thermal sensors: %+v", cpus)
	}
	f.options = Options{CPUChip: "other", CPUFile: "temp3_input", CPUOffset: -1}
	f.chip(filepath.Join(f.sys, "devices/platform", "other"), "hwmon2", "other",
		map[string]string{"temp3_input": "1500"})
	cpus = f.cpus(f.hwmon(), f.cpuTopology())
	value(t, cpus[0].ConfiguredCelsius, 0.5)
	if cpus[0].PackageCelsius != nil {
		t.Fatal("configured sensor should not be presented as a package sensor")
	}
}

func TestMixedGPUDiscovery(t *testing.T) {
	f := newFixture(t)
	addAMD := func(addr, hwmon string, edge string) string {
		device := f.pci(addr, "0x038000", "0x1002", "0x1234", "amdgpu")
		f.attrs(device, map[string]string{
			"product_name": "Same accelerator", "gpu_busy_percent": "0",
			"mem_info_vram_total": "34359738368", "mem_info_vram_used": "123456789",
			"current_link_speed": "16.0 GT/s PCIe", "current_link_width": "16",
		})
		return f.chip(device, hwmon, "amdgpu", map[string]string{
			"temp1_label": "VRAM", "temp1_input": "49000",
			"temp5_label": "Edge", "temp5_input": edge,
			"temp3_label": "Hot Spot", "temp3_input": "63000",
			"power1_label": "PPT", "power1_average": "21000000", "power1_cap": "90000000",
		})
	}
	first := addAMD("0000:01:00.0", "hwmon11", "41000")
	gpus := f.gpus(context.Background(), f.hwmon())
	if len(gpus) != 1 || gpus[0].Model != "Same accelerator" {
		t.Fatalf("headless AMD GPU missing without SMI: %+v", gpus)
	}
	value(t, gpus[0].CoreCelsius, 41.0)
	value(t, gpus[0].MemoryCelsius, 49.0)
	value(t, gpus[0].HotspotCelsius, 63.0)
	value(t, gpus[0].LoadPercent, 0.0)
	value(t, gpus[0].PowerWatts, 21.0)
	value(t, gpus[0].PowerCapWatts, 90.0)
	value(t, gpus[0].LinkWidth, uint64(16))
	value(t, gpus[0].VRAMTotalBytes, uint64(34359738368))
	value(t, gpus[0].VRAMUsedBytes, uint64(123456789))
	if gpus[0].PowerLabel != "PPT (average)" {
		t.Fatal(gpus[0].PowerLabel)
	}

	addAMD("0000:02:00.0", "hwmon0", "44000")
	nouveau := f.pci("0001:02:00.0", "0x030000", "0x10de", "0x1111", "nouveau")
	f.chip(nouveau, "hwmon2", "nouveau", map[string]string{"temp1_input": "39000", "fan1_input": "1800"})
	gpuFromDRM := f.pci("0001:03:00.0", "0x120000", "0x8086", "0x2222", "")
	symlink(t, gpuFromDRM, filepath.Join(f.sys, "class/drm/renderD128/device"))
	symlink(t, nouveau, filepath.Join(f.sys, "class/drm/card4/device"))
	f.pci("0000:01:00.1", "0x040300", "0x1002", "0x5678", "snd_hda_intel")

	gpus = f.gpus(context.Background(), f.hwmon())
	if len(gpus) != 4 || gpus[0].PCIAddress != "0000:01:00.0" || gpus[1].PCIAddress != "0000:02:00.0" ||
		gpus[2].Driver != "nouveau" || gpus[3].PCIAddress != "0001:03:00.0" {
		t.Fatalf("bad mixed inventory: %+v", gpus)
	}
	value(t, gpus[1].CoreCelsius, 44.0)
	value(t, gpus[2].CoreCelsius, 39.0)
	value(t, gpus[2].FanRPM, uint64(1800))
	if gpus[2].HotspotCelsius != nil || gpus[2].MemoryCelsius != nil || gpus[3].CoreCelsius != nil {
		t.Fatal("unavailable readings must be absent")
	}

	if err := os.Remove(filepath.Join(f.sys, "class/hwmon/hwmon11")); err != nil {
		t.Fatal(err)
	}
	renumbered := filepath.Join(filepath.Dir(first), "hwmon27")
	if err := os.Rename(first, renumbered); err != nil {
		t.Fatal(err)
	}
	symlink(t, renumbered, filepath.Join(f.sys, "class/hwmon/hwmon27"))
	if after := f.gpus(context.Background(), f.hwmon()); !reflect.DeepEqual(gpus, after) {
		t.Fatalf("hwmon renumbering changed inventory: %+v", after)
	}
}

func TestGPURemovalAndInvalidSensors(t *testing.T) {
	f := newFixture(t)
	addr := "0000:01:00.0"
	a := f.pci(addr, "0x038000", "0x1002", "0x1234", "amdgpu")
	first := f.chip(a, "hwmon1", "amdgpu", map[string]string{
		"temp1_label": "Unknown", "temp1_input": "41000",
		"temp2_label": "Junction", "temp2_input": "bad",
		"temp3_label": "Memory", "temp3_input": "-999999",
		"temp5_label": "GPU core", "temp5_input": "0",
		"power1_average": "-255", "fan1_input": "99999999999999999999999999",
	})
	f.attrs(a, map[string]string{"gpu_busy_percent": "255"})
	b := f.pci("0000:02:00.0", "0x038000", "0x1002", "0x1234", "amdgpu")
	f.chip(b, "hwmon6", "amdgpu", map[string]string{"temp1_input": "35000"})

	chips := f.hwmon()
	gpus := f.gpus(context.Background(), chips)
	if len(gpus) != 2 {
		t.Fatal(gpus)
	}
	value(t, gpus[0].CoreCelsius, 0.0)
	if gpus[0].HotspotCelsius != nil || gpus[0].MemoryCelsius != nil || gpus[0].LoadPercent != nil ||
		gpus[0].PowerWatts != nil || gpus[0].FanRPM != nil {
		t.Fatal("invalid readings must be absent")
	}
	if err := os.Remove(filepath.Join(first, "temp5_input")); err != nil {
		t.Fatal(err)
	}
	if after := f.gpus(context.Background(), chips); after[0].CoreCelsius != nil {
		t.Fatal("unknown label or removed input became a core temperature")
	}
	if err := os.RemoveAll(a); err != nil {
		t.Fatal(err)
	}
	gpus = f.gpus(context.Background(), chips)
	if len(gpus) != 1 || gpus[0].PCIAddress != "0000:02:00.0" {
		t.Fatalf("removed device remained in inventory: %+v", gpus)
	}
	value(t, gpus[0].CoreCelsius, 35.0)
}

func TestNvidiaSMIMergesByPCIAddress(t *testing.T) {
	f := newFixture(t)
	a := f.pci("0000:01:00.0", "0x030200", "0x10de", "0x1234", "nvidia")
	f.chip(a, "hwmon4", "nvidia", map[string]string{"temp4_input": "41000", "temp4_label": "GPU core"})
	b := f.pci("0001:01:00.0", "0x030200", "0x10de", "0x1235", "nvidia")
	f.attrs(b, map[string]string{"product_name": "NVIDIA B"})
	if gpus := f.gpus(context.Background(), f.hwmon()); len(gpus) != 2 || gpus[1].Model != "NVIDIA B" || gpus[1].CoreCelsius != nil {
		t.Fatalf("PCI discovery should work without nvidia-smi: %+v", gpus)
	}

	f.nvidiaSMI = filepath.Join(f.t.TempDir(), "nvidia-smi")
	write(t, f.nvidiaSMI, "#!/bin/sh\ncat <<'EOF'\n00000001:01:00.0, Vendor B, 56.5, 0, 16384, 0, 50.25, 90\n"+
		"00000000:01:00.0, Vendor A, 42, [N/A], [N/A], [N/A], [N/A], [N/A]\n"+
		"00000000:02:00.0, Unknown GPU, 91, 100, 8, 8, 1, 1\nEOF\n", 0755)
	gpus := f.gpus(context.Background(), f.hwmon())
	if len(gpus) != 2 || gpus[0].Model != "Vendor A" || gpus[1].Model != "Vendor B" {
		t.Fatalf("bad SMI correlation: %+v", gpus)
	}
	value(t, gpus[0].CoreCelsius, 41.0)
	value(t, gpus[1].CoreCelsius, 56.5)
	value(t, gpus[1].VRAMTotalBytes, uint64(16)<<30)
	value(t, gpus[1].VRAMUsedBytes, uint64(0))
	value(t, gpus[1].LoadPercent, 0.0)
	value(t, gpus[1].PowerWatts, 50.25)
	if gpus[0].LoadPercent != nil || gpus[0].VRAMTotalBytes != nil {
		t.Fatal("unsupported SMI readings must be absent")
	}
}

func TestStorageAndCache(t *testing.T) {
	f := newFixture(t)
	f.cpu(0, 0, "Intel CPU")
	nvme := filepath.Join(f.sys, "devices/pci0000:00/0000:05:00.0/nvme/nvme0")
	disk := filepath.Join(f.sys, "devices/pci0000:00/0000:04:00.0/ata1/1:0:0:0")
	f.attrs(nvme, map[string]string{"model": "SSD"})
	f.attrs(disk, map[string]string{"model": "HDD", "power/runtime_status": "suspended"})
	f.chip(nvme, "hwmon1", "nvme", map[string]string{"temp1_input": "30900"})
	f.chip(disk, "hwmon2", "drivetemp", map[string]string{"temp1_input": "33300"})

	ctx, cancel := context.WithCancel(context.Background())
	var workers sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		workers.Wait()
		latest.Store(nil)
	})
	workers.Go(func() { f.run(ctx, 10*time.Millisecond, time.Hour) })
	var snapshot Snapshot
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snapshot = Current()
		if len(snapshot.Storage) > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if len(snapshot.CPUs) != 1 || len(snapshot.Storage) != 2 || snapshot.Storage[1].Model != "HDD" ||
		snapshot.Storage[1].Celsius != nil || snapshot.Storage[0].Model != "SSD" {
		t.Fatalf("bad storage snapshot: %+v", snapshot)
	}
	value(t, snapshot.Storage[0].Celsius, 30.9)
	f.attrs(disk, map[string]string{"power/runtime_status": "active"})
	workers.Go(func() {
		for i := 0; i < 10; i++ {
			_ = Current().Storage[1].Celsius
			time.Sleep(time.Millisecond)
		}
	})
	value(t, f.storage(f.hwmon())[1].Celsius, 33.3)
	if Current().Storage[1].Celsius != nil {
		t.Fatal("HTTP readers must keep cached storage until the storage poll")
	}
}

func TestCPUUtilizationByPackage(t *testing.T) {
	f := newFixture(t)
	f.cpu(0, 0, "Socket A")
	f.cpu(1, 0, "Socket A")
	f.cpu(8, 2, "Socket B")
	stat := filepath.Join(f.proc, "stat")
	write(t, stat, "cpu 0 0 0 0 0 0 0 0\ncpu0 10 0 0 90 0 0 0 0 50 0\ncpu1 10 0 0 90 0 0 0 0 0 0\ncpu8 10 0 0 90 0 0 0 0 0 0\nintr 12\n", 0644)
	before := f.cpuTimes(f.cpuTopology())
	write(t, stat, "cpu 0 0 0 0 0 0 0 0\ncpu0 30 0 0 170 0 0 0 0 1000 0\ncpu1 70 0 0 130 0 0 0 0 0 0\ncpu8 10 0 0 190 0 0 0 0 0 0\nintr 12\n", 0644)
	after := f.cpuTimes(f.cpuTopology())
	value(t, cpuLoad(before[0], after[0]), 40.0)
	value(t, cpuLoad(before[2], after[2]), 0.0)
	if cpuLoad(nil, after[0]) != nil {
		t.Fatal("first sample should omit CPU load")
	}
	delete(after[0], 1)
	if cpuLoad(before[0], after[0]) != nil {
		t.Fatal("socket with offline CPU should wait for a fresh baseline")
	}
	if cpuLoad(after[2], before[2]) != nil {
		t.Fatal("counter reset must invalidate the sample")
	}
}

func TestStorageTypeIdentifierAndMissingSensor(t *testing.T) {
	f := newFixture(t)
	nvme := filepath.Join(f.sys, "devices/pci0000:00/0000:07:00.0/nvme/nvme17")
	hdd := filepath.Join(f.sys, "devices/pci0000:00/0000:01:00.0/host7/1:0:0:0")
	sata := filepath.Join(f.sys, "devices/pci0000:00/0000:01:00.0/ata8/2:0:0:0")
	for _, fixture := range []struct {
		node, path, model, wwid, rotational string
	}{
		{"nvme17n1", nvme, "NVMe", "", "0"},
		{"nvme17n2", nvme, "NVMe", "", "0"},
		{"sda", hdd, "HDD", "naa.hdd", "1"},
		{"sdb", sata, "SATA SSD", "naa.ssd", "0"},
	} {
		block := filepath.Join(f.sys, "block", fixture.node)
		f.attrs(fixture.path, map[string]string{"model": fixture.model, "wwid": fixture.wwid})
		f.attrs(block, map[string]string{"queue/rotational": fixture.rotational})
		symlink(t, fixture.path, filepath.Join(block, "device"))
	}
	f.chip(nvme, "hwmon6", "nvme", map[string]string{"temp1_input": "32500"})
	f.chip(hdd, "hwmon5", "drivetemp", map[string]string{"temp1_input": "34000"})

	disks := f.storage(f.hwmon())
	if len(disks) != 3 || disks[0].ID != "0000:07:00.0" || disks[0].Kind != "nvme" ||
		disks[1].ID != "naa.hdd" || disks[1].Kind != "hdd" || disks[1].Driver != "drivetemp" ||
		disks[2].ID != "naa.ssd" || disks[2].Kind != "sata-ssd" || disks[2].Celsius != nil {
		t.Fatalf("unexpected inventory: %+v", disks)
	}
	value(t, disks[0].Celsius, 32.5)
	value(t, disks[1].Celsius, 34.0)
}

func TestRAMPageCacheAndAvailability(t *testing.T) {
	f := newFixture(t)
	info := filepath.Join(f.proc, "meminfo")
	write(t, info, "MemTotal: 1048576 kB\nMemAvailable: 786432 kB\nCached: 65536 kB\nSwapTotal: 0 kB\nSwapFree: 0 kB\n", 0644)
	memory := f.ram()
	if memory == nil || memory.TotalBytes != 1<<30 || memory.AvailableBytes != 3<<28 || memory.UsedBytes != 1<<28 {
		t.Fatalf("unexpected memory values: %+v", memory)
	}
	value(t, memory.PageCacheBytes, uint64(64)<<20)
	write(t, info, "MemTotal: 1024 kB\nMemAvailable: 512 kB\nCached: bad kB\nSwapTotal: 0 kB\nSwapFree: 0 kB\n", 0644)
	if memory := f.ram(); memory == nil || memory.PageCacheBytes != nil {
		t.Fatalf("unavailable cache should not invalidate the other fields: %+v", memory)
	}
}

func TestGPUInstantaneousPowerAndInvalidVRAM(t *testing.T) {
	f := newFixture(t)
	address := "0000:01:00.0"
	device := f.pci(address, "0x038000", "0x1002", "0x1234", "amdgpu")
	f.attrs(device, map[string]string{"mem_info_vram_used": "16000", "mem_info_vram_total": "8000"})
	f.chip(device, "hwmon6", "amdgpu", map[string]string{
		"power1_input": "12500000", "power1_average": "21000000", "power1_label": "PPT",
	})
	// Canonical PCI identity survives duplicate discovery paths.
	symlink(t, device, filepath.Join(f.sys, "bus/pci/devices/0000:01:01.0"))
	gpus := f.gpus(context.Background(), f.hwmon())
	if len(gpus) != 1 || gpus[0].PCIAddress != address || gpus[0].PowerLabel != "PPT (instantaneous)" {
		t.Fatalf("unexpected GPU metadata: %+v", gpus)
	}
	value(t, gpus[0].PowerWatts, 12.5)
	if gpus[0].VRAMUsedBytes != nil {
		t.Fatal("inconsistent usage should be unavailable")
	}
}
