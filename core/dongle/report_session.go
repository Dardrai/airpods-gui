package dongle

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
)

// reportMessage is a message this client can send to the AirPods. The list is complete: it has no
// offer of a file, no file contents and no request to install one.
type reportMessage uint16

const (
	messageSync            reportMessage = 0x00
	messageAskProtocol     reportMessage = 0x01
	messageAskRange        reportMessage = 0x06
	messageReportProcessed reportMessage = 0x09
	messageAcceptReport    reportMessage = 0x0d
	messagePauseNoted      reportMessage = 0x0e
	messageWithdrawalNoted reportMessage = 0x10
	messageRouteAccepted   reportMessage = 0x18
	messageRouteEndNoted   reportMessage = 0x1a
	messageRelayed         reportMessage = 0x1b
	messageAskModel        reportMessage = 0xffff
)

// Messages the AirPods send.
const (
	receivedSync           = 0x00
	receivedProtocol       = 0x02
	receivedOffer          = 0x05
	receivedRange          = 0x07
	receivedPause          = 0x08
	receivedWithdrawal     = 0x0c
	receivedConfirmation   = 0x0f
	receivedRouteAnnounced = 0x17
	receivedRouteEnded     = 0x19
	receivedRelayed        = 0x1b
	receivedModel          = 0xffff
)

const (
	reportProtocolOffered = 7
	reportAnnouncedSize   = 30
	reportAnnounceKind    = 10
	reportMaxSize         = 256 * 1024
	reportMaxParts        = 256
	// reportRangeSize is small enough for the dongle's receive buffer.
	reportRangeSize = 448
	reportMaxPeers  = 3
	reportMaxResets = 3

	reportTaken    uint16 = 1
	reportRefused  uint16 = 2
	routeNoted     uint16 = 0
	routesAreFull  uint16 = 0x0b
	reportPaused   uint16 = 1
	reportContinue uint16 = 2

	reportCaseModel = "A3122"

	reportPollPause    = 60 * time.Millisecond
	reportQuestionWait = 2 * time.Second
	reportQuestions    = 3
	reportStallLimit   = 5 * time.Second
	// reportQuietWait ends a read that has values once nothing more arrived for this long.
	reportQuietWait = 4 * time.Second
	reportTimeLimit = 90 * time.Second
)

var (
	reportFramePrefix = []byte{4, 0, 4, 0, 0x4f, 0}
	modelQuestion     = []byte{0xbc, 9, 0x63, 0, 0x20, 0, 0, 0, 1}
	modelAnswer       = []byte{0xbc, 9, 0x63, 0, 0x21, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 5}
)

func validRoute(route uint16) bool { return route != 0 && route != math.MaxUint16 }

func isEarbudModel(model string) bool { return model == "A3063" || model == "A3064" }

// reportPeer is the primary earbud, at route 0, or the other earbud or the case behind it.
type reportPeer struct {
	route     uint16
	sequence  uint16
	syncs     int // sent and not answered
	synced    bool
	protocol  uint16
	supported bool
	model     string
	paused    bool
	ignored   bool // it stopped in the middle of a report
	report    *incomingReport
	asked     int
	askedAt   time.Time
}

// reportAnnouncement is what an earbud or the case says about the report it offers.
type reportAnnouncement struct {
	version     [4]uint32
	size, parts int
}

// collectedReport is a whole report file with its announcement.
type collectedReport struct {
	reportAnnouncement
	data []byte
}

// incomingReport is a report on its way. It is read section by section, as the AirPods expect.
type incomingReport struct {
	collectedReport
	id          uint16
	offer       []byte
	section     int
	offset, end int
	asked       int // size of the range asked for, 0 for none
	accepted    bool
	complete    bool
	result      uint16
	progress    time.Time
}

