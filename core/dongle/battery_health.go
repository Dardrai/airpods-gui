package dongle

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// diagnosticReportTag marks reports and each of their parts.
const diagnosticReportTag = "MTIC"

// Layout of a report file: a header, one descriptor per part, then the parts. Big-endian.
const (
	reportFileFormat         = 2
	reportFileHeaderSize     = 44
	reportFileDescriptorSize = 40
)

// Tags of a part's metadata. It holds both, in either order.
const (
	reportModelTag     = 0x20158200
	reportEventTag     = 0x20158201
	reportMetadataSize = 25
	reportEarbudModel  = "A3064"
)

// Events with battery values. Their payloads are little-endian and have exactly these sizes.
const (
	batteryCapacityEvent        = 0x80000
	batteryCapacityEventVariant = 0x80001
	batteryCapacityEventSize    = 213
	batteryHealthEvent          = 0x90000
	batteryHealthEventSize      = 1015
	caseHealthEvent             = 0x80001
	caseHealthEventSize         = 962
)

// Offsets in the payloads.
const (
	reportSideOffset      = 0x35
	batteryCapacityOffset = 0x8d // in 0.1 mAh

	// These are not the numbers the AirPods' other messages use.
	reportSideRight byte = 1
	reportSideLeft  byte = 2
)

// BatteryHealthOfferWait is how long someone who asked for reports waits for the first.
const BatteryHealthOfferWait = 15 * time.Second

// BatteryHealthFirmware is the only AirPods firmware whose reports can be read.
const BatteryHealthFirmware = "9B47"

// BatteryHealthAvailable reports whether the reports of these AirPods can be read: AirPods Pro 3
// running BatteryHealthFirmware.
func BatteryHealthAvailable(model, firmware string) bool {
	return BatteryHealthModel(model) && firmware == BatteryHealthFirmware
}

// BatteryHealthModel reports whether a model is AirPods Pro 3, which offer these reports.
func BatteryHealthModel(model string) bool {
	return slices.Contains([]string{"A3063", "A3064", "A3065"}, model)
}

// Temperatures are what an earbud battery recorded, in whole degrees Celsius.
type Temperatures struct {
	Minimum int16 `json:"minimum"`
	Average int16 `json:"average"`
	Maximum int16 `json:"maximum"`
}

// EarbudBatteryHealth is what one earbud, or the case, recorded about its battery. Nil values were not in the
// report. The capacity is the earbud's own figure, not a share of what it had when new.
type EarbudBatteryHealth struct {
	ChargeCycles    *uint16       `json:"charge_cycles"`
	CapacityMah     *float64      `json:"capacity_mah"`
	Temperatures    *Temperatures `json:"temperatures_c"`
	ChargingSeconds *uint32       `json:"charging_seconds"`
	// WirelessSeconds is the part of it on a wireless charger. Only the case reports it.
	WirelessSeconds *uint32 `json:"wireless_charging_seconds,omitempty"`
}

// UpdatedBy returns the values of a newer report, keeping those it does not have.
func (h EarbudBatteryHealth) UpdatedBy(newer EarbudBatteryHealth) EarbudBatteryHealth {
	return EarbudBatteryHealth{
		ChargeCycles:    cmp.Or(newer.ChargeCycles, h.ChargeCycles),
		CapacityMah:     cmp.Or(newer.CapacityMah, h.CapacityMah),
		Temperatures:    cmp.Or(newer.Temperatures, h.Temperatures),
		ChargingSeconds: cmp.Or(newer.ChargingSeconds, h.ChargingSeconds),
		WirelessSeconds: cmp.Or(newer.WirelessSeconds, h.WirelessSeconds),
	}
}

// BatteryHealth holds the battery values that were read. An earbud or the case without a new report
// is nil.
type BatteryHealth struct {
	Left, Right, Case *EarbudBatteryHealth
}

