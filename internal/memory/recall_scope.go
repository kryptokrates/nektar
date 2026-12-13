package memory

import "context"

type recallScopeKey struct{}

type recallScope struct {
	allow      func(string) bool
	hidePaused bool
}

// WithRecallScope attaches a per-caller Space filter to ctx. Every RecallAllShards made while serving
// that request (recall, groundedAnswer, catch-up) honors it unless RecallInput sets its own filter.
// Used by the server to scope connected AI apps to their DockGrant.
func WithRecallScope(ctx context.Context, allow func(string) bool, hidePaused bool) context.Context {
	return context.WithValue(ctx, recallScopeKey{}, recallScope{allow: allow, hidePaused: hidePaused})
}

func applyRecallScope(ctx context.Context, in *RecallInput) {
	sc, ok := ctx.Value(recallScopeKey{}).(recallScope)
	if !ok {
		return
	}
	if in.AllowShard == nil {
		in.AllowShard = sc.allow
	}
	if sc.hidePaused {
		in.HidePaused = true
	}
}
