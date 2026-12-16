package main

import (
	"strings"
	"testing"

	"github.com/Dardrai/airpods-gui/core/dongle/sim"
)

// requests counts the typed requests of one kind and length; length 0 takes any.
func requests(device *sim.Device, kind byte, length int) (count int) {
	for _, payload := range device.Commits() {
		if len(payload) > 0 && payload[0] == kind && (length == 0 || len(payload) == length) {
			count++
		}
	}
	return count
}

func TestFirmware02Commands(t *testing.T) {
	idle := func(c *sim.Config) { c.Flags = 3 }
	chargeable := func(c *sim.Config) {
		c.Cached[1] = sim.CachedReport{Age: 1, Revision: 1, Packet: sim.Metadata("A3064", "9B47", "SIMSERIAL123")}
	}
	old := func(c *sim.Config) {
		c.GameBuffer, c.AudioRestartPhases = 0, nil
		delete(c.Replies, 28)
		delete(c.Replies, 33)
		chargeable(c)
	}
	healthy := func(c *sim.Config) {
		c.Flags = 3
		c.Cached[1] = sim.CachedReport{Age: 1, Revision: 2, Packet: sim.Metadata("A3063", "9B47", "SIMSERIAL123")}
	}
	for _, tc := range []struct {
		name   string
		mutate func(*sim.Config)
		args   []string
		code   int
		out    string
		err    string
		kind   byte // counts requests of this kind and length
		length int
		sent   int
	}{
		{"buffer read", nil, []string{"game-buffer"}, 0, "Game Mode buffer: 60 ms\n", "", 29, 2, 0},
		{"buffer save", idle, []string{"game-buffer", "30"}, 0, "Game Mode buffer: 30 ms (saved and verified)\n", "", 29, 2, 1},
		{"buffer same", idle, []string{"game-buffer", "60"}, 0, "Game Mode buffer: 60 ms (no change needed; no write sent)\n", "", 29, 2, 0},
		{"buffer busy", nil, []string{"game-buffer", "15"}, 1, "", "Error: The dongle saves the Game Mode buffer only while idle", 29, 2, 1},
		{"buffer lost", func(c *sim.Config) { c.Flags, c.GameBufferWriteLost = 3, true }, []string{"game-buffer", "15"}, 3, "", "Game Mode buffer: not confirmed: the dongle reports 60 ms", 29, 2, 1},
		{"buffer old firmware", old, []string{"game-buffer", "15"}, 1, "", "Error: Game Mode buffer unavailable: the dongle firmware is older than 0.1.78", 29, 2, 0},
		{"buffer bad value", nil, []string{"game-buffer", "45"}, 2, "", "usage: airpods game-buffer", 29, 0, 0},
		{"restart", nil, []string{"restart-audio"}, 0, "restart-audio: restarted on USB; the dongle sent a new AAC-ELD audio packet\n", "", 27, 0, 4},
		{"restart busy", func(c *sim.Config) { c.Fail = map[byte]byte{27: 2} }, []string{"restart-audio"}, 1, "", "Error: The dongle cannot restart audio right now", 27, 0, 1},
		{"restart cancelled", func(c *sim.Config) { c.AudioRestartPhases = sim.Hex{1, 5} }, []string{"restart-audio"}, 3, "", "audio restart: not confirmed: the playback route changed", 27, 0, 2},
		{"restart old firmware", old, []string{"restart-audio"}, 1, "", "Error: Restarting audio is unavailable", 27, 0, 1},
		{"battery", nil, []string{"battery"}, 0, "Battery left: 80% (not charging, report age 1000 ms)\nBattery right: 75% (charging, report age 1000 ms)\nBattery case: 40% (not charging, report age 1000 ms)\n", "", 28, 1, 1},
		{"battery held", func(c *sim.Config) {
			c.Replies[28] = sim.BatteryReport([2]byte{80, 5}, [2]byte{80, 6}, [2]byte{255, 255})
		}, []string{"battery"}, 0, "Battery left: 80% (held by Optimized Charge Limit, report age 1000 ms)\nBattery right: 80% (held by Optimized Battery Charging, report age 1000 ms)\nBattery case: unknown (not reported)\n", "", 28, 1, 1},
		{"battery old firmware", old, []string{"battery"}, 1, "", "Error: The AirPods' own battery report is unavailable", 28, 1, 1},
		{"health", healthy, []string{"battery-health"}, 0, "Battery health left: 88 charge cycles; reported capacity 52.5 mAh; 9 to 36 °C, average 27 °C; charged for 150h50m0s\nBattery health right: no new report\nBattery health case: no new report\n", "", 26, 13, 1},
		{"health none", func(c *sim.Config) { healthy(c); c.DiagnosticReportWithheld = true }, []string{"battery-health"}, 1, "", "Error: The AirPods offered no report within 15 seconds", 26, 13, 1},
		{"health playing", func(c *sim.Config) { healthy(c); c.Flags = 7 }, []string{"battery-health"}, 1, "", "Error: The dongle reads battery health only while idle", 26, 13, 1},
		{"health other firmware", nil, []string{"battery-health"}, 1, "", "Error: Battery health needs AirPods Pro 3 running firmware 9B47", 26, 0, 0},
		{"charge", chargeable, []string{"charge-to-full"}, 0, "charge-to-full: requested until 2023-11-15T02:13:20Z; the AirPods do not confirm it. Use airpods battery to follow the charge.\n", "", 33, 40, 1},
		{"charge partial", func(c *sim.Config) { chargeable(c); c.Replies[33] = sim.Hex{1} }, []string{"charge-to-full"}, 3, "", "charge to full: not confirmed: only 1 of 3 packets went out", 33, 40, 1},
		{"charge other firmware", nil, []string{"charge-to-full"}, 1, "", "Error: Charging to full once needs AirPods Pro 3 running firmware 9B47", 33, 0, 0},
		{"charge limit off", func(c *sim.Config) {
			chargeable(c)
			for i := range c.Settings {
				if c.Settings[i].Control == 0x3b {
					c.Settings[i].Value = 2
				}
			}
		}, []string{"charge-to-full"}, 1, "", "Error: Optimized charging must be reported as on", 33, 0, 0},
		{"charge old firmware", old, []string{"charge-to-full"}, 1, "", "Error: The AirPods' own battery report is unavailable", 33, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := sim.Demo()
			if tc.mutate != nil {
				tc.mutate(&cfg)
			}
			device, stdout, stderr, code := exec(t, cfg, tc.args...)
			if code != tc.code || stdout != tc.out || !strings.HasPrefix(stderr, tc.err) || (tc.err == "" && stderr != "") {
				t.Errorf("got %d %q %q", code, stdout, stderr)
			}
			if got := requests(device, tc.kind, tc.length); got != tc.sent {
				t.Errorf("%d requests of kind %d, want %d: %x", got, tc.kind, tc.sent, device.Commits())
			}
		})
	}
	_, stdout, stderr, code := exec(t, sim.Demo(), "--json", "battery")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "\"right\": {\n    \"level\": 75,\n    \"state\": \"charging\",\n    \"raw_status\": 1,\n    \"age_ms\": 1000\n  }") {
		t.Errorf("json: %d %q %q", code, stdout, stderr)
	}
}

// The live events of newer firmware are not listed as things the dongle can do.
func TestDetailsLeaveOutLiveEvents(t *testing.T) {
	cfg := sim.Demo()
	cfg.Capabilities = 0xfc10
	_, stdout, _, code := exec(t, cfg, "status", "--details")
	if code != 0 || !strings.Contains(stdout, "typed-rpc, airpods-update-transport, case-lid-events\n") {
		t.Errorf("%d %q", code, stdout)
	}
}
