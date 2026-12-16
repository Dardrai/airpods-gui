package dongle

import (
	"encoding/binary"
	"errors"
	"math"
	"reflect"
	"slices"
	"testing"

	"github.com/Dardrai/airpods-gui/core/dongle/sim"
)

// healthClient is a dongle with nothing playing and AirPods Pro 3 whose reports can be read.
func healthClient(change func(*sim.Config)) (*Client, *sim.Device) {
	return firmware02Client(func(c *sim.Config) {
		c.Flags = 3
		c.Cached[SlotMetadata] = sim.CachedReport{Age: 1, Revision: 2, Packet: sim.Metadata("A3063", BatteryHealthFirmware, "SIMSERIAL123")}
		if change != nil {
			change(c)
		}
	})
}

// sentReportMessages are the kinds of message a route got, in order, repeats left out.
func sentReportMessages(device *sim.Device, route uint16) (kinds []uint16) {
	for _, message := range device.ReportMessages() {
		if message.Route == route && (len(kinds) == 0 || kinds[len(kinds)-1] != message.Kind) {
			kinds = append(kinds, message.Kind)
		}
	}
	return kinds
}

func TestBatteryHealthIsReadAndConfirmed(t *testing.T) {
	client, device := healthClient(func(c *sim.Config) {
		c.DiagnosticReport = sim.DiagnosticReport(
			sim.ReportEvent{Event: 0x110001, Payload: make([]byte, 451)},
			sim.HealthEvent(2, 88, [3]int16{-7, 15, 34}, 52, 240),
			sim.CapacityEvent(2, 525),
			sim.HealthEvent(1, math.MaxUint16, [3]int16{50, 15, 34}, 0, math.MaxUint32))
	})
	health, err := client.ReadBatteryHealth(BatteryHealthOfferWait, nil)
	if err != nil {
		t.Fatal(err)
	}
	cycles, capacity, seconds := uint16(88), 52.5, uint32(240)
	want := BatteryHealth{Left: &EarbudBatteryHealth{ChargeCycles: &cycles, CapacityMah: &capacity, Temperatures: &Temperatures{-7, 15, 34}, ChargingSeconds: &seconds}}
	if !reflect.DeepEqual(health, want) {
		t.Errorf("got %+v", health.Left)
	}
	if got := sentReportMessages(device, 0); !slices.Equal(got, []uint16{0, 1, 0xffff, 0x0d, 6, 9}) {
		t.Errorf("sent %#x", got)
	}
	if _, err := client.ReadBatteryHealth(BatteryHealthOfferWait, nil); !errors.Is(err, ErrBatteryHealthNotOffered) {
		t.Errorf("a confirmed report came again: %v", err)
	}
}

// The earbud holds back each report until the one before is confirmed.
func TestBatteryHealthGetsPastReportsWithoutBatteryValues(t *testing.T) {
	other := sim.DiagnosticReport(sim.ReportEvent{Event: 0x110001, Payload: make([]byte, 451)})
	client, device := healthClient(func(c *sim.Config) {
		c.DiagnosticReport = other
		c.DiagnosticReportsNext = []sim.Hex{other, sim.DiagnosticReport(sim.CapacityEvent(1, 525)),
			sim.DiagnosticReport(sim.HealthEvent(1, 88, [3]int16{9, 27, 36}, 0, 240)), other}
	})
	health, err := client.ReadBatteryHealth(BatteryHealthOfferWait, nil)
	if err != nil || health.Left != nil || health.Right == nil || *health.Right.ChargeCycles != 88 || *health.Right.CapacityMah != 52.5 {
		t.Fatalf("got %+v, %v", health.Right, err)
	}
	confirmed := 0
	for _, message := range device.ReportMessages() {
		if message.Kind == uint16(messageReportProcessed) {
			confirmed++
		}
	}
	if confirmed != 5 {
		t.Errorf("%d reports confirmed", confirmed)
	}
}

