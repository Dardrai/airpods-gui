package dongle

import (
	"encoding/binary"
	"testing"

	"github.com/Dardrai/airpods-gui/core/dongle/sim"
)

func volumeReply() []byte {
	reply := make([]byte, 24)
	reply[0], reply[1], reply[2], reply[3] = 1, 1|2|16, 64, 80
	le := binary.LittleEndian
	le.PutUint32(reply[4:], 9)
	le.PutUint32(reply[8:], 0xaabbccdd)
	le.PutUint32(reply[12:], 4500)
	le.PutUint32(reply[16:], 3)
	return reply
}

func TestDecodePhysicalVolume(t *testing.T) {
	volume, err := DecodePhysicalVolume(volumeReply())
	if err != nil {
		t.Fatal(err)
	}
	if !volume.KnownPhysicalGain || !volume.PendingRequest || volume.InFlightRequest || volume.ActiveAuthority || !volume.EligibleUsbScope {
		t.Fatalf("flags: %+v", volume)
	}
	if *volume.ConfirmedLevel != 64 || *volume.DesiredLevel != 80 {
		t.Fatalf("levels: %d %d", *volume.ConfirmedLevel, *volume.DesiredLevel)
	}
	if volume.ObservationRevision != 9 || volume.AuthorityToken != 0xaabbccdd || volume.RemainingLeaseMs != 4500 || volume.UsbMediaGeneration != 3 {
		t.Fatalf("counters: %+v", volume)
	}
	want := `{"known_physical_gain": true, "pending_request": true, "in_flight_request": false, "active_authority": false, "eligible_usb_scope": true, "confirmed_level": 64, "desired_level": 80, "observation_revision": 9, "authority_token": 2864434397, "remaining_lease_ms": 4500, "usb_media_generation": 3}`
	if got := volume.Object().String(); got != want {
		t.Fatalf("got %s", got)
	}
}

func TestDecodePhysicalVolumeUnknownLevels(t *testing.T) {
	reply := volumeReply()
	reply[2], reply[3] = 255, 255
	volume, err := DecodePhysicalVolume(reply)
	if err != nil || volume.ConfirmedLevel != nil || volume.DesiredLevel != nil {
		t.Fatalf("%+v %v", volume, err)
	}
}

func TestDecodePhysicalVolumeRejectsMalformed(t *testing.T) {
	mutations := map[string]func([]byte) []byte{
		"short":       func(b []byte) []byte { return b[:23] },
		"long":        func(b []byte) []byte { return append(b, 0) },
		"version":     func(b []byte) []byte { b[0] = 2; return b },
		"flag bit":    func(b []byte) []byte { b[1] = 32; return b },
		"confirmed":   func(b []byte) []byte { b[2] = 128; return b },
		"desired":     func(b []byte) []byte { b[3] = 200; return b },
		"empty reply": func(b []byte) []byte { return nil },
	}
	for name, mutate := range mutations {
		if _, err := DecodePhysicalVolume(mutate(volumeReply())); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestPhysicalVolumeRead(t *testing.T) {
	cfg := sim.Default()
	cfg.Replies = map[byte]sim.Hex{16: volumeReply()}
	client, _ := newClient(cfg)
	volume, err := client.PhysicalVolume()
	if err != nil || *volume.ConfirmedLevel != 64 {
		t.Fatalf("%+v %v", volume, err)
	}
	client, _ = newClient(sim.Default())
	if volume, err = client.PhysicalVolume(); err != nil || *volume.ConfirmedLevel != 64 || volume.DesiredLevel != nil {
		t.Fatalf("default sim: %+v %v", volume, err)
	}
}

func TestSetInspectionAndBleScan(t *testing.T) {
	client, device := newClient(sim.Default())
	if err := client.SetInspection(true); err != nil || !device.Inspecting() {
		t.Fatalf("enable: %v", err)
	}
	if err := client.SetInspection(false); err != nil || device.Inspecting() {
		t.Fatalf("disable: %v", err)
	}
	if err := client.SetBleScan(false); err != nil || !device.BleScanPaused() {
		t.Fatalf("pause: %v", err)
	}
	if err := client.SetBleScan(true); err != nil || device.BleScanPaused() {
		t.Fatalf("resume: %v", err)
	}
}

func TestSampleVolume(t *testing.T) {
	client, _ := newClient(sim.Default())
	sample, err := client.Sample(SampleOptions{Volume: true})
	if err != nil {
		t.Fatal(err)
	}
	volume, ok := sample.Get("volume")
	if !ok {
		t.Fatalf("no volume in %s", sample.String())
	}
	if level, _ := volume.(Object).Get("confirmed_level"); level != 64 {
		t.Fatalf("level %v", level)
	}
}
