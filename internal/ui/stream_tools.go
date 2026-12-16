package ui

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"github.com/Dardrai/airpods-gui/core/dongle"
	"github.com/Dardrai/airpods-gui/internal/device"
	"github.com/Dardrai/airpods-gui/internal/i18n"
)

const (
	codecAACELD              byte = 3
	controlOptimizedCharging byte = 0x3b
)

// streamTools are the rows under Game Mode that newer dongle firmware adds: the saved Game Mode
// buffer and Restart audio. They show once the dongle has answered the buffer request, which is
// read together with the first audio state of a link; older firmware shows neither.
type streamTools struct {
	w       *Window
	buffer  *widget.Select
	restart *widget.Button
	rows    []*optionRow
	// known is the saved buffer in milliseconds, 0 when the dongle has not told it.
	known byte
	// asked is set once this dongle answered the buffer request, also when it refused it.
	asked  bool
	serial string
	busy   bool
	// saving is a buffer that is saved between a release and a takeover, nil without one.
	saving *bufferSave
	// loading is set while the page, not the user, moves the choice.
	loading bool
}

func newStreamTools(w *Window) *streamTools {
	s := &streamTools{w: w}
	s.buffer = widget.NewSelect(nil, s.chosen)
	s.restart = w.button("stream.restartButton", s.restartAudio)
	s.rows = []*optionRow{
		w.selectRow("stream.buffer", "stream.bufferHint", s.buffer),
		w.optionRow("stream.restart", "stream.restartHint", s.restart),
	}
	for _, row := range s.rows {
		row.Hide()
	}
	w.bind(s.relabel)
	return s
}

func bufferLabel(milliseconds byte) string {
	label := fmt.Sprintf("%d ms", milliseconds)
	if milliseconds == dongle.GameBufferDefaultMs {
		label += " (" + i18n.T("audio.default") + ")"
	}
	return label
}

func (s *streamTools) relabel() {
	s.loading = true
	defer func() { s.loading = false }()
	var labels []string
	for _, milliseconds := range dongle.GameBufferChoices() {
		labels = append(labels, bufferLabel(milliseconds))
	}
	s.buffer.SetOptions(labels)
	s.buffer.PlaceHolder = i18n.T("value.unknown")
	if s.known == 0 {
		s.buffer.ClearSelected()
	} else {
		s.buffer.SetSelected(bufferLabel(s.known))
	}
}

// follow forgets what was read when the dongle goes or another one comes: it may be running
// other firmware when it is back.
func (s *streamTools) follow() {
	st := s.w.state
	// A dongle that released the AirPods to save leaves USB for a moment.
	if (!st.Present && s.saving == nil) || (st.Present && st.Serial != s.serial) {
		s.serial, s.asked = st.Serial, false
		if s.known != 0 {
			s.known = 0
			s.relabel()
		}
	}
	s.updateEnabled()
}

// answered takes the reply to the buffer request. A refusal settles that the firmware is too
// old; any other failure is tried again with the next audio read.
func (s *streamTools) answered(milliseconds byte, err error) {
	switch {
	case err == nil:
		s.asked, s.known = true, milliseconds
		s.relabel()
	case errors.As(err, new(*dongle.Unsupported)):
		s.asked, s.known = true, 0
	}
	s.updateEnabled()
	s.w.charge.update()
}

func (s *streamTools) updateEnabled() {
	st := s.w.state
	if on := (st.Present || s.saving != nil) && s.known != 0; on != s.rows[0].Visible() {
		for _, row := range s.rows {
			showIf(row, on)
		}
		s.w.relayout()
	}
	free := st.Present && s.known != 0 && !s.busy && !s.w.hearingBusy
	// The dongle saves only while idle, and the app must not hold a lease of its own then. With
	// an audio stream open it has to let go of the AirPods first.
	enableWidget(s.buffer, free && !s.w.reconnecting && (idle(st.Status) || s.canReconnectToSave()))
	enableWidget(s.restart, free && st.Status.Streaming && st.Status.Codec == codecAACELD && !st.Status.MicrophoneActive)
}

