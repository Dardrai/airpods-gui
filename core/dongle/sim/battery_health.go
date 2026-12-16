package sim

import (
	"encoding/binary"
	"slices"
)

const (
	reportHeaderSize     = 44
	reportDescriptorSize = 40
)

// ReportEvent is one event of a diagnostic report.
type ReportEvent struct {
	Event   uint32
	Payload []byte
	Model   string // A3064 when empty
}

// CapacityEvent is a battery capacity in 0.1 mAh. Side is 1 for right and 2 for left.
func CapacityEvent(side byte, tenthsMah uint16) ReportEvent {
	payload := make([]byte, 213)
	payload[0x35] = side
	binary.LittleEndian.PutUint16(payload[0x8d:], tenthsMah)
	return ReportEvent{Event: 0x80000, Payload: payload}
}

// HealthEvent is the battery record of one earbud, with temperatures as minimum, average and
// maximum.
func HealthEvent(side byte, cycles uint16, temperatures [3]int16, capacityMah uint16, chargingSeconds uint32) ReportEvent {
	le, payload := binary.LittleEndian, make([]byte, 1015)
	payload[0x35] = side
	le.PutUint32(payload[0x71:], chargingSeconds)
	le.PutUint16(payload[0x85:], cycles)
	le.PutUint16(payload[0x87:], uint16(temperatures[2]))
	le.PutUint16(payload[0x89:], uint16(temperatures[1]))
	le.PutUint16(payload[0x8b:], uint16(temperatures[0]))
	le.PutUint16(payload[0x91:], capacityMah)
	return ReportEvent{Event: 0x90000, Payload: payload}
}

// CaseHealthEvent is the battery record of the case.
func CaseHealthEvent(cycles uint16, temperatures [3]int16, chargingSeconds, wirelessSeconds uint32) ReportEvent {
	le, payload := binary.LittleEndian, make([]byte, 962)
	le.PutUint32(payload[0x49:], chargingSeconds)
	le.PutUint32(payload[0x51:], wirelessSeconds)
	le.PutUint16(payload[0x5d:], cycles)
	le.PutUint16(payload[0x5f:], uint16(temperatures[2]))
	le.PutUint16(payload[0x61:], uint16(temperatures[1]))
	le.PutUint16(payload[0x63:], uint16(temperatures[0]))
	return ReportEvent{Event: 0x80001, Payload: payload, Model: "A3122"}
}

// DiagnosticReport builds a report file of AirPods firmware 9B47.
func DiagnosticReport(events ...ReportEvent) Hex {
	be := binary.BigEndian
	var table, body []byte
	bodyStart := reportHeaderSize + reportDescriptorSize*len(events)
	for _, event := range events {
		metadata := be.AppendUint32(be.AppendUint32(nil, 0x20158200), 5)
		model := event.Model
		if model == "" {
			model = "A3064"
		}
		metadata = append(metadata, model...)
		metadata = be.AppendUint32(be.AppendUint32(be.AppendUint32(metadata, 0x20158201), 4), event.Event)
		table = append(be.AppendUint32(table, reportDescriptorSize), "MTIC"...)
		at := bodyStart + len(body)
		for _, word := range []int{0, 0, 0, 0, at, len(metadata), at + len(metadata), len(event.Payload)} {
			table = be.AppendUint32(table, uint32(word))
		}
		body = slices.Concat(body, metadata, event.Payload)
	}
	var file []byte
	for _, word := range []int{2, reportHeaderSize, bodyStart + len(body), 9, 1, 47, 0, 0, 0, reportHeaderSize, len(table)} {
		file = be.AppendUint32(file, uint32(word))
	}
	return slices.Concat(file, table, body)
}
