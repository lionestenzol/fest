package gates

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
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

// materializeCited writes the file a Receipt cites under repoRoot and sets its mtime, so
// a drift case can place the cited code before (fresh) or after (drifted) produced_at.
func materializeCited(t *testing.T, repoRoot, rel string, mtime time.Time) {
	t.Helper()
	p := filepath.Join(repoRoot, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir cited: %v", err)
	}
	if err := os.WriteFile(p, []byte("package gates\n"), 0o644); err != nil {
		t.Fatalf("write cited: %v", err)
	}
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatalf("chtimes cited: %v", err)
	}
}

// receiptProducedAt is the produced_at stamp shared by the fixtures below; drift cases
// set the cited file's mtime relative to it (− = fresh, + = edited-after = stale).
const receiptProducedAt = "2026-06-28T00:00:00+00:00"

// A passing seam.v1 verify Receipt fixture (matches atlas-map-api seam.py:57-68:
// seam_version/tool/sha256/produced_at/status/data). data.verdict=="verified" and it
// cites evaluator.go:84 — which the fresh/drifted cases materialize with a set mtime.
const passingReceipt = `{"seam_version":"seam.v1","tool":"code-recon","op":"verify","sha256":"abc123","produced_at":"2026-06-28T00:00:00+00:00","status":"ok","data":{"claim":"DoD proven","mode":"verify","command":"rg -n foo","file_line":"evaluator.go:84","confidence":"high","verdict":"verified"}}`

// A busted Receipt: verify ran but the claim did not hold (verdict busted, status error).
const bustedReceipt = `{"seam_version":"seam.v1","tool":"code-recon","op":"verify","sha256":"def456","produced_at":"2026-06-28T00:00:00+00:00","status":"error","data":{"claim":"DoD proven","mode":"verify","command":"rg -n foo","file_line":"","confidence":"low","verdict":"busted"}}`

// An uncited verified Receipt: status ok + verdict verified but file_line is null, so its
// freshness cannot be proven — fail-closed (no citation to re-recon).
const uncitedReceipt = `{"seam_version":"seam.v1","tool":"code-recon","op":"verify","sha256":"f00d99","produced_at":"2026-06-28T00:00:00+00:00","status":"ok","data":{"claim":"DoD proven","mode":"verify","command":"rg -n foo","file_line":null,"confidence":"high","verdict":"verified"}}`

func TestEvaluateForTask_ReconVerifyGate(t *testing.T) {
	produced, perr := time.Parse(time.RFC3339, receiptProducedAt)
	if perr != nil {
		t.Fatalf("parse fixture produced_at: %v", perr)
	}

	tests := []struct {
		name          string
		ledgerLines   []string // nil => no ledger written at all
		citedFile     string   // rel path to materialize ("" => create no cited file)
		driftedMtime  bool     // true => cited file mtime AFTER produced_at (drift)
		wantPassed    bool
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
			name:          "c_fresh_receipt_passes",
			ledgerLines:   []string{passingReceipt},
			citedFile:     "evaluator.go", // mtime before produced_at => fresh
			driftedMtime:  false,
			wantPassed:    true,
			wantReconFail: false,
		},
		{
			name:          "d_drifted_receipt_fails",
			ledgerLines:   []string{passingReceipt},
			citedFile:     "evaluator.go", // mtime after produced_at => code drifted
			driftedMtime:  true,
			wantPassed:    false,
			wantReconFail: true,
		},
		{
			name:          "e_missing_cited_file_fails",
			ledgerLines:   []string{passingReceipt},
			citedFile:     "", // cited evaluator.go never created => moved/deleted
			wantPassed:    false,
			wantReconFail: true,
		},
		{
			name:          "f_uncited_verified_fails",
			ledgerLines:   []string{uncitedReceipt},
			citedFile:     "",
			wantPassed:    false,
			wantReconFail: true,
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

			if tc.citedFile != "" {
				mt := produced.Add(-time.Hour)
				if tc.driftedMtime {
					mt = produced.Add(time.Hour)
				}
				materializeCited(t, repoRoot, tc.citedFile, mt)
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
