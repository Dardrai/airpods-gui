package dongle

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
)

const (
	// kindBatteryState is the typed request kind of the AirPods' own battery report (firmware 0.1.77).
	kindBatteryState = 28
	// kindChargeToFull is the typed request kind of a timed full charge (firmware 0.1.79).
	kindChargeToFull = 33
)

// Battery states as the AirPods report them (BatteryComponent.RawStatus). The two optimized
// states mean the charge is being held: the battery is not charging.
const (
	BatteryCharging            byte = 1
	BatteryNotCharging         byte = 2
	BatteryDisconnected        byte = 4
	BatteryHeldAtLimit         byte = 5 // Optimized Charge Limit
	BatteryHeldByOptimizedPlan byte = 6 // Optimized Battery Charging
)

// BatteryComponent is one battery of a BatteryState. Level is nil without a usable reading.
type BatteryComponent struct {
	Observed  bool
	Level     *byte
	RawLevel  byte
	RawStatus byte
	AgeMs     uint32
	Revision  uint32
}

// State names what the battery is doing.
func (b BatteryComponent) State() string {
	switch {
	case !b.Observed:
		return "not reported"
	case b.RawLevel == BatteryUnknown || b.RawStatus == BatteryDisconnected:
		return "unavailable"
	}
	switch b.RawStatus {
	case BatteryCharging:
		return "charging"
	case BatteryNotCharging:
		return "not charging"
	case BatteryHeldAtLimit:
		return "held by Optimized Charge Limit"
	case BatteryHeldByOptimizedPlan:
		return "held by Optimized Battery Charging"
	}
	return "unknown"
}

// BatteryState is what the AirPods said about their batteries on this connection. Unlike the
// batteries of Status it never mixes in Bluetooth advertisements.
type BatteryState struct {
	ControlSession    uint32
	Left, Right, Case BatteryComponent
}

const (
	batteryStateSize        = 44
	batteryStateHeader      = 8
	batteryStateRecordSize  = 12
	batteryStateRecordCount = 3
)

// DecodeBatteryState validates and decodes a kind 28 reply.
func DecodeBatteryState(reply []byte) (BatteryState, error) {
	malformed := errors.New("Unsupported dongle battery state response.")
	if len(reply) != batteryStateSize || reply[0] != 1 || reply[1] != batteryStateSize || reply[2] != batteryStateRecordCount || reply[3] != 0 {
		return BatteryState{}, malformed
	}
	le := binary.LittleEndian
	state := BatteryState{ControlSession: le.Uint32(reply[4:])}
	if state.ControlSession == 0 {
		return BatteryState{}, malformed
	}
	for i, component := range []*BatteryComponent{&state.Left, &state.Right, &state.Case} {
		record := reply[batteryStateHeader+i*batteryStateRecordSize:]
		level, status, flags, age, revision := record[0], record[1], record[2], le.Uint32(record[4:]), le.Uint32(record[8:])
		if flags > 1 || record[3] != 0 || (level > 100 && level != BatteryUnknown) {
			return BatteryState{}, malformed
		}
		if flags == 0 {
			if level != BatteryUnknown || status != 255 || age != math.MaxUint32 || revision != 0 {
				return BatteryState{}, malformed
			}
			*component = BatteryComponent{RawLevel: level, RawStatus: status}
			continue
		}
		if age == math.MaxUint32 || revision == 0 {
			return BatteryState{}, malformed
		}
		*component = BatteryComponent{Observed: true, RawLevel: level, RawStatus: status, AgeMs: age, Revision: revision}
		if level <= 100 && status != BatteryDisconnected {
			component.Level = &level
		}
	}
	return state, nil
}

// BatteryState reads what the AirPods reported about their batteries (kind 28). It is read-only.
// Unsupported means firmware older than 0.1.77.
func (c *Client) BatteryState() (BatteryState, error) { return c.batteryState(nil) }

func (c *Client) batteryState(generation *uint32) (BatteryState, error) {
	reply, err := c.TypedRequest([]byte{kindBatteryState}, generation)
	var unsupported *Unsupported
	if errors.As(err, &unsupported) {
		return BatteryState{}, &Unsupported{Message: "The AirPods' own battery report is unavailable: the dongle firmware is older than 0.1.77"}
	}
	if err != nil {
		return BatteryState{}, err
	}
	return DecodeBatteryState(reply)
}

// ChargeToFullFirmware is the only AirPods firmware a timed full charge was worked out on.
const ChargeToFullFirmware = "9B47"

// ChargeToFullWindow is how long the AirPods are asked to ignore optimized charging.
const ChargeToFullWindow = 4 * time.Hour

const (
	optimizedChargingSetting = "optimized-charging"
	chargeToFullPackets      = 3
)