func parseReportOffer(body []byte) *incomingReport {
	be := binary.BigEndian
	if len(body) != reportAnnouncedSize || string(body[:4]) != diagnosticReportTag || be.Uint16(body[4:]) != reportAnnounceKind {
		return nil
	}
	report := &incomingReport{id: be.Uint16(body[6:]), offer: slices.Clone(body), end: reportFileHeaderSize}
	report.version = wordsAt(body, 8)
	size, parts := be.Uint32(body[24:]), int(be.Uint16(body[28:]))
	if !validRoute(report.id) || parts < 1 || parts > reportMaxParts || size > reportMaxSize ||
		int(size) < reportFileHeaderSize+reportFileDescriptorSize*parts {
		return nil
	}
	report.size, report.parts = int(size), parts
	report.data = make([]byte, size)
	return report
}

// take adds the bytes of a range and moves on to the next section, false when the file is wrong.
func (r *incomingReport) take(chunk []byte) bool {
	copy(r.data[r.offset:], chunk)
	r.offset += len(chunk)
	be, table := binary.BigEndian, reportFileHeaderSize+reportFileDescriptorSize*r.parts
	for r.offset == r.end && !r.complete {
		r.section++
		at := 0 // where the start and length of the section are, 0 for a descriptor
		part, piece := (r.section-2)/3, (r.section-2)%3
		descriptor := reportFileHeaderSize + reportFileDescriptorSize*part
		switch {
		case r.section == 1:
			if !r.headerValid() {
				return false
			}
			at = 28
		case part == r.parts:
			r.complete = true
			return true
		case piece == 0:
			r.offset, r.end = descriptor, descriptor+reportFileDescriptorSize
			continue
		case piece == 1:
			at = descriptor + 24
		default:
			at = descriptor + 32
		}
		start, length := uint64(be.Uint32(r.data[at:])), uint64(be.Uint32(r.data[at+4:]))
		if start+length > uint64(r.size) || (length != 0 && start < uint64(table)) {
			return false
		}
		r.offset, r.end = int(start), int(start+length)
	}
	return true
}

// reportSession talks to the AirPods over a channel until their reports are read.
type reportSession struct {
	started  time.Time
	channel  *reportChannel
	clock    Clock
	note     func(format string, args ...any)
	peers    []*reportPeer // the primary earbud first
	active   *reportPeer   // whose report is being read; one at a time fits the dongle's buffer
	progress time.Time
	resets   int
	probed   bool
	health   BatteryHealth
	taken    int
	problem  error
}

// readBatteryReports reads the reports of both earbuds and the case.
func (c *Client) readBatteryReports(status Status, offerWait time.Duration, note func(string, ...any)) (BatteryHealth, error) {
	channel, err := c.openReportChannel(status)
	if err != nil {
		note("channel not opened: %v", err)
		return BatteryHealth{}, err
	}
	defer channel.close()
	s := &reportSession{channel: channel, clock: c.clock, note: note}
	err = s.run(offerWait)
	for _, peer := range s.peers {
		waiting := "no report left"
		if peer.report != nil {
			waiting = fmt.Sprintf("report %d left, result %d", peer.report.id, peer.report.result)
		}
		note("%s: answered %v, protocol %d, usable %v, paused %v, %s", peer, peer.synced, peer.protocol, s.readable(peer), peer.paused, waiting)
	}
	note("ended after %v, %d reports read, error %v", c.clock.Now().Sub(s.started).Round(time.Millisecond), s.taken, err)
	// What was read is returned even if a later step failed: the AirPods no longer have it.
	if !s.health.empty() {
		return s.health, nil
	}
	switch {
	case err != nil:
		return BatteryHealth{}, err
	case s.problem != nil:
		return BatteryHealth{}, s.problem
	case s.taken > 0:
		return BatteryHealth{}, ErrBatteryHealthNoValues
	case !s.peers[0].supported || s.peers[0].model == "":
		return BatteryHealth{}, ErrBatteryHealthNoAnswer
	}
	return BatteryHealth{}, ErrBatteryHealthNotOffered
}

