package ui

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"github.com/Dardrai/airpods-gui/core/disconnect"
	"github.com/Dardrai/airpods-gui/core/dongle"
	"github.com/Dardrai/airpods-gui/internal/device"
	"github.com/Dardrai/airpods-gui/internal/i18n"
	"github.com/Dardrai/airpods-gui/internal/tray"
)

const (
	// healthGap is the room between the batteries and this section.
	healthGap float32 = 24
	// healthTitle and healthHeading are the text sizes of the two parts and of each battery.
	healthTitle   float32 = 18
	healthHeading float32 = 15
	// healthPreference keeps the last reports of a pair, under its salted key.
	healthPreference = "batteryHealth."
	// healthStepLimit is how long each step of a reconnect before a read may take.
	healthStepLimit = 20 * time.Second
	// healthStep is how often that is looked at.
	healthStep = 250 * time.Millisecond
	// healthTimeLayout is how the date of a report is shown.
	healthTimeLayout = "2006-01-02 15:04"

	// The app also asks by itself. A phone with LibrePods takes each report it reads, and the
	// AirPods then have none left, so asking soon after a connection gets to see more of them.
	healthAutoFirst = 5 * time.Second
	healthAutoAgain = 15 * time.Minute
	// healthAutoRetry is the wait while something else is going on, such as playback.
	healthAutoRetry = 30 * time.Second
	// healthAutoWait is short, since other requests wait meanwhile. It is enough to find the
	// other earbud and the case.
	healthAutoWait = 8 * time.Second
)

// healthParts are the titles of what has a battery, and healthCase is where the case is in it.
var healthParts = []string{"health.left", "health.right", "health.case"}

const healthCase = 2

// savedHealth is the last report of one earbud and when this app read it.
type savedHealth struct {
	dongle.EarbudBatteryHealth
	ReadAt time.Time `json:"read_at"`
}

// savedReports are the last reports of one pair, nil for what never sent one.
type savedReports struct {
	Left  *savedHealth `json:"left"`
	Right *savedHealth `json:"right"`
	Case  *savedHealth `json:"case"`
	// SidesChecked is missing in what a test build saved with left and right swapped.
	SidesChecked bool `json:"sides_checked"`
}

// partHealth is the block of one earbud or the case.
type partHealth struct {
	level, cycles, capacity, temperatures, charging, wireless *widget.Label
	latest                                                    *widget.Label // hidden before the first report
	latestBox                                                 fyne.CanvasObject
}

// healthTab shows what the earbuds and the case reported about their batteries. Each makes its
// reports at its own pace, so each keeps its last.
type healthTab struct {
	w       *Window
	content fyne.CanvasObject
	read    *widget.Button
	parts   [3]*partHealth // left, right, case
	hint    *widget.Label  // how reading works, or why it cannot
	saved   savedReports
	peer    [6]byte
	busy    bool
	// link is the connection the automatic reads belong to, zero without one.
	link healthLink
	// outcome is what the last read of this run came to, in place of the hint.
	outcome    *widget.Label
	outcomeBox fyne.CanvasObject
	hintBox    fyne.CanvasObject
}

// healthLink is one connection of AirPods whose reports can be read.
type healthLink struct {
	serial     string
	generation uint32
}

