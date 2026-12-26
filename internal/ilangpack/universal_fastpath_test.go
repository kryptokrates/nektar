package ilangpack

import (
	"slices"
	"testing"
)

func TestTryFastPathRuleSpecConversationalAndFolders(t *testing.T) {
	t.Run("conversational_desktop_access", func(t *testing.T) {
		spec, ok := TryFastPathRuleSpec("i want no agent to access files in the desktop", "personal")
		if !ok {
			t.Fatal("expected conversational desktop sentence to parse via fast-path")
		}
		if spec.Effect != "deny" || spec.SubjectScope != "all_agents" || spec.Space != "" {
			t.Fatalf("unexpected effect/subject/space: %+v", spec)
		}
		for _, wantCls := range []string{"file_read", "file_write", "file_delete"} {
			if !slices.Contains(spec.Classes, wantCls) {
				t.Fatalf("expected class %q in %+v", wantCls, spec.Classes)
			}
		}
		if len(spec.Targets) < 2 || spec.Targets[0].Pattern != "Desktop" {
			t.Fatalf("expected Desktop/desktop well-known folder targets, got %+v", spec.Targets)
		}
	})

	t.Run("dont_let_claude_read_env", func(t *testing.T) {
		spec, ok := TryFastPathRuleSpec("don't let claude read .env", "personal")
		if !ok {
			t.Fatal("expected don't let claude read .env to parse")
		}
		if spec.SubjectScope != "agent" || len(spec.Agents) != 1 || spec.Agents[0] != "claude" {
			t.Fatalf("expected agent claude, got %+v", spec)
		}
		if len(spec.Classes) != 1 || spec.Classes[0] != "file_read" || spec.Targets[0].Pattern != ".env" {
			t.Fatalf("expected file_read .env, got classes=%v targets=%+v", spec.Classes, spec.Targets)
		}
	})

	t.Run("ask_before_unlocking_vault_subpath", func(t *testing.T) {
		spec, ok := TryFastPathRuleSpec("ask before unlocking aws/prod/*", "personal")
		if !ok {
			t.Fatal("expected ask before unlocking aws/prod/* to parse")
		}
		if spec.Effect != "require_approval" || spec.ActionScope != "doors" {
			t.Fatalf("expected require_approval doors, got %+v", spec)
		}
		if len(spec.Targets) != 1 || spec.Targets[0].Match != "prefix" || spec.Targets[0].Pattern != "aws/prod/*" {
			t.Fatalf("expected prefix aws/prod/*, got %+v", spec.Targets)
		}
	})

	t.Run("space_scoping_preserved_when_not_folder", func(t *testing.T) {
		spec, ok := TryFastPathRuleSpec("block reading secrets.txt in archive", "personal")
		if !ok {
			t.Fatal("expected block reading secrets.txt in archive to parse")
		}
		if spec.Space != "archive" || spec.Targets[0].Pattern != "secrets.txt" {
			t.Fatalf("expected space=archive target=secrets.txt, got space=%q targets=%+v", spec.Space, spec.Targets)
		}
	})
}
