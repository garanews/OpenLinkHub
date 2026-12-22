package hardware

import (
	"path/filepath"
	"regexp"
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
		if read(chip.device, "power/runtime_status") != "suspended" {
			disk.Celsius = temperature(chip.dir, "temp1_input")
		}
		devices[chip.device] = disk
	}

	disks := make([]Storage, 0, len(devices))
	for device, disk := range devices {
		if disk.ID == "" {
			disk.ID = c.storageID(device, disk.Kind)
		}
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
