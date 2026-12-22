package temperatures

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func sensorScript(t *testing.T, path, body string, executable bool) {
	t.Helper()
	mode := os.FileMode(0644)
	if executable {
		mode = 0755
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func TestExternalExecutableFailures(t *testing.T) {
	for _, test := range []struct {
		name, body, failure string
		executable          bool
		want                float32
	}{
		{"valid", "#!/bin/sh\nprintf ' 42.375\\n'\n", "", true, 42.38},
		{"not-found", "", "not-found", false, 0},
		{"no-execute-permission", "#!/bin/sh\necho 45\n", "permission-denied", false, 0},
		{"bad-command-format", "not an executable format\n", "start-error", true, 0},
		{"nonzero-with-output", "#!/bin/sh\necho 45; exit 1\n", "exit-error", true, 0},
		{"blank-output", "#!/bin/sh\nprintf '  \\n'\n", "empty-output", true, 0},
		{"multiple-values", "#!/bin/sh\nprintf '36\\n40\\n'\n", "non-numeric", true, 0},
		{"non-numeric", "#!/bin/sh\necho error\n", "non-numeric", true, 0},
		{"nan", "#!/bin/sh\necho NaN\n", "invalid-temperature", true, 0},
		{"infinite", "#!/bin/sh\necho +Inf\n", "invalid-temperature", true, 0},
		{"negative-infinite", "#!/bin/sh\necho -Inf\n", "invalid-temperature", true, 0},
		{"zero", "#!/bin/sh\necho 0\n", "invalid-temperature", true, 0},
		{"negative", "#!/bin/sh\necho -20\n", "invalid-temperature", true, 0},
		{"too-hot", "#!/bin/sh\necho 150.01\n", "invalid-temperature", true, 0},
		{"oversized-output", "#!/bin/sh\nprintf '%0300d\\n' 0\n", "output-too-large", true, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "sensor")
			if test.body != "" {
				sensorScript(t, path, test.body, test.executable)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			got, failure := runExternalExecutable(ctx, path)
			if got != test.want || failure != test.failure {
				t.Fatalf("got (%v, %q), want (%v, %q)", got, failure, test.want, test.failure)
			}
			sampler := externalSampler{run: func(context.Context, string) (float32, string) { return got, failure }}
			sensor := &externalSensor{}
			sampler.sample(externalKey{path: path}, sensor, time.Now().Add(time.Second))
			if sensor.reading.FailSafe != (test.failure != "") {
				t.Fatalf("unexpected fail-safe state: %+v", sensor.reading)
			}
		})
	}
}

func TestExternalProcessGroupTimeoutAndCleanup(t *testing.T) {
	for _, test := range []struct {
		name, tail, failure string
		timeout             time.Duration
	}{
		{"timeout", "wait\n", "timeout", 200 * time.Millisecond},
		{"inherited-stdout", "echo 48\n", "output-not-closed", 2 * time.Second},
		{"detached-stdout", "echo 48\n", "", 2 * time.Second},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			path, marker := filepath.Join(dir, "script"), filepath.Join(dir, "leaked-child")
			body := fmt.Sprintf("#!/bin/sh\n(sleep 0.6; echo leaked > %q)", marker)
			if test.name == "detached-stdout" {
				body += " >/dev/null"
			}
			sensorScript(t, path, body+" &\n"+test.tail, true)
			ctx, cancel := context.WithTimeout(context.Background(), test.timeout)
			defer cancel()
			start := time.Now()
			reading, failure := runExternalExecutable(ctx, path)
			if failure != test.failure || (failure == "" && reading != 48) {
				t.Fatalf("got (%v, %s), want failure %q", reading, failure, test.failure)
			}
			if time.Since(start) > 500*time.Millisecond {
				t.Fatal("subprocess or its stdout pipe blocked past the expected timeout")
			}
			time.Sleep(time.Until(start.Add(650 * time.Millisecond)))
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("a child survived cleanup: %v", err)
			}
		})
	}
}

