package ui

import (
	"errors"
	"fmt"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"github.com/Dardrai/airpods-gui/core/dongle"
	"github.com/Dardrai/airpods-gui/internal/device"
	"github.com/Dardrai/airpods-gui/internal/i18n"
	"github.com/Dardrai/airpods-gui/internal/tray"
)

// gameModeFollowPeriod is how often the audio state is read again while Game Mode is on its
// way somewhere: waiting for playback, unconfirmed, turning off, or wanted by the user and
// waiting for the output to qualify. Nothing else is polled.
const gameModeFollowPeriod = 5 * time.Second

// codecLabels lists the codecs by number, in the current language.
func codecLabels() []string { return []string{i18n.T("audio.automatic"), "SBC", "AAC", "AAC-ELD"} }

// bitratesFor lists what the library accepts for a codec; 0 is the default.
func bitratesFor(codec byte) []uint32 {
	switch codec {
	case 2:
		return []uint32{0, 96000, 128000, 174000, 192000, 220000}
	case 3:
		return []uint32{0, 128000, 174000, 192000, 220000, 256000}
	}
	return []uint32{0}
}

func bitrateLabel(bitrate uint32) string {
	if bitrate == 0 {
		return i18n.T("audio.default")
	}
	return fmt.Sprintf("%d kbps", bitrate/1000)
}

func codecName(codec byte) string {
	if labels := codecLabels(); codec != 0 && int(codec) < len(labels) {
		return labels[codec]
	}
	return i18n.T("value.unknown")
}

type audioTab struct {
	w       *Window
	content fyne.CanvasObject

	current, requested, delay *widget.Label
	flags, gameState          *widget.Label
	codec, bitrate            *widget.Select
	variable, gameMode        *Switch
	apply                     *widget.Button

	// gameModeCard is the Game Mode card on the default page, with its own switch and a
	// row whose hint names the phase. It shows whenever the dongle can take typed requests.
	gameModeCard   fyne.CanvasObject
	gameModeRow    *optionRow
	gameModeOnPage *Switch
	// tools are the rows newer firmware adds to that card.
	tools *streamTools
	// lastRead is when the last audio state read started, for following Game Mode.
	lastRead time.Time

	// codecChoice and bitrateChoice are what the pickers mean, whatever language they are in.
	codecChoice   byte
	bitrateChoice uint32
	last          *dongle.AudioState

	// wantGame is the user's wish for Game Mode, for this session. The dongle takes the
	// request only while the output is eligible (AAC-ELD, playing), so the wish is kept here
	// and sent as soon as a read shows eligibility. gameArmed is set once that request went
	// out, so a reply that does not show it yet cannot trigger a second one; it is cleared
	// when eligibility goes or the dongle holds the request.
	wantGame  bool
	gameArmed bool

	have     bool
	pending  bool
	reading  bool
	writing  bool
	applying bool
	// relabeling is set while a language change refills the pickers.
	relabeling bool
}

