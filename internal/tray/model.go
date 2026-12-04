// Package tray builds the system tray menu and icon from device state.
package tray

import (
	"github.com/Dardrai/airpods-gui/core/disconnect"
	"github.com/Dardrai/airpods-gui/core/dongle"
	"github.com/Dardrai/airpods-gui/core/model"
	"github.com/Dardrai/airpods-gui/internal/device"
	"github.com/Dardrai/airpods-gui/internal/i18n"
	"github.com/Dardrai/airpods-gui/internal/icon"
)

// Row is one menu row's appearance.
type Row struct {
	Label    string
	Disabled bool
	Checked  bool
	Hidden   bool
}

// Mode is one Noise Control row.
type Mode struct {
	Word  string // the value word of the "mode" setting
	Value byte   // the status report's mode byte
	Key   string // the text's i18n key
}

// Label is the mode's name in the current language.
func (m Mode) Label() string { return i18n.T(m.Key) }

// Modes lists the Noise Control rows in menu order.
var Modes = []Mode{
	{"off", 1, "mode.off"},
	{"anc", 2, "mode.anc"},
	{"transparency", 3, "mode.transparency"},
	{"adaptive", 4, "mode.adaptive"},
}

// Model is the complete appearance of the menu for one state. It is comparable,
// so unchanged states do not rebuild the OS menu.
type Model struct {
	Header     Row
	Battery    Row
	Modes      [4]Row
	GameMode   Row
	Batteries  Row
	Disconnect Row
	Reconnect  Row
	Settings   string
	Quit       string
	Tooltip    string
	Icon       icon.Variant
}

const (
	defaultName = "AirPods"
	// tooltipLimit is what a Windows notification icon keeps of its tooltip.
	tooltipLimit = 127
)

// DeviceName is the marketing name of the connected model, once it is known.
func DeviceName(view model.View) string {
	if profile, ok := model.Find(view.Model); ok {
		return profile.Name
	}
	return defaultName
}

// Headline names the device and its connection state.
func Headline(st device.State, view model.View) string {
	text := headline(st, view)
	if st.Several && st.Present && st.Serial != "" {
		text += " · " + st.Serial // Which dongle this is, when there is more than one.
	}
	return text
}

func headline(st device.State, view model.View) string {
	switch {
	case st.ChooseDongle:
		return defaultName + " · " + i18n.T("state.chooseDongle")
	case st.Problem != "":
		return defaultName + " · " + i18n.T("state.problem")
	case !st.Present:
		return defaultName + " · " + i18n.T("state.noDongle")
	case st.Status.Connected:
		return DeviceName(view) + " · " + i18n.T("state.connected")
	}
	return DeviceName(view) + " · " + i18n.T("state.disconnect")
}

func clip(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit-1]) + "…"
}

// ModeName names the current listening mode, or "" when there is none to show.
func ModeName(st device.State) string {
	if st.Connected() {
		for _, mode := range Modes {
			if mode.Value == st.Status.ANC {
				return mode.Label()
			}
		}
	}
	return ""
}

// modeHidden leaves out rows the model has no use for.
func modeHidden(view model.View, mode Mode) bool {
	if !view.Identified() {
		return false
	}
	switch {
	case !view.Listening():
		return true
	case mode.Value == 1:
		return !view.OffAvailable()
	case mode.Value == 4:
		return !view.Adaptive()
	}
	return false
}

func modeAvailable(st device.State, mode Mode) bool {
	if !st.Ready() {
		return false
	}
	if st.Status.Has(dongle.CapTypedRPC) {
		return true
	}
	return st.Status.Has(dongle.CapListening) &&
		(mode.Value == dongle.ListeningANC || mode.Value == dongle.ListeningTransparency)
}

// IconFor picks the tray icon for a state.
func IconFor(st device.State) icon.Variant {
	switch {
	case !st.Present:
		return icon.Variant{Level: icon.NoBadge, NoDongle: true}
	case !st.Status.Connected:
		return icon.Variant{Level: icon.NoBadge, Dim: true}
	}
	if level, ok := LowestEarbud(st); ok {
		return icon.Variant{Level: level}
	}
	return icon.Variant{Level: icon.NoBadge}
}

// disconnectRow: with the routing handover the row needs a connection to act on; without
// it the row stays enabled, because clicking it is how the user learns what to do instead.
func disconnectRow(st device.State) Row {
	supported := disconnect.Pick(nil, st.Status).Kind() == disconnect.KindRouting
	return Row{Label: i18n.T("tray.disconnect"), Disabled: supported && !st.Connected()}
}

