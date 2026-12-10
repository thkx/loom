package loop

import (
	"context"
	"fmt"

	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/plugins/orchestrate/executionview"
)

// ExecutionView reconstructs a read-only view for one durable parent Job.
// It performs no model calls, tool calls, approvals, or state transitions.
func (a *App) ExecutionView(ctx context.Context, jobID string) (executionview.View, error) {
	if a == nil || a.Store == nil || a.EventLog == nil {
		return executionview.View{}, fmt.Errorf("execution view requires the App store and event log")
	}
	if a.WorkspaceID != "" {
		workspaceID, _, err := a.Store.JobWorkspace(jobID)
		if err != nil {
			return executionview.View{}, fmt.Errorf("load execution Job workspace: %w", err)
		}
		if workspaceID != a.WorkspaceID {
			return executionview.View{}, fmt.Errorf("job %s does not belong to the current workspace", jobID)
		}
	}
	store, ok := a.Store.(executionview.Store)
	if !ok {
		return executionview.View{}, fmt.Errorf("configured Job store does not support execution view queries")
	}
	return (executionview.Builder{
		Store: store,
		Log:   eventlog.StoreAdapter{Backend: a.EventLog},
	}).Build(ctx, jobID)
}
