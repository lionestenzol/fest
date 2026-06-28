package gates

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
)

// reconLedgerRelPath is the .audit sidecar the code-recon verify mode appends
// seam.v1 Receipts to (mirrors orient.mjs writing .audit/delta-scp-map.json).
const reconLedgerRelPath = ".audit/recon-ledger.jsonl"

// seamReceipt is the subset of the seam.v1 Receipt this gate reads.
// Shape mirrors atlas-map-api seam.py:57-68 (seam_version/tool/sha256/produced_at/
// status/data) — we do NOT invent a new content-addressed format, we read the existing one.
type seamReceipt struct {
	SeamVersion string          `json:"seam_version"`
	Tool        string          `json:"tool"`
	Op          string          `json:"op"`
	SHA256      string          `json:"sha256"`
	ProducedAt  string          `json:"produced_at"`
	Status      string          `json:"status"`
	Data        seamReceiptData `json:"data"`
}

// seamReceiptData is the verify mode's payload (claim/mode/command/file_line/
// confidence/verdict). Only status+verdict are load-bearing for the pass/fail decision.
type seamReceiptData struct {
	Claim      string `json:"claim"`
	Mode       string `json:"mode"`
	Command    string `json:"command"`
	FileLine   string `json:"file_line"`
	Confidence string `json:"confidence"`
	Verdict    string `json:"verdict"`
}

// evaluateReconVerifyGate is fail-closed: it returns a *GateFailure unless the
// repo's .audit/recon-ledger.jsonl carries at least one seam.v1 verify Receipt
// with status "ok" AND data.verdict "verified". A missing/empty ledger, a parse
// failure, or only error/busted Receipts all block completion — no done without proof.
//
// The repo root is resolved from the working directory where `fest task completed`
// runs (the target project), matching how a user invokes fest inside their repo.
func (e *GateEvaluator) evaluateReconVerifyGate(ctx context.Context, _ string) *GateFailure {
	if err := ctx.Err(); err != nil {
		return reconFailure("evaluation cancelled before reading the recon ledger")
	}

	repoRoot, err := os.Getwd()
	if err != nil {
		return reconFailure("could not resolve repository root to locate " + reconLedgerRelPath)
	}
	ledgerPath := filepath.Join(repoRoot, reconLedgerRelPath)

	f, err := os.Open(ledgerPath)
	if err != nil {
		// Fail-closed: absent ledger means no proof was produced.
		return reconFailure("no code-recon verify ledger at " + reconLedgerRelPath +
			" (run code-recon verify to produce a seam.v1 Receipt for this DoD)")
	}
	defer func() { _ = f.Close() }()

	found := false
	scanner := bufio.NewScanner(f)
	// Receipts can be long (embedded command + file_line); raise the line cap.
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var r seamReceipt
		if err := json.Unmarshal(line, &r); err != nil {
			// Skip malformed lines rather than crashing; an unparseable line is not proof.
			continue
		}
		if r.SeamVersion == "seam.v1" && r.Status == "ok" && r.Data.Verdict == "verified" {
			found = true
			break
		}
	}

	if !found {
		return reconFailure("no passing code-recon verify Receipt (status \"ok\" + verdict \"verified\") " +
			"in " + reconLedgerRelPath + " — the task DoD is unproven")
	}

	return nil
}

// reconFailure builds the recon_verify GateFailure with a consistent ID/name.
func reconFailure(reason string) *GateFailure {
	return &GateFailure{
		GateID: "recon_verify",
		Name:   "Recon Verify",
		Reason: reason,
	}
}