func (s *reportSession) run(offerWait time.Duration) error {
	start := s.clock.Now()
	s.progress, s.started = start, start
	if err := s.restart(); err != nil {
		return err
	}
	for {
		frame, err := s.channel.receive()
		if err != nil {
			return err
		}
		if frame != nil {
			if err := s.handle(frame); err != nil {
				return err
			}
		}
		if err := s.advance(); err != nil {
			return err
		}
		now := s.clock.Now()
		quiet := now.Sub(s.progress) >= reportQuietWait
		if now.Sub(start) >= reportTimeLimit || s.health.complete() && !s.pending() ||
			quiet && (!s.health.empty() || now.Sub(start) >= offerWait) {
			return nil
		}
		if frame == nil {
			if err := sleepContext(s.channel.client.ctx, s.clock, reportPollPause); err != nil {
				return err
			}
		}
	}
}

// pending is whether a report is on its way or its confirmation has not been answered.
func (s *reportSession) pending() bool {
	return slices.ContainsFunc(s.peers, func(peer *reportPeer) bool { return peer.report != nil && !peer.ignored })
}

// restart begins again with the primary earbud alone.
func (s *reportSession) restart() error {
	s.peers, s.active, s.probed = nil, nil, false
	return s.start(0)
}

func (s *reportSession) start(route uint16) error {
	peer := &reportPeer{route: route}
	s.peers = append(s.peers, peer)
	return s.ask(peer)
}

func (s *reportSession) peer(route uint16) *reportPeer {
	for _, peer := range s.peers {
		if peer.route == route {
			return peer
		}
	}
	return nil
}

func (s *reportSession) drop(peer *reportPeer) {
	s.peers = slices.DeleteFunc(s.peers, func(other *reportPeer) bool { return other == peer })
	if s.active == peer {
		s.active = nil
	}
}

func words(values ...uint16) (out []byte) {
	for _, value := range values {
		out = binary.BigEndian.AppendUint16(out, value)
	}
	return out
}

func (p *reportPeer) message(kind reportMessage, body []byte) []byte {
	p.sequence = p.sequence%math.MaxUint16 + 1
	return append(words(uint16(kind), uint16(len(body)), p.sequence), body...)
}

func (s *reportSession) send(peer *reportPeer, kind reportMessage, body []byte) error {
	message := peer.message(kind, body)
	if peer.route != 0 {
		message = s.peers[0].message(messageRelayed, append(words(peer.route), message...))
	}
	if kind != messageAskRange {
		s.note("to %s: %s%s", peer, messageName(uint16(kind)), messageDetail(uint16(kind), body))
	}
	frame := binary.LittleEndian.AppendUint16(slices.Clone(reportFramePrefix), uint16(len(message)))
	return s.channel.send(append(frame, message...))
}

// ask sends the next question a peer has not answered.
func (s *reportSession) ask(peer *reportPeer) error {
	peer.asked++
	peer.askedAt = s.clock.Now()
	switch {
	case !peer.synced:
		peer.syncs++
		return s.send(peer, messageSync, nil)
	case peer.protocol == 0:
		return s.send(peer, messageAskProtocol, words(reportProtocolOffered))
	case peer.model == "":
		return s.send(peer, messageAskModel, modelQuestion)
	}
	return nil
}

// askNext goes on after an answer.
func (s *reportSession) askNext(peer *reportPeer) error {
	peer.asked = 0
	s.progress = s.clock.Now()
	return s.ask(peer)
}

func splitMessage(data []byte) (kind uint16, body []byte, ok bool) {
	if len(data) < 6 || int(binary.BigEndian.Uint16(data[2:])) != len(data)-6 {
		return 0, nil, false
	}
	return binary.BigEndian.Uint16(data), data[6:], true
}

