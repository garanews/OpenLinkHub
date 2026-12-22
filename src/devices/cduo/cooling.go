package cduo

import (
	"OpenLinkHub/src/temperatures"
	"sort"
)

type CoolingChannel struct {
	ChannelID        int                           `json:"channelId"`
	Name             string                        `json:"name"`
	Label            string                        `json:"label,omitempty"`
	Profile          string                        `json:"profile"`
	RPM              *int16                        `json:"rpm,omitempty"`
	ReferenceCelsius *float32                      `json:"referenceCelsius,omitempty"`
	RequestedPWM     *byte                         `json:"requestedPwm,omitempty"`
	CommandAccepted  *bool                         `json:"commandAccepted,omitempty"`
	External         *temperatures.ExternalReading `json:"external,omitempty"`
}

// CoolingTelemetry returns a copy of the last readings and commands, without USB I/O.
func (d *Device) CoolingTelemetry() []CoolingChannel {
	if !d.coolingOnline.Load() {
		return nil
	}
	d.coolingMu.RLock()
	defer d.coolingMu.RUnlock()
	result := make([]CoolingChannel, 0, len(d.cooling))
	for _, channel := range d.cooling {
		result = append(result, channel)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ChannelID < result[j].ChannelID })
	return result
}

func (d *Device) syncCoolingProfiles() {
	d.coolingMu.Lock()
	defer d.coolingMu.Unlock()
	for channelID, status := range d.cooling {
		device := d.Devices[channelID]
		status.Label = device.Label
		if status.Profile != device.Profile {
			status.Profile = device.Profile
			status.ReferenceCelsius, status.External = nil, nil
		}
		d.cooling[channelID] = status
	}
}

func (d *Device) recordControl(channelID int, profile string, reference *float32, external *temperatures.ExternalReading) {
	d.coolingMu.Lock()
	defer d.coolingMu.Unlock()
	channel, ok := d.cooling[channelID]
	if ok && channel.Profile == profile {
		channel.ReferenceCelsius = reference
		channel.External = external
		d.cooling[channelID] = channel
	}
}

func (d *Device) recordRPM(channelID int, rpm *int16) {
	d.coolingMu.Lock()
	defer d.coolingMu.Unlock()
	if channel, ok := d.cooling[channelID]; ok {
		channel.RPM = rpm
		d.cooling[channelID] = channel
	}
}

func (d *Device) invalidateRPM() {
	d.coolingMu.Lock()
	defer d.coolingMu.Unlock()
	for id, channel := range d.cooling {
		channel.RPM = nil
		d.cooling[id] = channel
	}
}

func (d *Device) recordCommand(data map[int]byte, accepted *bool) {
	d.coolingMu.Lock()
	defer d.coolingMu.Unlock()
	for channelID, duty := range data {
		if channel, ok := d.cooling[channelID]; ok {
			channel.RequestedPWM = &duty
			channel.CommandAccepted = accepted
			d.cooling[channelID] = channel
		}
	}
}

// sendSpeedPacket encodes a percentage using the controller's existing PWM
// command, and retries an explicit rejection while the controller is reachable.
func sendSpeedPacket(data map[int]byte, mode byte, write func([]byte) []byte, retry func()) bool {
	buffer := make([]byte, len(data)*4+1)
	buffer[0] = byte(len(data))
	keys := make([]int, 0, len(data))
	for channelID := range data {
		keys = append(keys, channelID)
	}
	sort.Ints(keys)
	for i, channelID := range keys {
		offset := 1 + i*4
		buffer[offset] = byte(channelID)
		buffer[offset+1] = mode
		buffer[offset+2] = data[channelID]
	}

	for attempt := 0; attempt < 22; attempt++ {
		response := write(buffer)
		if len(response) < 4 {
			return false
		}
		if response[2] == 0 {
			return true
		}
		if attempt == 0 {
			continue
		}
		retry()
	}
	return false
}
