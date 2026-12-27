package marketsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// CLIFlagArgs groups parsed `nektar market` CLI flags before constructing an MCPInput.
type CLIFlagArgs struct {
	Sub         string
	Positional  []string
	Space       string
	Seq         int64
	SeqsCSV     string
	Sats        uint64
	Title       string
	DomainsCSV  string
	HubsCSV     string
	EpochsRange string
	IntoSpace   string
	FragmentRef string
	Direction   string
	Limit       int
	DryRun      bool
	KeyRingMode bool
}

// IsCLIBoolFlag reports whether a `nektar market` CLI flag takes no value argument.
func IsCLIBoolFlag(tok string) bool {
	switch strings.TrimLeft(tok, "-") {
	case "json", "csv", "dry-run", "keyring", "mainnet", "testnet", "h", "help":
		return true
	default:
		return false
	}
}

func parseSpaceSeqArg(raw string) (string, int64) {
	sp, seqStr, ok := strings.Cut(strings.TrimSpace(raw), "#")
	if !ok {
		return strings.TrimSpace(raw), 0
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(seqStr), 10, 64)
	return strings.TrimSpace(sp), n
}

func splitCSVNonEmpty(raw string) []string {
	var out []string
	for p := range strings.SplitSeq(raw, ",") {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func applyPolicyCLIArgs(in *MCPInput, pos []string) error {
	in.Op = "show"
	if len(pos) > 0 {
		in.Op = strings.ToLower(strings.TrimSpace(pos[0]))
	}
	switch in.Op {
	case "show", "get", "export":
		return nil
	case "preset":
		if len(pos) < 2 {
			return errors.New("usage: nektar market policy preset <guardrail|open_creator|strict_buyer|free_zero_spend>")
		}
		in.Preset = strings.TrimSpace(pos[1])
		return nil
	case "import":
		if len(pos) < 2 {
			return errors.New("usage: nektar market policy import <file.policy.json>")
		}
		raw, err := os.ReadFile(filepath.Clean(pos[1]))
		if err != nil {
			return err
		}
		in.RawPolicy = string(raw)
		return nil
	case "check", "evaluate":
		in.Op = "check"
		if len(pos) > 1 {
			in.Query = strings.TrimSpace(pos[1])
		}
		return nil
	default:
		return fmt.Errorf("unknown market policy op %q (want show|preset|export|import|check)", in.Op)
	}
}

func applyBountyCLIArgs(in *MCPInput, pos []string, fragmentRef string) error {
	if len(pos) == 0 {
		return errors.New("usage: nektar market bounty <post|fulfill> <query|want-id>")
	}
	in.Op = strings.ToLower(strings.TrimSpace(pos[0]))
	if in.Op == "post" && len(pos) > 1 {
		in.Query = strings.TrimSpace(strings.Join(pos[1:], " "))
	} else if in.Op == "fulfill" && len(pos) > 1 {
		in.WantID = strings.TrimSpace(pos[1])
	}
	if fragmentRef != "" {
		fSpace, fSeq := parseSpaceSeqArg(fragmentRef)
		if fSpace != "" {
			in.Space = fSpace
		}
		if fSeq > 0 {
			in.Seq = fSeq
		}
	}
	return nil
}

// BuildCLIMCPInput converts parsed `nektar market` CLI arguments into a normalized MCPInput.
func BuildCLIMCPInput(a CLIFlagArgs) (MCPInput, error) {
	in := MCPInput{
		Action:      a.Sub,
		Space:       strings.TrimSpace(a.Space),
		Seq:         a.Seq,
		Title:       strings.TrimSpace(a.Title),
		Domains:     splitCSVNonEmpty(a.DomainsCSV),
		Hubs:        splitCSVNonEmpty(a.HubsCSV),
		PriceSats:   a.Sats,
		TargetSpace: strings.TrimSpace(a.IntoSpace),
		Direction:   strings.TrimSpace(a.Direction),
		Limit:       a.Limit,
		DryRun:      a.DryRun,
	}
	for _, tok := range splitCSVNonEmpty(a.SeqsCSV) {
		if n, err := strconv.ParseInt(tok, 10, 64); err == nil && n > 0 {
			in.Seqs = append(in.Seqs, n)
		}
	}
	if a.KeyRingMode {
		in.ProductKind = "keyring_pass"
	}
	if lo, hi, ok := strings.Cut(strings.TrimSpace(a.EpochsRange), ".."); ok {
		in.MinEpoch, _ = strconv.ParseUint(strings.TrimSpace(lo), 10, 64)
		in.MaxEpoch, _ = strconv.ParseUint(strings.TrimSpace(hi), 10, 64)
		in.ProductKind = "keyring_pass"
	}

	pos := a.Positional
	switch a.Sub {
	case "overview", "list", "status":
		in.Action = "overview"
	case "policy":
		return in, applyPolicyCLIArgs(&in, pos)
	case "publish":
		if len(pos) > 0 {
			pSpace, pSeq := parseSpaceSeqArg(pos[0])
			if in.Space == "" && pSpace != "" {
				in.Space = pSpace
			}
			if in.Seq == 0 && pSeq > 0 {
				in.Seq = pSeq
			}
		}
	case "retract":
		if len(pos) == 0 {
			return in, errors.New("usage: nektar market retract <offer-id>")
		}
		in.OfferID = strings.TrimSpace(pos[0])
	case "discover":
		if len(pos) > 0 {
			in.Query = strings.TrimSpace(strings.Join(pos, " "))
		}
	case "buy":
		if len(pos) == 0 {
			return in, errors.New("usage: nektar market buy <offer-id> [--into-space <space>]")
		}
		in.OfferID = strings.TrimSpace(pos[0])
	case "bounty":
		return in, applyBountyCLIArgs(&in, pos, a.FragmentRef)
	case "reclaim":
		if len(pos) == 0 {
			return in, errors.New("usage: nektar market reclaim <id>")
		}
		in.ID = strings.TrimSpace(pos[0])
	case "history":
	default:
		return in, fmt.Errorf("unknown market subcommand %q (run 'nektar market --help')", a.Sub)
	}
	return in, nil
}

// ProbeLoopbackHealthPID probes the standard loopback Rules port (:18420 main / :18430 testnet)
// so `nektar down` can still locate a running daemon if daemon.json is stale on Windows.
func ProbeLoopbackHealthPID(netName string) (pid int, baseURL, network string) {
	baseURL = "http://127.0.0.1:18420"
	if strings.EqualFold(strings.TrimSpace(netName), "testnet") || strings.EqualFold(strings.TrimSpace(netName), "test") {
		baseURL = "http://127.0.0.1:18430"
	}
	hc := &http.Client{Timeout: 3 * time.Second}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+"/v1/health", nil)
	if err != nil {
		return 0, "", ""
	}
	resp, err := hc.Do(req) //nolint:gosec // G704: fixed 127.0.0.1 loopback URL
	if err != nil {
		return 0, "", ""
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 0, "", ""
	}
	var health struct {
		OK      bool   `json:"ok"`
		PID     int    `json:"pid"`
		Network string `json:"network"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&health) != nil || !health.OK || health.PID <= 0 {
		return 0, "", ""
	}
	return health.PID, baseURL, health.Network
}
