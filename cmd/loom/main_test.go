package main

import (
	"reflect"
	"testing"

	"github.com/thkx/loom/kernel/session"
	"github.com/thkx/loom/plugins/approval"
	"github.com/thkx/loom/plugins/orchestrate/loop"
)

func TestExtractEnvFlagBeforeSubcommand(t *testing.T) {
	path, rest := extractEnvFlag([]string{"-env", "/etc/loom.env", "run", "-task", "hello"}, "loom.env")
	if path != "/etc/loom.env" {
		t.Fatalf("expected explicit env path, got %q", path)
	}
	want := []string{"run", "-task", "hello"}
	if !reflect.DeepEqual(rest, want) {
		t.Fatalf("unexpected remaining args: got %v want %v", rest, want)
	}
}

func TestExtractEnvFlagAfterSubcommand(t *testing.T) {
	path, rest := extractEnvFlag([]string{"-task", "hello", "-env", "/etc/loom.env"}, "loom.env")
	if path != "/etc/loom.env" {
		t.Fatalf("expected explicit env path, got %q", path)
	}
	want := []string{"-task", "hello"}
	if !reflect.DeepEqual(rest, want) {
		t.Fatalf("unexpected remaining args: got %v want %v", rest, want)
	}
}

func TestConfigureControlServerWithoutAddressDisablesApproval(t *testing.T) {
	approver := approval.New(0)
	app := &loop.App{Approver: approver}
	configureControlServer(app, approver, approval.NewAsker(0), "")
	if app.Approver != nil {
		t.Fatal("approval must be disabled when no control server is available")
	}

	// The session layer's nil-approver path is the immediate-deny behavior used
	// by CLI runs without -ctl; no request should be left waiting for ten minutes.
	_ = session.ErrInterrupted
}