// Errors of ReadBatteryHealth.
var (
	ErrBatteryHealthModel      = errors.New("Battery health needs AirPods Pro 3 running firmware " + BatteryHealthFirmware)
	ErrBatteryHealthNotOffered = errors.New("The AirPods offered no report within 15 seconds. They decide when there is one; try again later")
	ErrBatteryHealthNoAnswer   = errors.New("The AirPods did not answer the request for a report. Try again")
	ErrBatteryHealthNoValues   = errors.New("The AirPods sent other reports, but none about the battery. Try again later")

	errBatteryHealthNoAirPods = errors.New("The AirPods have not reported their model yet; try again shortly")
	errBatteryHealthMalformed = errors.New("The AirPods' report is damaged or has an unknown form")
	errBatteryHealthStalled   = errors.New("The AirPods stopped sending their report. Try again")
)

const batteryHealthBusyText = "The dongle reads battery health only while idle: pause playback and stop microphone use, then wait for it to settle. " +
	"If it stays busy, close the player; some players keep sending silence while paused"

// ReadBatteryHealth collects the diagnostic reports that both earbuds and the case have waiting, and
// returns the battery values in them. It waits for up to offerWait, usually
// BatteryHealthOfferWait, and needs an idle dongle. The AirPods drop each report it reads, so no
// other app gets it. note takes lines for a log and may be nil. Unsupported means dongle firmware
// older than 0.1.79.
func (c *Client) ReadBatteryHealth(offerWait time.Duration, note func(format string, args ...any)) (BatteryHealth, error) {
	if note == nil {
		note = func(string, ...any) {}
	}
	status, err := c.Status()
	if err != nil {
		return BatteryHealth{}, err
	}
	if !status.ControlsReady {
		return BatteryHealth{}, ErrNotReady
	}
	cached, err := c.Cached(SlotMetadata)
	if err != nil {
		return BatteryHealth{}, err
	}
	if cached == nil {
		return BatteryHealth{}, errBatteryHealthNoAirPods
	}
	metadata, ok := ParseMetadata(cached.Packet)
	if !ok {
		return BatteryHealth{}, errBatteryHealthNoAirPods
	}
	if !BatteryHealthAvailable(metadata.Model, metadata.Firmware) {
		return BatteryHealth{}, ErrBatteryHealthModel
	}
	health, err := c.readBatteryReports(status, offerWait, note)
	if err != nil {
		var rejected *RequestRejected
		var unsupported *Unsupported
		switch {
		case errors.As(err, &unsupported):
			return BatteryHealth{}, &Unsupported{Message: "Battery health is unavailable: the dongle firmware is older than 0.1.79"}
		case errors.As(err, &rejected) && rejected.Code == 2:
			return BatteryHealth{}, &rewordedError{batteryHealthBusyText, err}
		}
		return BatteryHealth{}, err
	}
	return health, nil
}

func (h BatteryHealth) updatedBy(newer BatteryHealth) BatteryHealth {
	merge := func(old, next *EarbudBatteryHealth) *EarbudBatteryHealth {
		if old == nil || next == nil {
			return cmp.Or(next, old)
		}
		merged := old.UpdatedBy(*next)
		return &merged
	}
	return BatteryHealth{merge(h.Left, newer.Left), merge(h.Right, newer.Right), merge(h.Case, newer.Case)}
}

func (h BatteryHealth) empty() bool { return h == BatteryHealth{} }

// complete is whether a battery record of each came, not just a capacity, which has its own event.
func (h BatteryHealth) complete() bool {
	return !slices.ContainsFunc([]*EarbudBatteryHealth{h.Left, h.Right, h.Case}, func(part *EarbudBatteryHealth) bool {
		return part == nil || part.ChargeCycles == nil
	})
}

