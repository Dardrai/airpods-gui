package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fyne.io/fyne/v2"

	"github.com/Dardrai/airpods-gui/core/dongle"
	"github.com/Dardrai/airpods-gui/core/dongle/sim"
	"github.com/Dardrai/airpods-gui/internal/i18n"
)

func searchRig(t *testing.T) *rig {
	r := newRig(t, sim.Demo())
	r.shown()
	r.main(func() {
		r.w.win.Resize(fyne.NewSize(defaultWidth, defaultHeight))
		r.w.SetInfo(dongle.Metadata{Model: "A3063", Firmware: "9A348"})
	})
	return r
}

func (r *rig) find(query string) []searchEntry {
	r.w.search.open()
	r.w.search.field.SetText(query)
	return r.w.search.found
}

func TestSearchGoesToWhatItFinds(t *testing.T) {
	r := searchRig(t)
	for _, query := range []string{"battery health", "charge cycles", "tone volume", "game mode buffer"} {
		r.main(func() {
			found := r.find(query)
			if len(found) == 0 || !strings.EqualFold(found[0].title, query) {
				t.Fatalf("%s: found %+v", query, found)
			}
			r.w.search.field.OnSubmitted(query)
			row := found[0].path[len(found[0].path)-1]
			pos, ok := positionOf(r.w.Canvas().Content(), row, fyne.Position{})
			// An open section can be taller than the window; its start must show.
			if !ok || !r.onScreen(row) || pos.Y < 0 || pos.Y+min(row.Size().Height, r.w.Canvas().Size().Height/2) > r.w.Canvas().Size().Height {
				t.Errorf("%s: at %v, on the page %v", query, pos, ok)
			}
			mark := r.w.search.mark
			at, _ := positionOf(r.w.Canvas().Content(), mark, fyne.Position{})
			if !mark.Visible() || at.Y > pos.Y || at.Y+mark.Size().Height < pos.Y+row.Size().Height {
				t.Errorf("%s: marked %v %v, row at %v %v", query, at, mark.Size(), pos, row.Size())
			}
			if r.w.search.pop.Visible() {
				t.Errorf("%s: the search stayed open", query)
			}
		})
	}
}

func TestSearchKnowsTheMenuTheSwitchAndOtherWords(t *testing.T) {
	r := searchRig(t)
	r.main(func() {
		if found := r.find("theme"); len(found) == 0 || !found[0].inMenu {
			t.Errorf("theme: %+v", found)
		} else {
			r.w.search.goTo(found[0])
			if !r.w.menu.pop.Visible() {
				t.Error("the panel did not open")
			}
		}
		found := r.find("find nearby")
		if len(found) == 0 || !found[0].locked {
			t.Fatalf("find nearby: %+v", found)
		}
		r.w.search.goTo(found[0])
		if !r.w.menu.pop.Visible() || r.w.Experimental() {
			t.Error("must lead to the switch and leave it alone")
		}
		if found := r.find("tone volume"); len(found) == 0 || found[0].where != "Accessibility" && found[0].where != "Audio" {
			t.Errorf("tone volume is placed wrongly: %+v", found)
		}
		if found := r.find("call"); len(found) != 1 || found[0].title != "Call controls" {
			t.Errorf("call: want the setting alone, found %+v", found)
		}
		if len(r.find("siri")) == 0 {
			t.Error("a setting is not found by its values")
		}
		if len(r.find("zzzz")) != 0 || len(r.find("  ")) != 0 {
			t.Error("found something for nothing")
		}
		i18n.SetLanguage(i18n.German)
		defer i18n.SetLanguage(i18n.English)
		if found := r.find("batteriezustand"); len(found) == 0 {
			t.Error("not found in another language")
		}
	})
	r.experiments(true)
	r.main(func() {
		found := r.find("find nearby")
		if len(found) == 0 || found[0].locked {
			t.Fatalf("with the switch on: %+v", found)
		}
		r.w.search.goTo(found[0])
		if !r.w.nearbyRow.fold.Open() {
			t.Error("the section did not open")
		}
	})
}

