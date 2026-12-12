package sqlite

import "testing"

func TestJobEndRejectsNonTerminalStatuses(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open in-memory store: %v", err)
	}
	defer store.Close()

	if err := store.JobStart("job-1", "task", "", ""); err != nil {
		t.Fatalf("start Job: %v", err)
	}

	for _, status := range []string{"", "queued", "claimed", "running", "unknown"} {
		t.Run(status, func(t *testing.T) {
			if err := store.JobEnd("job-1", status, 0, nil, ""); err == nil {
				t.Fatalf("JobEnd accepted non-terminal status %q", status)
			}
			got, err := store.JobStatus("job-1")
			if err != nil {
				t.Fatalf("read Job status: %v", err)
			}
			if got != "running" {
				t.Fatalf("invalid terminal transition changed Job status to %q", got)
			}
		})
	}

	if err := store.JobEnd("job-1", "done", 0, "result", ""); err != nil {
		t.Fatalf("JobEnd rejected valid terminal status: %v", err)
	}
}
