package temperatures

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExternalExecutableGraphProfile(t *testing.T) {
	points := []Point{{X: 0, Y: 35}, {X: 40, Y: 35}, {X: 50, Y: 50}, {X: 60, Y: 75}, {X: 70, Y: 100}}
	for _, test := range []struct {
		reading string
		pwm     float32
	}{
		{"35", 35},
		{"50", 50},
		{"55", 62.5},
		{"60", 75},
		{"70", 100},
		{"95", 100},
	} {
		t.Run(test.reading, func(t *testing.T) {
			executable := filepath.Join(t.TempDir(), "synthetic-temperature")
			if err := os.WriteFile(executable, []byte("#!/bin/sh\nprintf '%s\\n' "+test.reading+"\n"), 0755); err != nil {
				t.Fatal(err)
			}
			actual := Interpolate(points, GetExternalBinaryTemperature(executable))
			if actual != test.pwm {
				t.Fatalf("curve returned %v, want %v", actual, test.pwm)
			}
		})
	}
}