func (s *reportSession) handle(frame []byte) error {
	if len(frame) < 8 || !bytes.HasPrefix(frame, reportFramePrefix) || int(binary.LittleEndian.Uint16(frame[6:])) != len(frame)-8 {
		return nil
	}
	kind, body, ok := splitMessage(frame[8:])
	if !ok {
		return nil
	}
	peer := s.peers[0]
	if kind != receivedRange && kind != receivedRelayed {
		s.note("from %s: %s%s", peer, messageName(kind), messageDetail(kind, body))
	}
	switch kind {
	case receivedRouteAnnounced, receivedRouteEnded:
		if len(body) != 2 || !validRoute(binary.BigEndian.Uint16(body)) {
			return nil
		}
		return s.handleRoute(binary.BigEndian.Uint16(body), kind == receivedRouteEnded)
	case receivedRelayed:
		if len(body) < 2 || !validRoute(binary.BigEndian.Uint16(body)) {
			return nil
		}
		route := binary.BigEndian.Uint16(body)
		peer = s.peer(route)
		if kind, body, ok = splitMessage(body[2:]); !ok || peer == nil {
			s.note("from route %d: ignored, known %v, valid %v", route, peer != nil, ok)
			return nil
		}
		if kind != receivedRange {
			s.note("from %s: %s%s", peer, messageName(kind), messageDetail(kind, body))
		}
	}
	return s.handleMessage(peer, kind, body)
}

func (s *reportSession) handleRoute(route uint16, ended bool) error {
	root, known := s.peers[0], s.peer(route)
	if ended {
		if known != nil {
			s.drop(known)
		}
		return s.send(root, messageRouteEndNoted, words(routeNoted, route))
	}
	if known != nil {
		return s.send(root, messageRouteAccepted, words(routeNoted, route))
	}
	if len(s.peers) >= reportMaxPeers {
		// A route from earlier that never answered makes room for a live one.
		silent := slices.IndexFunc(s.peers, func(peer *reportPeer) bool { return peer.route != 0 && !peer.synced })
		if silent < 0 {
			return s.send(root, messageRouteAccepted, words(routesAreFull, route))
		}
		s.drop(s.peers[silent])
	}
	s.progress = s.clock.Now()
	if err := s.send(root, messageRouteAccepted, words(routeNoted, route)); err != nil {
		return err
	}
	return s.start(route)
}

func (s *reportSession) handleMessage(peer *reportPeer, kind uint16, body []byte) error {
	be, report := binary.BigEndian, peer.report
	switch kind {
	case receivedSync:
		return s.handleSync(peer, body)
	case receivedProtocol:
		if !peer.synced || peer.protocol != 0 || (len(body) != 4 && len(body) != 6) || be.Uint16(body) != 0 || be.Uint16(body[2:]) == 0 {
			return nil
		}
		peer.protocol = be.Uint16(body[2:])
		peer.supported = peer.protocol == 5 && len(body) == 4 || peer.protocol == 6 && (len(body) == 4 || be.Uint16(body[4:]) == 0)
		return s.askNext(peer)
	case receivedModel:
		if peer.protocol == 0 || peer.model != "" || len(body) != len(modelAnswer)+5 || !bytes.HasPrefix(body, modelAnswer) {
			return nil
		}
		peer.model = string(body[len(modelAnswer):])
		s.progress = s.clock.Now()
	case receivedOffer:
		return s.handleOffer(peer, body)
	case receivedRange:
		return s.handleRange(peer, body)
	case receivedPause:
		if len(body) != 2 || (be.Uint16(body) != reportPaused && be.Uint16(body) != reportContinue) {
			return nil
		}
		peer.paused = be.Uint16(body) == reportPaused
		if report != nil {
			report.progress, report.asked = s.clock.Now(), 0
		}
		return s.send(peer, messagePauseNoted, body)
	case receivedWithdrawal:
		if report == nil || len(body) != 2 || be.Uint16(body) != report.id {
			return nil
		}
		peer.report = nil
		if s.active == peer {
			s.active = nil
		}
		if report.accepted {
			return s.send(peer, messageWithdrawalNoted, words(report.id))
		}
	case receivedConfirmation:
		if report != nil && report.result != 0 && bytes.Equal(body, words(report.id, report.result)) {
			peer.report = nil
			s.progress = s.clock.Now()
		}
	}
	return nil
}

