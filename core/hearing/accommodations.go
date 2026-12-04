package hearing

import (
	"bytes"
	"errors"
	"time"

	"github.com/Dardrai/airpods-gui/core/dongle"
)

// Accommodations are the Headphone Accommodations fields of the media assist record: the phone
// and media enable flags, which can be written one by one, and the curves, which a preset sets.
// They can only be edited while Hearing Aid and the hearing gate are off, as the python
// reference tool requires.
//
// UNVERIFIED: nothing here has run against real AirPods; tested only against the simulator.

// AccommodationTarget names which flags a change sets.
type AccommodationTarget int

// The flags that can be written.
const (
	AccommodationPhone AccommodationTarget = iota + 1
	AccommodationMedia
	AccommodationBoth // headphone-accommodations: both flags together
)

// AccommodationState is what the AirPods last reported about the accommodations. Preset is a
// name from PresetNames, PresetAudiogram, or PresetCustom, and empty when the curves could
// not be classified.
type AccommodationState struct {
	Phone, Media Flag
	Preset       string
	Revision     uint64
}

// AccommodationResult is a confirmed accommodation change.
type AccommodationResult struct {
	State AccommodationState
	Sent  bool
}

// accommodationEditable refuses unless Hearing Aid and the gate are reported off and the
// record's enrollment byte is one this app edits (0 or 2).
func accommodationEditable(state ModeState, pme []byte) error {
	if state.HearingEnabled == FlagUnknown || state.AssistEnabled == FlagUnknown || pme == nil {
		return refuse("Wait for the AirPods to report their hearing modes before changing accommodations.")
	}
	if state.HearingEnabled != FlagOff || state.AssistEnabled != FlagOff || (pme[9] != 0 && pme[9] != 2) {
		return refuse("Turn Hearing Aid and Media Assist off before editing Headphone Accommodations.")
	}
	return nil
}

// accommodationPackets returns what the AirPods are expected to report and what goes on the
// wire: the same record, with the enrollment byte 2 on the wire as the python reference sends it.
func accommodationPackets(pme []byte, phone, media *bool, curves []byte) (expected, wire []byte) {
	expected = bytes.Clone(pme)
	if phone != nil {
		expected[10] = wireByte(*phone)
	}
	if media != nil {
		expected[11] = wireByte(*media)
	}
	if curves != nil {
		copy(expected[12:], curves)
	}
	wire = bytes.Clone(expected)
	wire[9] = 2
	return expected, wire
}

func accommodationState(cache *modeCache, fitting *Settings) AccommodationState {
	state := cache.state()
	out := AccommodationState{Phone: state.VoiceEnabled, Media: state.PMEMediaEnabled, Revision: state.Revision}
	if cache.pme != nil {
		out.Preset = presetOf(cache.pme[12:], fitting)
	}
	return out
}

// ReadAccommodations reads the kept reports and, for the preset name, the saved audiogram. It
// sends nothing but reads. Blocking; run it on the device owner goroutine.
func (m *Modes) ReadAccommodations(c *dongle.Client) (AccommodationState, error) {
	o, err := m.beginHearing(c)
	if err != nil {
		return AccommodationState{}, err
	}
	defer o.close()
	var fitting *Settings
	if _, value, settings, err := readSettings(o.Exchange); err == nil && value[1] == 2 {
		fitting = &settings
	}
	return accommodationState(&m.cache, fitting), nil
}

// SetAccommodation writes the phone flag, the media flag, or both, leaving everything else in
// the record as reported. It is StartSetAccommodation followed by Step until done.
func (m *Modes) SetAccommodation(c *dongle.Client, target AccommodationTarget, on bool) (*AccommodationResult, error) {
	change, err := m.StartSetAccommodation(c, target, on)
	if err != nil {
		return nil, err
	}
	return change.wait(c)
}