func TestSamplerRecoveryAndSingleProcess(t *testing.T) {
	key := externalKey{"fixture", 100 * time.Millisecond}
	var calls atomic.Int32
	release := make(chan struct{})
	started := make(chan struct{})
	events := make(chan string, 5)
	s := externalSampler{
		sensors: make(map[externalKey]*externalSensor),
		run: func(_ context.Context, _ string) (float32, string) {
			switch calls.Add(1) {
			case 1:
				return 41, ""
			case 2:
				close(started)
				<-release
				return 0, "timeout"
			case 3:
				return 0, "non-numeric"
			default:
				return 49.5, ""
			}
		},
		log: func(_ externalKey, failure string) { events <- failure },
	}
	if idle := s.status(key); idle.State != "idle" || calls.Load() != 0 {
		t.Fatalf("status started the script: %+v", idle)
	}

	s.poll(key)
	awaitExternal(t, func() bool { return s.status(key).State == "ok" })
	if reading := s.status(key); reading.FailSafe || *reading.LastValidCelsius != 41 || reading.LastValidAt == nil {
		t.Fatalf("unexpected healthy reading: %+v", reading)
	}
	makeDue := func() {
		s.mu.Lock()
		s.sensors[key].started = time.Now().Add(-2 * externalSampleInterval)
		s.mu.Unlock()
	}
	makeDue()
	s.poll(key)
	<-started
	var polls sync.WaitGroup
	for range 32 {
		polls.Go(func() { s.poll(key) })
	}
	polls.Wait()
	if calls.Load() != 2 {
		t.Fatalf("controller polls spawned extra processes: %d", calls.Load())
	}

	makeDue() // Model a command which cannot be reaped by the deadline.
	if reading := s.poll(key); !reading.FailSafe || reading.Failure != "timeout" || *reading.LastValidCelsius != 41 {
		t.Fatalf("deadline should activate emergency and retain last reading: %+v", reading)
	}
	if calls.Load() != 2 {
		t.Fatal("deadline started another command before the old one finished")
	}
	close(release)
	awaitExternal(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return !s.sensors[key].running
	})
	makeDue()
	s.poll(key)
	awaitExternal(t, func() bool { return s.status(key).Failure == "non-numeric" })
	makeDue()
	s.poll(key)
	awaitExternal(t, func() bool { return s.status(key).State == "ok" && len(events) == 2 })
	if reading := s.status(key); reading.FailSafe || *reading.LastValidCelsius != 49.5 {
		t.Fatalf("valid sample did not restore curve input: %+v", reading)
	}
	if failure, recovered := <-events, <-events; failure != "timeout" || recovered != "" {
		t.Fatalf("want exactly one activation and recovery, got %q and %q", failure, recovered)
	}
}