// summary lists for the log which values are there, and the charge cycles to tell records apart.
func (h BatteryHealth) summary() string {
	var out []string
	for _, part := range []struct {
		name   string
		health *EarbudBatteryHealth
	}{{"left", h.Left}, {"right", h.Right}, {"case", h.Case}} {
		if part.health == nil {
			continue
		}
		has := []string{part.name}
		if cycles := part.health.ChargeCycles; cycles != nil {
			has = append(has, fmt.Sprintf("cycles %d", *cycles))
		}
		for name, there := range map[string]bool{
			"capacity": part.health.CapacityMah != nil, "temperatures": part.health.Temperatures != nil,
			"charging time": part.health.ChargingSeconds != nil, "wireless time": part.health.WirelessSeconds != nil,
		} {
			if there {
				has = append(has, name)
			}
		}
		slices.Sort(has[1:])
		out = append(out, strings.Join(has, ", "))
	}
	return strings.Join(out, "; ")
}

func wordsAt(data []byte, offset int) (words [4]uint32) {
	for i := range words {
		words[i] = binary.BigEndian.Uint32(data[offset+4*i:])
	}
	return words
}

// reportPart is one event of a report file.
type reportPart struct{ metadata, payload []byte }

// headerValid is whether the start of a report file fits its announcement.
func (r *incomingReport) headerValid() bool {
	be := binary.BigEndian
	return be.Uint32(r.data) == reportFileFormat && be.Uint32(r.data[4:]) == reportFileHeaderSize && be.Uint32(r.data[8:]) == uint32(r.size) &&
		wordsAt(r.data, 12) == r.version &&
		be.Uint32(r.data[36:]) == reportFileHeaderSize && be.Uint32(r.data[40:]) == uint32(reportFileDescriptorSize*r.parts)
}

// splitReport checks every section of a report file before any of it is used.
func splitReport(report collectedReport) ([]reportPart, error) {
	be, data := binary.BigEndian, report.data
	tableEnd := reportFileHeaderSize + reportFileDescriptorSize*report.parts
	if len(data) != report.size || len(data) < tableEnd {
		return nil, errBatteryHealthMalformed
	}
	if !(&incomingReport{collectedReport: report}).headerValid() {
		return nil, errBatteryHealthMalformed
	}
	type span struct{ start, end uint64 }
	var spans []span
	valid := true
	section := func(at int) []byte {
		start, length := uint64(be.Uint32(data[at:])), uint64(be.Uint32(data[at+4:]))
		if start+length > uint64(len(data)) || (length != 0 && start < uint64(tableEnd)) {
			valid = false
			return nil
		}
		if length != 0 {
			spans = append(spans, span{start, start + length})
		}
		return data[start : start+length]
	}
	section(28) // Metadata of the whole file, which is not used.
	parts := make([]reportPart, 0, report.parts)
	for i := range report.parts {
		at := reportFileHeaderSize + reportFileDescriptorSize*i
		if be.Uint32(data[at:]) != reportFileDescriptorSize || string(data[at+4:at+8]) != diagnosticReportTag {
			return nil, errBatteryHealthMalformed
		}
		part := reportPart{metadata: section(at + 24), payload: section(at + 32)}
		if len(part.metadata) == 0 || len(part.payload) == 0 {
			return nil, errBatteryHealthMalformed
		}
		parts = append(parts, part)
	}
	slices.SortFunc(spans, func(a, b span) int { return cmp.Compare(a.start, b.start) })
	for i := 1; i < len(spans); i++ {
		valid = valid && spans[i-1].end <= spans[i].start
	}
	if !valid {
		return nil, errBatteryHealthMalformed
	}
	return parts, nil
}

// event names the event of a part and the model it is about, empty for metadata of another form.
func (p reportPart) event() (event uint32, model string) {
	if len(p.metadata) != reportMetadataSize {
		return 0, ""
	}
	var haveEvent bool
	for rest := p.metadata; len(rest) > 0; {
		if len(rest) < 8 {
			return 0, ""
		}
		tag, size := binary.BigEndian.Uint32(rest), binary.BigEndian.Uint32(rest[4:])
		rest = rest[8:]
		switch {
		case tag == reportModelTag && size == uint32(len(reportEarbudModel)) && len(rest) >= int(size) && model == "":
			model = string(rest[:size])
		case tag == reportEventTag && size == 4 && len(rest) >= int(size) && !haveEvent:
			event, haveEvent = binary.BigEndian.Uint32(rest), true
		default:
			return 0, ""
		}
		rest = rest[size:]
	}
	if !haveEvent {
		return 0, ""
	}
	return event, model
}

