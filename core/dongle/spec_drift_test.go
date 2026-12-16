package dongle

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// specPathEnvironment overrides where the firmware protocol spec is read from.
const specPathEnvironment = "AIRPODS_DONGLE_PROTOCOL_JSON"

// specFeatureNameForKind maps every hand-coded Go kind constant to its opcode name in the spec.
var specFeatureNameForKind = map[string]string{
	"kindSetAudioProfile": "configure_audio_profile",
	"kindSetGameMode":     "set_game_mode",
	"kindPerformance":     "read_performance",
	"kindNearbyStart":     "start_nearby_finder",
	"kindNearbySnapshot":  "read_nearby_finder",
	"kindNearbyStop":      "stop_nearby_finder",
	"kindAudioState":      "read_audio_profile",
	"kindLease":           "settings_workflow_lease",
	"kindRouting":         "read_routing_status",
	"kindHandover":        "request_routing_handover",
	"kindReconnectPolicy": "reconnect_policy",
	"kindFirmwareInfo":    "read_firmware_version",

	"kindSetDiagnosticBleScan":   "set_diagnostic_ble_scan",
	"kindEnableAacEldInspection": "enable_aac_eld_inspection",
	"kindReadPhysicalVolume":     "read_physical_volume",

	"kindRestartAudio": "restart_audio",
	"kindBatteryState": "read_battery_state",
	"kindGameBuffer":   "game_buffer",
	"kindChargeToFull": "charge_to_full",

	"kindReportChannel": "airpods_update_transport",
}

// specCapabilityNameForBit maps every exported Go capability constant to its name in the spec.
var specCapabilityNameForBit = map[string]string{
	"CapControl":        "pair_and_reconnect",
	"CapListening":      "confirmed_noise_control",
	"CapPairPhone":      "phone_pairing",
	"CapRawTransport":   "settings_transport",
	"CapTypedRPC":       "typed_features",
	"CapLease":          "settings_workflow_lease",
	"CapPerComponent":   "battery_observation_flags",
	"CapHostVolume":     "usb_host_volume_authority",
	"CapRuntimeBootsel": "active_audio_runtime_update",
	"CapRouting":        "explicit_routing_handover",

	"CapAirPodsUpdateTransport": "airpods_update_transport",
	"CapCaseLidEvents":          "case_lid_events",
	"CapCaseLidOpen":            "case_lid_open",
	"CapCaseLidClosed":          "case_lid_closed",
	"CapConversationDuck":       "conversation_duck",
	"CapCaseLidOpenToggle":      "case_lid_open_toggle",
}

type specNamedValue struct {
	Name     string `json:"name"`
	Value    int    `json:"value"`
	Reserved bool   `json:"reserved"`
}

// loadProtocolSpec finds dongle-protocol.json or skips the test when the sibling repo is absent.
func loadProtocolSpec(t *testing.T) (features, capabilities []specNamedValue) {
	t.Helper()
	candidates := []string{os.Getenv(specPathEnvironment)}
	directory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		candidates = append(candidates,
			filepath.Join(directory, "..", "airpods-dongle", "protocol", "dongle-protocol.json"))
		parent := filepath.Dir(directory)
		if parent == directory {
			break
		}
		directory = parent
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		raw, err := os.ReadFile(candidate)
		if err != nil {
			continue
		}
		var spec struct {
			Features []specNamedValue `json:"features"`
		}
		if err := json.Unmarshal(raw, &spec); err != nil {
			t.Fatalf("parse %s: %v", candidate, err)
		}
		// The capabilities array sits inside a nested object; find it generically.
		var generic map[string]json.RawMessage
		if err := json.Unmarshal(raw, &generic); err != nil {
			t.Fatal(err)
		}
		capabilities = findNamedArray(generic, "capabilities")
		if len(spec.Features) == 0 || len(capabilities) == 0 {
			t.Fatalf("%s: features or capabilities missing", candidate)
		}
		return spec.Features, capabilities
	}
	t.Skipf("dongle-protocol.json not found (set %s or check out ../airpods-dongle); spec drift check skipped",
		specPathEnvironment)
	return nil, nil
}

// findNamedArray searches nested objects for an array of {name,value} under key.
func findNamedArray(object map[string]json.RawMessage, key string) []specNamedValue {
	if raw, ok := object[key]; ok {
		var entries []specNamedValue
		if json.Unmarshal(raw, &entries) == nil && len(entries) > 0 {
			return entries
		}
	}
	for _, raw := range object {
		var nested map[string]json.RawMessage
		if json.Unmarshal(raw, &nested) == nil {
			if found := findNamedArray(nested, key); found != nil {
				return found
			}
		}
	}
	return nil
}