func (s *streamTools) chosen(label string) {
	if s.loading || s.busy || s.known == 0 {
		return
	}
	i := slices.IndexFunc(dongle.GameBufferChoices(), func(milliseconds byte) bool { return bufferLabel(milliseconds) == label })
	if i < 0 || dongle.GameBufferChoices()[i] == s.known {
		return
	}
	milliseconds := dongle.GameBufferChoices()[i]
	if !idle(s.w.state.Status) {
		s.askToReconnect(milliseconds)
		return
	}
	s.run(i18n.T("stream.buffer"), func(c *dongle.Client) error {
		_, err := c.SetGameBuffer(milliseconds)
		return err
	}, func(err error) string {
		switch {
		case err == nil:
			s.known = milliseconds
			s.relabel()
			return i18n.T("policy.saved")
		case device.IsUnconfirmed(err):
			s.asked = false // The next audio read shows what the dongle kept.
		}
		s.relabel()
		if device.IsBusy(err) && !device.IsUnconfirmed(err) && !errors.Is(err, dongle.ErrNotSent) {
			return i18n.T("stream.bufferBusy")
		}
		return device.Explain(err)
	})
}

func (s *streamTools) restartAudio() {
	s.run(i18n.T("stream.restart"), func(c *dongle.Client) error {
		_, err := c.RestartAudio()
		return err
	}, func(err error) string {
		switch {
		case err == nil:
			return i18n.T("stream.restarted")
		case device.IsUnconfirmed(err):
			return i18n.T("stream.restartUnconfirmed")
		case device.IsBusy(err) && !errors.Is(err, dongle.ErrNotSent):
			return i18n.T("stream.restartBusy")
		}
		return device.Explain(err)
	})
}

// run sends one request, never repeated, and puts what outcome makes of it on the window's line.
func (s *streamTools) run(name string, job func(*dongle.Client) error, outcome func(error) string) {
	s.busy = true
	s.updateEnabled()
	s.w.say(name + ": " + i18n.T("device.sending"))
	s.w.owner.SubmitCommand(job, func(err error) {
		s.w.do(func() {
			s.busy = false
			if err != nil {
				s.w.logf("%s: %v", name, err)
			}
			text := name + ": " + outcome(err)
			if err == nil {
				s.w.sayBriefly(text)
			} else {
				s.w.say(text)
			}
			s.updateEnabled()
		})
	})
}

// chargeCard offers one full charge past the limit of Optimized charging. It shows only where
// that can work: AirPods Pro 3 on the one firmware it is known for, with Optimized charging
// reported on, and a dongle with newer firmware.
type chargeCard struct {
	w       *Window
	content fyne.CanvasObject
	button  *widget.Button
	busy    bool
}

func newChargeCard(w *Window) *chargeCard {
	c := &chargeCard{w: w}
	c.button = w.button("charge.button", c.charge)
	c.content = container.New(tightLayout{}, card(newStack(w.optionRow("charge.title", "charge.hint", c.button))), gap(sectionGap))
	c.content.Hide()
	return c
}

func (c *chargeCard) update() {
	w := c.w
	on := w.state.Ready() && w.audio.tools.known != 0 && dongle.ChargeToFullAvailable(w.info.Model, w.info.Firmware) &&
		w.settings.viewReports()[controlOptimizedCharging] == 1
	if on != c.content.Visible() {
		showIf(c.content, on)
		w.relayout()
	}
	enableWidget(c.button, on && !c.busy && !w.hearingBusy)
}

func (c *chargeCard) charge() {
	name := i18n.T("charge.title")
	c.busy = true
	c.update()
	c.w.say(name + ": " + i18n.T("device.sending"))
	var until time.Time
	c.w.owner.SubmitCommand(func(client *dongle.Client) (err error) {
		until, err = client.ChargeToFull()
		return err
	}, func(err error) {
		c.w.do(func() {
			c.busy = false
			text := ""
			switch {
			case err == nil:
				text = fmt.Sprintf(i18n.T("charge.sent"), until.Local().Format("15:04"))
			case errors.As(err, new(*dongle.Unsupported)):
				text = i18n.T("charge.unavailable")
			default:
				text = device.Explain(err)
			}
			if err != nil {
				c.w.logf("charge to full: %v", err)
			}
			c.w.say(name + ": " + text)
			c.update()
		})
	})
}