func TestSearchArrowsChooseAResult(t *testing.T) {
	r := searchRig(t)
	r.main(func() {
		p := r.w.search
		press := func(name fyne.KeyName) { p.field.TypedKey(&fyne.KeyEvent{Name: name}) }
		press(fyne.KeyDown) // Nothing listed yet: must not fail.
		count := len(r.find("a"))
		if count < 10 {
			t.Fatalf("want a list that scrolls, found %d", count)
		}
		seen := func(step string, want int) {
			t.Helper()
			row := p.results.Objects[p.chosen]
			top := row.Position().Y - p.scroll.Offset.Y
			if p.chosen != want || top < -1 || top+row.Size().Height > p.scroll.Size().Height+1 {
				t.Errorf("%s: chose %d at %v, want %d in view", step, p.chosen, top, want)
			}
			for i, back := range p.backs {
				if shown := back.FillColor == look(colorThumb); shown != (i == want) {
					t.Errorf("%s: result %d shown as chosen: %v", step, i, shown)
				}
			}
		}
		seen("at first", 0)
		press(fyne.KeyDown)
		seen("down", 1)
		press(fyne.KeyUp)
		press(fyne.KeyUp)
		seen("up from the first", count-1)
		press(fyne.KeyDown)
		seen("down from the last", 0)
		for range count - 1 {
			press(fyne.KeyDown)
		}
		seen("down to the last", count-1)
		press(fyne.KeyPageDown)
		seen("page down at the end", count-1)
		for range count {
			press(fyne.KeyPageUp)
		}
		seen("page up to the first", 0)

		found := r.find("volume")
		press(fyne.KeyDown)
		row := found[1].path[len(found[1].path)-1]
		press(fyne.KeyReturn)
		if p.pop.Visible() || !found[1].inMenu && !found[1].locked && !r.onScreen(row) {
			t.Errorf("Enter did not go to %q", found[1].title)
		}
		r.find("tone")
		if p.chosen != 0 {
			t.Error("a new query must start at its first result")
		}
	})
}

// The mark must cover the card's own shape, not stick out of it.
func TestSearchMarkStaysInTheCard(t *testing.T) {
	r := searchRig(t)
	r.main(func() {
		for _, query := range []string{"call controls", "tone volume", "charge cycles", "game mode buffer", "battery health"} {
			found := r.find(query)
			if len(found) == 0 {
				t.Fatalf("%s: not found", query)
			}
			r.w.search.goTo(found[0])
			var card fyne.CanvasObject = found[0].path[len(found[0].path)-1]
			for _, object := range found[0].path {
				if s, ok := object.(*surface); ok && s.fill == colorCard {
					card = s
				}
			}
			mark := r.w.search.mark
			at, _ := positionOf(r.w.Canvas().Content(), mark, fyne.Position{})
			pos, _ := positionOf(r.w.Canvas().Content(), card, fyne.Position{})
			top, bottom := at.Y-pos.Y, pos.Y+card.Size().Height-at.Y-mark.Size().Height
			if top < -0.5 || bottom < -0.5 || at.X < pos.X-0.5 || at.X+mark.Size().Width > pos.X+card.Size().Width+0.5 {
				t.Errorf("%s: mark %v %v sticks out of the card %v %v", query, at, mark.Size(), pos, card.Size())
			}
			if (top < 0.5) != (mark.TopLeftCornerRadius == cardRadius) || (bottom < 0.5) != (mark.BottomLeftCornerRadius == cardRadius) {
				t.Errorf("%s: corners %v and %v, with %v above and %v below", query, mark.TopLeftCornerRadius, mark.BottomLeftCornerRadius, top, bottom)
			}
		}
	})
}

// TestRenderSearch saves the search and where it leads when AIRPODS_SCREENS_DIR is set.
func TestRenderSearch(t *testing.T) {
	dir := os.Getenv("AIRPODS_SCREENS_DIR")
	if dir == "" {
		t.Skip("AIRPODS_SCREENS_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r := startRig(t, sim.Demo(), ThemeDark)
	r.shown()
	r.main(func() {
		r.w.win.Resize(fyne.NewSize(defaultWidth, defaultHeight))
		r.w.SetInfo(dongle.Metadata{Model: "A3063", Firmware: "9B47"})
		savePNG(t, filepath.Join(dir, "search-header.png"), r.w)
		r.find("volume")
		savePNG(t, filepath.Join(dir, "search-open.png"), r.w)
		r.w.search.field.TypedKey(&fyne.KeyEvent{Name: fyne.KeyDown})
		savePNG(t, filepath.Join(dir, "search-arrow.png"), r.w)
		r.w.search.goTo(r.find("call controls")[0])
		savePNG(t, filepath.Join(dir, "search-found-single.png"), r.w)
		found := r.find("charge cycles")
		r.w.search.goTo(found[0])
		savePNG(t, filepath.Join(dir, "search-found.png"), r.w)
	})
}
