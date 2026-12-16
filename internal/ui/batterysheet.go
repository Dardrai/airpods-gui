package ui

import (
	"image"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"

	"github.com/Dardrai/airpods-gui/core/model"
	"github.com/Dardrai/airpods-gui/internal/device"
	"github.com/Dardrai/airpods-gui/internal/i18n"
	"github.com/Dardrai/airpods-gui/internal/tray"
)

const (
	sheetArt       float32 = 72
	sheetRing      float32 = 28
	sheetModeIcon  float32 = 18
	sheetTitleSize float32 = 17
)

// sheetColumnGaps are columnGaps for the small picture: the same order, closer together.
var sheetColumnGaps = []float32{12, 8, 4, 0, 0}

// batterySheet is the Show batteries window: the top of the page in small. The name, a
// connection, a column per battery with the page's pictures, gauges and wording, and the
// listening mode, on the page's own background.
type batterySheet struct {
	title     *text
	status    *statusDot
	columns   [3]*batteryColumn
	shown     [3]reading
	headphone bool
	grid      *fyne.Container
	mode      *text
	modeIcon  *canvas.Raster
	modeKind  int
	modeRow   fyne.CanvasObject
	content   fyne.CanvasObject
	// held tells the raw battery states, nil when nobody reads them.
	held func() [3]byte
}

// NewBatterySheet makes the content of the Show batteries window.
func NewBatterySheet() tray.PopupContent {
	return newBatterySheet()
}

// BatterySheet is NewBatterySheet with the reason for a held charge, as the page shows it.
func (w *Window) BatterySheet() tray.PopupContent {
	s := newBatterySheet()
	s.held = func() [3]byte { return w.held.states }
	return s
}

func newBatterySheet() *batterySheet {
	s := &batterySheet{title: newText(fallbackName, sheetTitleSize, true, theme.ColorNameForeground, fyne.TextAlignCenter), status: newStatusDot("", colorDim), modeKind: -1}
	for i, kind := range []int{artLeft, artRight, artCase} {
		s.columns[i] = newBatteryColumnSized(kind, "", sheetArt, sheetColumnGaps)
		s.columns[i].ring.SetMinSize(fyne.NewSquareSize(sheetRing))
		s.shown[i] = reading{level: -1, percent: dashText, dim: true, artDim: true}
	}
	s.grid = container.NewGridWithColumns(3, s.columns[0].box, s.columns[1].box, s.columns[2].box)
	s.mode = newText("", textStatus, false, theme.ColorNameForeground, fyne.TextAlignLeading)
	s.modeIcon = canvas.NewRaster(func(w, h int) image.Image {
		return iconImage(s.modeKind, w, h, look(theme.ColorNameForeground))
	})
	s.modeIcon.SetMinSize(fyne.NewSquareSize(sheetModeIcon))
	s.modeRow = container.NewCenter(newSurface(container.NewHBox(container.NewCenter(s.modeIcon), container.NewCenter(s.mode)), colorRail, 15, 14, 6))
	s.modeRow.Hide()
	s.content = WindowSheet(container.New(tightLayout{},
		s.title, container.New(insetLayout{top: 4}, s.status),
		container.New(insetLayout{top: 16}, s.grid), container.New(insetLayout{top: 10, bottom: 4}, s.modeRow)))
	return s
}

// Object is what goes in the window.
func (s *batterySheet) Object() fyne.CanvasObject { return s.content }

// Update shows a state, in the current language.
func (s *batterySheet) Update(st device.State, view model.View) {
	s.title.SetText(deviceName(view.Model))
	status, _ := connectionText(st)
	fill := colorDim
	if st.Connected() {
		fill = colorGreen
	}
	if status != s.status.value || fill != s.status.fill {
		s.status.Set(status, fill)
	}
	var held [3]byte
	if s.held != nil {
		held = s.held()
	}
	s.fitModel(view.Model)
	components := []int{tray.BatteryLeft, tray.BatteryRight, tray.BatteryCase}
	if s.headphone {
		// One battery, under whichever side reports it.
		components = []int{tray.BatteryRight}
		if tray.ReadBattery(st, tray.BatteryLeft).Known {
			components = []int{tray.BatteryLeft}
		}
	}
	for i, component := range components {
		battery := tray.ReadBattery(st, component)
		next := batteryReading(battery).withHeld(battery, held[component])
		next.artDim = !tray.ArtAvailable(st, component)
		if next != s.shown[i] {
			s.shown[i] = next
			s.columns[i].show(next.level, next.percent, next.note, next.dim)
			s.columns[i].setArtDim(next.artDim)
		}
	}
	s.showMode(st)
}

// fitModel gives the columns the model's pictures and names; over-ear models have one.
func (s *batterySheet) fitModel(number string) {
	set := artSetFor(number)
	profile, known := model.Find(number)
	headphone := known && profile.Headphone
	if headphone != s.headphone {
		s.headphone = headphone
		s.grid.Layout = layout.NewGridLayoutWithColumns(3)
		if headphone {
			s.grid.Layout = layout.NewGridLayoutWithColumns(1)
		}
		showIf(s.columns[1].box, !headphone)
		showIf(s.columns[2].box, !headphone)
		for i := range s.shown {
			s.shown[i].level = -2 // the columns read other batteries now: draw them again
		}
		s.grid.Refresh()
	}
	kinds, keys := []int{artLeft, artRight, artCase}, []string{"battery.left", "battery.right", "battery.case"}
	if headphone {
		kinds, keys = []int{artHeadphones}, []string{"battery.battery"}
	}
	for i, kind := range kinds {
		s.columns[i].setArt(set, kind)
		s.columns[i].label.SetText(i18n.T(keys[i]))
	}
}

// showMode is the listening mode with its icon; the line is left out when there is none.
func (s *batterySheet) showMode(st device.State) {
	name := tray.ModeName(st)
	showIf(s.modeRow, name != "")
	if name == "" {
		return
	}
	s.mode.SetText(name)
	for _, mode := range tray.Modes {
		if icon, ok := wordIcons[mode.Word]; ok && mode.Value == st.Status.ANC && icon != s.modeKind {
			s.modeKind = icon
			s.modeIcon.Refresh()
		}
	}
}
