package dongle

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"time"
)

const (
	// kindRestartAudio is the typed request kind that restarts the AAC-ELD stream (firmware 0.1.77).
	kindRestartAudio = 27
	// kindGameBuffer is the typed request kind of the saved Game Mode buffer (firmware 0.1.78).
	kindGameBuffer = 29
)

// GameBufferDefaultMs is the Game Mode receiver buffer of a dongle that never saved another one.
const GameBufferDefaultMs byte = 60

// GameBufferChoices are the Game Mode receiver buffers the dongle can save, in milliseconds.
func GameBufferChoices() []byte { return []byte{15, 30, GameBufferDefaultMs} }

const gameBufferUnavailableText = "Game Mode buffer unavailable: the dongle firmware is older than 0.1.78, or its saved configuration is unreadable"

const gameBufferBusyText = "The dongle saves the Game Mode buffer only while idle: pause playback and stop microphone use, then wait for it to settle. " +
	"If it stays busy, close the player or stop spatial audio; some players keep sending silence while paused"

// DecodeGameBuffer validates a kind 29 reply.
func DecodeGameBuffer(reply []byte) (byte, error) {
	if len(reply) != 2 || reply[0] != 1 || !slices.Contains(GameBufferChoices(), reply[1]) {
		return 0, errors.New("Unsupported dongle Game Mode buffer response.")
	}
	return reply[1], nil
}

// GameBuffer reads the saved Game Mode receiver buffer in milliseconds (kind 29). It is how much
// audio the AirPods are asked to hold in Game Mode, not a measured delay. Unsupported means
// firmware older than 0.1.78, or a saved value the dongle cannot read.
func (c *Client) GameBuffer() (byte, error) {
	reply, err := c.TypedRequest([]byte{kindGameBuffer}, nil)
	var unsupported *Unsupported
	if errors.As(err, &unsupported) {
		return 0, &Unsupported{Message: gameBufferUnavailableText}
	}
	if err != nil {
		return 0, err
	}
	return DecodeGameBuffer(reply)
}

// SetGameBuffer saves a Game Mode receiver buffer once and reads it back. It reads first, so
// firmware without the request receives no write, and sends nothing when the value is already
// saved, returning changed false. The dongle saves only while idle (code 2 busy otherwise). An
// Unconfirmed save may have happened: never retry it automatically.
func (c *Client) SetGameBuffer(milliseconds byte) (changed bool, err error) {
	if !slices.Contains(GameBufferChoices(), milliseconds) {
		return false, NotSent(errors.New("Invalid Game Mode buffer."))
	}
	current, err := c.GameBuffer()
	if err != nil || current == milliseconds {
		return false, err
	}
	reply, err := c.TypedRequest([]byte{kindGameBuffer, milliseconds}, nil)
	if err != nil {
		var rejected *RequestRejected
		var unsupported *Unsupported
		switch {
		case errors.Is(err, ErrNotSent):
			return false, err
		case errors.As(err, &unsupported):
			return false, &Unsupported{Message: gameBufferUnavailableText + "; nothing was saved"}
		case errors.As(err, &rejected) && rejected.Code == 2:
			return false, &rewordedError{gameBufferBusyText, err}
		case errors.As(err, &rejected) && (rejected.Code == 1 || rejected.Code == 3 || rejected.Code == 4):
			return false, err
		}
		return false, gameBufferUnconfirmed(err)
	}
	saved, err := DecodeGameBuffer(reply)
	if err == nil && saved == milliseconds {
		saved, err = c.GameBuffer()
	}
	if err == nil && saved != milliseconds {
		err = fmt.Errorf("the dongle reports %d ms", saved)
	}
	if err != nil {
		return false, gameBufferUnconfirmed(err)
	}
	return true, nil
}

func gameBufferUnconfirmed(err error) error {
	return &Unconfirmed{
		Message: fmt.Sprintf("Game Mode buffer: not confirmed: %v. It may have been saved; read it again before retrying.", err),
		Err:     err,
	}
}

// Audio restart phases, byte 1 of the kind 27 reply.
const (
	restartPhaseWaitingSuspend byte = 1
	restartPhaseSubmitted      byte = 4
	restartPhaseCancelled      byte = 5
	restartPhaseUnconfirmed    byte = 6
)

