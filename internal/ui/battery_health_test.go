package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"github.com/Dardrai/airpods-gui/core/dongle"
	"github.com/Dardrai/airpods-gui/core/dongle/sim"
	"github.com/Dardrai/airpods-gui/internal/choices"
	"github.com/Dardrai/airpods-gui/internal/i18n"
)

// healthRig shows the page for AirPods whose reports can be read.
func healthRig(t *testing.T, flags byte, change func(*sim.Config)) *rig {
	t.Helper()
	cfg := sim.Demo()
	cfg.Flags = flags
	cfg.Cached[1] = sim.CachedReport{Age: 1, Revision: 2, Packet: sim.Metadata("A3063", "9B47", "SIMSERIAL123")}
	if change != nil {
		change(&cfg)
	}
	store := &choices.Store{Dir: t.TempDir()}
	r := newRigWith(t, cfg, func(o *Options) { o.Choices = store })
	r.shown()
	r.main(func() { r.w.SetInfo(dongle.Metadata{Model: "A3063", Firmware: "9B47"}) })
	r.until(func() bool { return r.w.healthRow.object.Visible() && !r.w.health.read.Disabled() }, "read offered")
	return r
}

func TestBatteryHealthKeepsTheLastReportOfEachEarbud(t *testing.T) {
	r := healthRig(t, 3, nil)
	tab := r.w.health
	r.main(func() {
		if tab.parts[0].latestBox.Visible() || tab.parts[0].cycles.Text != unknownValue {
			t.Error("values shown before any report")
		}
		if tab.parts[0].level.Text != "80%" || tab.parts[healthCase].level.Text != "40%" {
			t.Errorf("levels %q, %q", tab.parts[0].level.Text, tab.parts[healthCase].level.Text)
		}
		test.Tap(tab.read)
		if !tab.read.Disabled() {
			t.Error("a second read is offered while one runs")
		}
	})
	r.untilWithin(20*time.Second, func() bool { return !tab.busy && tab.saved.Left != nil }, "report read")
	check := func(when string) {
		t.Helper()
		left := tab.parts[0]
		for got, want := range map[string]string{
			left.cycles.Text: "88", left.capacity.Text: "52.5 mAh", left.temperatures.Text: "9°C to 36°C · 27°C average",
			left.charging.Text: "6 days, 6 hr, 50 min", tab.parts[1].cycles.Text: unknownValue,
		} {
			if got != want {
				t.Errorf("%s: %q, want %q", when, got, want)
			}
		}
		if !left.latestBox.Visible() || !strings.HasPrefix(left.latest.Text, "Latest report 20") || tab.parts[1].latestBox.Visible() {
			t.Errorf("%s: dates %q, %q", when, left.latest.Text, tab.parts[1].latest.Text)
		}
	}
	r.main(func() {
		check("read")
		if !strings.HasSuffix(r.w.banner.Text, "Left earbud") || tab.outcome.Text != "New values: Left earbud" {
			t.Errorf("said %q", r.w.banner.Text)
		}
		if r.w.opts.Fyne.Preferences().String(healthPreference+choices.LegacyName(tab.peer)) != "" {
			t.Error("the address is in the settings")
		}
		tab.saved = savedReports{}
		tab.load()
		tab.show()
		check("loaded")
	})
	confirmed := false
	for _, message := range r.dev.ReportMessages() {
		confirmed = confirmed || message.Kind == 9
	}
	if !confirmed {
		t.Error("the report was not confirmed, so the next one stays behind it")
	}
}

