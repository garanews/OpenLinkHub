package hardware

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Linux counts user, nice, system, idle, iowait, irq, softirq and steal.
// guest and guest_nice are already included in user and nice.
type cpuTimes [8]uint64

type packageTimes map[int]map[int]cpuTimes

func (c collector) cpuTimes(logical map[int]logicalCPU) packageTimes {
	file, err := os.Open(filepath.Join(c.proc, "stat"))
	if err != nil {
		return nil
	}
	defer file.Close()

	stats := make(packageTimes)
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 || !strings.HasPrefix(fields[0], "cpu") {
			break
		}
		index, err := strconv.Atoi(strings.TrimPrefix(fields[0], "cpu"))
		cpu, ok := logical[index]
		if err != nil || !ok || cpu.packageID < 0 || len(fields) < 9 {
			continue
		}
		var times cpuTimes
		valid := true
		for i := range times {
			times[i], err = strconv.ParseUint(fields[i+1], 10, 64)
			if err != nil {
				valid = false
				break
			}
		}
		if valid {
			if stats[cpu.packageID] == nil {
				stats[cpu.packageID] = make(map[int]cpuTimes)
			}
			stats[cpu.packageID][index] = times
		}
	}
	return stats
}

func cpuLoad(previous, current map[int]cpuTimes) *float64 {
	if len(previous) == 0 || len(current) != len(previous) {
		return nil
	}
	var busy, total float64
	for index, now := range current {
		then, ok := previous[index]
		if !ok {
			return nil
		}
		for i := range now {
			if now[i] < then[i] {
				return nil
			}
			delta := float64(now[i] - then[i])
			total += delta
			if i != 3 && i != 4 {
				busy += delta
			}
		}
	}
	if total == 0 {
		return nil
	}
	load := 100 * busy / total
	return &load
}