func newAudioTab(w *Window) *audioTab {
	t := &audioTab{w: w}
	t.current, t.requested, t.delay = newValue(dashText), newValue(dashText), newValue(dashText)
	t.flags, t.gameState = newValue(dashText), newValue(dashText)
	t.codec = widget.NewSelect(codecLabels(), func(label string) {
		if t.relabeling {
			return
		}
		for i, option := range codecLabels() {
			if option == label {
				t.codecChoice = byte(i)
			}
		}
		t.codecChanged()
	})
	t.bitrate = widget.NewSelect([]string{bitrateLabel(0)}, func(label string) {
		if t.relabeling {
			return
		}
		for _, bitrate := range bitratesFor(t.codecChoice) {
			if bitrateLabel(bitrate) == label {
				t.bitrateChoice = bitrate
			}
		}
	})
	t.variable = NewSwitch(nil)
	t.apply = w.button("audio.apply", t.applyProfile)
	t.gameMode = NewSwitch(func(on bool) {
		if !t.applying {
			t.setGameMode(on, nil)
		}
	})
	t.gameModeOnPage = NewSwitch(func(on bool) {
		if !t.applying {
			t.setGameMode(on, nil)
		}
	})
	t.gameModeRow = w.optionRow("audio.gameMode", "", t.gameModeOnPage)
	t.tools = newStreamTools(w)
	caption, head := captionText("")
	w.bind(func() { caption.SetText(i18n.T("section.playback")) })
	t.gameModeCard = container.New(tightLayout{}, head, card(newStack(t.gameModeRow, t.tools.rows[0], t.tools.rows[1])), gap(sectionGap))
	t.gameModeCard.Hide()
	t.showGameModePhase()
	t.content = newStack(
		w.valueRow("audio.active", t.current),
		w.valueRow("audio.requested", t.requested),
		w.valueRow("audio.delay", t.delay),
		w.valueRow("audio.state", t.flags),
		w.selectRow("audio.codec", "", t.codec),
		w.selectRow("audio.bitrate", "", t.bitrate),
		w.optionRow("audio.variable", "", t.variable),
		w.optionRow("audio.applyRow", "audio.applyHint", t.apply),
		w.optionRow("audio.gameMode", "", t.gameMode),
		w.valueRow("audio.gameStatus", t.gameState),
	)
	t.codecChanged()
	t.updateEnabled()
	w.texts = append(w.texts, t.relabel)
	return t
}

// relabel puts the current language on the pickers and the values on show.
func (t *audioTab) relabel() {
	t.relabeling = true
	codec, bitrate := t.codecChoice, t.bitrateChoice
	labels := codecLabels()
	t.codec.SetOptions(labels)
	t.codec.Selected = ""
	t.codec.SetSelected(labels[codec])
	options := make([]string, 0, 6)
	for _, value := range bitratesFor(codec) {
		options = append(options, bitrateLabel(value))
	}
	t.bitrate.SetOptions(options)
	t.bitrate.Selected = ""
	t.bitrate.SetSelected(bitrateLabel(bitrate))
	t.relabeling = false
	if t.last != nil {
		t.showValues(*t.last)
	}
	t.showGameModePhase()
}

func (t *audioTab) selectedCodec() byte { return t.codecChoice }

func (t *audioTab) selectedBitrate() uint32 { return t.bitrateChoice }

func (t *audioTab) codecChanged() {
	codec := t.selectedCodec()
	previous := t.bitrate.Selected
	var options []string
	keep := false
	for _, bitrate := range bitratesFor(codec) {
		label := bitrateLabel(bitrate)
		options = append(options, label)
		keep = keep || label == previous
	}
	t.bitrate.SetOptions(options)
	if !keep {
		t.bitrate.SetSelected(options[0])
		t.bitrateChoice = bitratesFor(codec)[0]
	}
	if codec != 3 {
		t.variable.SetChecked(false)
	}
	t.updateEnabled()
}

// usable is whether a request could be sent now.
func (t *audioTab) usable() bool {
	return t.w.state.Present && t.w.state.Status.Has(dongle.CapTypedRPC) && t.have && !t.writing && !t.pending &&
		!t.w.state.Status.MicrophoneActive
}

func (t *audioTab) updateEnabled() {
	// Not while recording: a profile change could restart the link under the microphone.
	usable := t.usable()
	codec := t.selectedCodec()
	enableWidget(t.codec, usable)
	enableWidget(t.bitrate, usable && codec >= 2)
	enableWidget(t.variable, usable && codec == 3)
	setEnabled(t.apply, usable)
	enableWidget(t.gameMode, usable)
	enableWidget(t.gameModeOnPage, usable)
	t.tools.follow()
	t.showGameModeCard()
	t.showGameModePhase()
	if t.w.opts.OnGameMode != nil {
		t.w.opts.OnGameMode(t.gameModeForTray(usable))
	}
}

