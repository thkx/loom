package jobworkspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestMaterializeArtifactVerificationUsesImmutableSourcePlusExactArtifact(t *testing.T) {
	base := t.TempDir()
	sourceRoot := filepath.Join(base, "source")
	if err := os.Mkdir(sourceRoot, 0700); err != nil {
		t.Fatal(err)
	}
	runGit(t, sourceRoot, "init")
	runGit(t, sourceRoot, "config", "user.email", "loom-test@example.invalid")
	runGit(t, sourceRoot, "config", "user.name", "Loom Test")
	if err := os.WriteFile(filepath.Join(sourceRoot, "README.md"), []byte("committed baseline\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sourceRoot, "base.txt"), []byte("baseline only\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit(t, sourceRoot, "add", ".")
	runGit(t, sourceRoot, "commit", "-m", "baseline")

	store, err := sqlite.Open(filepath.Join(base, "loom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const workspaceID = "workspace-verification-snapshot"
	if err := store.JobStart("child-verification", "produce an artifact", workspaceID, sourceRoot); err != nil {
		t.Fatal(err)
	}

	allocator := &Allocator{Store: store, Root: filepath.Join(base, "job-workspaces")}
	childRoot, err := allocator.Allocate(context.Background(), "child-verification", sourceRoot)
	if err != nil {
		t.Fatalf("allocate Child workspace: %v", err)
	}
	// These changes exist in the mutable Child workspace but are not part of the
	// one explicitly captured artifact and must not leak into verification.
	if err := os.WriteFile(filepath.Join(childRoot, "unsubmitted.txt"), []byte("must not be visible"), 0600); err != nil {
		t.Fatal(err)
	}
	artifact := []byte("Child's captured README\n")
	sum := sha256.Sum256(artifact)
	artifactSHA := hex.EncodeToString(sum[:])

	verificationRoot, snapshotDigest, cleanup, err := allocator.MaterializeArtifactVerification(
		context.Background(), "child-verification", childRoot, "attempt-1",
		"README.md", artifact, artifactSHA,
	)
	if err != nil {
		t.Fatalf("materialize artifact verification workspace: %v", err)
	}
	defer cleanup()

	if verificationRoot == childRoot {
		t.Fatal("verification workspace reused mutable Child workspace")
	}
	snapshotRecord, err := store.JobWorkspaceSnapshot("child-verification")
	if err != nil {
		t.Fatalf("load persisted Child snapshot: %v", err)
	}
	if snapshotDigest == "" || snapshotDigest != snapshotRecord.ManifestDigest {
		t.Fatalf("verification snapshot digest = %q, persisted digest = %q", snapshotDigest, snapshotRecord.ManifestDigest)
	}
	got, err := os.ReadFile(filepath.Join(verificationRoot, "README.md"))
	if err != nil || string(got) != string(artifact) {
		t.Fatalf("verification artifact overlay = %q, %v", got, err)
	}
	got, err = os.ReadFile(filepath.Join(verificationRoot, "base.txt"))
	if err != nil || string(got) != "baseline only\n" {
		t.Fatalf("verification baseline file = %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(verificationRoot, "unsubmitted.txt")); !os.IsNotExist(err) {
		t.Fatalf("mutable Child-only file leaked into verification workspace: %v", err)
	}
	if _, err := os.Stat(filepath.Join(verificationRoot, ".git")); !os.IsNotExist(err) {
		t.Fatalf("verification workspace unexpectedly contains Git metadata: %v", err)
	}
	cleanup()
	if _, err := os.Stat(verificationRoot); !os.IsNotExist(err) {
		t.Fatalf("completed verification workspace was not cleaned up: %v", err)
	}
}

func TestMaterializeArtifactVerificationRejectsUnsafePathAndDigestMismatch(t *testing.T) {
	base := t.TempDir()
	sourceRoot := filepath.Join(base, "source")
	if err := os.Mkdir(sourceRoot, 0700); err != nil {
		t.Fatal(err)
	}
	runGit(t, sourceRoot, "init")
	runGit(t, sourceRoot, "config", "user.email", "loom-test@example.invalid")
	runGit(t, sourceRoot, "config", "user.name", "Loom Test")
	if err := os.WriteFile(filepath.Join(sourceRoot, "file.txt"), []byte("baseline"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit(t, sourceRoot, "add", ".")
	runGit(t, sourceRoot, "commit", "-m", "baseline")

	store, err := sqlite.Open(filepath.Join(base, "loom.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("child-verification", "produce an artifact", "workspace-verification-invalid", sourceRoot); err != nil {
		t.Fatal(err)
	}
	allocator := &Allocator{Store: store, Root: filepath.Join(base, "job-workspaces")}
	childRoot, err := allocator.Allocate(context.Background(), "child-verification", sourceRoot)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("artifact")
	sum := sha256.Sum256(payload)
	validDigest := hex.EncodeToString(sum[:])

	for _, tc := range []struct {
		name, artifactPath, digest string
	}{
		{name: "path traversal", artifactPath: "../outside", digest: validDigest},
		{name: "absolute path", artifactPath: filepath.Join(base, "outside"), digest: validDigest},
		{name: "case-insensitive alias", artifactPath: "FILE.txt", digest: validDigest},
		{name: "digest mismatch", artifactPath: "file.txt", digest: strings.Repeat("0", 64)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, _, err := allocator.MaterializeArtifactVerification(
				context.Background(), "child-verification", childRoot, tc.name,
				tc.artifactPath, payload, tc.digest,
			); err == nil {
				t.Fatal("unsafe artifact verification input was accepted")
			}
		})
	}
}

