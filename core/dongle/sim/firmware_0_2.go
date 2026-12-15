package sim

import (
	"encoding/binary"
	"slices"
)

// gameBuffer serves kind 29: [29] reads the saved Game Mode buffer, [29 ms] saves it while idle.
func (d *Device) gameBuffer(request []byte) ([]byte, byte) {
	if d.cfg.GameBuffer == 0 {
		return nil, 7 // Firmware older than 0.1.78.
	}
	if len(request) > 2 || (len(request) == 2 && !slices.Contains([]byte{15, 30, 60}, request[1])) {
		return nil, 1
	}
	if len(request) == 2 {
		if d.cfg.Flags&(4|16|64) != 0 {
			return nil, 2
		}
		if !d.cfg.GameBufferWriteLost {
			d.cfg.GameBuffer = request[1]
		}
	}
	return []byte{1, d.cfg.GameBuffer}, 0
}

// restartAudio serves kind 27. A start takes AudioRestartPhases one phase per request from then on
// and stays at the last one; without phases the firmware does not know the request.
func (d *Device) restartAudio(request []byte) ([]byte, byte) {
	if len(d.cfg.AudioRestartPhases) == 0 {
		return nil, 7
	}
	if len(request) != 6 || request[1] > 1 {
		return nil, 1
	}
	if request[1] == 1 {
		d.restartToken, d.restartStep = append([]byte(nil), request[2:]...), 0
	} else if !slices.Equal(d.restartToken, request[2:]) {
		return nil, 3
	}
	phase := d.cfg.AudioRestartPhases[min(d.restartStep, len(d.cfg.AudioRestartPhases)-1)]
	d.restartStep++
	return append([]byte{1, phase, 1, 0}, request[2:]...), 0
}

// simulatedControlSession is the AirPods control session BatteryReport names.
const simulatedControlSession = 0x1234

// BatteryReport builds a kind 28 reply from level and raw status pairs for left, right and case.
// Level 255 with status 255 is a battery the AirPods have not reported.
func BatteryReport(left, right, inCase [2]byte) Hex {
	le := binary.LittleEndian
	reply := le.AppendUint32([]byte{1, 44, 3, 0}, simulatedControlSession)
	for _, battery := range [][2]byte{left, right, inCase} {
		if battery == [2]byte{255, 255} {
			reply = append(reply, 255, 255, 0, 0, 255, 255, 255, 255, 0, 0, 0, 0)
			continue
		}
		reply = append(reply, battery[0], battery[1], 1, 0)
		reply = le.AppendUint32(reply, 1000) // age
		reply = le.AppendUint32(reply, 1)    // revision
	}
	return reply
}
