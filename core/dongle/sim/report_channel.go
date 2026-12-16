package sim

import (
	"encoding/binary"
	"slices"
)

// The channel of kind 26 to the AirPods, with the limits of the dongle's receive buffer.
const (
	channelBufferSize  = 1024
	channelBufferDepth = 8
	channelRelayedSize = 206
)

var channelToken = []byte{0x51, 0x52, 0x53, 0x54}

// ReportMessage is a message that went to the AirPods over the channel. Route 0 is the primary
// earbud.
type ReportMessage struct {
	Route, Kind uint16
	Body        []byte
}

// reportSource is an earbud or the case with the reports it has waiting, first one first.
type reportSource struct {
	route    uint16
	model    string
	reports  []Hex
	sequence uint16
}

type reportChannel struct {
	open      bool
	sources   []*reportSource
	announced bool // the routes, which happens once in a connection
	partial   []byte
	sent      uint32
	taken     uint32
	queue     [][]byte
	messages  []ReportMessage
}

// ReportMessages returns every message sent to the AirPods over the channel, in order.
func (d *Device) ReportMessages() []ReportMessage {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.channel.messages)
}

func (d *Device) reportChannel(request []byte) ([]byte, byte) {
	le, ch := binary.LittleEndian, &d.channel
	if len(d.cfg.DiagnosticReport) == 0 {
		return nil, 7
	}
	if d.cfg.Flags&(4|16|64) != 0 {
		ch.open = false
		return nil, 2
	}
	if len(request) < 6 {
		return nil, 1
	}
	if request[1] == 1 {
		if len(request) != 13 || request[2] != 1 {
			return nil, 1
		}
		if ch.sources == nil {
			ch.sources = []*reportSource{{model: "A3064", reports: append([]Hex{d.cfg.DiagnosticReport}, d.cfg.DiagnosticReportsNext...)}}
			if d.cfg.DiagnosticReportWithheld {
				ch.sources[0].reports = nil
			}
			if d.cfg.DiagnosticReportsOther != nil {
				ch.sources = append(ch.sources, &reportSource{route: 5, model: "A3063", reports: d.cfg.DiagnosticReportsOther})
			}
			if d.cfg.DiagnosticReportsCase != nil {
				ch.sources = append(ch.sources, &reportSource{route: 9, model: "A3122", reports: d.cfg.DiagnosticReportsCase})
			}
		}
		ch.open, ch.partial, ch.queue, ch.sent, ch.taken = true, nil, nil, 0, 0
		return append(append([]byte{1}, channelToken...), 0xe8, 3, 0, 4, channelBufferDepth), 0
	}
	if !ch.open || !slices.Equal(request[2:6], channelToken) {
		return nil, 3
	}
	body := request[6:]
	switch {
	case request[1] == 2 && len(body) == 0:
		out := append([]byte{1}, make([]byte, 17)...)
		le.PutUint32(out[1:], ch.sent)
		if len(ch.queue) > 0 {
			le.PutUint32(out[11:], ch.taken+1)
			le.PutUint16(out[15:], uint16(len(ch.queue[0])))
			out[17] = byte(len(ch.queue))
		}
		return out, 0
	case request[1] == 3 && len(body) > 8:
		if le.Uint32(body) != ch.sent+1 || int(le.Uint16(body[6:])) != len(ch.partial) {
			return nil, 3
		}
		ch.partial = append(ch.partial, body[8:]...)
		if total := int(le.Uint16(body[4:])); len(ch.partial) > total {
			return nil, 1
		} else if len(ch.partial) == total {
			frame := ch.partial
			ch.partial = nil
			ch.sent++
			if !d.channelFrame(frame) {
				ch.open = false
				return nil, 1
			}
		}
		return nil, 0
	case request[1] == 4 && len(body) == 6:
		if len(ch.queue) == 0 || le.Uint32(body) != ch.taken+1 {
			return nil, 3
		}
		rest := ch.queue[0][le.Uint16(body[4:]):]
		return slices.Clone(rest[:min(len(rest), 452)]), 0
	case request[1] == 5 && len(body) == 4:
		if len(ch.queue) == 0 || le.Uint32(body) != ch.taken+1 {
			return nil, 3
		}
		ch.queue = ch.queue[1:]
		ch.taken++
		return nil, 0
	case request[1] == 6 && len(body) == 0:
		ch.open = false
		return nil, 0
	case request[1] == 8 && len(body) == 0:
		out := []byte{1, 0, 0, 0, 0}
		if ch.announced {
			for i, source := range ch.sources[1:] {
				le.PutUint16(out[1+2*i:], source.route)
			}
		}
		return out, 0
	}
	return nil, 1
}