// SetAccommodationPreset applies a stock preset, or PresetAudiogram. It is
// StartSetAccommodationPreset followed by Step until done.
func (m *Modes) SetAccommodationPreset(c *dongle.Client, name string) (*AccommodationResult, error) {
	change, err := m.StartSetAccommodationPreset(c, name)
	if err != nil {
		return nil, err
	}
	return change.wait(c)
}

// StartSetAccommodation sends one media assist record with only the requested flags changed
// (and the enrollment byte 2 on the wire). Everything is checked on fresh reports first: the
// model has hearing assistance, Hearing Aid and the gate are off, and the reports do not move
// while checking. A request equal to the report sends nothing. *Refused means nothing was sent.
func (m *Modes) StartSetAccommodation(c *dongle.Client, target AccommodationTarget, on bool) (*AccommodationChange, error) {
	var phone, media *bool
	switch target {
	case AccommodationPhone:
		phone = &on
	case AccommodationMedia:
		media = &on
	case AccommodationBoth:
		phone, media = &on, &on
	default:
		return nil, refuse("Unknown accommodation setting.")
	}
	return m.startAccommodation(c, phone, media, "")
}

// StartSetAccommodationPreset sends the preset's curves in the media assist record and, when
// the saved Custom Transparency record's curves differ, writes them there too with a read back,
// as the python reference does. The record must be the reviewed 104 byte form. For
// PresetAudiogram the saved audiogram must be writable. *Refused means nothing was sent.
func (m *Modes) StartSetAccommodationPreset(c *dongle.Client, name string) (*AccommodationChange, error) {
	if !ValidPreset(name) {
		return nil, refuse("Unknown preset %q. Use one of %v or %s.", name, PresetNames, PresetAudiogram)
	}
	return m.startAccommodation(c, nil, nil, name)
}

func (m *Modes) startAccommodation(c *dongle.Client, phone, media *bool, preset string) (*AccommodationChange, error) {
	if err := m.requireIdle(); err != nil {
		return nil, err
	}
	o, err := m.beginHearing(c)
	if err != nil {
		return nil, err
	}
	defer o.close()
	m.editable = false
	if err := m.refresh(o); err != nil {
		return nil, err
	}
	initial := m.cache.state()
	pme := m.cache.pme
	if err := accommodationEditable(initial, pme); err != nil {
		return nil, err
	}
	if m.revisions[dongle.SlotHearingPME-dongle.SlotHearingAid] == 0 {
		return nil, refuse("The current hearing modes are not known yet. Read them first.")
	}
	baselinePME := bytes.Clone(pme)
	var curves, transparency, coupled []byte
	var found *Characteristic
	if preset != "" {
		_, fittingValue, fitting, err := readSettings(o.Exchange)
		if err != nil {
			return nil, err
		}
		if fittingValue[1] != 2 {
			return nil, refuse("These AirPods have no writable saved audiogram, so presets cannot be applied.")
		}
		if preset == PresetAudiogram {
			curves = audiogramCurves(fitting)
		} else {
			curves, _ = StockCurves(preset)
		}
		found, transparency, err = findTransparency(readOnly(o.Exchange))
		if err != nil {
			return nil, err
		}
		if found == nil || len(transparency) != recordSize {
			return nil, refuse("Presets need the 104 byte Custom Transparency record, which these AirPods do not report.")
		}
		if _, err := parseTransparency(transparency); err != nil {
			return nil, err
		}
		coupled = coupledTransparency(transparency, curves, preset == PresetAudiogram)
		if !bytes.Equal(coupled, transparency) && found.WriteOpcode == 0 {
			return nil, refuse("Custom Transparency is read-only on these AirPods.")
		}
	}
	expected, wire := accommodationPackets(pme, phone, media, curves)
	if err := m.refresh(o); err != nil {
		return nil, err
	}
	if m.cache.state() != initial || !bytes.Equal(m.cache.pme, baselinePME) {
		return nil, refuse("The hearing modes moved while the request was being checked. Read them again.")
	}
	change := &AccommodationChange{modes: m, expected: expected, original: baselinePME,
		start: o.start, deadline: o.deadline, preset: preset}
	if bytes.Equal(expected, baselinePME) && bytes.Equal(coupled, transparency) {
		change.ended = true
		change.result = &AccommodationResult{State: accommodationState(&m.cache, nil)}
		return change, nil
	}
	if !bytes.Equal(expected, baselinePME) {
		const index = dongle.SlotHearingPME - dongle.SlotHearingAid
		m.fences[index], m.fenced[index] = m.revisions[index], true
		m.cache.invalidate(dongle.SlotHearingPME)
		if err := o.SendAAP(wire); err != nil {
			if errors.Is(err, dongle.ErrNotSent) {
				m.fenced[index] = false
				return nil, err
			}
			return nil, unconfirmed("The accommodation change was interrupted, so its state is unknown. Read it again.", err)
		}
		change.sent = true
		if err := o.SendAAP(requestReports); err != nil {
			return nil, unconfirmed("The accommodation change was sent, but its state is unknown. Read it again.", err)
		}
	}
	if !bytes.Equal(coupled, transparency) {
		if err := writeCoupledTransparency(o, *found, transparency, coupled); err != nil {
			var already *dongle.Unconfirmed
			if change.sent && !errors.As(err, &already) {
				// The record above went out, so this is no longer a change that sent nothing.
				return nil, unconfirmed("The preset was only partly written: "+err.Error(), err)
			}
			return nil, err
		}
		change.sent = true
		change.coupled, change.characteristic = coupled, *found
	}
	change.confirmBy = o.clock.Now().Add(confirmLimit)
	m.accommodation = change
	return change, nil
}

