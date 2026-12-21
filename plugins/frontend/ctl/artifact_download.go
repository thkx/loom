package ctl

import (
	"context"
	"mime"
	"net/http"
	"path"
	"strings"

	"github.com/thkx/loom/plugins/orchestrate/executionview"
	"github.com/thkx/loom/plugins/store/sqlite"
)

const maxAcceptedArtifactDownloadBytes int64 = 32 << 20

type acceptedArtifactReader interface {
	ReadArtifact(context.Context, string, string, int64) (sqlite.ArtifactRef, []byte, error)
}

func (s *Server) handleAcceptedArtifactDownload(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticate(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	query := r.URL.Query()
	parentJobID := strings.TrimSpace(query.Get("job"))
	toolCallID := query.Get("tool_call")
	taskID := query.Get("task")
	childJobID := query.Get("child")
	artifactRefID := query.Get("ref")
	targetName := query.Get("target")
	if parentJobID == "" || toolCallID == "" || taskID == "" || childJobID == "" ||
		artifactRefID == "" || targetName == "" ||
		len(parentJobID) > 256 || len(toolCallID) > 256 || len(taskID) > 256 ||
		len(childJobID) > 256 || len(artifactRefID) > 256 || len(targetName) > 1024 {
		http.Error(w, "invalid artifact download identity", http.StatusBadRequest)
		return
	}
	if s.App == nil || s.App.Store == nil {
		http.Error(w, "artifact download is unavailable", http.StatusServiceUnavailable)
		return
	}

	// ExecutionView is the existing Parent/workspace authorization boundary.
	view, err := s.App.ExecutionView(r.Context(), parentJobID)
	if err != nil {
		http.Error(w, "artifact publication record was not found", http.StatusNotFound)
		return
	}
	var accepted *executionview.AcceptedArtifact
	for i := range view.AcceptedArtifacts {
		item := &view.AcceptedArtifacts[i]
		if item.ToolCallID == toolCallID && item.TaskID == taskID &&
			item.ChildJobID == childJobID && item.ArtifactRef == artifactRefID &&
			item.TargetName == targetName {
			if accepted != nil {
				http.Error(w, "artifact publication identity is ambiguous", http.StatusConflict)
				return
			}
			accepted = item
		}
	}
	if accepted == nil || accepted.Status != "accepted" {
		http.Error(w, "accepted artifact was not found", http.StatusNotFound)
		return
	}

	// A ledger entry is not sufficient by itself: require the same persisted
	// Parent -> direct Child relation in the current execution projection.
	directChild := false
	for _, invocation := range view.Delegations {
		if invocation.ToolCallID != accepted.ToolCallID {
			continue
		}
		for _, child := range invocation.Children {
			if child.Execution.Task.ID == accepted.TaskID &&
				child.Execution.ChildJobID == accepted.ChildJobID {
				directChild = true
				break
			}
		}
	}
	if !directChild {
		http.Error(w, "artifact Child is not directly delegated by this Parent", http.StatusNotFound)
		return
	}
	if accepted.Size < 0 || accepted.Size > maxAcceptedArtifactDownloadBytes {
		http.Error(w, "artifact exceeds the download size limit", http.StatusRequestEntityTooLarge)
		return
	}

	workspaceID, _, err := s.App.Store.JobWorkspace(parentJobID)
	if err != nil || workspaceID == "" || workspaceID != s.App.WorkspaceID {
		http.Error(w, "artifact workspace is unavailable", http.StatusNotFound)
		return
	}
	reader, ok := s.App.Store.(acceptedArtifactReader)
	if !ok {
		http.Error(w, "artifact read capability is unavailable", http.StatusServiceUnavailable)
		return
	}
	ref, payload, err := reader.ReadArtifact(r.Context(), workspaceID, accepted.ArtifactRef, maxAcceptedArtifactDownloadBytes)
	if err != nil {
		http.Error(w, "accepted artifact bytes could not be verified", http.StatusConflict)
		return
	}
	if ref.WorkspaceID != workspaceID || ref.ID != accepted.ArtifactRef ||
		ref.JobID != accepted.ChildJobID || ref.SHA256 != accepted.SHA256 ||
		ref.Size != accepted.Size || int64(len(payload)) != accepted.Size {
		http.Error(w, "artifact bytes do not match the accepted publication snapshot", http.StatusConflict)
		return
	}

	filename := acceptedArtifactDownloadFilename(accepted.TargetName)
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": filename})
	if disposition == "" {
		disposition = `attachment; filename="artifact.bin"`
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Content-Length", strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(disposition), "never")))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}

func acceptedArtifactDownloadFilename(targetName string) string {
	base := path.Base(strings.ReplaceAll(targetName, "\\", "/"))
	var out strings.Builder
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9', r == '.', r == '-', r == '_', r == ' ':
			out.WriteRune(r)
		}
	}
	filename := strings.Trim(out.String(), " .")
	if filename == "" || filename == "." || filename == ".." {
		return "artifact.bin"
	}
	return filename
}
