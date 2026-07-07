// Package status provides atomic status change operations for festivals.
package status

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Obedience-Corp/fest/internal/id"
	"github.com/Obedience-Corp/fest/internal/registry"
)

// AtomicStatusChange performs an atomic status change for a festival.
// For dungeon statuses (completed, archived, someday), it uses date-based directories.
// Returns the new path of the festival.
func AtomicStatusChange(ctx context.Context, festivalPath, fromStatus, toStatus string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	festivalName := filepath.Base(festivalPath)
	festivalsRoot := festivalsRootFromPath(festivalPath, fromStatus)

	// Windows holds an implicit lock on any directory that is a process's
	// current working directory (or an ancestor of it) -- renaming or
	// removing festivalPath then fails with "used by another process" if
	// fest was invoked from inside the festival being promoted, which is
	// the natural way to run `fest promote`. Step out to festivalsRoot
	// (guaranteed to exist and untouched by the move) before touching the
	// filesystem. No-op on platforms without this restriction, and a no-op
	// whenever cwd isn't actually inside festivalPath.
	if err := escapeCwdIfInside(festivalPath, festivalsRoot); err != nil {
		return "", err
	}

	// Record status history before move
	if err := RecordStatusChange(ctx, festivalPath, fromStatus, toStatus, ""); err != nil {
		// Log warning but don't fail - history is optional
		_ = err
	}

	// Resolve aliases like "completed" -> "dungeon/completed"
	resolvedStatus := id.ResolveStatusPath(toStatus)

	var newPath string
	if strings.HasPrefix(resolvedStatus, "dungeon/") {
		// All dungeon statuses use date-based directories
		dateDir := CalculateDateDir(time.Now())
		statusDir := filepath.Join(festivalsRoot, resolvedStatus)
		var err error
		newPath, err = MoveToDateDirectory(festivalPath, statusDir, dateDir)
		if err != nil {
			return "", err
		}
	} else {
		newPath = filepath.Join(festivalsRoot, resolvedStatus, festivalName)

		// Check if destination exists
		if _, err := os.Stat(newPath); err == nil {
			return "", os.ErrExist
		}

		// Create parent and move
		if err := os.MkdirAll(filepath.Dir(newPath), 0755); err != nil {
			return "", err
		}
		if err := os.Rename(festivalPath, newPath); err != nil {
			return "", err
		}
	}

	// Update registry with new path/status
	updateRegistry(ctx, festivalsRoot, festivalName, toStatus, newPath)

	return newPath, nil
}

// updateRegistry updates the ID registry with the new festival status and path.
// This is best-effort - registry updates are non-blocking.
// Writes a move event to the JSONL events log.
func updateRegistry(ctx context.Context, festivalsRoot, festivalName, newStatus, newPath string) {
	if ctx == nil {
		ctx = context.Background()
	}
	regPath := registry.GetEventsPath(festivalsRoot)
	reg, err := registry.Load(ctx, regPath)
	if err != nil {
		return
	}

	// Try to extract ID from directory name
	festivalID, err := id.ExtractIDFromDirName(festivalName)
	if err != nil {
		return
	}

	// Get existing entry to determine old status
	entry, err := reg.Get(ctx, festivalID)
	if err != nil {
		// Entry doesn't exist - this shouldn't happen for proper festivals
		return
	}

	oldStatus := entry.Status

	// Update with event logging
	_ = reg.UpdateStatusWithEvent(ctx, festivalID, oldStatus, newStatus)
}

// escapeCwdIfInside changes the process's working directory to safeDir if
// the current working directory is path itself or a descendant of it.
// It's a no-op (returns nil without changing anything) when cwd isn't
// inside path. safeDir must already exist.
func escapeCwdIfInside(path, safeDir string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	absCwd, err := filepath.Abs(cwd)
	if err != nil {
		return err
	}

	rel, err := filepath.Rel(absPath, absCwd)
	if err != nil {
		return nil // can't relate the paths (e.g. different volumes) -- assume not inside
	}
	inside := rel == "." || !strings.HasPrefix(rel, "..")
	if !inside {
		return nil
	}

	return os.Chdir(safeDir)
}
