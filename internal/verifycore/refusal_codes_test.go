package verifycore

import "testing"

func TestClassifyRefusalCodeAndExitCodes(t *testing.T) {
	cases := []struct {
		reason   string
		wantCode string
		wantExit int
	}{
		{"", "", 0},
		{"witness UTXO spent by tx deadbeef", RefusalRetracted, 3},
		{"artifact retracted on-chain", RefusalRetracted, 3},
		{"expected issuer pubkey 02aa does not match 03bb", RefusalUntrusted, 4},
		{"cross-network artifact: receipt network testnet does not match verifier network main", RefusalNetwork, 3},
		{"trajectory faithfulness failed: file modified after last verify pass", RefusalTrajectory, 3},
		{"policy forbid rule triggered (git push --force)", RefusalPolicy, 2},
		{"replay nonce already consumed", RefusalReplay, 3},
		{"SPV BUMP merkle proof invalid against block header", RefusalBump, 3},
		{"invalid ECDSA signature on receipt", RefusalSig, 3},
		{"AuditBundle hash mismatch (tampered)", RefusalTampered, 3},
		{"open zip: unexpected EOF (truncated)", RefusalParse, 3},
	}
	for _, tc := range cases {
		got := ClassifyRefusalCode(tc.reason)
		if got != tc.wantCode {
			t.Errorf("ClassifyRefusalCode(%q) = %q, want %q", tc.reason, got, tc.wantCode)
		}
		if exit := ExitCodeForRefusal(got); exit != tc.wantExit {
			t.Errorf("ExitCodeForRefusal(%q) = %d, want %d", got, exit, tc.wantExit)
		}
	}
}
