package sqlite

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"strconv"
	"testing"
)

func TestValidateArtifactV4ArchiveChecksRecordClosure(t *testing.T) {
	archive := makeArtifactV4ReaderArchive(t)
	readSummary, summary, err := validateArtifactV4Archive(bytes.NewReader(archive), testArtifactV4ReaderLimits())
	if err != nil {
		t.Fatal(err)
	}
	if readSummary.Records != 5 || summary.Jobs != 1 || summary.Events != 1 ||
		summary.Blobs != 1 || summary.Refs != 1 {
		t.Fatalf("unexpected preflight summaries: read=%+v records=%+v", readSummary, summary)
	}
}

func TestValidateArtifactV4ArchiveRejectsBlobPayloadDigestMismatch(t *testing.T) {
	archive := append([]byte(nil), makeArtifactV4ReaderArchive(t)...)
	// Locate the single blob's raw payload by walking the known framing.
	offset := len(artifactV4Magic)
	for {
		metadataLength := int(binary.BigEndian.Uint32(archive[offset : offset+4]))
		if uint32(metadataLength) == artifactV4TrailerMarker {
			t.Fatal("test archive unexpectedly has no blob frame")
		}
		metadataStart := offset + 4
		metadataEnd := metadataStart + metadataLength
		var record artifactV4Envelope
		if err := decodeMemoryImportJSON(archive[metadataStart:metadataEnd], &record); err != nil {
			t.Fatal(err)
		}
		payloadLengthOffset := metadataEnd
		payloadLength := int(binary.BigEndian.Uint64(archive[payloadLengthOffset : payloadLengthOffset+8]))
		payloadStart := payloadLengthOffset + 8
		if record.Type == "artifact_blob" {
			archive[payloadStart] ^= 0xff
			break
		}
		offset = payloadStart + payloadLength
	}
	// Recompute the archive checksum so preflight reaches the per-blob digest check.
	trailer := len(archive) - 4 - sha256.Size
	digest := sha256.Sum256(archive[:trailer])
	copy(archive[trailer+4:], digest[:])
	if _, _, err := validateArtifactV4Archive(bytes.NewReader(archive), testArtifactV4ReaderLimits()); err == nil {
		t.Fatal("expected modified blob payload to fail its SHA-256 check")
	}
}

func TestValidateArtifactV4ArchiveRejectsUnreferencedBlob(t *testing.T) {
	archive := makeArtifactV4ReaderArchive(t)
	preflight := newArtifactV4Preflight()
	// A complete valid archive passes record-level checks, but a blob without
	// its matching ref must fail the final closure check.
	_, err := walkArtifactV4Archive(bytes.NewReader(archive), testArtifactV4ReaderLimits(), preflight.accept)
	if err != nil {
		t.Fatal(err)
	}
	preflight.blobs["aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"] = struct{}{}
	if _, err := preflight.finish(); err == nil {
		t.Fatal("expected unreferenced blob to fail closure validation")
	}
}

func TestArtifactV4PreflightRejectsDependencyCycles(t *testing.T) {
	for name, steps := range map[string]map[artifactV4StepKey][]string{
		"self-loop": {
			{jobID: "job", stepID: "a"}: {"a"},
		},
		"multi-step-cycle": {
			{jobID: "job", stepID: "a"}: {"b"},
			{jobID: "job", stepID: "b"}: {"c"},
			{jobID: "job", stepID: "c"}: {"a"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			preflight := newArtifactV4Preflight()
			preflight.header = &artifactV4Header{WorkspaceID: "workspace"}
			preflight.jobs["job"] = struct{}{}
			preflight.steps = steps
			if _, err := preflight.finish(); err == nil {
				t.Fatal("expected cyclic dependencies to be rejected")
			}
		})
	}
}

