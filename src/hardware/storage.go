package hardware

import (
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

var ataPort = regexp.MustCompile(`(^|/)ata[0-9]+(/|$)`)

func (c collector) storage(chips []hwmon) []Storage {
	devices := make(map[string]Storage)
	for _, path := range glob(c.sys, "block/*") {
		device, err := filepath.EvalSymlinks(filepath.Join(path, "device"))
		if err != nil || strings.HasPrefix(device, filepath.Join(c.sys, "devices/virtual")+"/") {
			continue
		}
		// Exclude devices such as optical drives and SCSI enclosures.
		if deviceType := read(device, "type"); deviceType != "" && deviceType != "0" {
			continue
		}
		disk := Storage{Model: read(device, "model"), ID: read(device, "wwid")}
		switch {
		case strings.HasPrefix(filepath.Base(path), "nvme"):
			disk.Kind = "nvme"
		case read(path, "queue/rotational") == "1":
			disk.Kind = "hdd"
		case read(path, "queue/rotational") == "0" &&
			(read(device, "vendor") == "ATA" || ataPort.MatchString(device)):
			disk.Kind = "sata-ssd"
		}
		// Multiple namespaces on one controller share its hwmon temperature.
		devices[device] = disk
	}

	for _, chip := range chips {
		if chip.device == "" || (chip.name != "nvme" && chip.name != "drivetemp") {
			continue
		}
		disk := devices[chip.device]
		disk.Driver = chip.name
		if disk.Model == "" {
			disk.Model = read(chip.device, "model")
		}
		if chip.name == "nvme" {
			disk.Kind = "nvme"
		}
		if !runtimeSuspended(chip.device) {
			if temp := temperature(chip.dir, "temp1_input"); temp != nil {
				keepMax(&disk.Celsius, *temp)
			}
		}
		devices[chip.device] = disk
	}

	byID := make(map[string]Storage, len(devices))
	for _, device := range slices.Sorted(maps.Keys(devices)) {
		disk := devices[device]
		if disk.ID == "" {
			disk.ID = c.storageID(device, disk.Kind)
		}
		if existing, ok := byID[disk.ID]; ok {
			if disk.Celsius != nil {
				keepMax(&existing.Celsius, *disk.Celsius)
			}
			if existing.Model == "" {
				existing.Model = disk.Model
			}
			if existing.Driver == "" {
				existing.Driver = disk.Driver
			}
			if existing.Kind == "" {
				existing.Kind = disk.Kind
			}
			disk = existing
		}
		byID[disk.ID] = disk
	}
	disks := make([]Storage, 0, len(byID))
	for _, disk := range byID {
		disks = append(disks, disk)
	}
	sort.Slice(disks, func(i, j int) bool { return disks[i].ID < disks[j].ID })
	return disks
}

func (c collector) storageID(device, kind string) string {
	if kind == "nvme" {
		for path := filepath.Dir(device); path != filepath.Dir(path); path = filepath.Dir(path) {
			if addr := filepath.Base(path); pciAddress.MatchString(addr) {
				return addr
			}
		}
		nqn, address := read(device, "subsysnqn"), read(device, "address")
		if nqn != "" && address != "" {
			return nqn + "@" + address
		}
	}
	return strings.TrimPrefix(device, c.sys+"/")
}
