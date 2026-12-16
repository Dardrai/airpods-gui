package ui

import (
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2/test"

	"github.com/Dardrai/airpods-gui/core/dongle"
	"github.com/Dardrai/airpods-gui/core/dongle/sim"
)

func TestGameBufferIsSavedWhileIdle(t *testing.T) {
	cfg := sim.Demo()
	cfg.Flags = 3 // connected, nothing playing
	r := newRig(t, cfg)
	r.shown()
	tools := r.w.audio.tools
	r.until(func() bool { return tools.known == 60 }, "buffer read")
	r.main(func() {
		if !r.onScreen(tools.rows[0]) || tools.buffer.Disabled() || tools.buffer.Selected != bufferLabel(60) {
			t.Errorf("shown %v, selected %q", r.onScreen(tools.rows[0]), tools.buffer.Selected)
		}
		if !tools.restart.Disabled() {
			t.Error("restart offered with nothing playing")
		}
		tools.buffer.SetSelected(bufferLabel(30))
	})
	r.until(func() bool { return tools.known == 30 && !tools.busy }, "buffer saved")
	saves := 0
	for _, commit := range r.dev.Commits() {
		if commit[0] == 29 && len(commit) == 2 {
			saves++
		}
	}
	if saves != 1 {
		t.Errorf("%d saves", saves)
	}
}

func TestStreamToolsStayOffOlderFirmware(t *testing.T) {
	cfg := sim.Demo()
	cfg.GameBuffer = 0
	r := newRig(t, cfg)
	r.shown()
	tools := r.w.audio.tools
	r.until(func() bool { return tools.asked }, "refusal")
	r.main(func() {
		if r.onScreen(tools.rows[0]) || r.onScreen(tools.rows[1]) || !r.onScreen(r.w.audio.gameModeCard) {
			t.Error("rows of newer firmware shown")
		}
		r.w.audio.read()
	})
	r.flush()
	if count, _ := requestsOfKind(r.dev, 29); count != 1 {
		t.Errorf("asked %d times", count)
	}
}

func TestRestartAudioWhilePlaying(t *testing.T) {
	cfg := sim.Demo()
	cfg.Codec = codecAACELD
	r := newRig(t, cfg)
	r.shown()
	tools := r.w.audio.tools
	r.until(func() bool { return tools.known != 0 && !tools.restart.Disabled() }, "restart offered")
	r.main(func() {
		test.Tap(tools.restart)
	})
	r.until(func() bool { return strings.HasSuffix(r.w.banner.Text, "new audio is being sent") }, "restarted")
}

func TestChargeToFullOnlyWhereItWorks(t *testing.T) {
	t.Run("other firmware", func(t *testing.T) {
		r := newRig(t, sim.Demo())
		r.shown()
		r.until(func() bool { return r.w.audio.tools.known != 0 }, "buffer read")
		r.main(func() {
			if r.onScreen(r.w.charge.content) {
				t.Error("offered on firmware it was never worked out for")
			}
		})
	})
	t.Run("9B47", func(t *testing.T) {
		cfg := sim.Demo()
		cfg.Cached[1] = sim.CachedReport{Age: 1, Revision: 2, Packet: sim.Metadata("A3063", "9B47", "SIMSERIAL123")}
		r := newRig(t, cfg)
		r.shown()
		r.main(func() { r.w.SetInfo(dongle.Metadata{Model: "A3063", Firmware: "9B47"}) })
		r.until(func() bool { return r.w.charge.content.Visible() }, "offered")
		r.main(func() { test.Tap(r.w.charge.button) })
		r.until(func() bool { return strings.Contains(r.w.banner.Text, "requested until") }, "sent")
		if count, _ := requestsOfKind(r.dev, 33); count != 1 {
			t.Errorf("%d requests", count)
		}
	})
}