func (s *reportSession) handleSync(peer *reportPeer, body []byte) error {
	if len(body) != 0 {
		return nil
	}
	if !peer.synced || (peer.syncs > 0 && peer.protocol == 0) {
		first := !peer.synced
		peer.syncs, peer.synced = max(0, peer.syncs-1), true
		if first {
			return s.askNext(peer)
		}
		return nil
	}
	// The other side began again.
	if s.resets++; s.resets > reportMaxResets {
		return errBatteryHealthStalled
	}
	if peer.route == 0 {
		return s.restart()
	}
	s.drop(peer)
	return s.start(peer.route)
}

func (s *reportSession) handleOffer(peer *reportPeer, body []byte) error {
	if old := peer.report; old != nil {
		if bytes.Equal(old.offer, body) {
			// Its answer got lost.
			if !old.accepted {
				return nil
			}
			if err := s.send(peer, messageAcceptReport, body); err != nil || old.result == 0 {
				return err
			}
			return s.send(peer, messageReportProcessed, words(old.id, old.result))
		}
		if old.result == 0 {
			return nil
		}
	}
	if report := parseReportOffer(body); report != nil {
		peer.report = report
		s.progress = s.clock.Now()
	} else {
		s.note("%s: offer not usable", peer)
	}
	return nil
}

func (s *reportSession) handleRange(peer *reportPeer, body []byte) error {
	be, report := binary.BigEndian, peer.report
	if report == nil || report.asked == 0 || len(body) < 12 || be.Uint16(body[2:]) != report.id ||
		be.Uint32(body[4:]) != uint32(report.offset) || int(be.Uint16(body[8:])) != report.asked {
		return nil
	}
	count, asked := int(be.Uint16(body[10:])), report.asked
	report.asked = 0
	report.progress = s.clock.Now()
	s.progress = report.progress
	valid := be.Uint16(body) == 0 && count >= 1 && count <= asked && count == len(body)-12 && report.take(body[12:])
	if valid && !report.complete {
		return nil
	}
	s.active = nil
	if valid {
		valid = s.keep(peer, report.collectedReport)
	}
	report.result = reportTaken
	if !valid {
		report.result = reportRefused
		s.problem = errBatteryHealthMalformed
	}
	s.note("%s: report %d of %d bytes read, result %d", peer, report.id, report.size, report.result)
	report.data = nil
	// The AirPods hold back the next report until this one is confirmed.
	return s.send(peer, messageReportProcessed, words(report.id, report.result))
}

// keep takes the battery values of a report, false when its form is wrong.
func (s *reportSession) keep(peer *reportPeer, report collectedReport) bool {
	parts, err := splitReport(report)
	if err != nil {
		return false
	}
	for _, part := range parts {
		event, model := part.event()
		found := "no battery values"
		if values := part.batteryValues(); !values.empty() {
			found = values.summary()
		}
		s.note("%s: event %#x of model %q, %d bytes, version %v: %s", peer, event, model, len(part.payload), report.version, found)
	}
	s.taken++
	health, err := decodeBatteryHealth(report)
	if err == nil {
		s.health = s.health.updatedBy(health)
	}
	return err == nil || errors.Is(err, ErrBatteryHealthNoValues)
}

// readable is whether the reports of a peer are for us.
func (s *reportSession) readable(peer *reportPeer) bool {
	root := s.peers[0]
	return root.supported && isEarbudModel(root.model) && peer.supported && !peer.ignored &&
		(isEarbudModel(peer.model) || (peer.route != 0 && peer.model == reportCaseModel))
}