func TestArtifactV4PreflightAcceptsAcyclicDependencies(t *testing.T) {
	preflight := newArtifactV4Preflight()
	preflight.header = &artifactV4Header{WorkspaceID: "workspace"}
	preflight.jobs["job"] = struct{}{}
	preflight.steps = map[artifactV4StepKey][]string{
		{jobID: "job", stepID: "a"}: {},
		{jobID: "job", stepID: "b"}: {"a"},
		{jobID: "job", stepID: "c"}: {"a", "b"},
	}
	if _, err := preflight.finish(); err != nil {
		t.Fatalf("valid acyclic dependencies rejected: %v", err)
	}
}

func TestArtifactV4PreflightAcceptsLargeDependencyChain(t *testing.T) {
	const stepCount = 100_000
	preflight := newArtifactV4Preflight()
	preflight.header = &artifactV4Header{WorkspaceID: "workspace"}
	preflight.jobs["job"] = struct{}{}
	preflight.steps = make(map[artifactV4StepKey][]string, stepCount)
	for i := 0; i < stepCount; i++ {
		key := artifactV4StepKey{jobID: "job", stepID: strconv.Itoa(i)}
		if i == 0 {
			preflight.steps[key] = nil
			continue
		}
		preflight.steps[key] = []string{strconv.Itoa(i - 1)}
	}
	if _, err := preflight.finish(); err != nil {
		t.Fatalf("large acyclic dependency chain rejected: %v", err)
	}
}

func TestArtifactV4PreflightValidatesJobLifecycleStatus(t *testing.T) {
	for _, status := range []string{"queued", "claimed", "running", "done", "failed", "cancelled"} {
		t.Run("accept_"+status, func(t *testing.T) {
			preflight := newArtifactV4Preflight()
			preflight.header = &artifactV4Header{WorkspaceID: "workspace"}
			err := preflight.accept(artifactV4Envelope{
				Type: "job",
				Job:  &artifactV4Job{ID: "job", Status: status, ExecutionMode: "live", WorkspaceID: "workspace"},
			}, bytes.NewReader(nil), 0)
			if err != nil {
				t.Fatalf("valid Job status %q rejected: %v", status, err)
			}
		})
	}

	for _, status := range []string{"", "unknown", "completed", "RUNNING"} {
		t.Run("reject_"+strconv.Quote(status), func(t *testing.T) {
			preflight := newArtifactV4Preflight()
			preflight.header = &artifactV4Header{WorkspaceID: "workspace"}
			err := preflight.accept(artifactV4Envelope{
				Type: "job",
				Job:  &artifactV4Job{ID: "job", Status: status, ExecutionMode: "live", WorkspaceID: "workspace"},
			}, bytes.NewReader(nil), 0)
			if err == nil {
				t.Fatalf("invalid Job status %q accepted", status)
			}
		})
	}
}

func TestArtifactV4PreflightValidatesStepLifecycleStatus(t *testing.T) {
	for _, status := range []string{"pending", "running", "done", "failed"} {
		t.Run("accept_"+status, func(t *testing.T) {
			preflight := newArtifactV4Preflight()
			preflight.header = &artifactV4Header{WorkspaceID: "workspace"}
			preflight.jobs["job"] = struct{}{}
			err := preflight.accept(artifactV4Envelope{
				Type: "step",
				Step: &artifactV4Step{JobID: "job", StepID: "step", Status: status, DependsOn: []string{}},
			}, bytes.NewReader(nil), 0)
			if err != nil {
				t.Fatalf("valid Step status %q rejected: %v", status, err)
			}
		})
	}

	for _, status := range []string{"", "unknown", "completed", "SKIPPED"} {
		t.Run("reject_"+strconv.Quote(status), func(t *testing.T) {
			preflight := newArtifactV4Preflight()
			preflight.header = &artifactV4Header{WorkspaceID: "workspace"}
			preflight.jobs["job"] = struct{}{}
			err := preflight.accept(artifactV4Envelope{
				Type: "step",
				Step: &artifactV4Step{JobID: "job", StepID: "step", Status: status, DependsOn: []string{}},
			}, bytes.NewReader(nil), 0)
			if err == nil {
				t.Fatalf("invalid Step status %q accepted", status)
			}
		})
	}
}
