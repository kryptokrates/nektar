package main

import (
	"os"
	"path/filepath"
	"strings"
)

func isStdoutTTY() bool {
	if os.Getenv("NEKTAR_FORCE_TTY") == "1" {
		return true
	}
	if os.Getenv("NEKTAR_NO_TTY") == "1" {
		return false
	}
	fi, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

func readCompanionBearerToken(netName string) string {
	for _, k := range []string{"NEKTAR_MEMORY_TOKEN", "NEKTAR_HTTP_TOKEN"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	home, _ := os.UserHomeDir()
	sub := "main"
	if strings.EqualFold(strings.TrimSpace(netName), "testnet") {
		sub = "test"
	} else if strings.EqualFold(strings.TrimSpace(netName), "regtest") {
		sub = "regtest"
	}
	raw, err := os.ReadFile(filepath.Join(home, ".nektar-memory", sub, "http-token")) //nolint:gosec // standard local companion token path
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}
