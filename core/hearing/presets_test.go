package hearing

import (
	"bytes"
	"math"
	"testing"

	"github.com/Dardrai/airpods-gui/core/dongle/sim"
)

func TestStockPresetsAreNineDistinctFullCurves(t *testing.T) {
	if len(PresetNames) != 9 {
		t.Fatalf("%d presets", len(PresetNames))
	}
	seen := map[string]string{}
	for _, name := range PresetNames {
		curves, ok := StockCurves(name)
		if !ok || len(curves) != curvesSize {
			t.Fatalf("%s: ok=%v, %d bytes", name, ok, len(curves))
		}
		for i := 0; i < len(curves); i += 4 {
			if v := float64(floatAt(curves, i)); math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 90 {
				t.Errorf("%s: value %v at %d is not an audiogram level", name, v, i)
			}
		}
		if other, dup := seen[string(curves)]; dup {
			t.Errorf("%s repeats %s", name, other)
		}
		seen[string(curves)] = name
		if !ValidPreset(name) {
			t.Errorf("%s not valid", name)
		}
	}
	if _, ok := StockCurves("nope"); ok || ValidPreset("nope") || !ValidPreset(PresetAudiogram) {
		t.Error("preset name check wrong")
	}
	first, _ := StockCurves(PresetNames[0])
	first[0] ^= 0xff
	again, _ := StockCurves(PresetNames[0])
	if again[0] == first[0] {
		t.Error("StockCurves returned shared storage")
	}
	// A known first value from the reference: 17.9 dB for balanced-slight at 250 Hz.
	if v := floatAt(again, 0); math.Abs(float64(v)-17.834) > 0.01 {
		t.Errorf("first value %v", v)
	}
}

func TestAudiogramCurvesFollowTheReference(t *testing.T) {
	var s Settings
	for i := range Bands {
		s.LeftEQ[i] = float32(10 * (i + 1))
		s.RightEQ[i] = float32(10*(i+1) + 4)
	}
	s.LeftEQ[2], s.RightEQ[2] = 0, 0
	curves := audiogramCurves(s)
	if len(curves) != curvesSize {
		t.Fatalf("%d bytes", len(curves))
	}
	// Averages differ by 4 dB, so both ears are averaged; the zero at 1000 Hz becomes the 8000 Hz value.
	want := [Bands]float32{12, 22, 82, 42, 52, 62, 72, 82}
	for slot := range 4 {
		for i := range Bands {
			if got := floatAt(curves, slot*32+4*i); got != want[i] {
				t.Errorf("slot %d band %d: %v, want %v", slot, i, got, want[i])
			}
		}
	}
	// A 20 dB gap uses the better ear alone.
	for i := range Bands {
		s.RightEQ[i] = s.LeftEQ[i] + 20
	}
	s.RightEQ[2] = 30
	better := audiogramCurves(s)
	if got := floatAt(better, 4*4); got != s.LeftEQ[4] {
		t.Errorf("better ear not used: %v", got)
	}
}

func TestPresetOfClassifiesStockAudiogramAndCustom(t *testing.T) {
	stock, _ := StockCurves("vocal-strong")
	if got := presetOf(stock, nil); got != "vocal-strong" {
		t.Errorf("stock: %q", got)
	}
	s, err := parseSettings(sim.HearingRecord())
	if err != nil {
		t.Fatal(err)
	}
	if got := presetOf(audiogramCurves(s), &s); got != PresetAudiogram {
		t.Errorf("audiogram: %q", got)
	}
	if got := presetOf(audiogramCurves(s), nil); got != PresetCustom {
		t.Errorf("unknown audiogram: %q", got)
	}
	if got := presetOf(bytes.Repeat([]byte{1}, curvesSize), &s); got != PresetCustom {
		t.Errorf("custom: %q", got)
	}
}

func TestCoupledTransparencyReplacesOnlyTheTwoCurves(t *testing.T) {
	record := make([]byte, recordSize)
	for i := range record {
		record[i] = byte(i + 1)
	}
	curves := make([]byte, curvesSize)
	for i := 0; i < curvesSize; i += 4 {
		putFloat(curves, i, 95) // Out of the 0..80 clamp.
	}
	out := coupledTransparency(record, curves, true)
	for i := range Bands {
		if floatAt(out, offLeftEQ+4*i) != 80 || floatAt(out, offRightEQ+4*i) != 80 {
			t.Fatalf("band %d not clamped", i)
		}
	}
	if !bytes.Equal(out[:offLeftEQ], record[:offLeftEQ]) || !bytes.Equal(out[offLeftEQ+32:offRightEQ], record[offLeftEQ+32:offRightEQ]) ||
		!bytes.Equal(out[offRightEQ+32:], record[offRightEQ+32:]) {
		t.Error("bytes outside the curves changed")
	}
	if raw := coupledTransparency(record, curves, false); floatAt(raw, offLeftEQ) != 95 {
		t.Error("stock curves must not be clamped")
	}
}

func TestSettingsGains(t *testing.T) {
	s := Settings{LeftAmplification: 0.25, RightAmplification: -0.25}
	if s.Amplification() != 0 || s.Balance() != -0.5 {
		t.Errorf("amp %v balance %v", s.Amplification(), s.Balance())
	}
	got, ok := s.WithGains(0.5, 1)
	if !ok || got.LeftAmplification != 0 || got.RightAmplification != 1 {
		t.Errorf("%+v %v", got, ok)
	}
	for _, c := range [][2]float32{{1.5, 1}, {0, 3.5}, {float32(math.NaN()), 0}, {0, float32(math.Inf(1))}, {1.5, -2}} {
		if _, ok := s.WithGains(c[0], c[1]); ok {
			t.Errorf("accepted %v", c)
		}
	}
}

func TestTransparencyGainsMatchTheReference(t *testing.T) {
	s := TransparencySettings{LeftAmplification: 0.5, RightAmplification: 1}
	if s.Amplification() != 0.5 || s.Balance() != 0.5 {
		t.Errorf("amp %v balance %v", s.Amplification(), s.Balance())
	}
	for _, c := range []struct{ amp, bal, left, right float32 }{
		{0.5, 1, 0.5, 1.5}, {0.5, -1, 1.5, 0.5}, {1.5, 1.5, 1.5, 2}, {-1, -3, 2, -1}, {2, 3, 2, 2},
	} {
		got, ok := s.WithGains(c.amp, c.bal)
		if !ok || got.LeftAmplification != c.left || got.RightAmplification != c.right {
			t.Errorf("%+v: left %v right %v ok %v", c, got.LeftAmplification, got.RightAmplification, ok)
		}
	}
	for _, c := range [][2]float32{{2.5, 0}, {-1.5, 0}, {0, 3.1}, {float32(math.NaN()), 0}, {0, float32(math.NaN())}} {
		if _, ok := s.WithGains(c[0], c[1]); ok {
			t.Errorf("accepted %v", c)
		}
	}
}
