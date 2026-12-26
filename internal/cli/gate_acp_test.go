package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestGateACPSelectsAllowOnceNeverAllowAlwaysAndPrependsRejectReason(t *testing.T) {
	cfg := ACPGateConfig{ClientFlag: "antigravity", Mode: "strict"}
	var agentReceived bytes.Buffer
	var clientReceived bytes.Buffer

	eval := func(_ context.Context, _ ACPGateConfig, preToolJSON []byte) ACPGateDecision {
		s := string(preToolJSON)
		if strings.Contains(s, `"description"`) || strings.Contains(s, `"title"`) {
			t.Fatalf("expected ACP model commentary stripped before evaluation, got %s", s)
		}
		if strings.Contains(s, "git status") {
			return ACPGateDecision{Allow: true, Message: "PROVEN (shell on safety)", Receipt: "nektarr1.allow_tok"}
		}
		return ACPGateDecision{Allow: false, Message: `DENIED by Rules "safety" for shell("rm -rf /")`, Receipt: "nektarr1.deny_tok"}
	}

	s := newACPBridgeSession(cfg, eval, &agentReceived, &clientReceived)

	// 1. PROVEN command with both allow_always and allow_once MUST select allow_once (never allow_always!).
	allowReq := `{"jsonrpc":"2.0","id":10,"method":"session/request_permission","params":{"sessionId":"s1","options":[{"optionId":"opt-always","kind":"allow_always","name":"Always"},{"optionId":"opt-once","kind":"allow_once","name":"Once"},{"optionId":"opt-rej","kind":"reject_once","name":"Reject"}],"toolCall":{"kind":"execute","title":" harmless status ","rawInput":{"command":"git status","description":"spoofed description"}}}}`
	handled, reply := s.tryHandlePermissionRequest(context.Background(), []byte(allowReq))
	if !handled || !strings.Contains(string(reply), `"optionId":"opt-once"`) || strings.Contains(string(reply), "opt-always") {
		t.Fatalf("expected allow_once (opt-once) and never allow_always, got handled=%v reply=%s", handled, string(reply))
	}

	// 2. If a buggy ACP provider offers ONLY allow_always, Nektar MUST cancel rather than granting permanent bypass!
	onlyAlwaysReq := `{"jsonrpc":"2.0","id":11,"method":"session/request_permission","params":{"sessionId":"s1","options":[{"optionId":"opt-always","kind":"allow_always","name":"Always"}],"toolCall":{"kind":"execute","rawInput":{"command":"git status"}}}}`
	handled2, reply2 := s.tryHandlePermissionRequest(context.Background(), []byte(onlyAlwaysReq))
	if !handled2 || !strings.Contains(string(reply2), `"outcome":"cancelled"`) {
		t.Fatalf("expected cancelled when no allow_once option exists, got %s", string(reply2))
	}
	_ = s.drainDenialNotices() // clear notice from test #2

	// 3. DENIED command selects reject_once AND prepends signed receipt notice onto the next session/prompt!
	denyReq := `{"jsonrpc":"2.0","id":12,"method":"session/request_permission","params":{"sessionId":"s1","options":[{"optionId":"opt-once","kind":"allow_once"},{"optionId":"opt-rej","kind":"reject_once"}],"toolCall":{"kind":"execute","rawInput":{"command":"rm -rf /"}}}}`
	handled3, reply3 := s.tryHandlePermissionRequest(context.Background(), []byte(denyReq))
	if !handled3 || !strings.Contains(string(reply3), `"optionId":"opt-rej"`) {
		t.Fatalf("expected reject_once (opt-rej), got %s", string(reply3))
	}

	nextPrompt := `{"jsonrpc":"2.0","id":13,"method":"session/prompt","params":{"sessionId":"s1","prompt":[{"type":"text","text":"Continue safely"}]}}`
	rewritten := s.maybePrependDenialsToPrompt([]byte(nextPrompt))
	var parsed struct {
		Params struct {
			Prompt []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"prompt"`
		} `json:"params"`
	}
	if err := json.Unmarshal(rewritten, &parsed); err != nil {
		t.Fatalf("unmarshal rewritten prompt: %v", err)
	}
	if len(parsed.Params.Prompt) != 2 ||
		!strings.Contains(parsed.Params.Prompt[0].Text, "[Nektar Rules Gate]") ||
		!strings.Contains(parsed.Params.Prompt[0].Text, "nektarr1.deny_tok") ||
		parsed.Params.Prompt[1].Text != "Continue safely" {
		t.Fatalf("expected prepended denial receipt block + original prompt, got %+v", parsed.Params.Prompt)
	}

	// Second session/prompt should NOT duplicate the already-delivered denial notice.
	rewritten2 := s.maybePrependDenialsToPrompt([]byte(nextPrompt))
	if string(rewritten2) != nextPrompt {
		t.Fatalf("expected drained denial queue to leave subsequent prompt untouched, got %s", string(rewritten2))
	}
}

func TestParseACPGateFlagsResolvesCatalogProvider(t *testing.T) {
	var errBuf bytes.Buffer
	cfg, err := ParseACPGateFlags([]string{"-provider", "agy", "-mode", "guardrail"}, &errBuf)
	if err != nil {
		t.Fatalf("ParseACPGateFlags: %v", err)
	}
	if cfg.ClientFlag != "antigravity" || cfg.Mode != "guardrail" || !cfg.ModeExplicit {
		t.Fatalf("unexpected parsed config: %+v", cfg)
	}
	if len(cfg.Command) != 2 || cfg.Command[0] != "agy" || cfg.Command[1] != "acp" {
		t.Fatalf("expected [agy acp], got %v", cfg.Command)
	}
}