// channelFrame takes a frame for the AirPods, false when the dongle would refuse it.
func (d *Device) channelFrame(frame []byte) bool {
	be, ch := binary.BigEndian, &d.channel
	if len(frame) < 14 || !slices.Equal(frame[:6], []byte{4, 0, 4, 0, 0x4f, 0}) ||
		int(binary.LittleEndian.Uint16(frame[6:])) != len(frame)-8 || int(be.Uint16(frame[10:])) != len(frame)-14 {
		return false
	}
	source, message := ch.sources[0], frame[8:]
	if be.Uint16(message) == 0x1b {
		if len(message) < 14 || int(be.Uint16(message[10:])) != len(message)-14 {
			return false
		}
		route := be.Uint16(message[6:])
		message = message[8:]
		index := slices.IndexFunc(ch.sources, func(s *reportSource) bool { return s.route == route && route != 0 })
		if index < 0 {
			return true
		}
		source = ch.sources[index]
	}
	kind, body := be.Uint16(message), slices.Clone(message[6:])
	ch.messages = append(ch.messages, ReportMessage{source.route, kind, body})
	if d.cfg.DiagnosticReportUnanswered {
		return true
	}
	offer := func() {
		if len(source.reports) == 0 {
			return
		}
		file := source.reports[0]
		out := append([]byte("MTIC"), 0, 10)
		out = be.AppendUint16(out, uint16(7+len(source.reports)))
		out = append(append(out, file[12:28]...), file[8:12]...)
		d.channelReply(source, 5, be.AppendUint16(out, uint16(be.Uint32(file[40:])/reportDescriptorSize)))
	}
	switch kind {
	case 0:
		d.channelReply(source, 0, nil)
		offer()
	case 1:
		d.channelReply(source, 2, []byte{0, 0, 0, 6, 0, 0})
		if source.route == 0 && !ch.announced {
			ch.announced = true
			for _, other := range ch.sources[1:] {
				d.channelReply(source, 0x17, be.AppendUint16(nil, other.route))
			}
		}
	case 0xffff:
		d.channelReply(source, 0xffff, append([]byte{0xbc, 9, 0x63, 0, 0x21, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 5}, source.model...))
	case 6:
		file, at, size := source.reports[0], int(be.Uint32(body[2:])), int(be.Uint16(body[6:]))
		if source.route != 0 {
			size = min(size, channelRelayedSize)
		}
		chunk := file[min(at, len(file)):min(at+size, len(file))]
		out := append([]byte{0, 0}, body...)
		d.channelReply(source, 7, append(be.AppendUint16(out, uint16(len(chunk))), chunk...))
	case 9:
		source.reports = source.reports[1:]
		d.channelReply(source, 0x0f, body)
		offer()
	}
	return true
}

// channelReply queues a message from the AirPods. One that does not fit closes the channel.
func (d *Device) channelReply(source *reportSource, kind uint16, body []byte) {
	be, ch := binary.BigEndian, &d.channel
	message := func(from *reportSource, kind uint16, body []byte) []byte {
		from.sequence++
		out := be.AppendUint16(be.AppendUint16(be.AppendUint16(nil, kind), uint16(len(body))), from.sequence)
		return append(out, body...)
	}
	out := message(source, kind, body)
	if source.route != 0 {
		out = message(ch.sources[0], 0x1b, append(be.AppendUint16(nil, source.route), out...))
	}
	frame := append([]byte{4, 0, 4, 0, 0x4f, 0, byte(len(out)), byte(len(out) >> 8)}, out...)
	used := len(frame)
	for _, waiting := range ch.queue {
		used += len(waiting)
	}
	if used > channelBufferSize || len(ch.queue) == channelBufferDepth {
		ch.open = false
		return
	}
	ch.queue = append(ch.queue, frame)
}
