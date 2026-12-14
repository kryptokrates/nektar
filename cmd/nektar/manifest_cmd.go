package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/kryptokrates/nektar/internal/buildinfo"
	"github.com/kryptokrates/nektar/internal/capmanifest"
)

func cmdOpsManifest(args []string) error {
	if len(args) == 0 || isHelpArg(args[0]) {
		fmt.Println(`nektar ops manifest — BRC-179 Signed Capability Manifest inspection & CI pin verification

Subcommands:
  nektar ops manifest show   [-profile judge|strict-readonly|operator]
  nektar ops manifest verify [-profile judge|strict-readonly|operator] [-file <manifest.json>]
  nektar ops manifest diff   -from <profile|file> -to <profile|file>`)
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(args[0])) {
	case "show":
		return cmdOpsManifestShow(args[1:])
	case "verify":
		return cmdOpsManifestVerify(args[1:])
	case "diff":
		return cmdOpsManifestDiff(args[1:])
	default:
		return fmt.Errorf("unknown ops manifest subcommand %q (expected show|verify|diff)", args[0])
	}
}

func cmdOpsManifestShow(args []string) error {
	fs := flag.NewFlagSet("ops manifest show", flag.ContinueOnError)
	profile := fs.String("profile", "judge", "Built-in BRC-179 profile: judge | strict-readonly | operator")
	if err := fs.Parse(args); err != nil {
		return err
	}
	m, pin, err := capmanifest.BuiltinManifestForProfile(*profile)
	if err != nil {
		return err
	}
	if _, err := capmanifest.NewEnforcer(m, pin); err != nil {
		return err
	}
	raw, err := m.MarshalJSONDocument()
	if err != nil {
		return err
	}
	fmt.Println(string(raw))
	return nil
}

func cmdOpsManifestVerify(args []string) error {
	fs := flag.NewFlagSet("ops manifest verify", flag.ContinueOnError)
	profile := fs.String("profile", "judge", "Expected BRC-179 build-pin profile: judge | strict-readonly | operator")
	filePath := fs.String("file", "", "Optional external manifest JSON file to verify against the build pin")
	if err := fs.Parse(args); err != nil {
		return err
	}
	builtinM, pin, err := capmanifest.BuiltinManifestForProfile(*profile)
	if err != nil {
		return err
	}
	m := builtinM
	if strings.TrimSpace(*filePath) != "" {
		raw, rErr := os.ReadFile(strings.TrimSpace(*filePath)) // #nosec G304 -- explicit CLI manifest path
		if rErr != nil {
			return rErr
		}
		m, err = capmanifest.ParseManifestJSON(raw)
		if err != nil {
			return err
		}
	}
	enf, err := capmanifest.NewEnforcer(m, pin)
	if err != nil {
		return err
	}
	buildPinMatches := false
	switch strings.ToLower(strings.TrimSpace(*profile)) {
	case "strict-readonly", "readonly", "verify-only":
		buildPinMatches = pin == buildinfo.PinnedCapabilityManifestStrictReadOnly
	case "operator", "agent", "memory":
		buildPinMatches = pin == buildinfo.PinnedCapabilityManifestOperator
	default:
		buildPinMatches = pin == buildinfo.PinnedCapabilityManifestJudge
	}
	if !buildPinMatches {
		return fmt.Errorf("%w: buildinfo pin diverges from capmanifest pin for profile %q", capmanifest.ErrManifestPinMismatch, *profile)
	}
	return printPrettyJSON(map[string]any{
		"ok":                true,
		"schema":            capmanifest.Domain,
		"profile":           *profile,
		"fingerprint":       enf.Fingerprint(),
		"buildPin":          pin,
		"capabilityCount":   len(m.Capabilities),
	})
}

func loadManifestArg(spec string) (*capmanifest.Manifest, error) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return nil, errors.New("manifest profile or file path is required")
	}
	if m, _, err := capmanifest.BuiltinManifestForProfile(s); err == nil {
		return m, nil
	}
	raw, err := os.ReadFile(s) // #nosec G304 -- explicit CLI manifest file path
	if err != nil {
		return nil, err
	}
	return capmanifest.ParseManifestJSON(raw)
}

func cmdOpsManifestDiff(args []string) error {
	fs := flag.NewFlagSet("ops manifest diff", flag.ContinueOnError)
	fromArg := fs.String("from", "strict-readonly", "Base manifest profile or JSON file")
	toArg := fs.String("to", "judge", "Target manifest profile or JSON file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	fromM, err := loadManifestArg(*fromArg)
	if err != nil {
		return fmt.Errorf("load -from: %w", err)
	}
	toM, err := loadManifestArg(*toArg)
	if err != nil {
		return fmt.Errorf("load -to: %w", err)
	}
	return printPrettyJSON(capmanifest.DiffManifests(fromM, toM))
}