// The case lid and Conversation Awareness reach the status as capability bits: no new reads.
func TestLiveEventsDoNotRereadSettings(t *testing.T) {
	r := newRig(t, sim.Demo())
	r.shown()
	r.settle()
	r.flush()
	before, _ := requestsOfKind(r.dev, 2)
	r.main(func() {
		st := r.w.state
		st.Status.Capabilities |= dongle.CapConversationDuck | dongle.CapCaseLidOpen
		r.w.Update(st)
	})
	r.flush()
	if after, _ := requestsOfKind(r.dev, 2); after != before {
		t.Errorf("%d snapshot reads after a live event", after-before)
	}
}

// Systems keep the stream open after a pause: the buffer is then saved between a release and a
// takeover, once the user agreed to the interruption.
func TestGameBufferReconnectsWhenTheStreamStaysOpen(t *testing.T) {
	cfg := sim.Demo()
	cfg.Flags = 0x47
	r := newRig(t, cfg)
	r.shown()
	tools := r.w.audio.tools
	accept := false
	r.main(func() { r.w.confirm = func(_, _, _ string, answer func(bool)) { answer(accept) } })
	r.until(func() bool { return tools.known == 60 && !tools.buffer.Disabled() }, "buffer offered while streaming")
	r.main(func() { tools.buffer.SetSelected(bufferLabel(15)) })
	r.flush()
	r.main(func() {
		if tools.busy || tools.buffer.Selected != bufferLabel(60) || !r.w.state.Status.Connected {
			t.Errorf("cancelled: busy %v, selected %q", tools.busy, tools.buffer.Selected)
		}
		accept = true
		tools.buffer.SetSelected(bufferLabel(15))
	})
	r.untilWithin(20*time.Second, func() bool {
		return tools.known == 15 && !tools.busy && !r.w.reconnecting && r.w.state.Status.Connected
	}, "saved and connected again")
	r.main(func() {
		if tools.buffer.Selected != bufferLabel(15) || r.w.disconnecting {
			t.Errorf("selected %q, disconnecting %v", tools.buffer.Selected, r.w.disconnecting)
		}
	})
	var order []byte
	for _, commit := range r.dev.Commits() {
		if commit[0] == 21 || (commit[0] == 29 && len(commit) == 2) {
			order = append(order, commit[0])
		}
	}
	if string(order) != string([]byte{21, 29, 21}) {
		t.Errorf("sent %v, want release, save, takeover", order)
	}
}

// A dongle that refuses the release keeps its AirPods, and nothing is saved.
func TestGameBufferStaysWhenTheReleaseIsRefused(t *testing.T) {
	cfg := sim.Demo()
	cfg.Flags, cfg.RoutingBusy = 0x47, true
	r := newRig(t, cfg)
	r.shown()
	tools := r.w.audio.tools
	r.main(func() { r.w.confirm = func(_, _, _ string, answer func(bool)) { answer(true) } })
	r.until(func() bool { return tools.known == 60 && !tools.buffer.Disabled() }, "buffer offered")
	r.main(func() { tools.buffer.SetSelected(bufferLabel(15)) })
	r.until(func() bool { return !tools.busy && strings.Contains(r.w.banner.Text, "can't release") }, "refusal shown")
	r.main(func() {
		if tools.known != 60 || tools.buffer.Selected != bufferLabel(60) || r.w.disconnecting || !r.w.state.Status.Connected {
			t.Errorf("known %d, selected %q, disconnecting %v", tools.known, tools.buffer.Selected, r.w.disconnecting)
		}
	})
}

func TestHeldChargeIsShownWithItsReason(t *testing.T) {
	cfg := sim.Demo()
	cfg.Replies[28] = sim.BatteryReport([2]byte{80, 5}, [2]byte{75, 6}, [2]byte{40, 2})
	r := newRig(t, cfg)
	r.shown()
	r.until(func() bool { return r.w.held.states == [3]byte{5, 6, 2} }, "battery report read")
	r.main(func() {
		sheet := r.w.BatterySheet().(*batterySheet)
		sheet.Update(r.w.state, r.w.view())
		for i, want := range []string{"Held at limit", "Held, optimized", " "} {
			if got := r.w.header.columns[i].note.Text; got != want {
				t.Errorf("page column %d: %q", i, got)
			}
			if got := sheet.columns[i].note.Text; got != want {
				t.Errorf("popup column %d: %q", i, got)
			}
		}
	})
}
