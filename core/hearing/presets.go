package hearing

import (
	"encoding/hex"
	"math"
	"slices"
)

// PresetAudiogram names the accommodation curves derived from the saved audiogram.
const PresetAudiogram = "audiogram"

// PresetCustom is what reading reports for accommodation curves that match no preset.
const PresetCustom = "custom"

// PresetNames lists the nine stock accommodation presets, tuning then level, as the python
// reference tool names them. PresetAudiogram is also accepted when applying.
var PresetNames = [...]string{
	"balanced-slight", "balanced-moderate", "balanced-strong",
	"vocal-slight", "vocal-moderate", "vocal-strong",
	"brightness-slight", "brightness-moderate", "brightness-strong",
}

// curvesSize is the accommodation curves at the end of the media assist record: 32 floats.
const curvesSize = pmeSize - 12

// stockCurvesHex are the captured stock curves from LibrePods core Accommodations.kt, in
// PresetNames order. Each is the 8 point curve repeated for four slots.
var stockCurvesHex = [...]string{
	"08ac8e41d9ce8f411b2f8f41ba499c41ba49a841b6f3d041c976f641c976f64108ac8e41d9ce8f411b2f8f41ba499c41ba49a841b6f3d041c976f641c976f64108ac8e41d9ce8f411b2f8f41ba499c41ba49a841b6f3d041c976f641c976f64108ac8e41d9ce8f411b2f8f41ba499c41ba49a841b6f3d041c976f641c976f641",
	"6210da413d0af04160e50c42ac9c1e421b2f29429e6f334293184642931846426210da413d0af04160e50c42ac9c1e421b2f29429e6f334293184642931846426210da413d0af04160e50c42ac9c1e421b2f29429e6f334293184642931846426210da413d0af04160e50c42ac9c1e421b2f29429e6f33429318464293184642",
	"ac9c3b4204563e42751343422731604252b86b4208ac6b42d1226142d1226142ac9c3b4204563e42751343422731604252b86b4208ac6b42d1226142d1226142ac9c3b4204563e42751343422731604252b86b4208ac6b42d1226142d1226142ac9c3b4204563e42751343422731604252b86b4208ac6b42d1226142d1226142",
	"426013411b2f2b4139b454419eefea41b81e1e42e17a0842cff7d941cff7d941426013411b2f2b4139b454419eefea41b81e1e42e17a0842cff7d941cff7d941426013411b2f2b4139b454419eefea41b81e1e42e17a0842cff7d941cff7d941426013411b2f2b4139b454419eefea41b81e1e42e17a0842cff7d941cff7d941",
	"25063d41ba498641022be741c1ca534206816a42986e7042aec77642aec7764225063d41ba498641022be741c1ca534206816a42986e7042aec77642aec7764225063d41ba498641022be741c1ca534206816a42986e7042aec77642aec7764225063d41ba498641022be741c1ca534206816a42986e7042aec77642aec77642",
	"b81ece4139b40c42df4f5b429398864231c88c42a2858e42b21d9842b21d9842b81ece4139b40c42df4f5b429398864231c88c42a2858e42b21d9842b21d9842b81ece4139b40c42df4f5b429398864231c88c42a2858e42b21d9842b21d9842b81ece4139b40c42df4f5b429398864231c88c42a2858e42b21d9842b21d9842",
	"39b4144179e91c41d1223b4196438f410000b541b6f31c42500d5542500d554239b4144179e91c41d1223b4196438f410000b541b6f31c42500d5542500d554239b4144179e91c41d1223b4196438f410000b541b6f31c42500d5542500d554239b4144179e91c41d1223b4196438f410000b541b6f31c42500d5542500d5542",
	"17d9af4114aeba4191edd2410ad70b4210d82f425e3a6542c10a8b42c10a8b4217d9af4114aeba4191edd2410ad70b4210d82f425e3a6542c10a8b42c10a8b4217d9af4114aeba4191edd2410ad70b4210d82f425e3a6542c10a8b42c10a8b4217d9af4114aeba4191edd2410ad70b4210d82f425e3a6542c10a8b42c10a8b42",
	"10d825424ee22a421f8535425c8f4f42c9766742b8de8742b21d9442b21d944210d825424ee22a421f8535425c8f4f42c9766742b8de8742b21d9442b21d944210d825424ee22a421f8535425c8f4f42c9766742b8de8742b21d9442b21d944210d825424ee22a421f8535425c8f4f42c9766742b8de8742b21d9442b21d9442",
}

var stockCurves = func() [len(PresetNames)][]byte {
	var curves [len(PresetNames)][]byte
	for i, text := range stockCurvesHex {
		value, err := hex.DecodeString(text)
		if err != nil || len(value) != curvesSize {
			panic("hearing: bad stock accommodation curves")
		}
		curves[i] = value
	}
	return curves
}()

// StockCurves returns a copy of a stock preset's curves; false for an unknown name.
func StockCurves(name string) ([]byte, bool) {
	i := slices.Index(PresetNames[:], name)
	if i < 0 {
		return nil, false
	}
	return slices.Clone(stockCurves[i]), true
}

// ValidPreset reports whether name can be applied.
func ValidPreset(name string) bool {
	return name == PresetAudiogram || slices.Contains(PresetNames[:], name)
}

// audiogramCurves derives the accommodation curves from a saved audiogram the way the python
// reference does: both ears averaged when their pure tone averages (500, 1000, 2000 and 4000
// Hz) differ by under 15 dB, otherwise the better ear; zeros between 250 and 6000 Hz are
// replaced by the 8000 Hz value. The 8 points are repeated for the four slots.
func audiogramCurves(s Settings) []byte {
	average := func(curve [Bands]float32) float64 {
		return (float64(curve[1]) + float64(curve[2]) + float64(curve[3]) + float64(curve[5])) / 4
	}
	left, right := average(s.LeftEQ), average(s.RightEQ)
	var common [Bands]float32
	for i := range Bands {
		switch {
		case math.Abs(left-right) < 15:
			common[i] = float32((float64(s.LeftEQ[i]) + float64(s.RightEQ[i])) / 2)
		case left < right:
			common[i] = s.LeftEQ[i]
		default:
			common[i] = s.RightEQ[i]
		}
	}
	for i := 1; i < 7; i++ {
		if common[i] == 0 {
			common[i] = common[7]
		}
	}
	curves := make([]byte, curvesSize)
	for slot := range 4 {
		for i, v := range common {
			putFloat(curves, slot*32+4*i, v)
		}
	}
	return curves
}

// coupledTransparency returns the Custom Transparency record with its two audiograms replaced
// by the curves' left and right slots. For the audiogram preset each point is held to 0..80.
func coupledTransparency(record, curves []byte, clamp bool) []byte {
	out := slices.Clone(record)
	copy(out[offLeftEQ:offLeftEQ+32], curves[:32])
	copy(out[offRightEQ:offRightEQ+32], curves[64:96])
	if clamp {
		for _, start := range []int{offLeftEQ, offRightEQ} {
			for i := range Bands {
				putFloat(out, start+4*i, float32(math.Max(0, math.Min(80, float64(floatAt(out, start+4*i))))))
			}
		}
	}
	return out
}

// presetOf names the curves of a media assist record: a stock preset, the audiogram, or custom.
// fitting may be nil when the saved audiogram is unknown.
func presetOf(curves []byte, fitting *Settings) string {
	for i, stock := range stockCurves {
		if slices.Equal(curves, stock) {
			return PresetNames[i]
		}
	}
	if fitting != nil && slices.Equal(curves, audiogramCurves(*fitting)) {
		return PresetAudiogram
	}
	return PresetCustom
}