func TestBatteryHealthOfBothEarbudsAndTheCase(t *testing.T) {
	temperatures := [3]int16{9, 27, 36}
	whole := func(c *sim.Config) {
		c.DiagnosticReport = sim.DiagnosticReport(sim.ReportEvent{Event: 0x110001, Payload: make([]byte, 451)})
		c.DiagnosticReportsNext = []sim.Hex{sim.DiagnosticReport(sim.HealthEvent(1, 36, temperatures, 56, 581_940))}
		c.DiagnosticReportsOther = []sim.Hex{sim.DiagnosticReport(sim.HealthEvent(2, 37, temperatures, 56, 544_500))}
		c.DiagnosticReportsCase = []sim.Hex{sim.DiagnosticReport(sim.CaseHealthEvent(13, [3]int16{11, 28, 43}, 142_200, 107_940))}
	}
	client, device := healthClient(whole)
	health, err := client.ReadBatteryHealth(BatteryHealthOfferWait, t.Logf)
	if err != nil || !health.complete() {
		t.Fatalf("got %+v, %v", health, err)
	}
	if *health.Left.ChargeCycles != 37 || *health.Right.ChargeCycles != 36 || *health.Case.ChargeCycles != 13 ||
		health.Case.CapacityMah != nil || *health.Case.WirelessSeconds != 107_940 || health.Left.WirelessSeconds != nil ||
		*health.Case.Temperatures != (Temperatures{11, 28, 43}) {
		t.Errorf("got %+v %+v %+v", health.Left, health.Right, health.Case)
	}
	allowed := []uint16{0, 1, 6, 9, 0x0d, 0x0e, 0x10, 0x18, 0x1a, 0xffff}
	for _, message := range device.ReportMessages() {
		if !slices.Contains(allowed, message.Kind) {
			t.Errorf("sent message %#x, which is not for reading reports", message.Kind)
		}
	}

	// The routes are announced once; a later read finds them by asking the dongle.
	if _, err := client.ReadBatteryHealth(BatteryHealthOfferWait, nil); !errors.Is(err, ErrBatteryHealthNotOffered) {
		t.Errorf("second read: %v", err)
	}
	for _, route := range []uint16{5, 9} {
		syncs := 0
		for _, message := range device.ReportMessages() {
			if message.Route == route && message.Kind == 0 {
				syncs++
			}
		}
		if syncs != 2 {
			t.Errorf("route %d asked in %d of 2 reads", route, syncs)
		}
	}
}

func TestBatteryHealthProblems(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*sim.Config)
		want   error
		sent   []uint16
	}{
		"no answer":       {func(c *sim.Config) { c.DiagnosticReportUnanswered = true }, ErrBatteryHealthNoAnswer, []uint16{0}},
		"nothing offered": {func(c *sim.Config) { c.DiagnosticReportWithheld = true }, ErrBatteryHealthNotOffered, []uint16{0, 1, 0xffff}},
		"other events": {func(c *sim.Config) {
			c.DiagnosticReport = sim.DiagnosticReport(sim.ReportEvent{Event: 7, Payload: []byte{1}})
		}, ErrBatteryHealthNoValues, []uint16{0, 1, 0xffff, 0x0d, 6, 9}},
		"other AirPods": {func(c *sim.Config) {
			c.Cached[SlotMetadata] = sim.CachedReport{Age: 1, Revision: 1, Packet: sim.Metadata("A3063", "9A348", "S")}
		}, ErrBatteryHealthModel, nil},
		"not ready": {func(c *sim.Config) { c.Flags = 1 }, ErrNotReady, nil},
		"damaged":   {func(c *sim.Config) { c.DiagnosticReport[44+4] = 'X' }, errBatteryHealthMalformed, []uint16{0, 1, 0xffff, 0x0d, 6, 9}},
	} {
		t.Run(name, func(t *testing.T) {
			client, device := healthClient(tc.change)
			if _, err := client.ReadBatteryHealth(BatteryHealthOfferWait, nil); !errors.Is(err, tc.want) {
				t.Errorf("got %v", err)
			}
			if got := sentReportMessages(device, 0); !slices.Equal(got, tc.sent) {
				t.Errorf("sent %#x", got)
			}
		})
	}
	client, _ := healthClient(func(c *sim.Config) { c.Flags = 7 })
	var rejected *RequestRejected
	if _, err := client.ReadBatteryHealth(BatteryHealthOfferWait, nil); !errors.As(err, &rejected) || rejected.Code != 2 || err.Error() != batteryHealthBusyText {
		t.Errorf("while playing: %v", err)
	}
	client, _ = healthClient(func(c *sim.Config) { c.DiagnosticReport = nil })
	if _, err := client.ReadBatteryHealth(BatteryHealthOfferWait, nil); !errors.As(err, new(*Unsupported)) {
		t.Errorf("older firmware: %v", err)
	}
}