func newHealthTab(w *Window) *healthTab {
	t := &healthTab{w: w, hint: smallLabel(""), outcome: widget.NewLabel("")}
	t.hintBox = tight(t.hint)
	t.outcome.Wrapping = fyne.TextWrapWord
	t.outcomeBox = tight(t.outcome)
	t.outcomeBox.Hide()
	t.read = w.button("health.read", t.pressed)
	var levels, reports []fyne.CanvasObject
	for i, title := range healthParts {
		part := &partHealth{newValue(dashText), newValue(""), newValue(""), newValue(""), newValue(""), newValue(""), smallLabel(""), nil}
		part.latestBox = container.New(insetLayout{top: 4}, tight(part.latest))
		t.parts[i] = part
		levels = append(levels, w.closeValueRow(title, part.level))
		if i > 0 {
			reports = append(reports, container.New(insetLayout{top: 14, bottom: 14}, widget.NewSeparator()))
		}
		reports = append(reports, w.heading(title, healthHeading), gap(4),
			w.closeValueRow("health.cycles", part.cycles),
			w.closeValueRow("health.capacity", part.capacity),
			w.closeValueRow("health.temperatures", part.temperatures),
			w.closeValueRow("health.chargingTime", part.charging))
		if i == healthCase {
			reports = append(reports, w.closeValueRow("health.wireless", part.wireless))
		}
		reports = append(reports, part.latestBox)
	}
	stacked := func(objects ...fyne.CanvasObject) fyne.CanvasObject { return container.New(tightLayout{}, objects...) }
	t.content = stacked(
		gap(6), w.heading("health.level", healthTitle), gap(6), stacked(levels...),
		gap(24), w.heading("health.reports", healthTitle), gap(12), stacked(reports...),
		gap(18), t.hintBox, t.outcomeBox, gap(6), buttonRight(t.read), gap(8))
	w.bind(t.show)
	return t
}

// available is whether the section belongs on the page. It stays during a reconnect, when the
// dongle leaves USB for a moment.
func (t *healthTab) available() bool {
	return t.busy || (t.w.state.Present && dongle.BatteryHealthModel(t.w.info.Model))
}

// readable is whether the reports of this AirPods firmware are understood.
func (t *healthTab) readable() bool {
	return dongle.BatteryHealthAvailable(t.w.info.Model, t.w.info.Firmware)
}

// update follows the device state: the levels, the pair, and whether a read is possible.
func (t *healthTab) update() {
	st := t.w.state
	if st.Present && st.Status.Selected() && st.Status.Peer != t.peer {
		t.peer = st.Status.Peer
		t.load()
		t.show()
	}
	t.followLink()
	for component, label := range map[int]*widget.Label{
		tray.BatteryLeft: t.parts[0].level, tray.BatteryRight: t.parts[1].level, tray.BatteryCase: t.parts[healthCase].level,
	} {
		battery := tray.ReadBattery(st, component)
		next := batteryReading(battery).withHeld(battery, t.w.held.states[component])
		text := next.percent
		if next.note != "" {
			text += " · " + next.note
		}
		setLabel(label, text)
	}
	hint := i18n.T("health.readHint")
	if !t.busy && !t.readable() {
		hint = fmt.Sprintf(i18n.T("health.firmware"), dongle.BatteryHealthFirmware, cmp.Or(t.w.info.Firmware, i18n.T("value.unknown")))
	}
	setLabel(t.hint, hint)
	enableWidget(t.read, !t.busy && t.readable() && !t.w.hearingBusy && !t.w.reconnecting && !t.w.disconnecting && st.Ready() &&
		st.Status.Has(dongle.CapTypedRPC) && (idle(st.Status) || t.canReconnect()))
}

// followLink starts the automatic reads of a new connection, and ends those of the last one.
func (t *healthTab) followLink() {
	st := t.w.state
	var link healthLink
	if st.Ready() && st.Status.Has(dongle.CapTypedRPC) && t.readable() {
		link = healthLink{st.Serial, st.Status.Generation}
	}
	if link == t.link {
		return
	}
	t.link = link
	if link != (healthLink{}) {
		t.readLater(link, healthAutoFirst)
	}
}

func (t *healthTab) readLater(link healthLink, wait time.Duration) {
	time.AfterFunc(wait, func() { t.w.do(func() { t.readQuietly(link) }) })
}

