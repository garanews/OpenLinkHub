package temperatures

import (
	"OpenLinkHub/src/logger"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	DefaultExternalTimeoutMillis = 2000
	DefaultEmergencyPWM          = 100
	MinExternalTimeoutMillis     = 100
	MaxExternalTimeoutMillis     = 10000
	MinEmergencyPWM              = 20

	externalSampleInterval = time.Second
	externalIdleRetention  = time.Minute
	externalOutputLimit    = 256
)

type ExternalReading struct {
	State            string     `json:"state"`
	FailSafe         bool       `json:"failSafe"`
	LastValidCelsius *float32   `json:"lastValidCelsius,omitempty"`
	LastValidAt      *time.Time `json:"lastValidAt,omitempty"`
	Failure          string     `json:"failure,omitempty"`
}

type externalKey struct {
	path    string
	timeout time.Duration
}

type externalSensor struct {
	reading    ExternalReading
	lastAccess time.Time
	started    time.Time
	running    bool
}

type externalSampler struct {
	mu      sync.Mutex
	sensors map[externalKey]*externalSensor
	swept   time.Time
	run     func(context.Context, string) (float32, string)
	log     func(externalKey, string)
}

var externalSamplerInstance = externalSampler{
	sensors: make(map[externalKey]*externalSensor),
	run:     runExternalExecutable,
	log: func(key externalKey, failure string) {
		fields := logger.Fields{"binary": key.path, "timeout": key.timeout.String()}
		if failure == "" {
			logger.Log(fields).Info("External temperature sensor recovered")
		} else {
			fields["failure"] = failure
			logger.Log(fields).Warn("External temperature sensor fail-safe activated")
		}
	},
}

func (p TemperatureProfileData) ExternalTimeout() int {
	if p.ExternalTimeoutMillis < MinExternalTimeoutMillis || p.ExternalTimeoutMillis > MaxExternalTimeoutMillis {
		return DefaultExternalTimeoutMillis
	}
	return p.ExternalTimeoutMillis
}

func (p TemperatureProfileData) EmergencyDuty() byte {
	if p.EmergencyPWM < MinEmergencyPWM || p.EmergencyPWM > 100 {
		return DefaultEmergencyPWM
	}
	return byte(p.EmergencyPWM)
}

func (p TemperatureProfileData) externalKey() externalKey {
	return externalKey{p.Device, time.Duration(p.ExternalTimeout()) * time.Millisecond}
}

// PollExternalSensor schedules a reading if due and returns immediately. The
// previous successful reading remains usable during a poll until its deadline.
func (p TemperatureProfileData) PollExternalSensor() ExternalReading {
	return externalSamplerInstance.poll(p.externalKey())
}

// ExternalSensorStatus reads the cached state without starting the executable.
func (p TemperatureProfileData) ExternalSensorStatus() ExternalReading {
	return externalSamplerInstance.status(p.externalKey())
}

func (s *externalSampler) status(key externalKey) ExternalReading {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sensor := s.sensors[key]; sensor != nil {
		reading := sensor.reading
		if time.Since(sensor.lastAccess) > externalIdleRetention {
			reading.State = "idle"
			reading.FailSafe = false
			reading.Failure = ""
		}
		return reading
	}
	return ExternalReading{State: "idle"}
}

func (s *externalSampler) poll(key externalKey) ExternalReading {
	now := time.Now()
	s.mu.Lock()
	if now.Sub(s.swept) >= externalIdleRetention {
		for k, item := range s.sensors {
			if !item.running && now.Sub(item.lastAccess) > externalIdleRetention {
				delete(s.sensors, k)
			}
		}
		s.swept = now
	}
	sensor := s.sensors[key]
	if sensor == nil {
		sensor = &externalSensor{reading: ExternalReading{State: "pending", FailSafe: true}}
		s.sensors[key] = sensor
	}
	sensor.lastAccess = now
	logTimeout := false
	if sensor.running {
		// Even an uninterruptible kernel operation cannot keep the fans on
		// a stale reading or cause another process for this sampling key.
		if now.Sub(sensor.started) >= key.timeout && sensor.reading.State != "error" {
			sensor.reading.State = "error"
			sensor.reading.FailSafe = true
			sensor.reading.Failure = "timeout"
			logTimeout = true
		}
	} else if now.Sub(sensor.started) >= externalSampleInterval {
		sensor.running = true
		sensor.started = now
		go s.sample(key, sensor, now.Add(key.timeout))
	}
	result := sensor.reading
	s.mu.Unlock()
	if logTimeout && s.log != nil {
		s.log(key, "timeout")
	}
	return result
}