// GameWait says what a Game Mode the user asked for is waiting on, before the dongle holds
// the request.
type GameWait byte

const (
	// GameWaitNone: nothing is waited on.
	GameWaitNone GameWait = iota
	// GameWaitSwitching: the output is being switched to AAC-ELD.
	GameWaitSwitching
	// GameWaitPlayback: the output is AAC-ELD, and the request goes out once playback starts.
	GameWaitPlayback
)

// GameMode is what the menu knows of the dongle's Game Mode, from the window's last read of
// the audio state.
type GameMode struct {
	// Known is set once an audio state read happened over this connection. Whether Game Mode
	// can be switched on right now is a matter of the phase, never of showing the row.
	Known bool
	// Requested is the request the dongle holds; Phase is where it got to, from
	// dongle.GameModeOff to dongle.GameModeRestoring.
	Requested bool
	Phase     byte
	// Wait is set while the user wants Game Mode and the dongle does not hold the request yet.
	Wait GameWait
	// Busy is set while a request is in flight, or while the dongle cannot take one.
	Busy bool
}

// GameModeLabel names the Game Mode row, with the phase when that is more than on or off:
// waiting for playback, unconfirmed, failed and so on.
func GameModeLabel(game GameMode) string {
	label := i18n.T("audio.gameMode")
	if !game.Requested {
		switch game.Wait {
		case GameWaitSwitching:
			return label + " (" + i18n.T("game.switching") + ")"
		case GameWaitPlayback:
			return label + " (" + i18n.T("game.waiting eld") + ")"
		}
	}
	switch game.Phase {
	case dongle.GameModeOff, dongle.GameModeConfirmed:
		return label
	case dongle.GameModePending, dongle.GameModeUnconfirmed, dongle.GameModeFailed, dongle.GameModeUnsupported,
		dongle.GameModeRestoring:
		return label + " (" + i18n.T("game."+dongle.GameModeLabel(game.Phase)) + ")"
	}
	return label
}

// gameModeRow is checked while Game Mode is requested or wanted. It is there whenever a
// dongle with typed requests has answered, eligible for Game Mode or not, and is left out
// only before that.
func gameModeRow(st device.State, game GameMode) Row {
	return Row{
		Label:    GameModeLabel(game),
		Disabled: game.Busy,
		Checked:  game.Requested || game.Wait != GameWaitNone,
		Hidden:   !st.Present || !st.Status.Has(dongle.CapTypedRPC) || !game.Known,
	}
}

// BuildModel derives the menu appearance from a state, with no Game Mode known.
func BuildModel(st device.State, view model.View) Model {
	return BuildModelWithGameMode(st, view, GameMode{})
}

// BuildModelWithGameMode derives the menu appearance from a state. Reconnect stays available
// while the AirPods are away since that is when it is useful; it needs a dongle.
func BuildModelWithGameMode(st device.State, view model.View, game GameMode) Model {
	model := Model{
		Header:     Row{Label: Headline(st, view), Disabled: true},
		Battery:    Row{Label: batteryRow(st, view), Disabled: true},
		GameMode:   gameModeRow(st, game),
		Batteries:  Row{Label: i18n.T("tray.batteries"), Disabled: !HasReading(st)},
		Disconnect: disconnectRow(st),
		Reconnect:  Row{Label: i18n.T("tray.reconnect"), Disabled: !st.Present || !st.Status.Selected() || !st.Status.Has(dongle.CapControl)},
		Settings:   i18n.T("tray.settings"),
		Quit:       i18n.T("tray.quit"),
		Icon:       IconFor(st),
	}
	for i, mode := range Modes {
		model.Modes[i] = Row{
			Label:    mode.Label(),
			Disabled: !modeAvailable(st, mode),
			Checked:  st.Connected() && st.Status.ANC == mode.Value,
			Hidden:   modeHidden(view, mode),
		}
	}
	model.Tooltip = model.Header.Label
	if st.Connected() {
		model.Tooltip = DeviceName(view) + ": " + model.Battery.Label
		if name := ModeName(st); name != "" {
			model.Tooltip += " · " + name
		}
	}
	model.Tooltip = clip(model.Tooltip, tooltipLimit)
	return model
}
