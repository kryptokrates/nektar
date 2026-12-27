package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/eventbus"
	"github.com/kryptokrates/nektar/internal/judge"
)

func (a *App) registerJudgeEventsRoute(mux *http.ServeMux) {
	mux.Handle("GET /events", a.withOperatorAuth(http.HandlerFunc(a.handleJudgeEventsSSE)))
}

// publishTopicEvent emits a secret-free invalidation/activity event onto the Judge EventBus
// so connected localapp panels update reactively without polling loops.
func (a *App) publishTopicEvent(topic, kind string, payload any) {
	if a == nil || a.mem == nil {
		return
	}
	if bus := a.mem.EventBus(); bus != nil {
		bus.Publish(topic, kind, payload)
	}
}

// publishAdjudicationEvent broadcasts a secret-free adjudication summary onto the local Judge EventBus
// so the native localapp Control Panel sees every live rule check and verdict in real time.
// Zero raw command strings, file paths, or secret payloads are included.
func (a *App) publishAdjudicationEvent(in judge.AdjudicateInput, res *judge.AdjudicateResult) {
	if a == nil || a.mem == nil || res == nil || in.ZeroRetention {
		return
	}
	bus := a.mem.EventBus()
	if bus == nil {
		return
	}
	agent := ""
	toolClass := ""
	isGateCall := false
	if len(in.ContextAttrs) > 0 {
		agent = strings.TrimSpace(in.ContextAttrs["gate_harness"])
		toolClass = strings.TrimSpace(in.ContextAttrs["gate_tool_class"])
		isGateCall = agent != "" || toolClass != ""
	}
	if agent == "" {
		agent = "judge"
	}
	verdictLower := strings.ToLower(string(res.Verdict))
	nowUnix := time.Now().Unix()
	payload := map[string]any{
		"agent":        agent,
		"shard":        res.Shard,
		"ruleSpace":    res.Shard,
		"verdict":      string(res.Verdict),
		"decision":     string(res.Verdict),
		"toolClass":    toolClass,
		"derivedTier":  res.DerivedTier,
		"denialSource": res.DenialSource,
		"escalationId": res.EscalationID,
		"atUnix":       nowUnix,
	}
	if res.ReceiptToken != "" {
		tok := res.ReceiptToken
		if len(tok) > 28 {
			tok = tok[:28]
		}
		payload["receipt"] = tok
	}
	bus.Publish("adjudication:"+res.Shard, verdictLower, payload)
	if isGateCall {
		bus.Publish("gate", verdictLower, payload)
	}
}

func (a *App) handleJudgeEventsSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	_, _ = fmt.Fprintf(w, "data: {\"topic\":\"connected\",\"kind\":\"judge\",\"app\":\"nektar\"}\n\n")
	flusher.Flush()

	var bus *eventbus.Bus
	if a.mem != nil {
		bus = a.mem.EventBus()
	}
	if bus == nil {
		<-r.Context().Done()
		return
	}
	sub := bus.Subscribe([]string{"*"}, 64)
	defer sub.Close()

	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			_, _ = fmt.Fprintf(w, ": keepalive\n\n")
			flusher.Flush()
		case ev, ok := <-sub.Events():
			if !ok {
				return
			}
			// Emit unnamed data frames so browser EventSource.onmessage receives every topic.
			b, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", string(b))
			flusher.Flush()
		}
	}
}
