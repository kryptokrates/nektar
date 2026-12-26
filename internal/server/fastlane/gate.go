package fastlane

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"

	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/sysutil"
	"github.com/kryptokrates/nektar/internal/judge"
)

const (
	HeaderGateTicket = "X-BSV-Nektar-Gate-Ticket"
	gateTicketTTL    = 5 * time.Minute
)

type cachedKR struct {
	kr        *lattice.KeyRing
	expiresAt time.Time
}

type FastGateRequest struct {
	Shard                string            `json:"shard"`
	QueryAtom            string            `json:"queryAtom"`
	ProhibitionQueryAtom string            `json:"prohibitionQueryAtom,omitempty"`
	QueryFacts           []string          `json:"queryFacts,omitempty"`
	ClearanceRoot        string            `json:"clearanceRoot"`
	ContextAttrs         map[string]string `json:"contextAttrs,omitempty"`
	ILangJudgeBlock      string            `json:"ilangJudgeBlock,omitempty"`
}

// TicketVault manages per-boot loopback HMAC gate tickets and cached verified KeyRings.
type TicketVault struct {
	secret [32]byte
	cache  *lru.Cache[string, cachedKR]
}

func NewTicketVault() *TicketVault {
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		key = sha256.Sum256(fmt.Appendf(nil, "nektar-gate-fallback:%d", time.Now().UnixNano()))
	}
	c, _ := lru.New[string, cachedKR](256)
	return &TicketVault{secret: key, cache: c}
}

func cacheKey(principalPubHex, clearanceRoot string) string {
	return strings.ToLower(strings.TrimSpace(principalPubHex)) + ":" + strings.ToLower(strings.TrimSpace(clearanceRoot))
}

func (v *TicketVault) sign(principalPubHex, clearanceRoot string, expUnix int64) string {
	p := strings.ToLower(strings.TrimSpace(principalPubHex))
	cr := strings.ToLower(strings.TrimSpace(clearanceRoot))
	payload := fmt.Sprintf("v1.%s.%s.%d", p, cr, expUnix)
	mac := hmac.New(sha256.New, v.secret[:])
	_, _ = mac.Write([]byte("nektar:gate-ticket:v1:"))
	_, _ = mac.Write([]byte(payload))
	return payload + "." + hex.EncodeToString(mac.Sum(nil))
}

func (v *TicketVault) verify(rawTicket string, nowUnix int64) (string, string, bool) {
	parts := strings.Split(strings.TrimSpace(rawTicket), ".")
	if len(parts) != 5 || parts[0] != "v1" {
		return "", "", false
	}
	p := strings.ToLower(strings.TrimSpace(parts[1]))
	cr := strings.ToLower(strings.TrimSpace(parts[2]))
	expUnix, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil || p == "" || cr == "" || nowUnix > expUnix {
		return "", "", false
	}
	gotSig, err := hex.DecodeString(parts[4])
	if err != nil || len(gotSig) != sha256.Size {
		return "", "", false
	}
	payload := fmt.Sprintf("v1.%s.%s.%d", p, cr, expUnix)
	mac := hmac.New(sha256.New, v.secret[:])
	_, _ = mac.Write([]byte("nektar:gate-ticket:v1:"))
	_, _ = mac.Write([]byte(payload))
	if !hmac.Equal(gotSig, mac.Sum(nil)) {
		return "", "", false
	}
	return p, cr, true
}

func (v *TicketVault) MaybeIssueTicket(w http.ResponseWriter, r *http.Request, kr *lattice.KeyRing, authed, isOperator bool, callerPubHex string) {
	if v == nil || v.cache == nil || kr == nil || r == nil || !authed || !sysutil.IsStrictDirectLoopback(r) {
		return
	}
	principalPub := strings.ToLower(strings.TrimSpace(kr.Scope.PrincipalPubHex))
	if !isOperator && (callerPubHex == "" || !strings.EqualFold(callerPubHex, principalPub)) {
		return
	}
	cr := strings.ToLower(strings.TrimSpace(kr.ClearanceRoot))
	if principalPub == "" || cr == "" {
		return
	}
	exp := time.Now().Add(gateTicketTTL)
	v.cache.Add(cacheKey(principalPub, cr), cachedKR{kr: kr, expiresAt: exp})
	w.Header().Set(HeaderGateTicket, v.sign(principalPub, cr, exp.Unix()))
}

type ServeGateDeps struct {
	Metered          bool
	Mem              *judge.Service
	IsLoopbackHost   func(string) bool
	WriteCapErr      func(http.ResponseWriter, error)
	PublishAdjEvent  func(judge.AdjudicateInput, *judge.AdjudicateResult)
}

func writeJSON(w http.ResponseWriter, code int, val any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(val)
}

func (v *TicketVault) ServeFastGate(w http.ResponseWriter, r *http.Request, d ServeGateDeps) {
	if !sysutil.IsStrictDirectLoopback(r) || (d.IsLoopbackHost != nil && !d.IsLoopbackHost(r.Host)) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "fast gate ticket endpoint is restricted to direct loopback",
			"code":  "ERR_LOOPBACK_ONLY",
		})
		return
	}
	if d.Metered || v == nil || v.cache == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "full BRC-104 adjudication required", "code": "ERR_GATE_TICKET_MISS"})
		return
	}
	principalPub, clearanceRoot, ok := v.verify(r.Header.Get(HeaderGateTicket), time.Now().Unix())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or expired gate ticket", "code": "ERR_GATE_TICKET_MISS"})
		return
	}
	var req FastGateRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if !strings.EqualFold(strings.TrimSpace(req.ClearanceRoot), clearanceRoot) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "gate ticket clearanceRoot mismatch", "code": "ERR_GATE_TICKET_MISS"})
		return
	}
	ent, cached := v.cache.Get(cacheKey(principalPub, clearanceRoot))
	if !cached || ent.kr == nil || !time.Now().Before(ent.expiresAt) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "gate KeyRing session evicted", "code": "ERR_GATE_TICKET_MISS"})
		return
	}
	if err := d.Mem.VerifyActiveKeyRingForCaller(r.Context(), ent.kr, principalPub); err != nil {
		if errors.Is(err, judge.ErrCredentialRevoked) && d.WriteCapErr != nil {
			d.WriteCapErr(w, err)
			return
		}
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error(), "code": "ERR_GATE_TICKET_MISS"})
		return
	}
	exportFalse := false
	isFastReadOnly := strings.EqualFold(strings.TrimSpace(req.ContextAttrs["gate_tool_class"]), "file_read") &&
		strings.TrimSpace(req.ILangJudgeBlock) == ""
	in := judge.AdjudicateInput{
		Shard:                     req.Shard,
		QueryAtom:                 req.QueryAtom,
		ProhibitionQueryAtom:      req.ProhibitionQueryAtom,
		QueryFacts:                req.QueryFacts,
		KeyRing:                   ent.kr,
		ContextAttrs:              req.ContextAttrs,
		ILangJudgeBlock:           req.ILangJudgeBlock,
		ExportBundle:              &exportFalse,
		RequireExplicitKeyRing:    true,
		AuthenticatedCallerPubHex: principalPub,
		ReadOnlyFastGate:          isFastReadOnly,
	}
	res, err := d.Mem.Adjudicate(r.Context(), in)
	if err != nil {
		if d.WriteCapErr != nil {
			d.WriteCapErr(w, err)
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if d.PublishAdjEvent != nil {
		d.PublishAdjEvent(in, res)
	}
	writeJSON(w, http.StatusOK, res)
}
