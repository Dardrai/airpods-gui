package hearing

import (
	"bytes"
	"errors"
	"testing"

	"github.com/Dardrai/airpods-gui/core/dongle"
	"github.com/Dardrai/airpods-gui/core/dongle/sim"
)

// editablePair is a Pro 3 whose media assist record has the enrollment byte 2, the form the
// accommodations can be edited in.
func editablePair() *sim.HearingAirPods {
	a := proThree()
	record := sim.PMERecord()
	record[9] = 2
	a.Slots[4] = sim.CachedReport{Age: 1000, Revision: 1, Packet: record}
	return a
}

func lastPME(a *sim.HearingAirPods) []byte {
	var out []byte
	for _, p := range a.Received {
		if len(p) == pmeSize {
			out = p
		}
	}
	return out
}

func TestAccommodationFlagsAreWrittenOneByOne(t *testing.T) {
	a := editablePair()
	client, _ := rig(t, a)
	modes := new(Modes)
	result, err := modes.SetAccommodation(client, AccommodationPhone, true)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Sent || result.State.Phone != FlagOn || result.State.Media != FlagOff {
		t.Fatalf("%+v", result)
	}
	want := sim.PMERecord()
	want[9], want[10] = 2, 1
	samePackets(t, a.Received, [][]byte{want, askReports})
	a.Received = nil
	result, err = modes.SetAccommodation(client, AccommodationMedia, true)
	if err != nil {
		t.Fatal(err)
	}
	want[11] = 1
	samePackets(t, a.Received, [][]byte{want, askReports})
	if result.State.Phone != FlagOn || result.State.Media != FlagOn {
		t.Fatalf("%+v", result)
	}
	a.Received = nil
	if result, err = modes.SetAccommodation(client, AccommodationPhone, false); err != nil || !result.Sent {
		t.Fatalf("%+v %v", result, err)
	}
	want[10] = 2
	samePackets(t, a.Received, [][]byte{want, askReports})
	if got := lastPME(a); !bytes.Equal(got[12:], sim.PMERecord()[12:]) {
		t.Error("curves changed with a flag")
	}
	if a.Server.Writes != 0 {
		t.Error("a flag change wrote an attribute")
	}
}

func TestAccommodationAlreadyReportedSendsNothing(t *testing.T) {
	a := editablePair()
	client, _ := rig(t, a)
	result, err := new(Modes).SetAccommodation(client, AccommodationBoth, false)
	if err != nil || result.Sent || len(a.Received) != 0 {
		t.Fatalf("%+v %v %x", result, err, a.Received)
	}
}

func TestAccommodationBothSetsTheTwoFlagsTogether(t *testing.T) {
	a := editablePair()
	client, _ := rig(t, a)
	result, err := new(Modes).SetAccommodation(client, AccommodationBoth, true)
	if err != nil || result.State.Phone != FlagOn || result.State.Media != FlagOn {
		t.Fatalf("%+v %v", result, err)
	}
}

func TestAccommodationRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(a *sim.HearingAirPods)
		want  string
	}{
		"enrollment byte 1": {func(a *sim.HearingAirPods) { a.Slots[4] = sim.CachedReport{Revision: 1, Packet: sim.PMERecord()} }, "Turn Hearing Aid and Media Assist off"},
		"hearing aid on": {func(a *sim.HearingAirPods) {
			a.Slots[2] = sim.CachedReport{Revision: 1, Packet: hearingOn}
			a.Slots[3] = sim.CachedReport{Revision: 1, Packet: assistOn}
		}, "Turn Hearing Aid and Media Assist off"},
		"gate on":    {func(a *sim.HearingAirPods) { a.Slots[3] = sim.CachedReport{Revision: 1, Packet: assistOn} }, "Turn Hearing Aid and Media Assist off"},
		"unreported": {func(a *sim.HearingAirPods) { delete(a.Slots, 4) }, "Wait for the AirPods"},
	} {
		t.Run(name, func(t *testing.T) {
			a := editablePair()
			tc.setup(a)
			client, _ := rig(t, a)
			_, err := new(Modes).SetAccommodation(client, AccommodationPhone, true)
			refused(t, err, tc.want)
			if len(a.Received) != 0 || a.Server.Writes != 0 {
				t.Error("something was sent")
			}
		})
	}
	a := editablePair()
	client, _ := rig(t, a)
	_, err := new(Modes).StartSetAccommodation(client, 0, true)
	refused(t, err, "Unknown accommodation")
	_, err = new(Modes).StartSetAccommodationPreset(client, "loud")
	refused(t, err, "Unknown preset")
	a = proThree()
	a.Slots[1] = sim.CachedReport{Revision: 1, Packet: sim.Metadata("A9999", "9A348", "S")}
	client, _ = rig(t, a)
	_, err = new(Modes).SetAccommodation(client, AccommodationPhone, true)
	refused(t, err, "not supported")
}