// No damaged report may crash or be read past its end.
func TestBatteryHealthRefusesDamagedReports(t *testing.T) {
	good := sim.DiagnosticReport(sim.HealthEvent(2, 88, [3]int16{1, 2, 3}, 52, 240), sim.CapacityEvent(2, 525))
	announced := reportAnnouncement{version: [4]uint32{9, 1, 47, 0}, size: len(good), parts: 2}
	if _, err := decodeBatteryHealth(collectedReport{announced, good}); err != nil {
		t.Fatal(err)
	}
	be := binary.BigEndian
	for name, damage := range map[string]func([]byte){
		"format":              func(b []byte) { be.PutUint32(b, 3) },
		"size":                func(b []byte) { be.PutUint32(b[8:], 1) },
		"version":             func(b []byte) { be.PutUint32(b[12:], 8) },
		"table size":          func(b []byte) { be.PutUint32(b[40:], 40) },
		"descriptor size":     func(b []byte) { be.PutUint32(b[44:], 41) },
		"no metadata":         func(b []byte) { be.PutUint32(b[44+28:], 0) },
		"no payload":          func(b []byte) { be.PutUint32(b[44+36:], 0) },
		"past the end":        func(b []byte) { be.PutUint32(b[44+32:], uint32(len(b)-4)) },
		"overflow":            func(b []byte) { be.PutUint32(b[44+32:], math.MaxUint32) },
		"inside the table":    func(b []byte) { be.PutUint32(b[44+32:], 44) },
		"overlap":             func(b []byte) { copy(b[84+24:84+40], b[44+24:44+40]) },
		"whole file metadata": func(b []byte) { be.PutUint32(b[28:], 44); be.PutUint32(b[32:], 4) },
	} {
		damaged := append([]byte(nil), good...)
		damage(damaged)
		if _, err := decodeBatteryHealth(collectedReport{announced, damaged}); !errors.Is(err, errBatteryHealthMalformed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := decodeBatteryHealth(collectedReport{announced, good[:len(good)-1]}); !errors.Is(err, errBatteryHealthMalformed) {
		t.Errorf("cut short: %v", err)
	}
	for i := range good {
		for _, flip := range []byte{1, 0x80, 0xff} {
			damaged := append([]byte(nil), good...)
			damaged[i] ^= flip
			_, _ = decodeBatteryHealth(collectedReport{announced, damaged})
		}
	}
}

func TestBatteryHealthKeepsWhatANewerReportLacks(t *testing.T) {
	cycles, newer, capacity := uint16(5), uint16(6), 50.0
	got := EarbudBatteryHealth{ChargeCycles: &cycles, CapacityMah: &capacity}.UpdatedBy(EarbudBatteryHealth{ChargeCycles: &newer})
	if *got.ChargeCycles != 6 || *got.CapacityMah != 50 {
		t.Errorf("got %+v", got)
	}
}