// writeCoupledTransparency writes the whole record once and requires it to read back exactly,
// the way ExperimentalWriteTransparency does. The record is read again first and must still be
// the baseline.
func writeCoupledTransparency(o *operation, c Characteristic, baseline, written []byte) error {
	current, err := readValue(o.Exchange, c.Handle, "Could not read Custom Transparency.")
	if err != nil {
		return err
	}
	if !bytes.Equal(current, baseline) {
		return refuse("Custom Transparency changed on the AirPods. Read it again before changing it.")
	}
	request := writeRequest(c, written)
	response, err := o.Exchange(request)
	if err != nil {
		return unconfirmedWrite("No reply to the Custom Transparency write. It may have applied; read it again.", err)
	}
	if err := writeAcknowledged("Custom Transparency write.", request, response); err != nil {
		return unconfirmed("The AirPods did not acknowledge Custom Transparency. Read it again.", err)
	}
	for attempt := 1; ; attempt++ {
		value, err := readValue(o.Exchange, c.Handle, "Could not read Custom Transparency back.")
		if err != nil {
			return unconfirmed("The Custom Transparency write could not be read back. Read it again.", err)
		}
		if bytes.Equal(value, written) {
			return nil
		}
		if !bytes.Equal(value, baseline) || attempt == readbackTries {
			return unconfirmed("The AirPods did not confirm Custom Transparency. Read it again before changing it.", nil)
		}
		o.clock.Sleep(readbackWait)
	}
}

// AccommodationChange follows one accommodation change that was sent. Each Step is its own
// short device owner job; it never sends. Methods must not run concurrently.
type AccommodationChange struct {
	modes          *Modes
	expected       []byte
	original       []byte
	coupled        []byte
	characteristic Characteristic
	preset         string
	start          dongle.Status
	deadline       time.Time
	confirmBy      time.Time
	sent           bool
	ended          bool
	result         *AccommodationResult
	err            error
}

// Sent reports whether anything went to the AirPods.
func (ch *AccommodationChange) Sent() bool { return ch.sent }