// gameModeAvailable is whether Game Mode is offered: a dongle with typed requests that has
// been read. Whether the output is eligible right now does not matter; the toggle arms it.
func (t *audioTab) gameModeAvailable() bool {
	return t.w.state.Present && t.w.state.Status.Has(dongle.CapTypedRPC) && t.have
}

// showGameModeCard puts the default page's Game Mode card on the page where Game Mode is
// offered, and takes it off where it is not: with no dongle or no typed requests.
func (t *audioTab) showGameModeCard() {
	if on := t.gameModeAvailable(); on != t.gameModeCard.Visible() {
		showIf(t.gameModeCard, on)
		t.w.relayout()
	}
}

// gameWait is what a wanted Game Mode is waiting on.
func (t *audioTab) gameWait() tray.GameWait {
	if !t.wantGame || t.last == nil || t.last.GameModeRequested {
		return tray.GameWaitNone
	}
	if !t.last.GameModeSupported && t.last.RequestedCodec != 3 {
		return tray.GameWaitSwitching
	}
	return tray.GameWaitPlayback
}

// gameModeChecked is what the switches show: the wish, or the request the dongle holds.
func (t *audioTab) gameModeChecked() bool {
	return t.wantGame || (t.last != nil && t.last.GameModeRequested)
}

// showGameModePhase names the current phase in the default page's row.
func (t *audioTab) showGameModePhase() {
	phase := i18n.T("value.unknown")
	if t.last != nil {
		phase = gamePhaseText(t.last.GameModePhase)
		switch t.gameWait() {
		case tray.GameWaitSwitching:
			phase = i18n.T("game.switching")
		case tray.GameWaitPlayback:
			phase = i18n.T("game.waiting eld")
		}
		if t.w.state.Status.MicrophoneActive {
			phase += " (" + i18n.T("audio.gameModeMic") + ")"
		}
	}
	t.gameModeRow.SetHint(fmt.Sprintf(i18n.T("audio.gameModeHint"), phase))
}

// gameModeForTray is what the tray menu shows of Game Mode. usable is whether a request
// could be sent now.
func (t *audioTab) gameModeForTray(usable bool) tray.GameMode {
	game := tray.GameMode{Known: t.gameModeAvailable(), Busy: !usable, Wait: t.gameWait()}
	if t.last != nil {
		game.Requested, game.Phase = t.last.GameModeRequested, t.last.GameModePhase
	}
	return game
}

// followGameMode reads the audio state again, at most every gameModeFollowPeriod, while Game
// Mode is on its way to a phase it stays in, or is wanted and waiting for the output to
// qualify. With the window hidden this is what moves the tray's Game Mode row on, and what
// sends a wanted request once playback starts.
func (t *audioTab) followGameMode(now time.Time) {
	if t.last == nil || !t.gameModeAvailable() || t.writing || now.Sub(t.lastRead) < gameModeFollowPeriod {
		return
	}
	switch t.last.GameModePhase {
	case dongle.GameModePending, dongle.GameModeUnconfirmed, dongle.GameModeRestoring:
		t.read()
	default:
		if t.wantGame && !t.last.GameModeRequested {
			t.read()
		}
	}
}

func (t *audioTab) read() {
	if t.reading || !t.w.state.Present || !t.w.state.Status.Has(dongle.CapTypedRPC) {
		return
	}
	t.reading = true
	t.lastRead = t.w.now()
	var state dongle.AudioState
	askBuffer, buffer, bufferErr := !t.tools.asked, byte(0), error(nil)
	t.w.owner.Submit(func(c *dongle.Client) (err error) {
		if state, err = c.AudioState(); err == nil && askBuffer {
			buffer, bufferErr = c.GameBuffer()
		}
		return err
	}, func(err error) {
		t.w.do(func() {
			t.reading = false
			if err != nil {
				t.w.say(i18n.T("audio.title") + ": " + device.Explain(err))
				return
			}
			t.show(state)
			if askBuffer {
				t.tools.answered(buffer, bufferErr)
			}
		})
	})
}