func (s *externalSampler) sample(key externalKey, sensor *externalSensor, deadline time.Time) {
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	value, failure := s.run(ctx, key.path)
	now := time.Now()
	if ctx.Err() != nil {
		failure = "timeout"
	}

	s.mu.Lock()
	wasError := sensor.reading.State == "error"
	sensor.running = false
	if failure != "" {
		sensor.reading.State = "error"
		sensor.reading.FailSafe = true
		sensor.reading.Failure = failure
	} else {
		sensor.reading = ExternalReading{State: "ok", LastValidCelsius: &value, LastValidAt: &now}
	}
	s.mu.Unlock()

	if s.log != nil && wasError != (failure != "") {
		s.log(key, failure)
	}
}

// ExternalCurveTemperature makes the legacy table select a band even if the
// reading is outside its configured range or in a gap between bands.
func (p TemperatureProfileData) ExternalCurveTemperature(reading float32, graph bool) float32 {
	if graph {
		return reading
	}
	var last *TemperatureProfile
	for i := range p.Profiles {
		band := &p.Profiles[i]
		if band.Max < band.Min+0.1 {
			continue
		}
		if reading <= band.Max {
			return max(reading, band.Min+0.1)
		}
		last = band
	}
	if last != nil {
		return last.Max
	}
	return reading
}

// GetExternalBinaryTemperature retains the legacy scalar interface. Fan
// controllers use PollExternalSensor to distinguish a failure from a reading.
func GetExternalBinaryTemperature(path string) float32 {
	ctx, cancel := context.WithTimeout(context.Background(), DefaultExternalTimeoutMillis*time.Millisecond)
	defer cancel()
	value, _ := runExternalExecutable(ctx, path)
	return value
}

type externalOutput struct {
	buffer   bytes.Buffer
	overflow bool
}

func (o *externalOutput) Write(p []byte) (int, error) {
	room := externalOutputLimit - o.buffer.Len()
	o.overflow = o.overflow || len(p) > room
	o.buffer.Write(p[:min(room, len(p))])
	return len(p), nil
}

func runExternalExecutable(ctx context.Context, path string) (float32, string) {
	cmd := exec.CommandContext(ctx, path)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	killGroup := func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.Cancel = killGroup
	cmd.WaitDelay = 100 * time.Millisecond
	var output externalOutput
	cmd.Stdout = &output
	err := cmd.Run()
	if cmd.Process != nil {
		// Collect descendants which remain in the group after the leader exits.
		_ = killGroup()
	}

	switch {
	case ctx.Err() != nil:
		return 0, "timeout"
	case errors.Is(err, os.ErrNotExist), errors.Is(err, exec.ErrNotFound):
		return 0, "not-found"
	case errors.Is(err, os.ErrPermission):
		return 0, "permission-denied"
	case errors.Is(err, exec.ErrWaitDelay):
		return 0, "output-not-closed"
	case err != nil:
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return 0, "exit-error"
		}
		return 0, "start-error"
	case output.overflow:
		return 0, "output-too-large"
	}

	raw := strings.TrimSpace(output.buffer.String())
	if raw == "" {
		return 0, "empty-output"
	}
	temperature, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, "non-numeric"
	}
	rounded := math.Round(temperature*100) / 100
	if math.IsNaN(temperature) || math.IsInf(temperature, 0) || rounded <= 0 || temperature > 150 {
		return 0, "invalid-temperature"
	}
	return float32(rounded), ""
}

// UpdateExternalProfile applies settings only to an existing executable profile.
func UpdateExternalProfile(name string, timeoutMillis, pwm int) error {
	if !filepath.IsLocal(name) || filepath.Base(name) != name {
		return errors.New("invalid external executable profile name")
	}
	if timeoutMillis < MinExternalTimeoutMillis || timeoutMillis > MaxExternalTimeoutMillis {
		return errors.New("timeout must be between 100 and 10000 milliseconds")
	}
	if pwm < MinEmergencyPWM || pwm > 100 {
		return errors.New("emergency PWM must be between 20 and 100 percent")
	}

	mutex.Lock()
	defer mutex.Unlock()
	profile, ok := temperatures.Profiles[name]
	if !ok || profile.Sensor != SensorTypeExternalExecutable || profile.Internal {
		return errors.New("no editable external executable profile with that name")
	}
	profile.ExternalTimeoutMillis, profile.EmergencyPWM = timeoutMillis, pwm
	if err := writeExternalProfile(location, name, profile); err != nil {
		logger.Log(logger.Fields{"profile": name, "error": err}).Error("Unable to save external sensor settings")
		return errors.New("unable to save external sensor settings")
	}
	temperatures.Profiles[name] = profile
	return nil
}

func writeExternalProfile(dir, name string, profile TemperatureProfileData) error {
	file, err := os.CreateTemp(dir, ".temperature-profile-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "    ")
	writeErr := encoder.Encode(profile)
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(dir, name+".json"))
}