// ChargeToFullAvailable reports whether these AirPods take the timed full charge: AirPods Pro 3
// running ChargeToFullFirmware.
func ChargeToFullAvailable(model, firmware string) bool {
	return slices.Contains([]string{"A3063", "A3064", "A3065"}, model) && firmware == ChargeToFullFirmware
}

// Errors of ChargeToFull that are found before anything is sent; they also match ErrNotSent.
var (
	ErrChargeToFullModel     = errors.New("Charging to full once needs AirPods Pro 3 running firmware " + ChargeToFullFirmware)
	ErrChargeToFullSetting   = errors.New("Optimized charging must be reported as on; there is nothing to make an exception from")
	errChargeToFullBadClock  = errors.New("This computer's clock is outside the range the AirPods take")
	errChargeToFullNoAirPods = errors.New("The AirPods have not reported their model yet; try again shortly")
)

// ChargeToFull asks the AirPods once to charge to full during the next four hours, leaving the
// Optimized charging setting on (kind 33), and returns when that window ends. The dongle sends
// three packets, and the AirPods confirm none of them: a nil error means all three went out, not
// that the AirPods charge to full. Unconfirmed means only some may have gone out. Never retry it
// automatically.
func (c *Client) ChargeToFull() (time.Time, error) {
	settings, err := c.SettingsClient()
	if err != nil {
		return time.Time{}, NotSent(err)
	}
	generation := settings.Status().Generation
	report, err := c.Cached(SlotMetadata)
	if err != nil {
		return time.Time{}, NotSent(err)
	}
	if report == nil {
		return time.Time{}, NotSent(errChargeToFullNoAirPods)
	}
	metadata, ok := ParseMetadata(report.Packet)
	if !ok {
		return time.Time{}, NotSent(errChargeToFullNoAirPods)
	}
	if !ChargeToFullAvailable(metadata.Model, metadata.Firmware) {
		return time.Time{}, NotSent(ErrChargeToFullModel)
	}
	values, err := settings.Read()
	if err != nil {
		return time.Time{}, NotSent(err)
	}
	setting, _ := LookupSetting(optimizedChargingSetting)
	if record, reported := values[setting.Control]; !reported || setting.Decode(record.Value) != "on" {
		return time.Time{}, NotSent(ErrChargeToFullSetting)
	}
	battery, err := c.batteryState(&generation)
	if err != nil {
		return time.Time{}, NotSent(err)
	}
	start := c.clock.Now().UTC()
	end := start.Add(ChargeToFullWindow)
	if start.Unix() <= 0 || end.Unix() > math.MaxUint32 {
		return time.Time{}, NotSent(errChargeToFullBadClock)
	}
	reply, err := c.TypedRequest(chargeToFullRequest(battery.ControlSession, start), &generation)
	if err != nil {
		var rejected *RequestRejected
		var unsupported *Unsupported
		switch {
		case errors.Is(err, ErrNotSent):
			return time.Time{}, err
		case errors.As(err, &unsupported):
			return time.Time{}, &Unsupported{Message: "Charging to full once is unavailable: the dongle firmware is older than 0.1.79"}
		case errors.As(err, &rejected) && rejected.Code >= 1 && rejected.Code <= 3:
			return time.Time{}, err
		}
		return time.Time{}, chargeToFullUnconfirmed(err.Error(), err)
	}
	if len(reply) != 1 || reply[0] > chargeToFullPackets {
		return time.Time{}, chargeToFullUnconfirmed("the dongle returned an invalid receipt", nil)
	}
	if reply[0] != chargeToFullPackets {
		return time.Time{}, chargeToFullUnconfirmed(fmt.Sprintf("only %d of %d packets went out", reply[0], chargeToFullPackets), nil)
	}
	return end.Truncate(time.Second), nil
}

// chargeToFullRequest is kind 33: the control session, the time as seconds and microseconds, and
// the same time as text.
func chargeToFullRequest(controlSession uint32, now time.Time) []byte {
	stamp := now.Format("2006-01-02T15:04:05") + "+00:00"
	request := []byte{kindChargeToFull}
	request = binary.LittleEndian.AppendUint32(request, controlSession)
	request = binary.LittleEndian.AppendUint32(request, uint32(now.Unix()))
	request = binary.LittleEndian.AppendUint32(request, uint32(now.Nanosecond()/1000))
	request = binary.LittleEndian.AppendUint16(request, uint16(len(stamp)))
	return append(request, stamp...)
}

func chargeToFullUnconfirmed(reason string, err error) error {
	return &Unconfirmed{
		Message: "charge to full: not confirmed: " + reason + ". Some of it may have been sent; it is not retried automatically.",
		Err:     err,
	}
}
