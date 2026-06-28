package gates

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// writeReconLedger writes a .audit/recon-ledger.jsonl file under repoRoot with the
// given lines (one seam.v1 Receipt JSON object per line) and returns its path.
func writeReconLedger(t *testing.T, repoRoot string, lines ...string) string {
	t.Helper()
	auditDir := filepath.Join(repoRoot, ".audit")
	if err := os.MkdirAll(auditDir, 0o755); err != nil {
		t.Fatalf("mkdir .audit: %v", err)
	}
	ledgerPath := filepath.Join(auditDir, "recon-ledger.jsonl")
	content := ""
	for _, l := range lines {
		content += l + "\n"
	}
	if err := os.WriteFile(ledgerPath, []byte(content), 0o644); err != nil {
		t.Fatalf("write ledger: %v", err)
	}
	return ledgerPath
}

// writeTaskFile writes a minimal, marker-clean task .md (so the markers gate passes
// and only the recon_verify gate is under test) and returns its path.
func writeTaskFile(t *testing.T, dir string) string {
	t.Helper()
	taskPath := filepath.Join(dir, "01_some_task.md")
	body := "---\nfest_type: task\nfest_id: 01_some_task.md\n---\n\n" +
		"# Task: some task\n\n## Done When\n\n- [ ] DoD proven by a code-recon verify Receipt\n"
	if err := os.WriteFile(taskPath, []byte(body), 0o644); err != nil {
		t.Fatalf("write task: %v", err)
	}
	return taskPath
}

// A passing seam.v1 verify Receipt fixture (matches atlas-map-api seam.py:57-68:
// seam_version/tool/sha256/produced_at/status/data). data.verdict=="verified".
const passingReceipt = `{"seam_version":"seam.v1","tool":"code-recon","op":"verify","sha256":"abc123","produced_at":"2026-06-28T00:00:00+00:00","status":"ok","data":{"claim":"DoD proven","mode":"verify","command":"rg -n foo","file_line":"evaluator.go:84","confidence":"high","verdict":"verified"}}`

// A busted Receipt: verify ran but the claim did not hold (verdict busted, status error).
const bustedReceipt = `{"seam_version":"seam.v1","tool":"code-recon","op":"verify","sha256":"def456","produced_at":"2026-06-28T00:00:00+00:00","status":"error","data":{"claim":"DoD proven","mode":"verify","command":"rg -n foo","file_line":"","confidence":"low","verdict":"busted"}}`

func TestEvaluateForTask_ReconVerifyGate(t *testing.T) {
	tests := []struct {
		name         string
		ledgerLines  []string // nil => no ledger written at all
		wantPassed   bool
		wantReconFail bool
	}{
		{
			name:          "a_no_ledger_fails_closed",
			ledgerLines:   nil,
			wantPassed:    false,
			wantReconFail: true,
		},
		{
			name:          "b_busted_receipt_fails",
			ledgerLines:   []string{bustedReceipt},
			wantPassed:    false,
			wantReconFail: true,
		},
		{
			name:          "c_passing_receipt_passes",
			ledgerLines:   []string{passingReceipt},
			wantPassed:    true,
			wantReconFail: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repoRoot := t.TempDir()
			// The gate resolves <repo> from the cwd where `fest task completed` runs.
			t.Chdir(repoRoot)

			if tc.ledgerLines != nil {
				writeReconLedger(t, repoRoot, tc.ledgerLines...)
			}

			taskPath := writeTaskFile(t, repoRoot)

			e := NewGateEvaluator(repoRoot, repoRoot, repoRoot)
			result, err := e.EvaluateForTask(context.Background(), taskPath)
			if err != nil {
				t.Fatalf("EvaluateForTask error: %v", err)
			}

			if result.Passed != tc.wantPassed {
				t.Errorf("Passed = %v, want %v (failed gates: %+v)", result.Passed, tc.wantPassed, result.FailedGates)
			}

			gotReconFail := false
			for _, f := range result.FailedGates {
				if f.GateID == "recon_verify" {
					gotReconFail = true
				}
			}
			if gotReconFail != tc.wantReconFail {
				t.Errorf("recon_verify in FailedGates = %v, want %v", gotReconFail, tc.wantReconFail)
			}
		})
	}
}
