package ui

import (
	"strings"
	"testing"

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
		if !tools.buffer.Disabled() {
			t.Error("buffer can be changed during playback")
		}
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
