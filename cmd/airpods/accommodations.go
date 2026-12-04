package main

import (
	"errors"
	"fmt"

	"github.com/Dardrai/airpods-gui/core/dongle"
	"github.com/Dardrai/airpods-gui/core/hearing"
	"github.com/Dardrai/airpods-gui/internal/argparse"
)

type jsonAccommodations struct {
	Schema int    `json:"schema"`
	Phone  string `json:"phone"`
	Media  string `json:"media"`
	Preset string `json:"preset"`
}

func printAccommodations(ctx jobContext, state hearing.AccommodationState) error {
	if ctx.ns.Bool("json") {
		return writeJSON(ctx.stdout, jsonAccommodations{jsonSchema, state.Phone.String(), state.Media.String(), state.Preset})
	}
	fmt.Fprintln(ctx.stdout, "Phone accommodations: "+flagText(state.Phone))
	fmt.Fprintln(ctx.stdout, "Media accommodations: "+flagText(state.Media))
	preset := state.Preset
	if preset == "" {
		preset = "unknown"
	}
	fmt.Fprintln(ctx.stdout, "Preset: "+preset)
	return nil
}

func accommodationsShowJob(ctx jobContext) (jobFunc, *argparse.Exit) {
	return func(client *dongle.Client) error {
		state, err := new(hearing.Modes).ReadAccommodations(client)
		if err != nil {
			return err
		}
		return printAccommodations(ctx, state)
	}, nil
}

// accommodationsSetJob changes the phone and media flags or applies a preset, never both at once.
func accommodationsSetJob(ctx jobContext) (jobFunc, *argparse.Exit) {
	parser := ctx.cli.Parsers["hearing"].Parsers["accommodations"].Parsers["set"]
	phone, hasPhone := ctx.ns.String("phone")
	media, hasMedia := ctx.ns.String("media")
	both, hasBoth := ctx.ns.String("headphone")
	preset, hasPreset := ctx.ns.String("preset")
	switch {
	case !hasPhone && !hasMedia && !hasBoth && !hasPreset:
		return nil, parser.Error("nothing to set: give at least one of --phone, --media, --headphone and --preset")
	case hasPreset && (hasPhone || hasMedia || hasBoth):
		return nil, parser.Error("--preset cannot be combined with --phone, --media or --headphone")
	case hasBoth && (hasPhone || hasMedia):
		return nil, parser.Error("--headphone sets both flags, so it cannot be combined with --phone or --media")
	}
	yes := ctx.ns.Bool("yes")
	type step struct {
		target hearing.AccommodationTarget
		word   string
		name   string
	}
	var steps []step
	switch {
	case hasBoth:
		steps = append(steps, step{hearing.AccommodationBoth, both, "headphone accommodations"})
	default:
		if hasPhone {
			steps = append(steps, step{hearing.AccommodationPhone, phone, "phone accommodations"})
		}
		if hasMedia {
			steps = append(steps, step{hearing.AccommodationMedia, media, "media accommodations"})
		}
	}
	return func(client *dongle.Client) error {
		modes := new(hearing.Modes)
		if _, err := modes.Read(client); err != nil {
			return err
		}
		if err := requireHearingModel(client); err != nil {
			return err
		}
		needsAsk := hasPreset
		for _, s := range steps {
			needsAsk = needsAsk || s.word == "on"
		}
		if needsAsk {
			fmt.Fprintln(ctx.stderr, hearingWarning)
			if !yes {
				if err := confirmHearing("Change the accommodations?", "changing accommodations"); err != nil {
					return err
				}
			}
		}
		report := func(name, word string, result *hearing.AccommodationResult) {
			if result.Sent {
				fmt.Fprintf(ctx.stdout, "%s: %s (confirmed by the AirPods)\n", name, word)
			} else {
				fmt.Fprintf(ctx.stdout, "%s: %s (already reported; no write sent)\n", name, word)
			}
		}
		fail := func(err error) error {
			var plain *dongle.Unconfirmed
			if errors.As(err, &plain) {
				fmt.Fprintln(ctx.stderr, err)
				fmt.Fprintln(ctx.stderr, "It may have applied. Read it again with airpods hearing accommodations show.")
				return errUncertain
			}
			return err
		}
		if hasPreset {
			result, err := modes.SetAccommodationPreset(client, preset)
			if err != nil {
				return fail(err)
			}
			report("preset", preset, result)
			return nil
		}
		for _, s := range steps {
			result, err := modes.SetAccommodation(client, s.target, s.word == "on")
			if err != nil {
				return fail(err)
			}
			report(s.name, s.word, result)
		}
		return nil
	}, nil
}
