package dongle

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Dardrai/airpods-gui/core/dongle/sim"
)

func firmware02Client(change func(*sim.Config)) (*Client, *sim.Device) {
	cfg := sim.Demo()
	if change != nil {
		change(&cfg)
	}
	device := sim.New(cfg)
	client := NewClient(device)
	client.SetClock(sim.NewVirtualClock())
	return client, device
}

func TestGameBufferOffersOnlyKnownValues(t *testing.T) {
	client, device := firmware02Client(nil)
	if _, err := client.SetGameBuffer(45); !errors.Is(err, ErrNotSent) || len(device.Commits()) != 0 {
		t.Errorf("45 ms: %v, sent %x", err, device.Commits())
	}
	for _, reply := range [][]byte{nil, {1}, {2, 60}, {1, 45}, {1, 60, 0}} {
		if _, err := DecodeGameBuffer(reply); err == nil {
			t.Errorf("accepted %x", reply)
		}
	}
}

func TestRestartAudioNeverStartsTwice(t *testing.T) {
	starts := func(device *sim.Device) (count int) {
		var token []byte
		for _, payload := range device.Commits() {
			if payload[0] != kindRestartAudio {
				continue
			}
			if token != nil && !bytes.Equal(token, payload[2:]) {
				t.Errorf("request ID changed: %x", device.Commits())
			}
			token = payload[2:]
			if payload[1] == restartActionStart {
				count++
			}
		}
		return count
	}
	var unconfirmed *Unconfirmed
	for name, tc := range map[string]struct {
		change func(*sim.Config)
		good   bool
	}{
		"submitted":    {nil, true},
		"never done":   {func(c *sim.Config) { c.AudioRestartPhases = sim.Hex{1, 2} }, false},
		"unconfirmed":  {func(c *sim.Config) { c.AudioRestartPhases = sim.Hex{1, 6} }, false},
		"idle phase":   {func(c *sim.Config) { c.AudioRestartPhases = sim.Hex{0} }, false},
		"link trouble": {func(c *sim.Config) { c.Fail = map[byte]byte{kindRestartAudio: 6} }, false},
	} {
		client, device := firmware02Client(tc.change)
		source, err := client.RestartAudio()
		if tc.good && (err != nil || source != AudioRestartUSB) {
			t.Errorf("%s: %v %v", name, source, err)
		}
		if !tc.good && !errors.As(err, &unconfirmed) {
			t.Errorf("%s: %v", name, err)
		}
		if got := starts(device); got != 1 {
			t.Errorf("%s: %d starts", name, got)
		}
	}
	client, device := firmware02Client(nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.WithContext(ctx).RestartAudio(); !errors.Is(err, ErrNotSent) || starts(device) != 0 {
		t.Errorf("cancelled before the start: %v", err)
	}
}

func TestDecodeBatteryState(t *testing.T) {
	state, err := DecodeBatteryState(sim.BatteryReport([2]byte{80, 5}, [2]byte{55, 4}, [2]byte{255, 255}))
	if err != nil {
		t.Fatal(err)
	}
	if state.Left.Level == nil || *state.Left.Level != 80 || state.Left.State() != "held by Optimized Charge Limit" {
		t.Errorf("left %+v", state.Left)
	}
	if state.Right.Level != nil || state.Right.State() != "unavailable" {
		t.Errorf("a disconnected bud has no level: %+v", state.Right)
	}
	if state.Case.Observed || state.Case.Level != nil || state.Case.State() != "not reported" {
		t.Errorf("case %+v", state.Case)
	}
	for name, spoil := range map[string]func([]byte){
		"version":      func(b []byte) { b[0] = 2 },
		"count":        func(b []byte) { b[2] = 2 },
		"no session":   func(b []byte) { clear(b[4:8]) },
		"level":        func(b []byte) { b[8] = 120 },
		"flags":        func(b []byte) { b[10] = 2 },
		"reserved":     func(b []byte) { b[11] = 1 },
		"no revision":  func(b []byte) { clear(b[16:20]) },
		"ghost record": func(b []byte) { b[32] = 10 },
	} {
		reply := sim.BatteryReport([2]byte{80, 1}, [2]byte{55, 1}, [2]byte{255, 255})
		spoil(reply)
		if _, err := DecodeBatteryState(reply); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestChargeToFullRequestLayout(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 20, 30, 123456000, time.UTC)
	request := chargeToFullRequest(0x01020304, now)
	if len(request) != 40 || request[0] != 33 || !bytes.Equal(request[1:5], []byte{4, 3, 2, 1}) ||
		!bytes.Equal(request[9:15], []byte{0x40, 0xe2, 0x01, 0, 25, 0}) || string(request[15:]) != "2026-12-15T10:20:30+00:00" {
		t.Errorf("request %x", request)
	}
}