func awaitExternal(t *testing.T, predicate func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for !predicate() {
		if time.Now().After(deadline) {
			t.Fatal("external sampler did not reach expected state")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestExternalProfileCompatibilityAndSettings(t *testing.T) {
	var profile TemperatureProfileData
	err := json.Unmarshal([]byte(`{"sensor":7,"device":"/usr/local/bin/example","zeroRpm":false,"points":{"1":[{"x":0,"y":35},{"x":70,"y":100}]},"profiles":[{"min":0,"max":40,"fans":35},{"min":40,"max":70,"fans":80}]}`), &profile)
	if err != nil {
		t.Fatal(err)
	}
	if profile.ExternalTimeout() != 2000 || profile.EmergencyDuty() != 100 {
		t.Fatal("legacy profile should inherit the default settings")
	}
	if got := profile.ExternalCurveTemperature(40.04, false); got != float32(40)+0.1 {
		t.Fatalf("recovery in the gap between bands did not re-enter the curve: %v", got)
	}
	if got := profile.ExternalCurveTemperature(89, false); got != 70 {
		t.Fatalf("valid temperature above the last band did not reach its duty: %v", got)
	}
	savedProfiles, savedLocation := temperatures, location
	t.Cleanup(func() { temperatures, location = savedProfiles, savedLocation })
	location = t.TempDir()
	temperatures = &Temperatures{Profiles: map[string]TemperatureProfileData{"Legacy": profile, "Normal": {}}}

	if err := UpdateExternalProfile("Legacy", 99, 100); err == nil {
		t.Fatal("invalid timeout accepted")
	}
	if err := UpdateExternalProfile("Legacy", 2000, 0); err == nil {
		t.Fatal("invalid emergency duty accepted")
	}
	if err := UpdateExternalProfile("Normal", 2000, 100); err == nil {
		t.Fatal("non-external profile accepted")
	}
	if err := UpdateExternalProfile("Legacy", 700, 85); err != nil {
		t.Fatal(err)
	}
	file, err := os.ReadFile(filepath.Join(location, "Legacy.json"))
	if err != nil {
		t.Fatal(err)
	}
	var reloaded TemperatureProfileData
	if err := json.Unmarshal(file, &reloaded); err != nil {
		t.Fatal(err)
	}
	profile.ExternalTimeoutMillis, profile.EmergencyPWM = 700, 85
	if !reflect.DeepEqual(reloaded, profile) || !reflect.DeepEqual(*GetTemperatureProfile("Legacy"), profile) {
		t.Fatalf("configuration update altered other profile data: %+v", reloaded)
	}
}

func TestOneWorkerAcrossDifferentTimeoutsAndStaleReading(t *testing.T) {
	original := externalKey{"fixture", 100 * time.Millisecond}
	changed := externalKey{"fixture", 200 * time.Millisecond}
	var calls atomic.Int32
	first := make(chan struct{})
	unblock := make(chan struct{})
	s := externalSampler{
		sensors: make(map[externalKey]*externalSensor),
		run: func(context.Context, string) (float32, string) {
			if calls.Add(1) == 1 {
				close(first)
				<-unblock
			}
			return 42, ""
		},
	}
	defer func() {
		select {
		case <-unblock:
		default:
			close(unblock)
		}
	}()
	s.poll(original)
	<-first
	if got := s.poll(changed); !got.FailSafe || got.State != "pending" {
		t.Fatalf("new timeout should stay in emergency while the old worker is active: %+v", got)
	}
	s.mu.Lock()
	running := s.sensors[changed].running
	s.mu.Unlock()
	if running {
		t.Fatal("the timeout change started a second worker for the same path")
	}
	close(unblock)
	awaitExternal(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return !s.runningPaths[original.path]
	})
	s.poll(changed)
	awaitExternal(t, func() bool { return s.status(changed).State == "ok" })
	s.mu.Lock()
	s.sensors[changed].lastAccess = time.Now().Add(-2 * externalReuseWindow)
	s.mu.Unlock()
	if got := s.poll(changed); !got.FailSafe || got.State != "pending" || *got.LastValidCelsius != 42 {
		t.Fatalf("a stale reading should remain visible without controlling the fan: %+v", got)
	}
}

func TestStartupAndInvalidCurveStayInEmergency(t *testing.T) {
	validValue := float32(41)
	healthy := ExternalReading{State: "ok", LastValidCelsius: &validValue}
	profile := TemperatureProfileData{
		Sensor: SensorTypeExternalExecutable, EmergencyPWM: 35,
		Points:   map[uint8][]Point{1: {{X: 0, Y: 40}}},
		Profiles: []TemperatureProfile{{Min: 0, Max: 40, Fans: 30}, {Min: 40, Max: 80, Fans: 110}},
	}
	if got := profile.ExternalControlReading(healthy, true, false); got.FailSafe {
		t.Fatalf("valid constant curve was rejected: %+v", got)
	}
	for _, mode := range []struct{ graph, pump bool }{{true, true}, {false, false}} {
		if got := profile.ExternalControlReading(healthy, mode.graph, mode.pump); !got.FailSafe || got.Failure != "invalid-curve" {
			t.Fatalf("unusable curve fell through to normal control: %+v", got)
		}
	}
	saved := temperatures
	t.Cleanup(func() { temperatures = saved })
	temperatures = &Temperatures{Profiles: map[string]TemperatureProfileData{"External": profile, "Normal": {}}}
	if duty := StartupPWM("External", 50, 0, false); duty != 35 {
		t.Fatalf("startup ignored configured emergency PWM: %d", duty)
	}
	if duty := StartupPWM("External", 35, 50, false); duty != 50 {
		t.Fatalf("startup ignored pump minimum: %d", duty)
	}
	if duty := StartupPWM("missing", 50, 0, false); duty != 100 {
		t.Fatalf("missing configured profile used low PWM: %d", duty)
	}
	if duty := StartupPWM("External", 50, 0, true); duty != 50 {
		t.Fatalf("startup interfered with manual mode: %d", duty)
	}
}