func (t *audioTab) show(state dongle.AudioState) {
	t.have = true
	t.pending = state.Pending
	if !state.GameModeSupported || state.GameModeRequested {
		t.gameArmed = false
	}
	kept := state
	t.last = &kept
	t.showValues(state)
	t.applying = true
	t.codecChoice = state.RequestedCodec
	t.codec.SetSelected(codecLabels()[state.RequestedCodec])
	t.codecChanged()
	t.bitrateChoice = state.RequestedBitrate
	t.bitrate.SetSelected(bitrateLabel(state.RequestedBitrate))
	t.variable.SetChecked(state.Variable)
	t.gameMode.SetChecked(t.gameModeChecked())
	t.gameModeOnPage.SetChecked(t.gameModeChecked())
	t.applying = false
	t.showGameModePhase()
	t.updateEnabled()
	t.armGameMode()
}

// armGameMode sends the wanted request, once, when a read shows the output eligible and the
// dongle does not hold it yet.
func (t *audioTab) armGameMode() {
	if t.wantGame && !t.gameArmed && t.last != nil && t.last.GameModeSupported && !t.last.GameModeRequested && t.usable() {
		t.sendGameMode(true, nil)
	}
}

// showValues writes the read-only rows.
func (t *audioTab) showValues(state dongle.AudioState) {
	t.current.SetText(fmt.Sprintf("%s, %s", codecName(state.Codec), bitrateLabel(state.Bitrate)))
	t.requested.SetText(fmt.Sprintf("%s, %s", codecLabels()[state.RequestedCodec], bitrateLabel(state.RequestedBitrate)))
	if state.ReportedDelayTenthsMs != nil {
		t.delay.SetText(fmt.Sprintf("%.1f ms", float64(*state.ReportedDelayTenthsMs)/10))
	} else {
		t.delay.SetText(notReported())
	}
	text := i18n.T("audio.idle")
	switch {
	case state.Pending:
		text = i18n.T("audio.pending")
	case state.Streaming:
		text = i18n.T("audio.streaming")
	}
	if state.MicrophoneActive {
		text += i18n.T("audio.micActive")
	}
	t.flags.SetText(text)
	if state.GameModeSupported {
		t.gameState.SetText(gamePhaseText(state.GameModePhase))
	} else {
		t.gameState.SetText(i18n.T("audio.notSupported"))
	}
}

// writeMessage: a refusal did not apply, and neither did a request that was never sent;
// anything else may have, because a profile change can restart the link before the reply
// arrives.
func writeMessage(err error) string {
	var rejected *dongle.RequestRejected
	var unsupported *dongle.Unsupported
	if errors.As(err, &rejected) || errors.As(err, &unsupported) || errors.Is(err, device.ErrNoDongle) ||
		errors.Is(err, dongle.ErrNotSent) {
		return device.Explain(err)
	}
	return device.UnconfirmedNote()
}

// submit sends one audio request. outcome words a request the dongle accepted, empty for
// plain "applied"; notify, which may be nil, also hears what went wrong, for a request made
// from the tray, where the window's line is out of sight.
func (t *audioTab) submit(name string, job func(*dongle.Client) (dongle.AudioState, error),
	outcome func(dongle.AudioState) (text string, problem bool), notify func(title, text string)) {
	t.writing = true
	t.updateEnabled()
	var state dongle.AudioState
	t.w.owner.SubmitCommand(func(c *dongle.Client) (err error) {
		state, err = job(c)
		return err
	}, func(err error) {
		t.w.do(func() {
			t.writing = false
			if err != nil {
				text := writeMessage(err)
				t.w.say(name + ": " + text)
				// No answer is not worth a notification: the next read shows what happened.
				if notify != nil && text != device.UnconfirmedNote() {
					notify(name, text)
				}
				t.updateEnabled()
				t.read()
				return
			}
			text, problem := "", false
			if outcome != nil {
				text, problem = outcome(state)
			}
			if text == "" {
				text = i18n.T("audio.applied")
			}
			t.w.say(name + ": " + text)
			if problem && notify != nil {
				notify(name, text)
			}
			t.show(state)
		})
	})
}