func TestBatteryHealthReconnectsWhenAudioIsOpen(t *testing.T) {
	r := healthRig(t, 0x47, nil)
	tab := r.w.health
	accept := false
	r.main(func() {
		r.w.confirm = func(_, _, _ string, answer func(bool)) { answer(accept) }
		test.Tap(tab.read)
		if tab.busy {
			t.Error("went on without consent")
		}
		accept = true
		test.Tap(tab.read)
	})
	r.untilWithin(30*time.Second, func() bool { return !tab.busy }, "finished")
	r.main(func() {
		if tab.saved.Left == nil || !r.w.state.Status.Connected || r.w.disconnecting || r.w.reconnecting {
			t.Errorf("left %v, connected %v, said %q", tab.saved.Left, r.w.state.Status.Connected, r.w.banner.Text)
		}
	})
	var order []byte
	for _, commit := range r.dev.Commits() {
		if commit[0] == 21 || (commit[0] == 26 && commit[1] == 1) {
			order = append(order, commit[0])
		}
	}
	if string(order) != string([]byte{21, 21, 26}) {
		t.Errorf("sent %v, want release, takeover, read", order)
	}
}

func TestBatteryHealthIsAlsoReadWithoutAsking(t *testing.T) {
	r := healthRig(t, 3, nil)
	tab := r.w.health
	read := func() {
		t.Helper()
		r.main(func() { tab.readQuietly(tab.link) })
		r.untilWithin(20*time.Second, func() bool { return !tab.busy }, "quiet read finished")
	}
	read()
	var first time.Time
	r.main(func() {
		if tab.saved.Left == nil || tab.outcomeBox.Visible() || r.w.banner.Visible() {
			t.Fatalf("left %v, said %q", tab.saved.Left, r.w.banner.Text)
		}
		first = tab.saved.Left.ReadAt
	})
	read()
	r.main(func() {
		if !tab.saved.Left.ReadAt.Equal(first) {
			t.Error("the same report got a new date")
		}
		tab.readQuietly(healthLink{serial: "gone"})
		if tab.busy {
			t.Error("read for a connection that ended")
		}
	})
}

func TestBatteryHealthStaysQuietDuringPlayback(t *testing.T) {
	r := healthRig(t, 0x47, nil)
	r.main(func() {
		r.w.health.readQuietly(r.w.health.link)
		if r.w.health.busy {
			t.Error("asked during playback")
		}
	})
	r.flush()
	if count, _ := requestsOfKind(r.dev, 26); count != 0 {
		t.Errorf("%d requests", count)
	}
}

// A phone that plays keeps the dongle busy while its status looks idle.
func TestBatteryHealthOffersToReconnectWhenBusy(t *testing.T) {
	r := healthRig(t, 3, func(c *sim.Config) { c.Fail = map[byte]byte{26: 2} })
	tab, asked := r.w.health, 0
	r.main(func() {
		r.w.confirm = func(_, _, _ string, answer func(bool)) {
			asked++
			answer(true)
		}
		test.Tap(tab.read)
	})
	r.untilWithin(30*time.Second, func() bool { return !tab.busy && asked > 0 }, "reconnected and tried again")
	r.main(func() {
		if asked != 1 || !strings.HasPrefix(tab.outcome.Text, "Busy") {
			t.Errorf("asked %d times, said %q", asked, tab.outcome.Text)
		}
	})
}

func TestBatteryHealthPutsSwappedSidesRight(t *testing.T) {
	r := healthRig(t, 3, nil)
	tab := r.w.health
	r.main(func() {
		r.w.opts.Fyne.Preferences().SetString(tab.key(), `{"left":{"charge_cycles":36},"right":{"charge_cycles":37}}`)
		tab.load()
		if *tab.saved.Left.ChargeCycles != 37 || *tab.saved.Right.ChargeCycles != 36 {
			t.Error("still swapped")
		}
		tab.keep(dongle.BatteryHealth{Case: &dongle.EarbudBatteryHealth{}})
		tab.load()
		if *tab.saved.Left.ChargeCycles != 37 {
			t.Error("swapped twice")
		}
	})
}

