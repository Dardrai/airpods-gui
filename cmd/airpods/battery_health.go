package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/Dardrai/airpods-gui/core/dongle"
)

// runBatteryHealth reads the battery reports the AirPods have waiting. What they lack is left out.
func runBatteryHealth(client *dongle.Client, asJSON bool, stdout io.Writer) error {
	if err := requireTyped(client); err != nil {
		return err
	}
	health, err := client.ReadBatteryHealth(dongle.BatteryHealthOfferWait, nil)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(stdout, struct {
			Schema int                         `json:"schema"`
			Left   *dongle.EarbudBatteryHealth `json:"left"`
			Right  *dongle.EarbudBatteryHealth `json:"right"`
			Case   *dongle.EarbudBatteryHealth `json:"case"`
		}{jsonSchema, health.Left, health.Right, health.Case})
	}
	for _, earbud := range []struct {
		name   string
		health *dongle.EarbudBatteryHealth
	}{{"left", health.Left}, {"right", health.Right}, {"case", health.Case}} {
		text := "no new report"
		if earbud.health != nil {
			text = batteryHealthText(*earbud.health)
		}
		if _, err := fmt.Fprintf(stdout, "Battery health %s: %s\n", earbud.name, text); err != nil {
			return err
		}
	}
	return nil
}

func batteryHealthText(health dongle.EarbudBatteryHealth) string {
	var parts []string
	if health.ChargeCycles != nil {
		parts = append(parts, fmt.Sprintf("%d charge cycles", *health.ChargeCycles))
	}
	if health.CapacityMah != nil {
		parts = append(parts, "reported capacity "+strconv.FormatFloat(*health.CapacityMah, 'f', -1, 64)+" mAh")
	}
	if t := health.Temperatures; t != nil {
		parts = append(parts, fmt.Sprintf("%d to %d °C, average %d °C", t.Minimum, t.Maximum, t.Average))
	}
	if health.ChargingSeconds != nil {
		parts = append(parts, "charged for "+(time.Duration(*health.ChargingSeconds)*time.Second).String())
	}
	if health.WirelessSeconds != nil {
		parts = append(parts, "of that wireless "+(time.Duration(*health.WirelessSeconds)*time.Second).String())
	}
	return strings.Join(parts, "; ")
}
