package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/sysutil"
)

const HeaderGateTicket = "X-BSV-Nektar-Gate-Ticket"

type persistedGateTicket struct {
	ServerURL       string `json:"serverUrl"`
	PrincipalPubHex string `json:"principalPubHex"`
	ClearanceRoot   string `json:"clearanceRoot"`
	Ticket          string `json:"ticket"`
	ExpiresAtUnix   int64  `json:"expiresAtUnix"`
}

var loopbackFastGateHTTPClient = &http.Client{
	Timeout: 600 * time.Millisecond,
	Transport: &http.Transport{
		MaxIdleConns:        8,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     30 * time.Second,
	},
}

func isLoopbackGateServer(targetServer string) bool {
	u, err := url.Parse(strings.TrimSpace(targetServer))
	if err != nil || !strings.EqualFold(u.Scheme, "http") {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(u.Hostname())) {
	case "127.0.0.1", "localhost", "::1":
		return true
	default:
		return false
	}
}

func gateTicketFilePath(credPath string) string {
	if strings.TrimSpace(credPath) == "" {
		return ""
	}
	return filepath.Clean(credPath) + ".ticket"
}

func loadWarmLoopbackGateTicket(targetServer, credPath, principalPubHex, clearanceRoot string) (string, bool) {
	if !isLoopbackGateServer(targetServer) || strings.TrimSpace(clearanceRoot) == "" {
		return "", false
	}
	p := gateTicketFilePath(credPath)
	if p == "" {
		return "", false
	}
	raw, err := os.ReadFile(p) // #nosec G304,G703 -- sibling .ticket path next to validated CLI credential file
	if err != nil || len(raw) == 0 {
		return "", false
	}
	var st persistedGateTicket
	if json.Unmarshal(raw, &st) != nil {
		return "", false
	}
	cleanSrv := strings.TrimRight(strings.TrimSpace(targetServer), "/")
	if !strings.EqualFold(strings.TrimRight(strings.TrimSpace(st.ServerURL), "/"), cleanSrv) ||
		!strings.EqualFold(strings.TrimSpace(st.PrincipalPubHex), strings.TrimSpace(principalPubHex)) ||
		!strings.EqualFold(strings.TrimSpace(st.ClearanceRoot), strings.TrimSpace(clearanceRoot)) ||
		strings.TrimSpace(st.Ticket) == "" ||
		time.Now().Unix()+2 >= st.ExpiresAtUnix {
		return "", false
	}
	return strings.TrimSpace(st.Ticket), true
}

func HasWarmLoopbackGateTicket(targetServer, credPath, principalPubHex, clearanceRoot string) bool {
	_, ok := loadWarmLoopbackGateTicket(targetServer, credPath, principalPubHex, clearanceRoot)
	return ok
}

func SaveLoopbackGateTicketFromHeader(credPath, principalPubHex, clearanceRoot, targetServer, rawTicket string) {
	tok := strings.TrimSpace(rawTicket)
	if tok == "" || !isLoopbackGateServer(targetServer) || strings.TrimSpace(clearanceRoot) == "" {
		return
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 5 || parts[0] != "v1" {
		return
	}
	expUnix, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil || expUnix <= time.Now().Unix() {
		return
	}
	dst := gateTicketFilePath(credPath)
	if dst == "" {
		return
	}
	rec := persistedGateTicket{
		ServerURL:       strings.TrimRight(strings.TrimSpace(targetServer), "/"),
		PrincipalPubHex: strings.ToLower(strings.TrimSpace(principalPubHex)),
		ClearanceRoot:   strings.ToLower(strings.TrimSpace(clearanceRoot)),
		Ticket:          tok,
		ExpiresAtUnix:   expUnix,
	}
	encoded, err := json.Marshal(rec)
	if err != nil {
		return
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		return
	}
	_ = sysutil.HardenSecretFileACL(tmp)
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return
	}
	_ = sysutil.HardenSecretFileACL(dst)
}

type FastGateAttempt struct {
	CredPath        string
	PrincipalPubHex string
	ClearanceRoot   string
	TargetServer    string
	TargetShard     string
	QueryAtom       string
	ProhibAtom      string
	JudgeBlock      string
	QueryFacts      []string
	ContextAttrs    map[string]string
}

func TryFastLoopbackGateJudge(ctx context.Context, a FastGateAttempt) ([]byte, bool) {
	tok, ok := loadWarmLoopbackGateTicket(a.TargetServer, a.CredPath, a.PrincipalPubHex, a.ClearanceRoot)
	if !ok {
		return nil, false
	}
	payload := map[string]any{
		"shard":                a.TargetShard,
		"queryAtom":            a.QueryAtom,
		"prohibitionQueryAtom": a.ProhibAtom,
		"queryFacts":           a.QueryFacts,
		"clearanceRoot":        a.ClearanceRoot,
		"contextAttrs":         a.ContextAttrs,
	}
	if a.JudgeBlock != "" {
		payload["ilangJudgeBlock"] = a.JudgeBlock
	}
	reqBody, err := json.Marshal(payload)
	if err != nil {
		return nil, false
	}
	reqCtx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, strings.TrimRight(a.TargetServer, "/")+"/v1/gate/fast", bytes.NewReader(reqBody)) // #nosec G704 -- loopback-verified TargetServer
	if err != nil {
		return nil, false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderGateTicket, tok)

	resp, err := loopbackFastGateHTTPClient.Do(req)
	if err != nil {
		return nil, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusUnauthorized {
			if p := gateTicketFilePath(a.CredPath); p != "" {
				_ = os.Remove(p)
			}
		}
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil || len(body) == 0 {
		return nil, false
	}
	return body, true
}
