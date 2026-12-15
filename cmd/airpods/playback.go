package main

import (
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/Dardrai/airpods-gui/core/dongle"
)

// gameBufferWords are the Game Mode buffers as the command line takes them.
func gameBufferWords() []string {
	var words []string
	for _, milliseconds := range dongle.GameBufferChoices() {
		words = append(words, strconv.Itoa(int(milliseconds)))
	}
	return words
}

// runGameBuffer reads the saved Game Mode receiver buffer, or saves another one and reads it
// back. A save that may have happened is never retried.
func runGameBuffer(client *dongle.Client, word string, given bool, stdout io.Writer) error {
	if err := requireTyped(client); err != nil {
		return err
	}
	if !given {
		milliseconds, err := client.GameBuffer()
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "Game Mode buffer: %d ms\n", milliseconds)
		return err
	}
	milliseconds, err := strconv.ParseUint(word, 10, 8)
	if err != nil {
		return err
	}
	changed, err := client.SetGameBuffer(byte(milliseconds))
	if err != nil {
		return err
	}
	outcome := "no change needed; no write sent"
	if changed {
		outcome = "saved and verified"
	}
	_, err = fmt.Fprintf(stdout, "Game Mode buffer: %d ms (%s)\n", milliseconds, outcome)
	return err
}

// runRestartAudio restarts the AAC-ELD stream once and waits for a new audio packet.
func runRestartAudio(client *dongle.Client, stdout io.Writer) error {
	if err := requireTyped(client); err != nil {
		return err
	}
	source, err := client.RestartAudio()
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "restart-audio: restarted on %s; the dongle sent a new AAC-ELD audio packet\n", source)
	return err
}

// runChargeToFull asks for one full charge. The AirPods confirm nothing, and the line says so.
func runChargeToFull(client *dongle.Client, stdout io.Writer) error {
	if err := requireTyped(client); err != nil {
		return err
	}
	until, err := client.ChargeToFull()
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "charge-to-full: requested until %s; the AirPods do not confirm it. Use airpods battery to follow the charge.\n",
		until.Format(time.RFC3339))
	return err
}

type jsonBatteryComponent struct {
	Level     *int    `json:"level"`
	State     string  `json:"state"`
	RawStatus *int    `json:"raw_status"`
	AgeMs     *uint32 `json:"age_ms"`
}

func batteryComponentJSON(battery dongle.BatteryComponent) jsonBatteryComponent {
	out := jsonBatteryComponent{State: battery.State()}
	if battery.Level != nil {
		level := int(*battery.Level)
		out.Level = &level
	}
	if battery.Observed {
		status, age := int(battery.RawStatus), battery.AgeMs
		out.RawStatus, out.AgeMs = &status, &age
	}
	return out
}

// runBattery prints what the AirPods themselves reported about their batteries.
func runBattery(client *dongle.Client, asJSON bool, stdout io.Writer) error {
	if err := requireTyped(client); err != nil {
		return err
	}
	state, err := client.BatteryState()
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(stdout, struct {
			Schema int                  `json:"schema"`
			Left   jsonBatteryComponent `json:"left"`
			Right  jsonBatteryComponent `json:"right"`
			Case   jsonBatteryComponent `json:"case"`
		}{jsonSchema, batteryComponentJSON(state.Left), batteryComponentJSON(state.Right), batteryComponentJSON(state.Case)})
	}
	for _, entry := range []struct {
		name    string
		battery dongle.BatteryComponent
	}{{"left", state.Left}, {"right", state.Right}, {"case", state.Case}} {
		line := "Battery " + entry.name + ": "
		if entry.battery.Level == nil {
			line += "unknown"
		} else {
			line += dongle.BatteryText(*entry.battery.Level)
		}
		line += " (" + entry.battery.State()
		if entry.battery.Observed {
			line += fmt.Sprintf(", report age %d ms", entry.battery.AgeMs)
		}
		if _, err := fmt.Fprintln(stdout, line+")"); err != nil {
			return err
		}
	}
	return nil
}