func (t *audioTab) applyProfile() {
	t.applyCodecProfile(t.selectedCodec(), t.variable.Checked, t.selectedBitrate(), nil)
}

func (t *audioTab) applyCodecProfile(codec byte, variable bool, bitrate uint32, notify func(title, text string)) {
	t.submit(i18n.T("audio.codecProfile"), func(c *dongle.Client) (dongle.AudioState, error) {
		return c.SetAudioProfile(codec, variable, bitrate)
	}, nil, notify)
}

// setGameMode is the user's choice of Game Mode, from either switch or from the tray.
//
// On records the wish. Where the output is not eligible (not AAC-ELD, or not playing) there
// is nothing to send yet: if the output is not AAC-ELD the audio profile is applied with
// AAC-ELD first, through the usual apply path, and in any case the request goes out from
// the read that shows eligibility (armGameMode, kept reading by followGameMode). Off clears
// the wish and sends the off request when the dongle holds one; the codec is left alone.
func (t *audioTab) setGameMode(on bool, notify func(title, text string)) {
	if !on {
		t.wantGame, t.gameArmed = false, false
		if t.last == nil || !t.last.GameModeRequested {
			t.showGameModeChecked()
			return
		}
		t.sendGameMode(false, notify)
		return
	}
	if !t.usable() {
		t.showGameModeChecked()
		return
	}
	t.wantGame, t.gameArmed = true, false
	switch {
	case t.last.GameModeRequested || t.last.GameModeSupported:
		t.sendGameMode(true, notify)
	case t.last.RequestedCodec != 3:
		t.showGameModeChecked()
		t.applyCodecProfile(3, false, 0, notify)
	default:
		t.showGameModeChecked()
	}
}

// showGameModeChecked puts the wish on the switches, the row and the tray.
func (t *audioTab) showGameModeChecked() {
	t.applying = true
	t.gameMode.SetChecked(t.gameModeChecked())
	t.gameModeOnPage.SetChecked(t.gameModeChecked())
	t.applying = false
	t.showGameModePhase()
	t.updateEnabled()
}

// sendGameMode asks the dongle for Game Mode on or off. As the command line tool does, it
// reads the audio state first and writes only when the request differs, and a dongle that
// answers with the failed or unsupported phase counts as a problem.
func (t *audioTab) sendGameMode(on bool, notify func(title, text string)) {
	if t.writing {
		return
	}
	if on {
		t.gameArmed = true
	}
	// Both switches show the choice at once; the reply or the read after a failure corrects them.
	t.showGameModeChecked()
	sent := false
	t.submit(i18n.T("audio.gameMode"), func(c *dongle.Client) (dongle.AudioState, error) {
		state, err := c.AudioState()
		if err != nil || (on && !state.GameModeSupported) || state.GameModeRequested == on {
			return state, err
		}
		sent = true
		return c.SetGameMode(on)
	}, func(state dongle.AudioState) (string, bool) {
		switch {
		case on && !state.GameModeSupported:
			return i18n.T("audio.notSupported"), true
		case !sent:
			return gamePhaseText(state.GameModePhase), false
		case state.GameModePhase == dongle.GameModeFailed || state.GameModePhase == dongle.GameModeUnsupported:
			return gamePhaseText(state.GameModePhase), true
		}
		return "", false
	}, notify)
}

// gamePhaseText names a Game Mode phase the way the firmware's own tool does: waiting for
// playback, unconfirmed, on, turning off.
func gamePhaseText(phase byte) string {
	label := dongle.GameModeLabel(phase)
	return translated("game."+label, titleCase(label))
}
