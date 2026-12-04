package dongle

import (
	"encoding/binary"
	"errors"
)

// PhysicalVolume is the kind 16 reply: the AirPods' own volume as the dongle last observed
// it. Levels are AVRCP absolute volume, 0 to 127.
type PhysicalVolume struct {
	KnownPhysicalGain   bool
	PendingRequest      bool
	InFlightRequest     bool
	ActiveAuthority     bool
	EligibleUsbScope    bool
	ConfirmedLevel      *byte // nil when no level has been observed
	DesiredLevel        *byte // nil when no change is pending or in flight
	ObservationRevision uint32
	AuthorityToken      uint32
	RemainingLeaseMs    uint32
	UsbMediaGeneration  uint32
}

const (
	physicalVolumeSize         = 24
	physicalVolumeLevelUnknown = 255
	physicalVolumeLevelMaximum = 127
	physicalVolumeFlagsMask    = 31
)

// DecodePhysicalVolume validates and decodes a kind 16 reply.
func DecodePhysicalVolume(b []byte) (PhysicalVolume, error) {
	invalid := errors.New("Unsupported dongle physical volume.")
	if len(b) != physicalVolumeSize || b[0] != 1 || b[1]&^physicalVolumeFlagsMask != 0 {
		return PhysicalVolume{}, invalid
	}
	level := func(value byte) (*byte, error) {
		switch {
		case value == physicalVolumeLevelUnknown:
			return nil, nil
		case value > physicalVolumeLevelMaximum:
			return nil, invalid
		}
		return &value, nil
	}
	confirmed, err := level(b[2])
	if err != nil {
		return PhysicalVolume{}, err
	}
	desired, err := level(b[3])
	if err != nil {
		return PhysicalVolume{}, err
	}
	le := binary.LittleEndian
	return PhysicalVolume{
		KnownPhysicalGain:   b[1]&1 != 0,
		PendingRequest:      b[1]&2 != 0,
		InFlightRequest:     b[1]&4 != 0,
		ActiveAuthority:     b[1]&8 != 0,
		EligibleUsbScope:    b[1]&16 != 0,
		ConfirmedLevel:      confirmed,
		DesiredLevel:        desired,
		ObservationRevision: le.Uint32(b[4:]),
		AuthorityToken:      le.Uint32(b[8:]),
		RemainingLeaseMs:    le.Uint32(b[12:]),
		UsbMediaGeneration:  le.Uint32(b[16:]),
	}, nil
}

// PhysicalVolume reads the AirPods' physical volume (kind 16).
func (c *Client) PhysicalVolume() (PhysicalVolume, error) {
	reply, err := c.TypedRequest([]byte{kindReadPhysicalVolume}, nil)
	if err != nil {
		return PhysicalVolume{}, err
	}
	return DecodePhysicalVolume(reply)
}

// Object is the volume as a diagnostics record; unknown levels are null.
func (v PhysicalVolume) Object() Object {
	level := func(value *byte) any {
		if value == nil {
			return nil
		}
		return int(*value)
	}
	return Object{
		{"known_physical_gain", v.KnownPhysicalGain},
		{"pending_request", v.PendingRequest},
		{"in_flight_request", v.InFlightRequest},
		{"active_authority", v.ActiveAuthority},
		{"eligible_usb_scope", v.EligibleUsbScope},
		{"confirmed_level", level(v.ConfirmedLevel)},
		{"desired_level", level(v.DesiredLevel)},
		{"observation_revision", v.ObservationRevision},
		{"authority_token", v.AuthorityToken},
		{"remaining_lease_ms", v.RemainingLeaseMs},
		{"usb_media_generation", v.UsbMediaGeneration},
	}
}

func onOffByte(on bool) byte {
	if on {
		return 1
	}
	return 0
}

// emptyReply sends a typed request that the dongle answers with no payload.
func (c *Client) emptyReply(payload []byte) error {
	reply, err := c.TypedRequest(payload, nil)
	if err != nil {
		return err
	}
	if len(reply) != 0 {
		return errors.New("Unsupported dongle response.")
	}
	return nil
}

// SetInspection turns the AAC-ELD inspection on or off (kind 14); kind 13 reads it. The
// firmware turns it off by itself 120 seconds after the last enable.
func (c *Client) SetInspection(on bool) error {
	return c.emptyReply([]byte{kindEnableAacEldInspection, onOffByte(on)})
}

// SetBleScan resumes (true) or pauses (false) the dongle's BLE scan for diagnostics (kind 12).
func (c *Client) SetBleScan(on bool) error {
	return c.emptyReply([]byte{kindSetDiagnosticBleScan, onOffByte(on)})
}
