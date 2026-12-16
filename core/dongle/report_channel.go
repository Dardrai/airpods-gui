package dongle

import (
	"encoding/binary"
	"errors"
	"slices"
	"time"
)

// kindReportChannel is the typed request kind that carries the AirPods' file transfer messages
// (firmware 0.1.79 for the routes of the other earbud and the case). The same messages can update
// AirPods firmware. This client must never do that: reportMessage lists all it can send.
const kindReportChannel = 26

// Operations of kind 26.
const (
	reportChannelOpen        byte = 1
	reportChannelStatus      byte = 2
	reportChannelSend        byte = 3
	reportChannelRead        byte = 4
	reportChannelAcknowledge byte = 5
	reportChannelClose       byte = 6
	reportChannelRoutes      byte = 8
)

const (
	reportChannelVersion    byte = 1
	reportChannelOpenedSize      = 10
	reportChannelStatusSize      = 18
	reportChannelRoutesSize      = 5
	// reportChannelSendPage is what fits one request after the 14 bytes before it.
	reportChannelSendPage  = maxFragment - 14
	reportChannelSendLimit = 5 * time.Second
	reportChannelPause     = 20 * time.Millisecond
	// reportChannelLongestFrame is the acceptance of a report through the primary earbud.
	reportChannelLongestFrame = 52
)

var errReportChannel = errors.New("The dongle's channel to the AirPods gave an unexpected answer")

// reportChannel is one open channel. The dongle closes it five seconds after the last request, and
// when audio starts.
type reportChannel struct {
	client     *Client
	generation uint32
	token      []byte
	sent       uint32 // number of the last frame that went out
	received   uint32 // number of the last frame taken
}

func (c *Client) openReportChannel(status Status) (*reportChannel, error) {
	generation := status.Generation
	request := append([]byte{kindReportChannel, reportChannelOpen, reportChannelVersion}, status.Peer[:]...)
	opened, err := c.TypedRequest(binary.LittleEndian.AppendUint32(request, generation), &generation)
	if err != nil {
		return nil, err
	}
	if len(opened) != reportChannelOpenedSize || opened[0] != reportChannelVersion || binary.LittleEndian.Uint32(opened[1:]) == 0 {
		return nil, errReportChannel
	}
	channel := &reportChannel{client: c, generation: generation, token: slices.Clone(opened[1:5])}
	if binary.LittleEndian.Uint16(opened[5:]) < reportChannelLongestFrame {
		channel.close()
		return nil, errReportChannel
	}
	return channel, nil
}

func (ch *reportChannel) request(operation byte, body ...byte) ([]byte, error) {
	return ch.client.TypedRequest(slices.Concat([]byte{kindReportChannel, operation}, ch.token, body), &ch.generation)
}

// close needs no answer: the dongle also closes the channel by itself.
func (ch *reportChannel) close() { _, _ = ch.request(reportChannelClose) }

type reportChannelState struct {
	sent, next uint32
	nextSize   int
}

func (ch *reportChannel) state() (reportChannelState, error) {
	reply, err := ch.request(reportChannelStatus)
	if err != nil {
		return reportChannelState{}, err
	}
	if len(reply) != reportChannelStatusSize || reply[0] != reportChannelVersion {
		return reportChannelState{}, errReportChannel
	}
	le := binary.LittleEndian
	state := reportChannelState{sent: le.Uint32(reply[1:]), next: le.Uint32(reply[11:]), nextSize: int(le.Uint16(reply[15:]))}
	if (state.next == 0) != (state.nextSize == 0) || (state.next != 0 && state.next != ch.received+1) {
		return reportChannelState{}, errReportChannel
	}
	return state, nil
}

// send hands over one frame and waits until it went out.
func (ch *reportChannel) send(frame []byte) error {
	le, number := binary.LittleEndian, ch.sent+1
	for offset := 0; offset < len(frame); offset += reportChannelSendPage {
		body := le.AppendUint32(nil, number)
		body = le.AppendUint16(le.AppendUint16(body, uint16(len(frame))), uint16(offset))
		body = append(body, frame[offset:min(len(frame), offset+reportChannelSendPage)]...)
		if _, err := ch.request(reportChannelSend, body...); err != nil {
			return err
		}
	}
	start := ch.client.clock.Now()
	for {
		state, err := ch.state()
		if err != nil {
			return err
		}
		if state.sent == number {
			ch.sent = number
			return nil
		}
		if ch.client.clock.Now().Sub(start) > reportChannelSendLimit {
			return errBatteryHealthStalled
		}
		if err := sleepContext(ch.client.ctx, ch.client.clock, reportChannelPause); err != nil {
			return err
		}
	}
}

// receive returns the next frame, nil when none is there.
func (ch *reportChannel) receive() ([]byte, error) {
	state, err := ch.state()
	if err != nil || state.next == 0 {
		return nil, err
	}
	number := binary.LittleEndian.AppendUint32(nil, state.next)
	var frame []byte
	for len(frame) < state.nextSize {
		page, err := ch.request(reportChannelRead, binary.LittleEndian.AppendUint16(slices.Clone(number), uint16(len(frame)))...)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 || len(page) > state.nextSize-len(frame) {
			return nil, errReportChannel
		}
		frame = append(frame, page...)
	}
	if _, err := ch.request(reportChannelAcknowledge, number...); err != nil {
		return nil, err
	}
	ch.received = state.next
	return frame, nil
}

// routes are the relays to the other earbud and the case that the AirPods announced earlier in
// this connection. They may do so only once.
func (ch *reportChannel) routes() ([]uint16, error) {
	reply, err := ch.request(reportChannelRoutes)
	if err != nil {
		return nil, err
	}
	if len(reply) != reportChannelRoutesSize || reply[0] != reportChannelVersion {
		return nil, errReportChannel
	}
	var routes []uint16
	for _, route := range []uint16{binary.LittleEndian.Uint16(reply[1:]), binary.LittleEndian.Uint16(reply[3:])} {
		if validRoute(route) && !slices.Contains(routes, route) {
			routes = append(routes, route)
		}
	}
	return routes, nil
}
