package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/thkx/loom/kernel/eventlog"
	"github.com/thkx/loom/plugins/orchestrate/executionview"
	"github.com/thkx/loom/plugins/store/sqlite"
)

func cmdStatus(args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	dbPath := fs.String("db", "loom.db", "SQLite 数据库文件路径")
	jsonOutput := fs.Bool("json", false, "以 JSON 输出完整执行视图")
	fs.Parse(args)
	rest := fs.Args()
	if len(rest) != 1 {
		usage()
		os.Exit(1)
	}
	view, err := readExecutionView(*dbPath, rest[0])
	if err != nil {
		fatal(err)
	}
	if err := renderExecutionView(os.Stdout, view, *jsonOutput); err != nil {
		fatal(err)
	}
}

func readExecutionView(dbPath, jobID string) (executionview.View, error) {
	if _, err := os.Stat(dbPath); err != nil {
		return executionview.View{}, fmt.Errorf("SQLite database %q is not accessible: %w", dbPath, err)
	}
	store, err := sqlite.OpenReadOnly(dbPath)
	if err != nil {
		return executionview.View{}, fmt.Errorf("open SQLite database: %w", err)
	}
	view, buildErr := (executionview.Builder{
		Store: store,
		Log:   eventlog.StoreAdapter{Backend: store},
	}).Build(context.Background(), jobID)
	closeErr := store.Close()
	if buildErr != nil {
		return executionview.View{}, buildErr
	}
	if closeErr != nil {
		return executionview.View{}, fmt.Errorf("close SQLite database: %w", closeErr)
	}
	return view, nil
}

func renderExecutionView(w io.Writer, view executionview.View, jsonOutput bool) error {
	if jsonOutput {
		encoder := json.NewEncoder(w)
		encoder.SetIndent("", "  ")
		return encoder.Encode(view)
	}
	if _, err := fmt.Fprintf(w, "Job %s [%s]\nTask: %s\n", view.Parent.ID, view.Parent.Status, view.Parent.Task); err != nil {
		return err
	}
	if view.Parent.Agent != "" {
		if _, err := fmt.Fprintf(w, "Agent: %s\n", view.Parent.Agent); err != nil {
			return err
		}
	}
	if !view.Parent.StartedAt.IsZero() {
		if _, err := fmt.Fprintf(w, "Started: %s\n", view.Parent.StartedAt.Format(time.RFC3339)); err != nil {
			return err
		}
	}
	if view.Parent.EndedAt != nil {
		if _, err := fmt.Fprintf(w, "Ended:   %s\n", view.Parent.EndedAt.Format(time.RFC3339)); err != nil {
			return err
		}
	}
	if view.Parent.Error != "" {
		if _, err := fmt.Fprintf(w, "Error: %s\n", view.Parent.Error); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "\nTimeline (%d events):\n", len(view.Events)); err != nil {
		return err
	}
	for _, event := range view.Events {
		if _, err := fmt.Fprintf(w, "  #%d %s %-24s %s\n",
			event.Seq, event.Time.Format("15:04:05"), event.Kind, event.Summary); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "\nDelegations (%d):\n", len(view.Delegations)); err != nil {
		return err
	}
	for _, delegation := range view.Delegations {
		if _, err := fmt.Fprintf(w, "  Tool call %s", delegation.ToolCallID); err != nil {
			return err
		}
		if delegation.EventSeq != nil {
			if _, err := fmt.Fprintf(w, " (event #%d)", *delegation.EventSeq); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
		for _, child := range delegation.Children {
			execution := child.Execution
			if _, err := fmt.Fprintf(w, "    - %s agent=%s status=%s child=%s\n",
				execution.Task.ID, execution.Task.Agent, execution.Status, execution.ChildJobID); err != nil {
				return err
			}
			if child.Job != nil && child.Job.Error != "" {
				if _, err := fmt.Fprintf(w, "      error: %s\n", child.Job.Error); err != nil {
					return err
				}
			}
			if execution.Report != nil && execution.Report.Summary != "" {
				if _, err := fmt.Fprintf(w, "      report: %s\n", execution.Report.Summary); err != nil {
					return err
				}
			}
			for _, verification := range child.Verifications {
				if _, err := fmt.Fprintf(w, "      executor verification: %s status=%s executor=%s isolated=%t artifacts=%d criterion=%q\n",
					verification.ID, verification.Status, verification.Executor, verification.Isolated,
					verification.ArtifactCount, verification.Criterion); err != nil {
					return err
				}
				if verification.Status == "unknown" || verification.Status == "running" {
					if _, err := fmt.Fprintln(w, "        WARNING: outcome is unresolved; inspect side effects before any retry."); err != nil {
						return err
					}
				}
			}
			for _, review := range child.Reviews {
				if _, err := fmt.Fprintf(w, "      review: %s criterion=%q outcome=%s artifact=%s sha256=%s\n",
					review.ID, review.Criterion, review.Outcome, review.ArtifactRef, review.ArtifactSHA256); err != nil {
					return err
				}
				if _, err := fmt.Fprintf(w, "        evidence: %s\n", review.Evidence); err != nil {
					return err
				}
			}
			for _, attempt := range child.UnresolvedAttempts {
				if _, err := fmt.Fprintf(w, "      unresolved tool attempt: %s (%s)\n", attempt.ToolCallID, attempt.ToolName); err != nil {
					return err
				}
			}
		}
	}
	for _, attempt := range view.UnresolvedAttempts {
		if _, err := fmt.Fprintf(w, "\nWARNING: unresolved tool attempt %s (%s), idempotent=%t irreversible=%t\n",
			attempt.ToolCallID, attempt.ToolName, attempt.Idempotent, attempt.Irreversible); err != nil {
			return err
		}
	}
	if len(view.IntegrityIssues) > 0 {
		if _, err := fmt.Fprintln(w, "\nIntegrity issues:"); err != nil {
			return err
		}
		for _, issue := range view.IntegrityIssues {
			if _, err := fmt.Fprintf(w, "  - %s\n", issue); err != nil {
				return err
			}
		}
	}
	return nil
}