const (
	restartActionQuery byte = 0
	restartActionStart byte = 1

	restartPollPeriod = 150 * time.Millisecond
	restartTimeLimit  = 10 * time.Second
)

// AudioRestartSource is the input whose audio a restart brought back.
type AudioRestartSource byte

// Inputs of an audio restart.
const (
	AudioRestartUSB   AudioRestartSource = 1
	AudioRestartRelay AudioRestartSource = 2
)

func (s AudioRestartSource) String() string {
	if s == AudioRestartRelay {
		return "Bluetooth relay"
	}
	return "USB"
}

const restartUnavailableText = "Restarting audio is unavailable: the dongle firmware is older than 0.1.77"

const restartBusyText = "The dongle cannot restart audio right now: it needs AAC-ELD music playing through it and the microphone closed, " +
	"with no codec, Game Mode or connection change under way"

// RestartAudio suspends and starts the AAC-ELD stream once on the same connection (kind 27), then
// follows it for up to ten seconds until the dongle has sent a new audio packet. The start is sent
// once; a lost answer is followed with queries for the same request. Unconfirmed means the
// restart may have happened.
func (c *Client) RestartAudio() (AudioRestartSource, error) {
	status, err := c.Status()
	if err != nil {
		return 0, NotSent(err)
	}
	var token [4]byte
	for binary.LittleEndian.Uint32(token[:]) == 0 {
		if _, err := rand.Read(token[:]); err != nil {
			return 0, NotSent(err)
		}
	}
	request := func(action byte) ([]byte, error) {
		return c.TypedRequest(append([]byte{kindRestartAudio, action}, token[:]...), &status.Generation)
	}
	deadline := c.clock.Now().Add(restartTimeLimit)
	reply, err := request(restartActionStart)
	if err != nil {
		var rejected *RequestRejected
		var unsupported *Unsupported
		switch {
		case errors.Is(err, ErrNotSent):
			return 0, err
		case errors.As(err, &unsupported):
			return 0, &Unsupported{Message: restartUnavailableText}
		case errors.As(err, &rejected) && rejected.Code == 2:
			return 0, &rewordedError{restartBusyText, err}
		case errors.As(err, &rejected) && rejected.Code != 5 && rejected.Code != 6:
			return 0, err
		case errors.Is(err, ErrGenerationChanged):
			return 0, restartUnconfirmed("the connection changed", err)
		}
	}
	for {
		if err == nil {
			source, done, failure := decodeRestart(reply, token[:])
			if done || failure != nil {
				return source, failure
			}
		}
		if !c.clock.Now().Before(deadline) {
			return 0, restartUnconfirmed("the dongle did not report new audio in time", err)
		}
		if err := sleepContext(c.ctx, c.clock, restartPollPeriod); err != nil {
			return 0, restartUnconfirmed("stopped waiting", err)
		}
		reply, err = request(restartActionQuery)
		var rejected *RequestRejected
		var unsupported *Unsupported
		switch {
		case err == nil:
		case errors.As(err, &unsupported), errors.Is(err, ErrGenerationChanged), c.ctx.Err() != nil,
			errors.As(err, &rejected) && rejected.Code != 2 && rejected.Code != 5 && rejected.Code != 6:
			return 0, restartUnconfirmed(err.Error(), err)
		}
	}
}

// decodeRestart reads a kind 27 reply; done is false while the restart is under way.
func decodeRestart(reply, token []byte) (source AudioRestartSource, done bool, err error) {
	if len(reply) != 8 || reply[0] != 1 || reply[1] < restartPhaseWaitingSuspend || reply[1] > restartPhaseUnconfirmed ||
		reply[2] < 1 || reply[2] > 2 || reply[3] != 0 || !slices.Equal(reply[4:], token) {
		return 0, true, restartUnconfirmed("the dongle returned an invalid status", nil)
	}
	switch reply[1] {
	case restartPhaseSubmitted:
		return AudioRestartSource(reply[2]), true, nil
	case restartPhaseCancelled:
		return 0, true, restartUnconfirmed("the playback route changed, so the dongle cancelled it", nil)
	case restartPhaseUnconfirmed:
		return 0, true, restartUnconfirmed("the dongle could not confirm new audio", nil)
	}
	return 0, false, nil
}

func restartUnconfirmed(reason string, err error) error {
	return &Unconfirmed{Message: "audio restart: not confirmed: " + reason + ". Listen before trying again.", Err: err}
}
