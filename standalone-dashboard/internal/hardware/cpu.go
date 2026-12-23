package hardware

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

type logicalCPU struct {
	packageID int
	model     string
}

func (c collector) cpuTopology() map[int]logicalCPU {
	logical := make(map[int]logicalCPU)
	info, _ := os.ReadFile(filepath.Join(c.proc, "cpuinfo"))
	for _, block := range strings.Split(string(info), "\n\n") {
		fields := make(map[string]string)
		for _, line := range strings.Split(block, "\n") {
			key, value, ok := strings.Cut(line, ":")
			if ok {
				fields[strings.TrimSpace(key)] = strings.TrimSpace(value)
			}
		}
		index, err := strconv.Atoi(fields["processor"])
		if err != nil {
			continue
		}
		pkg, err := strconv.Atoi(fields["physical id"])
		if err != nil {
			pkg = -1
		}
		logical[index] = logicalCPU{pkg, fields["model name"]}
	}

	for _, dir := range glob(c.sys, "devices/system/cpu/cpu[0-9]*") {
		index, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(dir), "cpu"))
		if err != nil {
			continue
		}
		if pkg, err := strconv.Atoi(read(dir, "topology/physical_package_id")); err == nil && pkg >= 0 {
			logical[index] = logicalCPU{pkg, logical[index].model}
		}
	}
	return logical
}

func (c collector) cpus(chips []hwmon, logical map[int]logicalCPU) []CPU {
	packages := make(map[int]*CPU)
	for _, index := range slices.Sorted(maps.Keys(logical)) {
		cpu := logical[index]
		if cpu.packageID < 0 {
			continue
		}
		if pkg := packages[cpu.packageID]; pkg == nil || pkg.Model == "" {
			packages[cpu.packageID] = &CPU{PackageID: cpu.packageID, Model: cpu.model}
		}
	}

	// Package labels can also establish topology when CPU files are restricted.
	intelChips := make(map[string]int)
	for _, chip := range chips {
		if chip.name != "coretemp" {
			continue
		}
		for _, label := range glob(chip.dir, "temp*_label") {
			id, ok := strings.CutPrefix(read(chip.dir, filepath.Base(label)), "Package id ")
			if pkg, err := strconv.Atoi(id); ok && err == nil && pkg >= 0 {
				intelChips[chip.dir] = pkg
				if packages[pkg] == nil {
					packages[pkg] = &CPU{PackageID: pkg}
				}
				break
			}
		}
	}

	for _, chip := range chips {
		pkg, known := intelChips[chip.dir]
		if !known && (chip.name == "k10temp" || chip.name == "zenpower") {
			pkg, known = c.cpuPackageForDevice(chip.device, logical)
		}
		custom := (c.options.CPUChip != "" && chip.name == c.options.CPUChip) ||
			(c.options.CPUChip == "" && c.options.CPUFile != "" &&
				(chip.name == "coretemp" || chip.name == "k10temp" || chip.name == "zenpower"))
		if !known && len(packages) == 1 {
			for pkg = range packages {
				known = true
			}
		}
		cpu := packages[pkg]
		if !known || cpu == nil {
			continue
		}
		if custom && cpu.ConfiguredCelsius == nil {
			file := c.options.CPUFile
			if file == "" {
				file = "temp1_input"
			}
			if filepath.IsLocal(file) && filepath.Base(file) == file {
				if value := temperature(chip.dir, file); value != nil {
					*value += float64(c.options.CPUOffset)
					cpu.ConfiguredCelsius = value
				}
			}
		}
		if chip.name == "coretemp" || chip.name == "k10temp" || chip.name == "zenpower" {
			applyCPUSensors(cpu, chip, c.options.CPUOffset)
		}
	}

	cpus := make([]CPU, 0, len(packages))
	for _, cpu := range packages {
		cpus = append(cpus, *cpu)
	}
	sort.Slice(cpus, func(i, j int) bool { return cpus[i].PackageID < cpus[j].PackageID })
	return cpus
}

func applyCPUSensors(cpu *CPU, chip hwmon, offset int) {
	for _, reading := range chip.temperatures() {
		value := reading.celsius + float64(offset)
		label := strings.ToLower(reading.label)
		if chip.name == "coretemp" {
			switch {
			case strings.HasPrefix(label, "package id "):
				keepMax(&cpu.PackageCelsius, value)
			case strings.HasPrefix(label, "core "):
				keepMax(&cpu.MaxCoreCelsius, value)
			}
			continue
		}

		switch {
		case label == "tdie":
			keepMax(&cpu.PackageCelsius, value)
		case label == "tctl" || (chip.name == "k10temp" && label == "" && reading.file == "temp1_input"):
			// Older k10temp exposes only the control temperature in temp1.
			keepMax(&cpu.TctlCelsius, value)
		case strings.HasPrefix(label, "tccd"):
			keepMax(&cpu.MaxCCDCelsius, value)
		}
	}
}

// A NUMA node is not necessarily a socket. Only use its CPU list when all
// known members belong to a single package.
func (c collector) cpuPackageForDevice(device string, logical map[int]logicalCPU) (int, bool) {
	if device == "" {
		return 0, false
	}
	if node, err := strconv.Atoi(read(device, "numa_node")); err == nil && node >= 0 {
		path := filepath.Join(c.sys, "devices/system/node", "node"+strconv.Itoa(node))
		if pkg, ok := packageForCPUList(read(path, "cpulist"), logical); ok {
			return pkg, true
		}
	}
	return packageForCPUList(read(device, "local_cpulist"), logical)
}

func packageForCPUList(list string, logical map[int]logicalCPU) (int, bool) {
	pkg := -1
	for _, group := range strings.Split(list, ",") {
		first, last, isRange := strings.Cut(group, "-")
		lo, err := strconv.Atoi(first)
		if err != nil {
			return 0, false
		}
		hi := lo
		if isRange {
			hi, err = strconv.Atoi(last)
			if err != nil || hi < lo {
				return 0, false
			}
		}
		for index, cpu := range logical {
			if index < lo || index > hi || cpu.packageID < 0 {
				continue
			}
			if pkg >= 0 && pkg != cpu.packageID {
				return 0, false
			}
			pkg = cpu.packageID
		}
	}
	return pkg, pkg >= 0
}
