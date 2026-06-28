package gates

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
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
// with status "ok" AND data.verdict "verified" AND whose cited code has NOT drifted
// since it was produced (see reconReceiptDrift). A missing/empty ledger, a parse
// failure, only error/busted Receipts, or only stale (drifted/uncited) Receipts all
// block completion — no done without proof, and no proof that has since rotted.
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
	staleReason := ""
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
		if r.SeamVersion != "seam.v1" || r.Status != "ok" || r.Data.Verdict != "verified" {
			continue
		}
		// Drift check: a verified Receipt only counts if the code it cites STILL backs the
		// claim. A Receipt verified months ago against code that has since changed is not
		// proof — re-recon every cited file:line. (The STRUDEL ".audit 3-months-stale"
		// failure mode this gate exists to prevent.)
		if reason := reconReceiptDrift(repoRoot, r); reason != "" {
			staleReason = reason
			continue
		}
		found = true
		break
	}

	if !found {
		if staleReason != "" {
			return reconFailure("code-recon verify proof is stale: " + staleReason +
				" — re-run code-recon verify to refresh the Receipt")
		}
		return reconFailure("no passing code-recon verify Receipt (status \"ok\" + verdict \"verified\" + cited file unchanged) " +
			"in " + reconLedgerRelPath + " — the task DoD is unproven")
	}

	return nil
}

// reconReceiptDrift returns "" when the Receipt's cited code still backs the claim, or a
// human reason when the proof has rotted. Fail-closed: a verified Receipt counts only if
// it cites a file that still exists and was NOT modified after produced_at. An uncited
// Receipt, an unparseable stamp, a moved/deleted file, or a post-verification edit all
// count as drift. Mirrors the orient.mjs staleness signal (mtime newer than the cached
// stamp). See ~/.claude/rules/common/code-as-furniture.md — no rotten proof left passing.
func reconReceiptDrift(repoRoot string, r seamReceipt) string {
	rel := citedFilePath(r.Data.FileLine)
	if rel == "" {
		return "verified Receipt cites no file_line, so its freshness cannot be proven"
	}
	produced, ok := parseProducedAt(r.ProducedAt)
	if !ok {
		return "Receipt produced_at \"" + r.ProducedAt + "\" is unparseable, so freshness cannot be proven"
	}
	info, err := os.Stat(filepath.Join(repoRoot, rel))
	if err != nil {
		return "cited file " + rel + " no longer exists (moved or deleted since verification)"
	}
	if info.ModTime().After(produced) {
		return "cited file " + rel + " was modified after the Receipt was produced"
	}
	return ""
}

// citedFilePath strips a trailing :line or :start-end suffix from a code-recon file_line
// citation ("groundwork/cli.py:132-144" -> "groundwork/cli.py"). Empty in, empty out.
func citedFilePath(fileLine string) string {
	if fileLine == "" {
		return ""
	}
	idx := strings.LastIndex(fileLine, ":")
	if idx <= 0 {
		return fileLine
	}
	if isLineSuffix(fileLine[idx+1:]) {
		return fileLine[:idx]
	}
	return fileLine
}

// isLineSuffix reports whether s is a line citation: digits, optionally a digits range
// ("84", "132-144"). Anything else (a word, a Windows drive-letter tail) is not a suffix.
func isLineSuffix(s string) bool {
	if s == "" {
		return false
	}
	for _, part := range strings.Split(s, "-") {
		if part == "" {
			return false
		}
		for _, c := range part {
			if c < '0' || c > '9' {
				return false
			}
		}
	}
	return true
}

// parseProducedAt accepts the ledger's ISO-8601 stamp. ledger.mjs writes
// new Date().toISOString() (fractional ms + trailing "Z"), so RFC3339Nano is required;
// the "+00:00" offset form (seam.py) also parses under it. RFC3339 is the plain fallback.
func parseProducedAt(s string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// reconFailure builds the recon_verify GateFailure with a consistent ID/name.
func reconFailure(reason string) *GateFailure {
	return &GateFailure{
		GateID: "recon_verify",
		Name:   "Recon Verify",
		Reason: reason,
	}
}
