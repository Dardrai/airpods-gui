package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Dardrai/airpods-gui/core/dongle/sim"
	"github.com/Dardrai/airpods-gui/internal/cliutil"
)

func TestPauseBleScanResumedAfterCapture(t *testing.T) {
	device := sim.New(sim.Default())
	var stdout, stderr bytes.Buffer
	if code := runDiagArgs([]string{"--seconds", "2", "--pause-ble-scan"}, &stdout, &stderr, device.Open, sim.NewVirtualClock(), nil); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	pauses, resumes := 0, 0
	for _, c := range device.Commits() {
		if len(c) == 2 && c[0] == 12 {
			if c[1] == 0 {
				pauses++
			} else {
				resumes++
			}
		}
	}
	if pauses != 1 || resumes != 1 || device.BleScanPaused() {
		t.Fatalf("pauses %d resumes %d paused %v", pauses, resumes, device.BleScanPaused())
	}
}

func TestPauseBleScanResumedOnInterrupt(t *testing.T) {
	device := sim.New(sim.Default())
	stop := make(chan struct{})
	close(stop)
	var stdout, stderr bytes.Buffer
	code := runDiagArgs([]string{"--seconds", "60", "--pause-ble-scan"}, &stdout, &stderr, device.Open, sim.NewVirtualClock(), stop)
	if code != cliutil.ExitInterrupted || device.BleScanPaused() {
		t.Fatalf("exit %d paused %v: %s", code, device.BleScanPaused(), stderr.String())
	}
}

func TestVolumeInSample(t *testing.T) {
	device := sim.New(sim.Default())
	var stdout, stderr bytes.Buffer
	if code := runDiagArgs([]string{"--seconds", "1", "--volume"}, &stdout, &stderr, device.Open, sim.NewVirtualClock(), nil); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"volume": {"known_physical_gain": true,`) || !strings.Contains(stdout.String(), `"confirmed_level": 64`) {
		t.Fatalf("no volume in %s", stdout.String())
	}
}

func TestVolumeAndScanCombinationsRefused(t *testing.T) {
	for _, args := range [][]string{{"--radio", "--volume"}, {"--radio", "--pause-ble-scan"}, {"--legacy", "--volume"}} {
		var stdout, stderr bytes.Buffer
		device := sim.New(sim.Default())
		if code := runDiagArgs(args, &stdout, &stderr, device.Open, sim.NewVirtualClock(), nil); code != 2 {
			t.Errorf("%v: exit %d: %s", args, code, stderr.String())
		}
	}
}
