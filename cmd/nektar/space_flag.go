package main

import "strings"

// normalizeSpaceFlags lets every command accept the user-facing `--space <name>` (and `-space`,
// `--space=<name>`) as an alias of the historical `-memory` flag, without touching each FlagSet.
// Arguments after a bare `--` terminator are left untouched.
func normalizeSpaceFlags(args []string) []string {
	out := make([]string, 0, len(args))
	for i, a := range args {
		if a == "--" {
			return append(out, args[i:]...)
		}
		switch {
		case a == "--space" || a == "-space":
			out = append(out, "-memory")
		case strings.HasPrefix(a, "--space="):
			out = append(out, "-memory="+strings.TrimPrefix(a, "--space="))
		case strings.HasPrefix(a, "-space="):
			out = append(out, "-memory="+strings.TrimPrefix(a, "-space="))
		default:
			out = append(out, a)
		}
	}
	return out
}