func TestBatteryHealthOfTheCase(t *testing.T) {
	r := healthRig(t, 3, func(c *sim.Config) {
		c.DiagnosticReportsCase = []sim.Hex{sim.DiagnosticReport(sim.CaseHealthEvent(13, [3]int16{11, 28, 43}, 142_200, 107_940))}
	})
	tab := r.w.health
	r.main(func() { test.Tap(tab.read) })
	r.untilWithin(20*time.Second, func() bool { return !tab.busy && tab.saved.Case != nil }, "case read")
	r.main(func() {
		part := tab.parts[healthCase]
		if part.cycles.Text != "13" || part.capacity.Text != unknownValue || part.charging.Text != "1 day, 15 hr, 30 min" ||
			part.wireless.Text != "1 day, 5 hr, 59 min (75.9% of total)" || tab.outcome.Text != "New values: Left earbud, Charging case" {
			t.Errorf("%q %q %q %q, said %q", part.cycles.Text, part.capacity.Text, part.charging.Text, part.wireless.Text, tab.outcome.Text)
		}
	})
}

func TestBatteryHealthOnOlderDongles(t *testing.T) {
	r := healthRig(t, 3, func(c *sim.Config) { c.DiagnosticReport = nil })
	r.main(func() { test.Tap(r.w.health.read) })
	r.until(func() bool { return strings.Contains(r.w.banner.Text, "0.1.79") && !r.w.health.busy }, "explained")
}

func TestBatteryHealthOnlyWhereReportsCanBeRead(t *testing.T) {
	r := newRig(t, sim.Demo())
	r.shown()
	r.main(func() {
		r.w.SetInfo(dongle.Metadata{Model: "A3063", Firmware: "9A348"})
		if !r.w.healthRow.object.Visible() || !r.w.health.read.Disabled() || !strings.Contains(r.w.health.hint.Text, "9A348") {
			t.Errorf("other firmware: visible %v, hint %q", r.w.healthRow.object.Visible(), r.w.health.hint.Text)
		}
		r.w.SetInfo(dongle.Metadata{Model: "A2032", Firmware: "1A"})
		if r.w.healthRow.object.Visible() {
			t.Error("shown on a model without reports")
		}
	})
}

// TestRenderBatteryHealth saves the open section when AIRPODS_SCREENS_DIR is set.
func TestRenderBatteryHealth(t *testing.T) {
	dir := os.Getenv("AIRPODS_SCREENS_DIR")
	if dir == "" {
		t.Skip("AIRPODS_SCREENS_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := sim.Demo()
	cfg.Flags = 3
	cfg.Cached[1] = sim.CachedReport{Age: 1, Revision: 2, Packet: sim.Metadata("A3063", "9B47", "SIMSERIAL123")}
	cfg.DiagnosticReportsCase = []sim.Hex{sim.DiagnosticReport(sim.CaseHealthEvent(13, [3]int16{11, 28, 43}, 142_200, 107_940))}
	r := startRig(t, cfg, ThemeDark)
	defer r.main(func() { i18n.SetLanguage(i18n.English) })
	r.shown()
	r.main(func() {
		r.w.win.Resize(fyne.NewSize(defaultWidth, defaultHeight))
		r.w.SetInfo(dongle.Metadata{Model: "A3063", Firmware: "9B47"})
		r.w.healthRow.fold.Toggle()
	})
	r.until(func() bool { return !r.w.health.read.Disabled() }, "read offered")
	r.main(func() { test.Tap(r.w.health.read) })
	r.untilWithin(20*time.Second, func() bool { return r.w.health.saved.Left != nil && !r.w.health.busy }, "report read")
	r.main(func() { r.w.health.say(i18n.T("health.notOffered")) })
	for _, code := range []string{i18n.English, i18n.German} {
		r.main(func() {
			i18n.SetLanguage(code)
			r.w.relayout()
			pos, ok := positionOf(r.w.page, r.w.healthRow.object, fyne.Position{})
			if !ok {
				t.Error("not on the page")
			}
			r.w.scroll.ScrollToOffset(fyne.NewPos(0, pos.Y))
			savePNG(t, filepath.Join(dir, "health-"+code+".png"), r.w)
		})
	}
}
