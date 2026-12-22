package cduo

import (
	"OpenLinkHub/src/temperatures"
	"bytes"
	"testing"
)

func TestSpeedCommandEmergencyAndRecovery(t *testing.T) {
	profile := temperatures.TemperatureProfileData{
		EmergencyPWM: 90,
		Points: map[uint8][]temperatures.Point{
			1: {{X: 0, Y: 35}, {X: 41, Y: 35}, {X: 70, Y: 100}},
		},
	}
	d := &Device{cooling: map[int]CoolingChannel{
		0: {ChannelID: 0, Profile: "External"},
		1: {ChannelID: 1, Profile: "External"},
	}}
	d.coolingOnline.Store(true)
	for _, test := range []struct {
		name     string
		duty     byte
		response []byte
		reading  temperatures.ExternalReading
	}{
		{"emergency-unconfirmed", profile.EmergencyDuty(), nil,
			temperatures.ExternalReading{State: "error", FailSafe: true, Failure: "timeout"}},
		{"emergency-accepted", profile.EmergencyDuty(), []byte{0, 0, 0, 0},
			temperatures.ExternalReading{State: "error", FailSafe: true, Failure: "timeout"}},
		{"curve-recovered", byte(temperatures.Interpolate(profile.Points[1], 40)), []byte{0, 0, 0, 0},
			temperatures.ExternalReading{State: "ok", LastValidCelsius: new(float32(40))}},
	} {
		t.Run(test.name, func(t *testing.T) {
			data := map[int]byte{0: test.duty, 1: test.duty}
			for channel := range data {
				d.recordControl(channel, "External", test.reading.LastValidCelsius, &test.reading)
			}
			d.recordCommand(data, nil)
			accepted := sendSpeedPacket(data, 0, func(packet []byte) []byte {
				want := []byte{2, 0, 0, test.duty, 0, 1, 0, test.duty, 0}
				if !bytes.Equal(packet, want) {
					t.Fatalf("incorrect PWM command: %v, want %v", packet, want)
				}
				return test.response
			}, func() { t.Fatal("unexpected retry") })
			d.recordCommand(data, &accepted)
			channels := d.CoolingTelemetry()
			if len(channels) != 2 {
				t.Fatalf("bad channels: %+v", channels)
			}
			for _, status := range channels {
				if *status.RequestedPWM != test.duty || status.External.FailSafe != test.reading.FailSafe ||
					*status.CommandAccepted != (test.response != nil) || status.RPM != nil {
					t.Fatalf("invalid reported state: %+v", status)
				}
			}
		})
	}
	d.coolingOnline.Store(false)
	if status := d.CoolingTelemetry(); len(status) != 0 {
		t.Fatalf("unplugged controller still advertises current values: %+v", status)
	}
}

func TestSpeedCommandRetryStopsOnUSBFailure(t *testing.T) {
	calls := 0
	acknowledged := sendSpeedPacket(map[int]byte{0: 100}, 0, func(_ []byte) []byte {
		calls++
		if calls == 1 {
			return []byte{0, 0, 1, 0}
		}
		return nil
	}, func() {})
	if acknowledged || calls != 2 {
		t.Fatalf("retry should end when USB disappears, got accepted=%v calls=%d", acknowledged, calls)
	}
}
