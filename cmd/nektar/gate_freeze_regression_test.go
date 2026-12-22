package main

import "testing"

func TestSelfProtectedGateTargetHardeningH05(t *testing.T) {
	blocked := []normalizedGateAction{
		{ToolClass: "file_read", Target: "/workspace/app/.env"},
		{ToolClass: "file_read", Target: "/workspace/app/.env.production"},
		{ToolClass: "file_write", Target: "/home/alice/.nektar/main/wallet/identity.json"},
		{ToolClass: "file_read", Target: "/home/alice/.nektar/main/wallet/wallet.sqlite"},
		{ToolClass: "file_read", Target: "/home/alice/.nektar/main/operator-token"},
		{ToolClass: "file_read", Target: "/home/alice/.nektar/main/api-token"},
		{ToolClass: "file_read", Target: "/home/alice/.nektar/main/dock-token"},
		{ToolClass: "file_read", Target: "/home/alice/.nektar-memory/main/http-token"},
		{ToolClass: "shell", Target: "nektar ops service stop"},
		{ToolClass: "shell", Target: "nektar.exe ops service uninstall"},
	}
	for _, act := range blocked {
		if ok, _ := isSelfProtectedGateTarget(act, "", ""); !ok {
			t.Errorf("H-05 regression: expected self-protection fence to block %+v", act)
		}
	}

	allowed := []normalizedGateAction{
		{ToolClass: "file_read", Target: "/workspace/app/.env.example"},
		{ToolClass: "file_read", Target: "/workspace/app/.env.sample"},
		{ToolClass: "file_read", Target: "/workspace/app/.env.template"},
		{ToolClass: "file_read", Target: "/workspace/app/README.md"},
		{ToolClass: "shell", Target: "nektar status"},
	}
	for _, act := range allowed {
		if ok, reason := isSelfProtectedGateTarget(act, "", ""); ok {
			t.Errorf("H-05 false positive: unexpected fence block on %+v (%s)", act, reason)
		}
	}
}
