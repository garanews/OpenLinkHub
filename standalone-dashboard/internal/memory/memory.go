// Copied from OpenLinkHub cc2afb7b, src/systeminfo/systeminfo.go (GPL-3.0 or later).
package memory

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type MemoryUsage struct {
	Total       uint64
	Available   uint64
	Used        uint64
	UsedPercent float64
	SwapTotal   uint64
	SwapUsed    uint64
	SwapPercent float64
	Cached      *uint64 `json:",omitempty"`
}

// ParseMemoryUsage calculates used memory excluding reclaimable memory.
func ParseMemoryUsage(reader io.Reader) (*MemoryUsage, error) {
	values := make(map[string]uint64)
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 3 || fields[2] != "kB" {
			continue
		}

		name := strings.TrimSuffix(fields[0], ":")
		switch name {
		case "Cached":
			if value, err := strconv.ParseUint(fields[1], 10, 64); err == nil && value <= ^uint64(0)/1024 {
				values[name] = value * 1024
			}
		case "MemTotal", "MemAvailable", "SwapTotal", "SwapFree":
			value, err := strconv.ParseUint(fields[1], 10, 64)
			if err != nil || value > ^uint64(0)/1024 {
				return nil, fmt.Errorf("invalid memory value: %s", name)
			}
			values[name] = value * 1024
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	for _, name := range []string{"MemTotal", "MemAvailable", "SwapTotal", "SwapFree"} {
		if _, ok := values[name]; !ok {
			return nil, fmt.Errorf("missing memory value: %s", name)
		}
	}

	if values["MemTotal"] == 0 || values["MemAvailable"] > values["MemTotal"] || values["SwapFree"] > values["SwapTotal"] {
		return nil, fmt.Errorf("invalid memory totals")
	}

	data := &MemoryUsage{
		Total:     values["MemTotal"],
		Available: values["MemAvailable"],
		Used:      values["MemTotal"] - values["MemAvailable"],
		SwapTotal: values["SwapTotal"],
		SwapUsed:  values["SwapTotal"] - values["SwapFree"],
	}
	if cached, ok := values["Cached"]; ok {
		data.Cached = &cached
	}
	data.UsedPercent = float64(data.Used) / float64(data.Total) * 100
	if data.SwapTotal > 0 {
		data.SwapPercent = float64(data.SwapUsed) / float64(data.SwapTotal) * 100
	}
	return data, nil
}