// readQuietly asks without a word on the page: only a report shows. It never reconnects.
func (t *healthTab) readQuietly(link healthLink) {
	if t.w.closed || link != t.link {
		return
	}
	if t.busy || t.w.hearingBusy || t.w.reconnecting || t.w.disconnecting || !idle(t.w.state.Status) {
		t.readLater(link, healthAutoRetry)
		return
	}
	t.describe("automatic")
	t.setBusy(true)
	peer := t.peer
	var health dongle.BatteryHealth
	t.w.owner.Submit(func(c *dongle.Client) (err error) {
		health, err = c.ReadBatteryHealth(healthAutoWait, t.note)
		return err
	}, func(err error) {
		t.w.do(func() {
			if err == nil && peer == t.peer {
				t.keep(health)
			}
			t.setBusy(false)
			switch {
			case errors.As(err, new(*dongle.Unsupported)):
				return // The dongle's firmware is too old.
			case err != nil && !errors.Is(err, dongle.ErrBatteryHealthNotOffered):
				t.w.logf("battery health: automatic read: %v", err)
			}
			t.readLater(link, healthAutoAgain)
		})
	})
}

// note puts a step of a read in the debug log.
func (t *healthTab) note(format string, args ...any) { t.w.logf("battery health: "+format, args...) }

func (t *healthTab) canReconnect() bool {
	st := t.w.state
	return st.Ready() && st.Status.Has(dongle.CapRouting) && !st.Status.MicrophoneActive && !t.w.disconnecting && !t.w.reconnecting
}

// key is the preference of the pair in hand, empty when nothing can be kept.
func (t *healthTab) key() string {
	if t.w.opts.Choices == nil {
		return ""
	}
	key, err := t.w.opts.Choices.PairKey(t.peer)
	if err != nil {
		t.w.logf("battery health: no pair key: %v", err)
		return ""
	}
	return healthPreference + key
}

func (t *healthTab) load() {
	t.saved = savedReports{}
	key := t.key()
	if key == "" {
		return
	}
	saved := t.w.opts.Fyne.Preferences().String(key)
	if saved == "" {
		return
	}
	if err := json.Unmarshal([]byte(saved), &t.saved); err != nil {
		t.w.logf("battery health: saved reports unreadable: %v", err)
		t.saved = savedReports{}
	}
	if !t.saved.SidesChecked {
		t.saved.Left, t.saved.Right = t.saved.Right, t.saved.Left
	}
}

func (t *healthTab) keep(health dongle.BatteryHealth) {
	merge := func(saved **savedHealth, newer *dongle.EarbudBatteryHealth) {
		if newer == nil {
			return
		}
		next := savedHealth{EarbudBatteryHealth: *newer, ReadAt: t.w.now()}
		if *saved != nil {
			next.EarbudBatteryHealth = (*saved).UpdatedBy(*newer)
			if reflect.DeepEqual(next.EarbudBatteryHealth, (*saved).EarbudBatteryHealth) {
				return // The same report, still on offer.
			}
		}
		*saved = &next
	}
	merge(&t.saved.Left, health.Left)
	merge(&t.saved.Right, health.Right)
	merge(&t.saved.Case, health.Case)
	if key := t.key(); key != "" {
		t.saved.SidesChecked = true
		if data, err := json.Marshal(t.saved); err == nil {
			t.w.opts.Fyne.Preferences().SetString(key, string(data))
		}
	}
	t.show()
}

