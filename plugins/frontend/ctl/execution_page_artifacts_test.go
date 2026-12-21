package ctl

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/thkx/loom/plugins/orchestrate/executionview"
)

func TestExecutionPageRendersAcceptedArtifactLedgerAsHistoricalEvidence(t *testing.T) {
	data := executionPageData{View: executionview.View{
		Parent: executionview.Job{ID: "parent", Status: "done"},
		AcceptedArtifacts: []executionview.AcceptedArtifact{{
			ToolCallID: "call-1", TaskID: "task-1", ChildJobID: "child-1",
			ArtifactRef: "ref-1", SHA256: strings.Repeat("a", 64),
			TargetName: "dist/<app>.tar.gz", Size: 128, Status: "accepted",
			CreatedAt: time.Unix(1000, 0).UTC(),
		}},
	}}
	var body strings.Builder
	if err := executionPageTemplate.Execute(&body, data); err != nil {
		t.Fatal(err)
	}
	got := body.String()
	for _, want := range []string{
		"Artifact publication records", "dist/&lt;app&gt;.tar.gz", "accepted", "child-1", "Download captured artifact",
		"task-1", "128 bytes", strings.Repeat("a", 64),
		"These records track publication attempts", "An accepted record means publication succeeded at the recorded time",
		"it does not guarantee the destination file is still present or unchanged",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("accepted artifact detail %q missing: %s", want, got)
		}
	}
	if strings.Contains(got, "dist/<app>.tar.gz") {
		t.Fatal("artifact target name was not HTML escaped")
	}
}

func TestPublicExecutionViewDoesNotExposeAcceptedArtifactPaths(t *testing.T) {
	view := executionview.View{
		Parent: executionview.Job{ID: "parent", Status: "done"},
		AcceptedArtifacts: []executionview.AcceptedArtifact{{
			TargetName: "private/output.zip", Status: "accepted",
		}},
	}
	encoded, err := json.Marshal(toExecutionViewResponse(view))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "private/output.zip") ||
		strings.Contains(string(encoded), "accepted_artifacts") {
		t.Fatalf("public execution API leaked local accepted-artifact paths: %s", encoded)
	}
}
