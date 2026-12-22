package temperatures

import (
	"OpenLinkHub/src/logger"
	"context"
	"encoding/json"
	"errors"
	"golang.org/x/sys/unix"
	"io"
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
	externalReuseWindow    = 6 * time.Second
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
	mu           sync.Mutex
	sensors      map[externalKey]*externalSensor
	runningPaths map[string]bool
	swept        time.Time
	run          func(context.Context, string) (float32, string)
	log          func(externalKey, string)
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
	if p.Device == "" {
		return ExternalReading{State: "error", FailSafe: true, Failure: "profile-or-executable-missing"}
	}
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
	if now.Sub(sensor.lastAccess) > externalReuseWindow && sensor.reading.State == "ok" {
		sensor.reading.State = "pending"
		sensor.reading.FailSafe = true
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
		if s.runningPaths[key.path] {
			// A different profile or an edited timeout cannot spawn a duplicate.
			sensor.reading.State = "pending"
			sensor.reading.FailSafe = true
			sensor.reading.Failure = ""
		} else {
			if s.runningPaths == nil {
				s.runningPaths = make(map[string]bool)
			}
			s.runningPaths[key.path] = true
			sensor.running = true
			sensor.started = now
			go s.sample(key, sensor, now.Add(key.timeout))
		}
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
	delete(s.runningPaths, key.path)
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
	bytes []byte
	err   error
}

func runExternalExecutable(ctx context.Context, path string) (float32, string) {
	if ctx.Err() != nil {
		return 0, "timeout"
	}

	read, write, err := os.Pipe()
	if err != nil {
		return 0, "start-error"
	}
	defer read.Close()

	cmd := exec.Command(path)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout = write
	err = cmd.Start()
	_ = write.Close()
	var output externalOutput
	if err == nil {
		output, err = waitExternalExecutable(ctx, cmd, read)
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
	case len(output.bytes) > externalOutputLimit:
		return 0, "output-too-large"
	}

	raw := strings.TrimSpace(string(output.bytes))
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

// Wait for the process to exit before reaping it. Its unreaped PID pins
// the process group ID until cleanup has finished.
func waitExternalExecutable(ctx context.Context, cmd *exec.Cmd, read *os.File) (externalOutput, error) {
	pid := cmd.Process.Pid
	exited := make(chan error, 1)
	output := make(chan externalOutput, 1)
	go func() {
		var status unix.Siginfo
		for {
			err := unix.Waitid(unix.P_PID, pid, &status, unix.WEXITED|unix.WNOWAIT, nil)
			if !errors.Is(err, unix.EINTR) {
				exited <- err
				return
			}
		}
	}()
	go func() {
		defer read.Close()
		data, err := io.ReadAll(io.LimitReader(read, externalOutputLimit+1))
		output <- externalOutput{data, err}
	}()

	select {
	case err := <-exited:
		if err != nil {
			_ = cmd.Process.Kill()
			_ = read.Close()
			_ = cmd.Wait()
			return <-output, err
		}
	case <-ctx.Done():
		_ = unix.Kill(-pid, unix.SIGKILL)
		_ = read.Close()
		<-exited
		_ = cmd.Wait()
		return <-output, ctx.Err()
	}

	var result externalOutput
	var pipeErr error
	var received bool
	timer := time.NewTimer(100 * time.Millisecond)
	defer timer.Stop()
	select {
	case result = <-output:
		received = true
		pipeErr = result.err
	case <-timer.C:
		pipeErr = exec.ErrWaitDelay
	case <-ctx.Done():
		pipeErr = ctx.Err()
	}
	_ = unix.Kill(-pid, unix.SIGKILL)
	_ = read.Close()
	if !received {
		result = <-output
	}
	err := cmd.Wait()
	if err != nil {
		return result, err
	}
	return result, pipeErr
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
	if err := writeTemperatureProfile(location, name, profile); err != nil {
		logger.Log(logger.Fields{"profile": name, "error": err}).Error("Unable to save external sensor settings")
		return errors.New("unable to save external sensor settings")
	}
	temperatures.Profiles[name] = profile
	return nil
}

func writeTemperatureProfile(dir, name string, profile TemperatureProfileData) error {
	file, err := os.CreateTemp(dir, ".temperature-profile-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "    ")
	target := filepath.Join(dir, name+".json")
	if existing, err := os.Stat(target); err == nil {
		if err := file.Chmod(existing.Mode().Perm()); err != nil {
			_ = file.Close()
			return err
		}
	}
	writeErr := encoder.Encode(profile)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	return os.Rename(file.Name(), target)
}

// SpeedProfile keeps unnamed channels on the default curve, but an explicitly
// assigned profile which disappeared must not silently lower cooling.
func SpeedProfile(name string) *TemperatureProfileData {
	if name == "" {
		name = "Normal"
	}
	if profile := GetTemperatureProfile(name); profile != nil {
		return profile
	}
	return &TemperatureProfileData{Sensor: SensorTypeExternalExecutable}
}

// StartupPWM preserves the ordinary startup setting except when an automatic
// executable profile has not yet supplied a usable reading.
func StartupPWM(name string, fallback, pumpMinimum byte, manual bool) byte {
	if !manual {
		if profile := GetTemperatureProfile(name); profile != nil {
			if profile.Sensor == SensorTypeExternalExecutable {
				return max(profile.EmergencyDuty(), pumpMinimum)
			}
		} else if name != "" {
			return DefaultEmergencyPWM
		}
	}
	return fallback
}

// ExternalControlReading checks the parts of the configured curve needed by
// this channel before handing a valid sensor reading back to the controller.
func (p TemperatureProfileData) ExternalControlReading(reading ExternalReading, graph, pump bool) ExternalReading {
	if reading.FailSafe {
		return reading
	}
	valid := false
	if reading.LastValidCelsius == nil {
		reading.FailSafe = true
		reading.State = "pending"
		return reading
	}
	if graph {
		index := uint8(1)
		if pump {
			index = 0
		}
		points := p.Points[index]
		valid = len(points) > 0
		for _, point := range points {
			x, y := float64(point.X), float64(point.Y)
			valid = valid && !math.IsNaN(x) && !math.IsInf(x, 0) && y >= 0 && y <= 100
		}
	} else {
		for _, band := range p.Profiles {
			duty := band.Fans
			if pump {
				duty = band.Pump
			}
			if band.Max < band.Min+0.1 {
				continue
			}
			valid = duty <= 100
			if *reading.LastValidCelsius <= band.Max {
				break
			}
		}
	}
	if !valid {
		reading.FailSafe = true
		reading.State = "error"
		reading.Failure = "invalid-curve"
	}
	return reading
}