// show puts the kept reports on the page in the current language.
func (t *healthTab) show() {
	for i, saved := range []*savedHealth{t.saved.Left, t.saved.Right, t.saved.Case} {
		part := t.parts[i]
		if saved == nil {
			for _, label := range []*widget.Label{part.cycles, part.capacity, part.temperatures, part.charging, part.wireless} {
				setLabel(label, unknownValue)
			}
			part.latestBox.Hide()
			continue
		}
		cycles, capacity, temperatures, charging, wireless := unknownValue, unknownValue, unknownValue, unknownValue, unknownValue
		if saved.ChargeCycles != nil {
			cycles = strconv.Itoa(int(*saved.ChargeCycles))
		}
		if saved.CapacityMah != nil {
			capacity = strconv.FormatFloat(*saved.CapacityMah, 'f', -1, 64) + " mAh"
		}
		if recorded := saved.Temperatures; recorded != nil {
			temperatures = fmt.Sprintf(i18n.T("health.temperatureRange"), recorded.Minimum, recorded.Maximum, recorded.Average)
		}
		if saved.ChargingSeconds != nil {
			charging = healthDuration(*saved.ChargingSeconds)
		}
		if saved.WirelessSeconds != nil {
			wireless = healthDuration(*saved.WirelessSeconds)
			if total := saved.ChargingSeconds; total != nil && *total > 0 && *saved.WirelessSeconds <= *total {
				wireless = fmt.Sprintf(i18n.T("health.wirelessShare"), wireless, 100*float64(*saved.WirelessSeconds)/float64(*total))
			}
		}
		setLabel(part.cycles, cycles)
		setLabel(part.capacity, capacity)
		setLabel(part.temperatures, temperatures)
		setLabel(part.charging, charging)
		setLabel(part.wireless, wireless)
		setLabel(part.latest, fmt.Sprintf(i18n.T("health.latest"), saved.ReadAt.Local().Format(healthTimeLayout)))
		part.latestBox.Show()
	}
}

func healthDuration(seconds uint32) string {
	minutes := seconds / 60
	key := "health.duration"
	if minutes/60/24 == 1 {
		key = "health.durationOneDay"
	}
	return fmt.Sprintf(i18n.T(key), minutes/60/24, minutes/60%24, minutes%60)
}

// say reports next to the button, where the user looks, and on the window's line.
func (t *healthTab) say(text string) {
	shown := t.outcomeBox.Visible()
	first, size := utf8.DecodeRuneInString(text)
	setStatus(t.outcomeBox, t.outcome, string(unicode.ToUpper(first))+text[size:])
	t.hintBox.Hide()
	t.w.say(i18n.T("section.health") + ": " + text)
	if !shown {
		t.w.relayout()
	}
}

func (t *healthTab) pressed() {
	if t.busy {
		return
	}
	t.note("Read report pressed")
	if idle(t.w.state.Status) {
		t.setBusy(true)
		t.request(false)
		return
	}
	t.offerReconnect()
}

// offerReconnect asks before a read that has to reconnect the AirPods.
func (t *healthTab) offerReconnect() {
	t.w.confirm(i18n.T("health.askTitle"), i18n.T("health.askText"), i18n.T("health.askAccept"), func(accepted bool) {
		t.note("reconnect offered, accepted %v, possible %v", accepted, t.canReconnect())
		if accepted && !t.busy && t.canReconnect() {
			t.release()
		}
	})
}

func (t *healthTab) setBusy(busy bool) {
	t.busy = busy
	t.update()
	t.w.gate()
}

// describe puts the state a read starts in into the debug log.
func (t *healthTab) describe(kind string) {
	st := t.w.state.Status
	t.note("%s read: AirPods %s %s, playback %v, streaming %v, microphone %v", kind, t.w.info.Model, t.w.info.Firmware,
		st.USBPlayback, st.Streaming, st.MicrophoneActive)
}

// request asks once. The owner waits with the earbud, so other requests follow after it. The
// dongle can be busy without showing it, such as while a phone plays; then a reconnect is offered,
// unless there was one just now.
func (t *healthTab) request(reconnected bool) {
	t.describe("requested")
	t.say(i18n.T("health.waiting"))
	peer := t.w.state.Status.Peer
	var health dongle.BatteryHealth
	t.w.owner.SubmitCommand(func(c *dongle.Client) (err error) {
		health, err = c.ReadBatteryHealth(dongle.BatteryHealthOfferWait, t.note)
		return err
	}, func(err error) {
		t.w.do(func() {
			if err != nil {
				t.w.logf("battery health: %v", err)
			} else if peer == t.peer {
				t.keep(health)
			}
			t.setBusy(false)
			t.say(healthOutcome(health, err))
			if !reconnected && device.IsBusy(err) && !errors.Is(err, dongle.ErrNotSent) && t.canReconnect() {
				t.offerReconnect()
			}
		})
	})
}