// advance does what is due without a message: repeated questions, routes from earlier, and the
// next range or report.
func (s *reportSession) advance() error {
	now, root := s.clock.Now(), s.peers[0]
	for _, peer := range slices.Clone(s.peers) {
		if (!peer.synced || peer.protocol == 0 || peer.model == "") && peer.asked < reportQuestions && now.Sub(peer.askedAt) >= reportQuestionWait {
			if err := s.ask(peer); err != nil {
				return err
			}
		}
	}
	if !s.probed && s.readable(root) {
		s.probed = true
		routes, err := s.channel.routes()
		if err != nil {
			return err
		}
		s.note("routes the dongle remembers: %v", routes)
		for _, route := range routes {
			if s.peer(route) == nil && len(s.peers) < reportMaxPeers {
				if err := s.start(route); err != nil {
					return err
				}
			}
		}
	}
	if s.active == nil {
		next := slices.IndexFunc(s.peers, func(peer *reportPeer) bool {
			return peer.report != nil && !peer.report.accepted && !peer.paused && s.readable(peer)
		})
		if next < 0 {
			return nil
		}
		s.active = s.peers[next]
		report := s.active.report
		report.accepted, report.progress = true, now
		if err := s.send(s.active, messageAcceptReport, report.offer); err != nil {
			return err
		}
	}
	report := s.active.report
	if now.Sub(report.progress) > reportStallLimit {
		s.note("%s: no more data of report %d after %d of %d bytes", s.active, report.id, report.offset, report.size)
		s.active.ignored, s.active, s.problem = true, nil, errBatteryHealthStalled
		return nil
	}
	if report.asked != 0 || s.active.paused {
		return nil
	}
	report.asked = min(report.end-report.offset, reportRangeSize)
	body := binary.BigEndian.AppendUint32(words(report.id), uint32(report.offset))
	return s.send(s.active, messageAskRange, append(body, words(uint16(report.asked))...))
}

// String names a peer for the log.
func (p *reportPeer) String() string {
	name := p.model
	if name == "" {
		name = "unknown model"
	}
	if p.route == 0 {
		return "primary (" + name + ")"
	}
	return fmt.Sprintf("route %d (%s)", p.route, name)
}

var messageNames = map[uint16]string{
	0x00: "sync", 0x01: "which protocol?", 0x02: "protocol", 0x05: "report offered", 0x06: "range?", 0x07: "range",
	0x08: "pause or continue", 0x09: "report processed", 0x0c: "report withdrawn", 0x0d: "report accepted",
	0x0e: "pause noted", 0x0f: "processing confirmed", 0x10: "withdrawal noted", 0x17: "route announced",
	0x18: "route accepted", 0x19: "route ended", 0x1a: "route end noted", 0x1c: "relay answer", 0xffff: "model",
}

func messageName(kind uint16) string {
	if name, ok := messageNames[kind]; ok {
		return name
	}
	return fmt.Sprintf("message %#x", kind)
}

// messageDetail is what a message says that helps to follow a read. No message has an address or a
// serial number in it.
func messageDetail(kind uint16, body []byte) string {
	be := binary.BigEndian
	switch {
	case (kind == receivedOffer || kind == uint16(messageAcceptReport)) && len(body) == reportAnnouncedSize:
		return fmt.Sprintf(" %q id %d, %d bytes, %d parts", body[:4], be.Uint16(body[6:]), be.Uint32(body[24:]), be.Uint16(body[28:]))
	case kind == receivedModel && bytes.HasPrefix(body, modelAnswer):
		return fmt.Sprintf(" %q", body[len(modelAnswer):])
	case len(body) == 0 || kind == receivedModel:
		return ""
	case len(body) <= 6:
		return fmt.Sprintf(" %x", body)
	}
	return fmt.Sprintf(", %d bytes", len(body))
}