func (ch *AccommodationChange) wait(c *dongle.Client) (*AccommodationResult, error) {
	for {
		result, done, err := ch.Step(c)
		if done {
			return result, err
		}
		c.Clock().Sleep(confirmPoll)
	}
}

// confirmed needs a fresh media assist report equal to the expected one: the same enrollment
// (or the 2 that was sent), flags and curves, with the hearing modes still off.
func (ch *AccommodationChange) confirmed(cache *modeCache) bool {
	if len(ch.coupled) == 0 && bytes.Equal(ch.expected, ch.original) {
		return true
	}
	pme := cache.pme
	if pme == nil || len(pme) != len(ch.expected) || !bytes.Equal(pme[:9], ch.expected[:9]) ||
		(pme[9] != ch.expected[9] && pme[9] != 2) || !bytes.Equal(pme[10:], ch.expected[10:]) {
		return false
	}
	state := cache.state()
	return state.HearingEnabled == FlagOff && state.AssistEnabled == FlagOff
}

// Step looks once at the change. done means it ended: a nil error says the AirPods reported the
// requested record with a new reception revision and, for a preset, that the Custom
// Transparency record read back as written. A different report, a failed read or the 8 s limit
// ends it as *dongle.Unconfirmed. Run it on the device owner goroutine, every 100 ms or more.
func (ch *AccommodationChange) Step(c *dongle.Client) (*AccommodationResult, bool, error) {
	if ch.ended {
		return ch.result, true, ch.err
	}
	m := ch.modes
	o, err := reopenOperation(c, ch.start, ch.deadline)
	if err != nil {
		return ch.endUnlessBusy(c, err)
	}
	defer o.close()
	if err := m.refresh(o); err != nil {
		return ch.endUnlessBusy(c, err)
	}
	if !ch.confirmed(&m.cache) {
		if !o.clock.Now().Before(ch.confirmBy) {
			return ch.end(nil, errors.New("The accommodation change was sent, but the AirPods did not confirm it. Reconnect the AirPods and read the state again."))
		}
		return nil, false, nil
	}
	var fitting *Settings
	if ch.preset != "" {
		_, value, settings, err := readSettings(o.Exchange)
		if err != nil {
			return ch.endUnlessBusy(c, err)
		}
		fitting = &settings
		if len(ch.coupled) > 0 {
			current, err := readValue(readOnly(o.Exchange), ch.characteristic.Handle, "Could not read Custom Transparency back.")
			if err != nil {
				return ch.endUnlessBusy(c, err)
			}
			if !bytes.Equal(current, ch.coupled) {
				return ch.end(nil, errors.New("Custom Transparency no longer holds what was written. Read it again."))
			}
		}
		if value[1] != 2 {
			fitting = nil
		}
	}
	result := &AccommodationResult{State: accommodationState(&m.cache, fitting), Sent: ch.sent}
	return ch.end(result, nil)
}

// Absent stands in for Step when the owner has no device to run it with.
func (ch *AccommodationChange) Absent(cause error) (*AccommodationResult, bool, error) {
	if ch.ended {
		return ch.result, true, ch.err
	}
	return ch.end(nil, cause)
}

func (ch *AccommodationChange) endUnlessBusy(c *dongle.Client, err error) (*AccommodationResult, bool, error) {
	var rejected *dongle.RequestRejected
	if errors.As(err, &rejected) && rejected.Code == 2 && c.Clock().Now().Before(ch.confirmBy) {
		return nil, false, nil
	}
	return ch.end(nil, err)
}

func (ch *AccommodationChange) end(result *AccommodationResult, err error) (*AccommodationResult, bool, error) {
	m := ch.modes
	ch.ended = true
	if m.accommodation == ch {
		m.accommodation = nil
	}
	m.editable = false
	if err == nil {
		ch.result = result
		return result, true, nil
	}
	if !ch.sent {
		ch.err = err
		return nil, true, err
	}
	ch.err = unconfirmed(err.Error(), err)
	return nil, true, ch.err
}