// healthLayout is where a battery record has its values.
type healthLayout struct {
	charging, wireless, cycles, temperatures, capacity int // wireless is 0 where there is none
}

var (
	earbudHealthLayout = healthLayout{charging: 0x71, cycles: 0x85, temperatures: 0x87, capacity: 0x91}
	caseHealthLayout   = healthLayout{charging: 0x49, wireless: 0x51, cycles: 0x5d, temperatures: 0x5f, capacity: 0x69}
)

// batteryValues adds the battery values of a part to health.
func (p reportPart) batteryValues() (health BatteryHealth) {
	event, model := p.event()
	if model == reportCaseModel {
		if event == caseHealthEvent && len(p.payload) == caseHealthEventSize {
			health.Case = p.record(caseHealthLayout)
		}
		return health
	}
	if model != reportEarbudModel || len(p.payload) <= reportSideOffset {
		return health
	}
	var earbud *EarbudBatteryHealth
	switch {
	case (event == batteryCapacityEvent || event == batteryCapacityEventVariant) && len(p.payload) == batteryCapacityEventSize:
		if capacity := p.capacity(batteryCapacityOffset, 10); capacity != nil {
			earbud = &EarbudBatteryHealth{CapacityMah: capacity}
		}
	case event == batteryHealthEvent && len(p.payload) == batteryHealthEventSize:
		earbud = p.record(earbudHealthLayout)
	}
	switch p.payload[reportSideOffset] {
	case reportSideLeft:
		health.Left = earbud
	case reportSideRight:
		health.Right = earbud
	}
	return health
}

func (p reportPart) capacity(offset int, perMah float64) *float64 {
	raw := binary.LittleEndian.Uint16(p.payload[offset:])
	if raw == 0 || raw == math.MaxUint16 {
		return nil
	}
	value := float64(raw) / perMah
	return &value
}

// record decodes a battery record, nil when it holds nothing.
func (p reportPart) record(at healthLayout) *EarbudBatteryHealth {
	le := binary.LittleEndian
	seconds := func(offset int) *uint32 {
		value := le.Uint32(p.payload[offset:])
		if offset == 0 || value == math.MaxUint32 {
			return nil
		}
		return &value
	}
	health := EarbudBatteryHealth{
		CapacityMah:     p.capacity(at.capacity, 1),
		ChargingSeconds: seconds(at.charging),
		WirelessSeconds: seconds(at.wireless),
	}
	if cycles := le.Uint16(p.payload[at.cycles:]); cycles != math.MaxUint16 {
		health.ChargeCycles = &cycles
	}
	temperature := func(index int) int16 { return int16(le.Uint16(p.payload[at.temperatures+2*index:])) }
	recorded := Temperatures{Maximum: temperature(0), Average: temperature(1), Minimum: temperature(2)}
	if recorded.Minimum > math.MinInt16 && recorded.Minimum <= recorded.Average &&
		recorded.Average <= recorded.Maximum && recorded.Maximum < math.MaxInt16 {
		health.Temperatures = &recorded
	}
	if health == (EarbudBatteryHealth{}) {
		return nil
	}
	return &health
}

// decodeBatteryHealth collects the battery values of a report file. Later events win.
func decodeBatteryHealth(report collectedReport) (BatteryHealth, error) {
	parts, err := splitReport(report)
	if err != nil {
		return BatteryHealth{}, err
	}
	var out BatteryHealth
	for _, part := range parts {
		out = out.updatedBy(part.batteryValues())
	}
	if out.empty() {
		return BatteryHealth{}, ErrBatteryHealthNoValues
	}
	return out, nil
}