func TestPresetWritesCurvesToBothRecords(t *testing.T) {
	a := editablePair()
	client, _ := rig(t, a)
	modes := new(Modes)
	result, err := modes.SetAccommodationPreset(client, "vocal-moderate")
	if err != nil {
		t.Fatal(err)
	}
	curves, _ := StockCurves("vocal-moderate")
	if !result.Sent || result.State.Preset != "vocal-moderate" {
		t.Fatalf("%+v", result)
	}
	sent := lastPME(a)
	if !bytes.Equal(sent[12:], curves) || sent[9] != 2 || !bytes.Equal(sent[:9], sim.PMERecord()[:9]) {
		t.Errorf("record %x", sent)
	}
	transparency := a.Server.Find(sim.UUIDTransparency).Value
	original := sim.TransparencyRecord(false)
	if !bytes.Equal(transparency[offLeftEQ:offLeftEQ+32], curves[:32]) || !bytes.Equal(transparency[offRightEQ:offRightEQ+32], curves[64:96]) {
		t.Error("Custom Transparency curves not coupled")
	}
	if !bytes.Equal(transparency[:offLeftEQ], original[:offLeftEQ]) || !bytes.Equal(transparency[offLeftAmp:offRightEQ], original[offLeftAmp:offRightEQ]) ||
		!bytes.Equal(transparency[offRightAmp:], original[offRightAmp:]) {
		t.Error("Custom Transparency changed outside its curves")
	}
	if a.Server.Writes != 1 {
		t.Errorf("%d attribute writes", a.Server.Writes)
	}
	state, err := new(Modes).ReadAccommodations(client)
	if err != nil || state.Preset != "vocal-moderate" {
		t.Errorf("%+v %v", state, err)
	}
	// Applying it again changes nothing.
	a.Received, a.Server.Writes = nil, 0
	again, err := modes.SetAccommodationPreset(client, "vocal-moderate")
	if err != nil || again.Sent || len(a.Received) != 0 || a.Server.Writes != 0 {
		t.Errorf("%+v %v", again, err)
	}
}

func TestAudiogramPresetUsesTheSavedAudiogram(t *testing.T) {
	a := editablePair()
	client, _ := rig(t, a)
	result, err := new(Modes).SetAccommodationPreset(client, PresetAudiogram)
	if err != nil || result.State.Preset != PresetAudiogram {
		t.Fatalf("%+v %v", result, err)
	}
	settings, _ := parseSettings(sim.HearingRecord())
	if !bytes.Equal(lastPME(a)[12:], audiogramCurves(settings)) {
		t.Error("curves are not the audiogram's")
	}
}

func TestPresetRefusals(t *testing.T) {
	a := editablePair()
	a.Server.Find(sim.UUIDTransparency).Value = sim.ShortTransparencyRecord(false)
	client, _ := rig(t, a)
	_, err := new(Modes).SetAccommodationPreset(client, "balanced-slight")
	refused(t, err, "104 byte")
	a = editablePair()
	record := sim.HearingRecord()
	record[1] = 0
	a.Server.Find(sim.UUIDHearing).Value = record
	client, _ = rig(t, a)
	_, err = new(Modes).SetAccommodationPreset(client, "balanced-slight")
	refused(t, err, "no writable saved audiogram")
	a = editablePair()
	a.Server.Find(sim.UUIDTransparency).Props = 0x02
	client, _ = rig(t, a)
	_, err = new(Modes).SetAccommodationPreset(client, "balanced-slight")
	refused(t, err, "read-only")
	if len(a.Received) != 0 || a.Server.Writes != 0 {
		t.Error("a refusal sent something")
	}
}

func TestAccommodationUnconfirmedWhenTheAirPodsStaySilent(t *testing.T) {
	a := editablePair()
	client, _ := rig(t, a)
	a.Silent = true
	_, err := new(Modes).SetAccommodation(client, AccommodationPhone, true)
	var lost *dongle.Unconfirmed
	if !errors.As(err, &lost) {
		t.Fatalf("got %v", err)
	}
	if errors.Is(err, dongle.ErrNotSent) {
		t.Error("an unconfirmed change must not look unsent")
	}
}

func TestAccommodationRefusesWhileAnotherChangeRuns(t *testing.T) {
	a := editablePair()
	client, _ := rig(t, a)
	modes := new(Modes)
	change, err := modes.StartSetAccommodation(client, AccommodationPhone, true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = modes.StartSetAccommodation(client, AccommodationMedia, true)
	refused(t, err, "still being confirmed")
	if _, err := change.wait(client); err != nil {
		t.Fatal(err)
	}
	if _, err := modes.StartSetAccommodation(client, AccommodationMedia, true); err != nil {
		t.Fatal(err)
	}
}

func TestPresetWithARefusedTransparencyWriteIsUnconfirmed(t *testing.T) {
	// The media assist record already went out, so a failed second write is not "nothing sent".
	a := editablePair()
	client, _ := rig(t, a)
	a.Server.RefuseWrites = true
	_, err := new(Modes).SetAccommodationPreset(client, "balanced-strong")
	var lost *dongle.Unconfirmed
	if !errors.As(err, &lost) {
		t.Fatalf("got %v", err)
	}
}
