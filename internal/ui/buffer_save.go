package ui

import (
	"errors"
	"time"

	"github.com/Dardrai/airpods-gui/core/disconnect"
	"github.com/Dardrai/airpods-gui/core/dongle"
	"github.com/Dardrai/airpods-gui/internal/device"
	"github.com/Dardrai/airpods-gui/internal/i18n"
)

const (
	// bufferSaveLimit is how long the dongle gets to become idle after it released the AirPods.
	bufferSaveLimit = 15 * time.Second
	// bufferSaveStep is how often that is looked at.
	bufferSaveStep = 250 * time.Millisecond
)

// bufferSave is a Game Mode buffer on its way to a dongle that is not idle. Systems keep the
// audio stream open after a pause, so waiting for silence may never end. Instead the AirPods are
// released, the buffer is saved, and the AirPods are taken back.
//
// Each step is a job of its own: without AirPods the dongle comes back on USB as a device
// without audio, so the owner has to open it again between them.
type bufferSave struct {
	milliseconds byte
	serial       string
	deadline     time.Time
	lastErr      error
}

// canReconnectToSave is whether the release and the takeover are possible now.
func (s *streamTools) canReconnectToSave() bool {
	st := s.w.state
	return st.Ready() && st.Status.Has(dongle.CapRouting) && !st.Status.MicrophoneActive &&
		!s.w.disconnecting && !s.w.reconnecting
}

func (s *streamTools) askToReconnect(milliseconds byte) {
	s.w.confirm(i18n.T("stream.bufferAskTitle"), i18n.T("stream.bufferAskText"), i18n.T("stream.bufferAskAccept"), func(accepted bool) {
		if !accepted || s.busy || s.known == 0 || !s.canReconnectToSave() {
			s.relabel()
			return
		}
		s.releaseToSave(milliseconds)
	})
}

// bufferSay reports on the window's line.
func (s *streamTools) bufferSay(text string) { s.w.say(i18n.T("stream.buffer") + ": " + text) }

func (s *streamTools) releaseToSave(milliseconds byte) {
	save := &bufferSave{milliseconds: milliseconds, serial: s.w.state.Serial}
	s.busy, s.saving, s.w.disconnecting = true, save, true
	s.updateEnabled()
	s.w.device.update(s.w.state)
	s.bufferSay(i18n.T("stream.bufferReconnecting"))
	s.w.owner.SubmitCommand(func(c *dongle.Client) error {
		status, err := c.Status()
		if err != nil {
			return err
		}
		_, err = disconnect.Pick(c, status).Disconnect()
		return err
	}, func(err error) {
		s.w.do(func() {
			if err != nil && !device.IsUnconfirmed(err) {
				// Refused: the AirPods are still connected, and nothing was saved.
				s.w.logf("game mode buffer: release: %v", err)
				s.endSave()
				s.relabel()
				s.bufferSay(releaseProblem(err))
				return
			}
			save.deadline = s.w.now().Add(bufferSaveLimit)
			s.saveWhenIdle(save)
		})
	})
}

func releaseProblem(err error) string {
	switch {
	case errors.Is(err, disconnect.ErrIntentChanged):
		return i18n.T("disconnect.intentChanged")
	case device.IsBusy(err) && !errors.Is(err, dongle.ErrNotSent):
		return i18n.T("disconnect.busy")
	}
	return device.Explain(err)
}

func (s *streamTools) endSave() {
	s.busy, s.saving, s.w.disconnecting = false, nil, false
	s.w.device.update(s.w.state)
	s.updateEnabled()
}

// saveWhenIdle looks at the status until the AirPods are gone and nothing plays, then saves.
func (s *streamTools) saveWhenIdle(save *bufferSave) {
	if s.w.closed {
		return
	}
	st := s.w.state
	if s.w.now().After(save.deadline) {
		s.w.logf("game mode buffer: gave up waiting for an idle dongle: %v", save.lastErr)
		s.takeBack(i18n.T("stream.bufferNotSaved"))
		return
	}
	if !st.Present || st.Serial != save.serial || st.Status.Connected || !idle(st.Status) {
		s.saveLater(save)
		return
	}
	s.w.owner.SubmitCommand(func(c *dongle.Client) error {
		_, err := c.SetGameBuffer(save.milliseconds)
		return err
	}, func(err error) {
		s.w.do(func() {
			switch {
			case err == nil:
				s.known = save.milliseconds
				s.takeBack(i18n.T("policy.saved"))
			case device.IsUnconfirmed(err):
				// It may have been saved, so it is not sent again; the next read tells.
				s.w.logf("game mode buffer: %v", err)
				s.asked = false
				s.takeBack(device.UnconfirmedNote())
			case errors.As(err, new(*dongle.Unsupported)):
				s.w.logf("game mode buffer: %v", err)
				s.takeBack(i18n.T("stream.bufferNotSaved"))
			default:
				// Still closing the connection, or just off USB: nothing was saved yet.
				save.lastErr = err
				s.saveLater(save)
			}
		})
	})
}

func (s *streamTools) saveLater(save *bufferSave) {
	time.AfterFunc(bufferSaveStep, func() { s.w.do(func() { s.saveWhenIdle(save) }) })
}

// takeBack connects the AirPods again, however the save went, and then says how that was.
func (s *streamTools) takeBack(result string) {
	s.endSave()
	s.relabel()
	s.w.reconnecting = true
	s.w.device.update(s.w.state)
	s.updateEnabled()
	var outcome disconnect.Outcome
	s.w.owner.SubmitCommand(ReconnectJob(&outcome), func(err error) {
		s.w.do(func() {
			problem := ""
			if err != nil {
				problem = ReconnectProblem(err)
			}
			s.w.ReconnectDone(outcome, problem)
			s.updateEnabled()
			if problem != "" {
				s.bufferSay(result + " " + i18n.T("device.reconnect") + ": " + problem)
				return
			}
			s.bufferSay(result)
		})
	})
}