func healthOutcome(health dongle.BatteryHealth, err error) string {
	switch {
	case errors.Is(err, dongle.ErrBatteryHealthNotOffered):
		return i18n.T("health.notOffered")
	case errors.Is(err, dongle.ErrBatteryHealthNoAnswer):
		return i18n.T("health.noAnswer")
	case errors.Is(err, dongle.ErrBatteryHealthNoValues):
		return i18n.T("health.noValues")
	case errors.As(err, new(*dongle.Unsupported)):
		return i18n.T("health.unavailable")
	case device.IsBusy(err) && !errors.Is(err, dongle.ErrNotSent):
		return i18n.T("health.busy")
	case err != nil:
		return device.Explain(err)
	}
	var parts []string
	for i, part := range []*dongle.EarbudBatteryHealth{health.Left, health.Right, health.Case} {
		if part != nil {
			parts = append(parts, i18n.T(healthParts[i]))
		}
	}
	return fmt.Sprintf(i18n.T("health.newValues"), strings.Join(parts, ", "))
}

// release starts the read that needs a reconnect: an audio stream the system keeps open closes
// only with the connection. The AirPods are released, taken back, and asked before audio starts.
func (t *healthTab) release() {
	serial, peer := t.w.state.Serial, t.w.state.Status.Peer
	t.w.disconnecting = true
	t.setBusy(true)
	t.w.device.update(t.w.state)
	t.say(i18n.T("health.reconnecting"))
	t.w.owner.SubmitCommand(func(c *dongle.Client) error {
		status, err := c.Status()
		if err != nil {
			return err
		}
		_, err = disconnect.Pick(c, status).Disconnect()
		return err
	}, func(err error) {
		t.w.do(func() {
			if err != nil && !device.IsUnconfirmed(err) {
				t.w.logf("battery health: release: %v", err)
				t.w.disconnecting = false
				t.w.device.update(t.w.state)
				t.setBusy(false)
				t.say(releaseProblem(err))
				return
			}
			released := func(st device.State) bool {
				return st.Present && st.Serial == serial && !st.Status.Connected && idle(st.Status)
			}
			// However the release went, the AirPods are taken back.
			t.when(released, func(bool) { t.takeBack(serial, peer) })
		})
	})
}

func (t *healthTab) takeBack(serial string, peer [6]byte) {
	t.w.disconnecting, t.w.reconnecting = false, true
	t.w.device.update(t.w.state)
	var outcome disconnect.Outcome
	t.w.owner.SubmitCommand(ReconnectJob(&outcome), func(err error) {
		t.w.do(func() {
			problem := ""
			if err != nil {
				problem = ReconnectProblem(err)
			}
			t.w.ReconnectDone(outcome, problem)
			if problem != "" {
				t.w.logf("battery health: reconnect: %v", err)
				t.setBusy(false)
				t.say(i18n.T("device.reconnect") + ": " + problem)
				return
			}
			t.say(i18n.T("health.reconnecting"))
			ready := func(st device.State) bool {
				return st.Ready() && st.Serial == serial && st.Status.Peer == peer && idle(st.Status)
			}
			t.when(ready, func(reached bool) {
				if !reached {
					t.setBusy(false)
					t.say(i18n.T("health.notRead"))
					return
				}
				t.request(true)
			})
		})
	})
}

// when looks at the device state until it fits or the step took too long, then goes on.
func (t *healthTab) when(fits func(device.State) bool, next func(reached bool)) {
	deadline := t.w.now().Add(healthStepLimit)
	var look func()
	look = func() {
		switch {
		case t.w.closed:
		case fits(t.w.state):
			next(true)
		case t.w.now().After(deadline):
			t.note("the dongle did not get ready within %v", healthStepLimit)
			next(false)
		default:
			time.AfterFunc(healthStep, func() { t.w.do(look) })
		}
	}
	look()
}