// goConstants returns the integer-literal constants of the non-test package files whose name matches.
func goConstants(t *testing.T, match func(string) bool) map[string]int {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]int{}
	fileSet := token.NewFileSet()
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fileSet, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range parsed.Decls {
			general, ok := declaration.(*ast.GenDecl)
			if !ok || general.Tok != token.CONST {
				continue
			}
			for _, spec := range general.Specs {
				valueSpec := spec.(*ast.ValueSpec)
				for index, name := range valueSpec.Names {
					if !match(name.Name) || index >= len(valueSpec.Values) {
						continue
					}
					literal, ok := valueSpec.Values[index].(*ast.BasicLit)
					if !ok || literal.Kind != token.INT {
						continue
					}
					value, err := strconv.ParseInt(literal.Value, 0, 32)
					if err != nil {
						t.Fatalf("%s: %v", name.Name, err)
					}
					found[name.Name] = int(value)
				}
			}
		}
	}
	return found
}

func TestFeatureKindsMatchSpec(t *testing.T) {
	features, _ := loadProtocolSpec(t)
	valueByName := map[string]specNamedValue{}
	for _, feature := range features {
		valueByName[feature.Name] = feature
	}
	kinds := goConstants(t, func(name string) bool {
		return strings.HasPrefix(name, "kind") && len(name) > 4 && name[4] >= 'A' && name[4] <= 'Z'
	})
	for goName, value := range kinds {
		specName, mapped := specFeatureNameForKind[goName]
		if !mapped {
			t.Errorf("%s = %d has no entry in specFeatureNameForKind; add it", goName, value)
			continue
		}
		feature, exists := valueByName[specName]
		switch {
		case !exists:
			t.Errorf("%s maps to %q, which is not in the spec", goName, specName)
		case feature.Reserved:
			t.Errorf("%s maps to reserved opcode %q", goName, specName)
		case feature.Value != value:
			t.Errorf("%s = %d but spec %s = %d", goName, value, specName, feature.Value)
		}
	}
	for goName := range specFeatureNameForKind {
		if _, present := kinds[goName]; !present {
			t.Errorf("%s is mapped but no longer defined in Go; drop the mapping", goName)
		}
	}
}

func TestCapabilityBitsMatchSpec(t *testing.T) {
	_, capabilities := loadProtocolSpec(t)
	valueByName := map[string]int{}
	for _, capability := range capabilities {
		valueByName[capability.Name] = capability.Value
	}
	bits := goConstants(t, func(name string) bool {
		return strings.HasPrefix(name, "Cap") && name != "CapabilityNames"
	})
	for goName, value := range bits {
		specName, mapped := specCapabilityNameForBit[goName]
		if !mapped {
			t.Errorf("%s = %#x has no entry in specCapabilityNameForBit; add it", goName, value)
			continue
		}
		specValue, exists := valueByName[specName]
		if !exists {
			t.Errorf("%s maps to %q, which is not in the spec", goName, specName)
		} else if specValue != value {
			t.Errorf("%s = %#x but spec %s = %#x", goName, value, specName, specValue)
		}
	}
	for specName, specValue := range valueByName {
		covered := false
		for goName, mapped := range specCapabilityNameForBit {
			if mapped == specName {
				covered = bits[goName] == specValue
			}
		}
		if !covered {
			t.Errorf("spec capability %s = %#x has no matching Go constant", specName, specValue)
		}
	}
}

// The diagnostics collector may only issue read opcodes that exist in the spec.
func TestDiagnosticsWhitelistIsSpecReads(t *testing.T) {
	features, _ := loadProtocolSpec(t)
	nameByValue := map[int]specNamedValue{}
	for _, feature := range features {
		nameByValue[feature.Value] = feature
	}
	source, err := os.ReadFile("diag.go")
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`(?s)func \(c \*Client\) Feature\(.*?case ([0-9, ]+):`).FindSubmatch(source)
	if match == nil {
		t.Fatal("Feature whitelist case line not found in diag.go")
	}
	for _, field := range strings.Split(string(match[1]), ",") {
		value, err := strconv.Atoi(strings.TrimSpace(field))
		if err != nil {
			t.Fatal(err)
		}
		feature, exists := nameByValue[value]
		if !exists || feature.Reserved {
			t.Errorf("whitelisted opcode %d is not a live spec opcode", value)
		} else if !strings.HasPrefix(feature.Name, "read_") {
			t.Errorf("whitelisted opcode %d (%s) is not a read opcode", value, feature.Name)
		}
	}
}
