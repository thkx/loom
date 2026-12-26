package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/thkx/loom/kernel/security"
)

const (
	maxArtifactMemoryIndexBytes  = 256 * 1024
	artifactMemoryIndexBatchSize = 100
)

// RebuildArtifactMemoryIndex reconstructs only explicitly opted-in, eligible
// text artifacts for one workspace. Blob bytes remain authoritative; the
// redacted projection and FTS postings are disposable derived data.
func (s *Store) RebuildArtifactMemoryIndex(ctx context.Context, workspaceID string) (int, error) {
	if ctx == nil {
		return 0, errors.New("artifact memory rebuild context is required")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if strings.TrimSpace(workspaceID) == "" {
		return 0, errors.New("workspace_id is required for artifact memory rebuild")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	// Acquire the SQLite writer reservation before reading source metadata.
	if _, err := tx.ExecContext(ctx, "UPDATE artifact_blobs SET created_at=created_at WHERE workspace_id=?", workspaceID); err != nil {
		return 0, fmt.Errorf("lock artifact memory projection rebuild: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM artifact_memory_search_projection WHERE workspace_id=?", workspaceID); err != nil {
		return 0, fmt.Errorf("clear artifact memory projection: %w", err)
	}

	var lastRowID int64
	indexed := 0
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		rows, err := tx.QueryContext(ctx, `SELECT r.rowid,r.id,r.sha256,r.source_path,r.file_name,
			b.size,p.policy_version
			FROM artifact_refs r
			JOIN artifact_blobs b ON b.workspace_id=r.workspace_id AND b.sha256=r.sha256
			JOIN artifact_memory_index_policy p ON p.workspace_id=r.workspace_id AND p.ref_id=r.id
			WHERE r.workspace_id=? AND p.enabled=1 AND r.rowid>?
			ORDER BY r.rowid LIMIT ?`, workspaceID, lastRowID, artifactMemoryIndexBatchSize)
		if err != nil {
			return 0, err
		}
		type candidate struct {
			rowID                               int64
			refID, digest, sourcePath, fileName string
			size                                int64
			policyVersion                       int
		}
		batch := make([]candidate, 0, artifactMemoryIndexBatchSize)
		for rows.Next() {
			var item candidate
			if err := rows.Scan(&item.rowID, &item.refID, &item.digest, &item.sourcePath,
				&item.fileName, &item.size, &item.policyVersion); err != nil {
				rows.Close()
				return 0, err
			}
			batch = append(batch, item)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return 0, err
		}
		if err := rows.Close(); err != nil {
			return 0, err
		}
		if len(batch) == 0 {
			break
		}

		for _, item := range batch {
			lastRowID = item.rowID
			if item.size < 0 || item.size > maxArtifactMemoryIndexBytes ||
				!artifactMemoryTextEligible(item.sourcePath, item.fileName) {
				continue
			}
			var payload []byte
			if err := tx.QueryRowContext(ctx, `SELECT payload FROM artifact_blobs
				WHERE workspace_id=? AND sha256=? AND size=?`,
				workspaceID, item.digest, item.size).Scan(&payload); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				return 0, fmt.Errorf("read artifact %q for memory projection: %w", item.refID, err)
			}
			if int64(len(payload)) != item.size || !utf8.Valid(payload) || strings.IndexByte(string(payload), 0) >= 0 {
				continue
			}
			digest := sha256.Sum256(payload)
			if hex.EncodeToString(digest[:]) != item.digest {
				return 0, fmt.Errorf("artifact %q failed SHA-256 verification during memory indexing", item.refID)
			}
			redacted := security.RedactMemoryPayload(string(payload))
			if strings.TrimSpace(redacted) == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO artifact_memory_search_projection(
				workspace_id,ref_id,sha256,source_path,file_name,policy_version,content,updated_at
			) VALUES(?,?,?,?,?,?,?,?)`, workspaceID, item.refID, item.digest, item.sourcePath,
				item.fileName, item.policyVersion, redacted, time.Now().UnixMilli()); err != nil {
				return 0, fmt.Errorf("write artifact memory projection %q: %w", item.refID, err)
			}
			indexed++
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return indexed, nil
}

// artifactMemoryTextEligible deliberately uses a small extension allowlist.
// It never trusts artifact_blobs.media_type, which is capture metadata only.
func artifactMemoryTextEligible(sourcePath, fileName string) bool {
	// Artifact paths may originate on Windows or Unix hosts. Normalize both
	// separator styles before checking path components and sensitive basenames.
	sourcePath = strings.ReplaceAll(sourcePath, "\\", "/")
	fileName = strings.ReplaceAll(fileName, "\\", "/")
	pathBase := strings.ToLower(path.Base(sourcePath))
	fileBase := strings.ToLower(path.Base(fileName))
	if pathBase == "" || pathBase == "." || pathBase == "/" ||
		fileBase == "" || fileBase == "." || fileBase == "/" {
		return false
	}
	for _, candidatePath := range []string{sourcePath, fileName} {
		for _, component := range strings.Split(strings.ToLower(candidatePath), "/") {
			switch component {
			case ".ssh", ".aws", ".azure", ".gnupg", "secrets", "credentials", "private":
				return false
			}
		}
	}
	for _, base := range []string{pathBase, fileBase} {
		if base == ".env" || strings.HasPrefix(base, ".env.") || strings.HasPrefix(base, ".env_") ||
			base == ".netrc" || base == ".npmrc" || base == ".pypirc" ||
			base == ".git-credentials" || base == "credentials" {
			return false
		}
	}
	// Both the captured source path and caller-provided display name must be
	// in the allowlist; a misleading FileName cannot make a secret path indexable.
	if !artifactMemoryAllowedExtension(path.Ext(pathBase)) {
		return false
	}
	return artifactMemoryAllowedExtension(path.Ext(fileBase))
}

func artifactMemoryAllowedExtension(ext string) bool {
	switch strings.ToLower(ext) {
	case ".txt", ".md", ".markdown", ".rst",
		".go", ".js", ".jsx", ".ts", ".tsx", ".vue", ".dart",
		".py", ".rs", ".java", ".c", ".h", ".cc", ".cpp", ".hpp", ".cs",
		".rb", ".php", ".swift", ".kt", ".kts", ".scala",
		".sh", ".bash", ".zsh", ".sql",
		".json", ".yaml", ".yml", ".toml", ".xml":
		return true
	default:
		return false
	}
}
