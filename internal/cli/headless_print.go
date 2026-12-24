package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode"
)

// SanitizeText strips control/ANSI escape characters from single-line console or UI labels.
func SanitizeText(raw string) string {
	var b strings.Builder
	inEsc := false
	for _, r := range raw {
		if inEsc {
			if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || r == '~' || r == '\a' {
				inEsc = false
			}
			continue
		}
		if r == 0x1b {
			inEsc = true
			continue
		}
		if r == '\n' || r == '\r' || r == '\t' {
			b.WriteByte(' ')
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(strings.Join(strings.Fields(b.String()), " "))
}

// CopyToClipboard copies text into the OS clipboard without CGO or third-party TUI modules.
func CopyToClipboard(ctx context.Context, text string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.CommandContext(ctx, "clip.exe")
	case "darwin":
		cmd = exec.CommandContext(ctx, "pbcopy")
	default:
		if p, err := exec.LookPath("wl-copy"); err == nil {
			cmd = exec.CommandContext(ctx, p)
		} else if p, err := exec.LookPath("xclip"); err == nil {
			cmd = exec.CommandContext(ctx, p, "-selection", "clipboard")
		} else {
			return errors.New("no clipboard utility found (install wl-copy or xclip)")
		}
	}
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}

// ReadOptionalPipeStdin reads piped stdin when non-interactive or explicitly requested via "-".
func ReadOptionalPipeStdin(in *os.File, force bool) string {
	if in == nil {
		return ""
	}
	if !force {
		fi, err := in.Stat()
		if err != nil || (fi.Mode()&os.ModeCharDevice) != 0 {
			return ""
		}
	}
	raw, _ := io.ReadAll(io.LimitReader(in, 256<<10))
	return strings.TrimSpace(string(raw))
}

// PrintOptions configures `nektar -p` headless search or offline receipt verification.
type PrintOptions struct {
	Version     string
	Input       string
	Limit       int
	AsJSON      bool
	MemoryURL   string
	MemoryToken string
	Out         io.Writer
	VerifyFn    func(tok string, jsonOut bool) error
}

// RunHeadlessPrint executes one-shot Memory search or offline `nektarr1.*` receipt verification (`nektar -p`).
func RunHeadlessPrint(ctx context.Context, opts PrintOptions) error {
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	q := strings.TrimSpace(opts.Input)
	if strings.HasPrefix(q, "nektarr1.") || strings.HasPrefix(q, "nektarp1.") {
		if opts.VerifyFn == nil {
			return errors.New("verify callback unavailable")
		}
		return opts.VerifyFn(q, opts.AsJSON)
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 10
	}
	body, _ := json.Marshal(map[string]any{
		"query":    q,
		"limit":    limit,
		"clientId": "cli",
	})
	hc := &http.Client{Timeout: 6 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(opts.MemoryURL, "/")+"/v1/recall", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if opts.MemoryToken != "" {
		req.Header.Set("Authorization", "Bearer "+opts.MemoryToken)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("brain daemon unreachable (%s) — start with `nektar up`", opts.MemoryURL)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("recall HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if opts.AsJSON {
		_, _ = fmt.Fprintln(out, strings.TrimSpace(string(raw)))
		return nil
	}
	var parsed struct {
		Notes []struct {
			Shard string `json:"shard"`
			Seq   int64  `json:"seq"`
			Path  string `json:"path"`
			Text  string `json:"text"`
		} `json:"notes"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return err
	}
	if len(parsed.Notes) == 0 {
		_, _ = fmt.Fprintln(out, "No matching notes found in Memory.")
		return nil
	}
	for _, n := range parsed.Notes {
		label := n.Shard
		if n.Path != "" {
			label += "/" + n.Path
		}
		_, _ = fmt.Fprintf(out, "[%s #%d]\n%s\n\n", label, n.Seq, strings.TrimSpace(n.Text))
	}
	return nil
}

// StreamMemoryEventsNDJSON streams live Memory activity from `/events` as newline-delimited JSON (`nektar --stream-json`).
func StreamMemoryEventsNDJSON(ctx context.Context, memoryURL, memoryToken string, out io.Writer) error {
	if out == nil {
		out = os.Stdout
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(memoryURL, "/")+"/events", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	if memoryToken != "" {
		req.Header.Set("Authorization", "Bearer "+memoryToken)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if payload, ok := strings.CutPrefix(line, "data:"); ok {
			p := strings.TrimSpace(payload)
			if p != "" {
				_, _ = fmt.Fprintln(out, p)
			}
		}
	}
	return sc.Err()
}

// FormatOneLineStatus formats the single-line shell / Claude Code `/statusline` summary (`nektar status --line`).
func FormatOneLineStatus(mode string, rulesOnline, brainOnline bool, totalNotes, driftedNotes int) string {
	if strings.TrimSpace(mode) == "" {
		mode = "Guardrail"
	}
	brainPart := "Memory stopped"
	if brainOnline {
		brainPart = fmt.Sprintf("Memory %d notes", totalNotes)
		if driftedNotes > 0 {
			brainPart += fmt.Sprintf(" (%d drifted)", driftedNotes)
		}
	}
	rulesPart := "Rules stopped"
	if rulesOnline {
		rulesPart = "Rules ARMED"
	}
	return fmt.Sprintf("nektar · %s · %s · %s", mode, brainPart, rulesPart)
}

// MapInitialSheetName normalizes a CLI `--tab` value to a Local Control Panel sheet ID.
func MapInitialSheetName(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "brain", "memory", "notes", "spaces", "2":
		return "brain"
	case "rules", "rule", "shield", "packs", "3":
		return "rules"
	case "sell":
		return "sell"
	case "market", "store", "wallet", "4":
		return "market"
	case "receipts", "proofs", "verify", "5":
		return "receipts"
	case "agents", "health", "6":
		return "agents"
	default:
		return ""
	}
}

// DockClientRecord mirrors one entry from `/v1/dock/clients`.
type DockClientRecord struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Docked bool   `json:"docked"`
}

// FetchDockClients queries connected AI clients from the local Memory daemon and joins armed pre-tool hooks.
func FetchDockClients(ctx context.Context, memoryURL, memoryToken string, armed []string) ([]DockClientRecord, []AgentSummary) {
	armedSet := make(map[string]bool, len(armed))
	for _, a := range armed {
		armedSet[strings.ToLower(strings.TrimSpace(a))] = true
	}
	var clients []DockClientRecord
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(memoryURL, "/")+"/v1/dock/clients", nil)
	if err == nil {
		if memoryToken != "" {
			req.Header.Set("Authorization", "Bearer "+memoryToken)
		}
		if resp, rErr := (&http.Client{Timeout: 2 * time.Second}).Do(req); rErr == nil {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
			_ = resp.Body.Close()
			var parsed struct {
				Clients []DockClientRecord `json:"clients"`
			}
			_ = json.Unmarshal(raw, &parsed)
			clients = parsed.Clients
		}
	}
	rows := make([]AgentSummary, 0, len(clients))
	for _, c := range clients {
		lbl := strings.TrimSpace(c.Label)
		if lbl == "" {
			lbl = c.ID
		}
		rows = append(rows, AgentSummary{
			Label:      lbl,
			Docked:     c.Docked,
			RulesArmed: armedSet[strings.ToLower(c.ID)] || armedSet[strings.ToLower(lbl)],
		})
	}
	return clients, rows
}
