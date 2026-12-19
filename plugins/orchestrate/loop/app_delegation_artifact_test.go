package loop

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/thkx/loom/plugins/orchestrate/delegation"
)

func TestChildArtifactsUsesHostCollector(t *testing.T) {
	want := []delegation.Artifact{{Kind: "file", Ref: "artifact-1"}, {Kind: "file", Ref: "artifact-2"}}
	app := &App{
		CollectChildArtifacts: func(ctx context.Context, jobID string) ([]delegation.Artifact, error) {
			if jobID != "child-job" {
				t.Fatalf("collector job ID = %q, want child-job", jobID)
			}
			return want, nil
		},
	}

	got, err := (delegatedChildExecutor{app: app}).childArtifacts(context.Background(), "child-job")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("child artifacts = %#v, want %#v", got, want)
	}
}

func TestChildArtifactsPropagatesCollectionFailure(t *testing.T) {
	wantErr := errors.New("artifact store unavailable")
	app := &App{
		CollectChildArtifacts: func(context.Context, string) ([]delegation.Artifact, error) {
			return nil, wantErr
		},
	}

	if _, err := (delegatedChildExecutor{app: app}).childArtifacts(context.Background(), "child-job"); !errors.Is(err, wantErr) {
		t.Fatalf("childArtifacts() error = %v, want %v", err, wantErr)
	}
}

func TestChildArtifactsAllowsNoConfiguredCollector(t *testing.T) {
	got, err := (delegatedChildExecutor{app: &App{}}).childArtifacts(context.Background(), "child-job")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("child artifacts = %#v, want none", got)
	}
}
