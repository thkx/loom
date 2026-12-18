package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thkx/loom/kernel/eventlog"
)

func testArtifactV4ImportLimits() ArtifactImportLimits {
	return ArtifactImportLimits{
		MaxArchiveBytes:        8 << 20,
		MaxMetadataBytes:       1 << 20,
		MaxRecords:             100,
		MaxEventBytes:          1 << 20,
		MaxAggregateEventBytes: 2 << 20,
		MaxBlobBytes:           1 << 20,
		MaxAggregateBlobBytes:  2 << 20,
	}
}

func TestImportArtifactArchiveRoundTripsIntoRemappedWorkspace(t *testing.T) {
	archive := makeArtifactV4ReaderArchive(t)
	destination := openArtifactTestStore(t)

	summary, err := destination.ImportArtifactArchive(
		context.Background(), bytes.NewReader(archive), "destination-ws", "/destination",
		testArtifactV4ImportLimits(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if summary != (ArtifactExportSummary{Jobs: 1, Events: 1, Blobs: 1, Refs: 1}) {
		t.Fatalf("unexpected import summary: %+v", summary)
	}

	var mode, workspacePath string
	if err := destination.DB.QueryRow(
		"SELECT execution_mode,workspace_path FROM jobs WHERE id=?", "reader-job",
	).Scan(&mode, &workspacePath); err != nil {
		t.Fatal(err)
	}
	if mode != "archive" || workspacePath != "/destination" {
		t.Fatalf("imported job mode/path = %q/%q", mode, workspacePath)
	}

	var eventPayload []byte
	if err := destination.DB.QueryRow(
		"SELECT payload FROM session_events WHERE id=?", "reader-event",
	).Scan(&eventPayload); err != nil {
		t.Fatal(err)
	}
	if string(eventPayload) != "event-payload" {
		t.Fatalf("raw event payload changed: %q", eventPayload)
	}

	var blobPayload []byte
	var blobSize int64
	if err := destination.DB.QueryRow(
		"SELECT payload,size FROM artifact_blobs WHERE workspace_id=? AND sha256=?",
		"destination-ws", hex.EncodeToString(sha256Sum([]byte("blob-payload"))),
	).Scan(&blobPayload, &blobSize); err != nil {
		t.Fatal(err)
	}
	if string(blobPayload) != "blob-payload" || blobSize != int64(len(blobPayload)) {
		t.Fatalf("artifact payload/size mismatch: %q/%d", blobPayload, blobSize)
	}

	var refCount, projectionCount int
	if err := destination.DB.QueryRow(
		"SELECT COUNT(*) FROM artifact_refs WHERE workspace_id=? AND id=?",
		"destination-ws", "reader-ref",
	).Scan(&refCount); err != nil {
		t.Fatal(err)
	}
	if err := destination.DB.QueryRow(
		"SELECT COUNT(*) FROM session_event_search_projection WHERE event_id=?",
		"reader-event",
	).Scan(&projectionCount); err != nil {
		t.Fatal(err)
	}
	if refCount != 1 || projectionCount != 1 {
		t.Fatalf("ref/projection counts = %d/%d", refCount, projectionCount)
	}

	// Import restores authoritative bytes and provenance only. It must not
	// silently opt imported artifacts into Memory indexing or create derived
	// artifact projections/FTS postings.
	var policyRows, artifactProjectionRows, artifactFTSHits int
	if err := destination.DB.QueryRow(`SELECT COUNT(*) FROM artifact_memory_index_policy
		WHERE workspace_id=?`, "destination-ws").Scan(&policyRows); err != nil {
		t.Fatal(err)
	}
	if err := destination.DB.QueryRow(`SELECT COUNT(*) FROM artifact_memory_search_projection
		WHERE workspace_id=?`, "destination-ws").Scan(&artifactProjectionRows); err != nil {
		t.Fatal(err)
	}
	if err := destination.DB.QueryRow(`SELECT COUNT(*) FROM artifact_memory_search_fts
		WHERE artifact_memory_search_fts MATCH ?`, "blob-payload").Scan(&artifactFTSHits); err != nil {
		t.Fatal(err)
	}
	if policyRows != 0 || artifactProjectionRows != 0 || artifactFTSHits != 0 {
		t.Fatalf("import must leave Artifact Memory indexing default-off: policies=%d projections=%d FTS hits=%d",
			policyRows, artifactProjectionRows, artifactFTSHits)
	}
}

func TestImportArtifactArchiveRejectsInvalidBlobBeforeDestinationMutation(t *testing.T) {
	archive := append([]byte(nil), makeArtifactV4ReaderArchive(t)...)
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
	trailer := len(archive) - 4 - sha256.Size
	digest := sha256.Sum256(archive[:trailer])
	copy(archive[trailer+4:], digest[:])

	destination := openArtifactTestStore(t)
	if _, err := destination.ImportArtifactArchive(
		context.Background(), bytes.NewReader(archive), "destination-ws", "/destination",
		testArtifactV4ImportLimits(),
	); err == nil {
		t.Fatal("expected modified blob to be rejected")
	}
	var jobs, blobs, refs int
	for query, target := range map[string]*int{
		"SELECT COUNT(*) FROM jobs WHERE workspace_id='destination-ws'":           &jobs,
		"SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id='destination-ws'": &blobs,
		"SELECT COUNT(*) FROM artifact_refs WHERE workspace_id='destination-ws'":  &refs,
	} {
		if err := destination.DB.QueryRow(query).Scan(target); err != nil {
			t.Fatal(err)
		}
	}
	if jobs != 0 || blobs != 0 || refs != 0 {
		t.Fatalf("invalid archive mutated destination: jobs=%d blobs=%d refs=%d", jobs, blobs, refs)
	}
}

func TestImportArtifactArchiveRequiresEmptyDestination(t *testing.T) {
	destination := openArtifactTestStore(t)
	if err := destination.JobStart("existing-job", "task", "destination-ws", "/destination"); err != nil {
		t.Fatal(err)
	}
	if _, err := destination.ImportArtifactArchive(
		context.Background(), bytes.NewReader(makeArtifactV4ReaderArchive(t)),
		"destination-ws", "/destination", testArtifactV4ImportLimits(),
	); err == nil {
		t.Fatal("expected non-empty destination to be rejected")
	}
}

func sha256Sum(value []byte) []byte {
	sum := sha256.Sum256(value)
	return sum[:]
}

func TestImportArtifactArchiveRollsBackOnGlobalEventIDCollision(t *testing.T) {
	destination := openArtifactTestStore(t)
	if _, err := destination.DB.Exec(`INSERT INTO session_events(id,session_id,seq,kind,ts,payload)
		VALUES(?,?,?,?,?,?)`, "reader-event", "unrelated-job", 0, "existing", 1, "{}"); err != nil {
		t.Fatal(err)
	}

	if _, err := destination.ImportArtifactArchive(
		context.Background(), bytes.NewReader(makeArtifactV4ReaderArchive(t)),
		"destination-ws", "/destination", testArtifactV4ImportLimits(),
	); err == nil {
		t.Fatal("expected global event ID collision to reject import")
	}

	var importedJobs, importedSteps, importedEvents, importedBlobs, importedRefs int
	checks := []struct {
		query string
		value *int
	}{
		{"SELECT COUNT(*) FROM jobs WHERE workspace_id='destination-ws'", &importedJobs},
		{"SELECT COUNT(*) FROM steps s JOIN jobs j ON j.id=s.job WHERE j.workspace_id='destination-ws'", &importedSteps},
		{"SELECT COUNT(*) FROM session_events WHERE session_id='reader-job'", &importedEvents},
		{"SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id='destination-ws'", &importedBlobs},
		{"SELECT COUNT(*) FROM artifact_refs WHERE workspace_id='destination-ws'", &importedRefs},
	}
	for _, check := range checks {
		if err := destination.DB.QueryRow(check.query).Scan(check.value); err != nil {
			t.Fatal(err)
		}
	}
	if importedJobs != 0 || importedSteps != 0 || importedEvents != 0 || importedBlobs != 0 || importedRefs != 0 {
		t.Fatalf("failed import left partial rows: jobs=%d steps=%d events=%d blobs=%d refs=%d",
			importedJobs, importedSteps, importedEvents, importedBlobs, importedRefs)
	}
	var existingEvents int
	if err := destination.DB.QueryRow("SELECT COUNT(*) FROM session_events WHERE id='reader-event'").Scan(&existingEvents); err != nil {
		t.Fatal(err)
	}
	if existingEvents != 1 {
		t.Fatalf("pre-existing event changed: count=%d", existingEvents)
	}
}

func TestImportArtifactArchiveAcceptsEmptyWorkspaceSnapshot(t *testing.T) {
	source := openArtifactTestStore(t)
	var archive bytes.Buffer
	if _, err := source.ExportArtifactArchive(context.Background(), "empty-ws", "/empty", &archive); err != nil {
		t.Fatal(err)
	}

	destination := openArtifactTestStore(t)
	summary, err := destination.ImportArtifactArchive(
		context.Background(), bytes.NewReader(archive.Bytes()), "destination-ws", "/destination",
		testArtifactV4ImportLimits(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if summary != (ArtifactExportSummary{}) {
		t.Fatalf("empty snapshot produced non-empty summary: %+v", summary)
	}
	for _, table := range []string{"jobs", "artifact_blobs", "artifact_refs"} {
		var count int
		query := "SELECT COUNT(*) FROM " + table + " WHERE workspace_id=?"
		if err := destination.DB.QueryRow(query, "destination-ws").Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("empty import inserted %d rows into %s", count, table)
		}
	}
}

func TestArtifactV4ExportImportExportPreservesPayloadAndProvenance(t *testing.T) {
	first := openArtifactTestStore(t)
	if _, err := first.ImportArtifactArchive(
		context.Background(), bytes.NewReader(makeArtifactV4ReaderArchive(t)),
		"first-ws", "/first", testArtifactV4ImportLimits(),
	); err != nil {
		t.Fatal(err)
	}

	var exported bytes.Buffer
	exportSummary, err := first.ExportArtifactArchive(context.Background(), "first-ws", "/first", &exported)
	if err != nil {
		t.Fatal(err)
	}
	if exportSummary != (ArtifactExportSummary{Jobs: 1, Events: 1, Blobs: 1, Refs: 1}) {
		t.Fatalf("unexpected re-export summary: %+v", exportSummary)
	}
	readSummary, archiveSummary, err := validateArtifactV4Archive(
		bytes.NewReader(exported.Bytes()), testArtifactV4ReaderLimits(),
	)
	if err != nil {
		t.Fatalf("re-exported archive failed validation: %v", err)
	}
	if readSummary.Records != 5 || archiveSummary != exportSummary {
		t.Fatalf("re-export validation summary mismatch: read=%+v archive=%+v export=%+v",
			readSummary, archiveSummary, exportSummary)
	}

	second := openArtifactTestStore(t)
	if _, err := second.ImportArtifactArchive(
		context.Background(), bytes.NewReader(exported.Bytes()),
		"second-ws", "/second", testArtifactV4ImportLimits(),
	); err != nil {
		t.Fatalf("second import failed: %v", err)
	}

	var eventPayload []byte
	if err := second.DB.QueryRow("SELECT payload FROM session_events WHERE id=?", "reader-event").Scan(&eventPayload); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(eventPayload, []byte("event-payload")) {
		t.Fatalf("event payload changed across export/import: %q", eventPayload)
	}
	var blobPayload []byte
	if err := second.DB.QueryRow(
		"SELECT payload FROM artifact_blobs WHERE workspace_id=? AND sha256=?",
		"second-ws", hex.EncodeToString(sha256Sum([]byte("blob-payload"))),
	).Scan(&blobPayload); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(blobPayload, []byte("blob-payload")) {
		t.Fatalf("blob payload changed across export/import: %q", blobPayload)
	}
	var refCount int
	if err := second.DB.QueryRow(
		"SELECT COUNT(*) FROM artifact_refs WHERE workspace_id=? AND id=? AND job_id=? AND event_id=?",
		"second-ws", "reader-ref", "reader-job", "reader-event",
	).Scan(&refCount); err != nil {
		t.Fatal(err)
	}
	if refCount != 1 {
		t.Fatalf("artifact provenance was not preserved: refs=%d", refCount)
	}
}

func TestImportArtifactArchivePreservesRawEventAndRedactsSearchProjection(t *testing.T) {
	const rawPayload = `{"type":"tool_result","api_key":"sk-test-secretvalue123456789","message":"deployment completed"}`
	const secret = "sk-test-secretvalue123456789"

	source := openArtifactTestStore(t)
	if err := source.JobStart("redaction-job", "task", "source-ws", "/source"); err != nil {
		t.Fatal(err)
	}
	if err := source.AppendEvent(eventlog.Row{
		ID: "redaction-event", SessionID: "redaction-job", Seq: 0,
		Kind: "tool_result", Payload: rawPayload,
	}); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if _, err := source.ExportArtifactArchive(context.Background(), "source-ws", "/source", &archive); err != nil {
		t.Fatal(err)
	}

	destination := openArtifactTestStore(t)
	if _, err := destination.ImportArtifactArchive(
		context.Background(), bytes.NewReader(archive.Bytes()), "destination-ws", "/destination",
		testArtifactV4ImportLimits(),
	); err != nil {
		t.Fatal(err)
	}

	var storedRaw, projection string
	if err := destination.DB.QueryRow(
		"SELECT e.payload,p.payload FROM session_events e JOIN session_event_search_projection p ON p.event_id=e.id WHERE e.id=?",
		"redaction-event",
	).Scan(&storedRaw, &projection); err != nil {
		t.Fatal(err)
	}
	if storedRaw != rawPayload {
		t.Fatalf("authoritative raw event changed during import: got %q, want %q", storedRaw, rawPayload)
	}
	if strings.Contains(projection, secret) {
		t.Fatalf("search projection leaked secret value: %q", projection)
	}
	if !strings.Contains(projection, "[REDACTED]") {
		t.Fatalf("search projection did not contain redaction marker: %q", projection)
	}
}

func rewriteArtifactV4RefEventID(t *testing.T, archive []byte, eventID string) []byte {
	t.Helper()
	var rebuilt bytes.Buffer
	rebuilt.Write(archive[:len(artifactV4Magic)])
	offset := len(artifactV4Magic)
	for {
		if offset+4 > len(archive) {
			t.Fatal("truncated test archive frame")
		}
		metadataLengthBytes := archive[offset : offset+4]
		metadataLength := binary.BigEndian.Uint32(metadataLengthBytes)
		if metadataLength == artifactV4TrailerMarker {
			digest := sha256.Sum256(rebuilt.Bytes())
			rebuilt.Write(metadataLengthBytes)
			rebuilt.Write(digest[:])
			return rebuilt.Bytes()
		}
		offset += 4
		metadataEnd := offset + int(metadataLength)
		if metadataEnd+8 > len(archive) {
			t.Fatal("truncated test archive metadata")
		}
		var record artifactV4Envelope
		if err := decodeMemoryImportJSON(archive[offset:metadataEnd], &record); err != nil {
			t.Fatal(err)
		}
		payloadLength := binary.BigEndian.Uint64(archive[metadataEnd : metadataEnd+8])
		payloadStart := metadataEnd + 8
		payloadEnd := payloadStart + int(payloadLength)
		if payloadEnd > len(archive) {
			t.Fatal("truncated test archive payload")
		}
		if record.Type == "artifact_ref" {
			record.Ref.EventID = eventID
			metadata, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			var length [4]byte
			binary.BigEndian.PutUint32(length[:], uint32(len(metadata)))
			rebuilt.Write(length[:])
			rebuilt.Write(metadata)
		} else {
			rebuilt.Write(metadataLengthBytes)
			rebuilt.Write(archive[offset:metadataEnd])
		}
		var payloadSize [8]byte
		binary.BigEndian.PutUint64(payloadSize[:], payloadLength)
		rebuilt.Write(payloadSize[:])
		rebuilt.Write(archive[payloadStart:payloadEnd])
		offset = payloadEnd
	}
}

func TestImportArtifactArchiveRejectsRefToMissingEvent(t *testing.T) {
	archive := rewriteArtifactV4RefEventID(t, makeArtifactV4ReaderArchive(t), "missing-event")
	destination := openArtifactTestStore(t)
	if _, err := destination.ImportArtifactArchive(
		context.Background(), bytes.NewReader(archive), "destination-ws", "/destination",
		testArtifactV4ImportLimits(),
	); err == nil || !strings.Contains(err.Error(), "references unknown event") {
		t.Fatalf("expected missing event provenance to be rejected, got %v", err)
	}
	for _, table := range []string{"jobs", "session_events", "artifact_blobs", "artifact_refs"} {
		var count int
		if err := destination.DB.QueryRow("SELECT COUNT(*) FROM " + table + " WHERE " +
			map[string]string{
				"jobs":           "workspace_id='destination-ws'",
				"session_events": "session_id='reader-job'",
				"artifact_blobs": "workspace_id='destination-ws'",
				"artifact_refs":  "workspace_id='destination-ws'",
			}[table]).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("rejected archive left %d rows in %s", count, table)
		}
	}
}

func addArtifactV4StepsAndRechecksum(t *testing.T, archive []byte, steps []artifactV4Step) []byte {
	t.Helper()
	var rebuilt bytes.Buffer
	rebuilt.Write(archive[:len(artifactV4Magic)])
	offset := len(artifactV4Magic)
	inserted := false
	writeFrame := func(record artifactV4Envelope, payload []byte) {
		t.Helper()
		metadata, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		var metadataLength [4]byte
		binary.BigEndian.PutUint32(metadataLength[:], uint32(len(metadata)))
		rebuilt.Write(metadataLength[:])
		rebuilt.Write(metadata)
		var payloadLength [8]byte
		binary.BigEndian.PutUint64(payloadLength[:], uint64(len(payload)))
		rebuilt.Write(payloadLength[:])
		rebuilt.Write(payload)
	}
	for {
		if offset+4 > len(archive) {
			t.Fatal("truncated Artifact V4 fixture")
		}
		metadataLength := binary.BigEndian.Uint32(archive[offset : offset+4])
		if metadataLength == artifactV4TrailerMarker {
			digest := sha256.Sum256(rebuilt.Bytes())
			var marker [4]byte
			binary.BigEndian.PutUint32(marker[:], artifactV4TrailerMarker)
			rebuilt.Write(marker[:])
			rebuilt.Write(digest[:])
			return rebuilt.Bytes()
		}
		frameStart := offset
		metadataStart := offset + 4
		metadataEnd := metadataStart + int(metadataLength)
		if metadataEnd+8 > len(archive) {
			t.Fatal("truncated Artifact V4 fixture metadata")
		}
		payloadLength := binary.BigEndian.Uint64(archive[metadataEnd : metadataEnd+8])
		payloadStart := metadataEnd + 8
		payloadEnd := payloadStart + int(payloadLength)
		if payloadEnd > len(archive) {
			t.Fatal("truncated Artifact V4 fixture payload")
		}
		var record artifactV4Envelope
		if err := decodeMemoryImportJSON(archive[metadataStart:metadataEnd], &record); err != nil {
			t.Fatal(err)
		}
		rebuilt.Write(archive[frameStart:payloadEnd])
		if record.Type == "job" && !inserted {
			for _, step := range steps {
				stepCopy := step
				writeFrame(artifactV4Envelope{Type: "step", Step: &stepCopy}, nil)
			}
			inserted = true
		}
		offset = payloadEnd
	}
}

func TestImportArtifactArchiveRejectsCyclicStepsBeforeDestinationMutation(t *testing.T) {
	cases := []struct {
		name  string
		steps []artifactV4Step
	}{
		{
			name: "self-loop",
			steps: []artifactV4Step{
				{JobID: "reader-job", StepID: "a", Input: "a", Status: "pending", DependsOn: []string{"a"}},
			},
		},
		{
			name: "multi-step-cycle",
			steps: []artifactV4Step{
				{JobID: "reader-job", StepID: "a", Input: "a", Status: "pending", DependsOn: []string{"b"}},
				{JobID: "reader-job", StepID: "b", Input: "b", Status: "pending", DependsOn: []string{"a"}},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			archive := addArtifactV4StepsAndRechecksum(t, makeArtifactV4ReaderArchive(t), tc.steps)
			destination := openArtifactTestStore(t)
			if _, err := destination.ImportArtifactArchive(
				context.Background(), bytes.NewReader(archive), "destination-ws", "/destination",
				testArtifactV4ImportLimits(),
			); err == nil || !strings.Contains(err.Error(), "dependency cycle") {
				t.Fatalf("expected cyclic dependency archive to be rejected, got %v", err)
			}

			checks := []struct {
				query string
				value *int
			}{
				{"SELECT COUNT(*) FROM jobs WHERE workspace_id='destination-ws'", new(int)},
				{"SELECT COUNT(*) FROM steps s JOIN jobs j ON j.id=s.job WHERE j.workspace_id='destination-ws'", new(int)},
				{"SELECT COUNT(*) FROM session_events WHERE session_id='reader-job'", new(int)},
				{"SELECT COUNT(*) FROM session_event_search_projection WHERE session_id='reader-job'", new(int)},
				{"SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id='destination-ws'", new(int)},
				{"SELECT COUNT(*) FROM artifact_refs WHERE workspace_id='destination-ws'", new(int)},
			}
			for _, check := range checks {
				if err := destination.DB.QueryRow(check.query).Scan(check.value); err != nil {
					t.Fatal(err)
				}
				if *check.value != 0 {
					t.Fatalf("rejected cyclic archive mutated destination: query=%q count=%d", check.query, *check.value)
				}
			}
		})
	}
}

func TestImportArtifactArchiveConcurrentSameDestinationIsAtomic(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "concurrent-artifact-import.db")
	first, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open first store: %v", err)
	}
	defer first.Close()
	second, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open second store: %v", err)
	}
	defer second.Close()

	archive := makeArtifactV4ReaderArchive(t)
	start := make(chan struct{})
	type result struct {
		summary ArtifactExportSummary
		err     error
	}
	results := make(chan result, 2)
	importArchive := func(store *Store) {
		<-start
		summary, err := store.ImportArtifactArchive(
			context.Background(), bytes.NewReader(archive), "destination-ws", "/destination",
			testArtifactV4ImportLimits(),
		)
		results <- result{summary: summary, err: err}
	}
	go importArchive(first)
	go importArchive(second)
	close(start)

	successes := 0
	for range 2 {
		got := <-results
		if got.err == nil {
			successes++
			if got.summary != (ArtifactExportSummary{Jobs: 1, Events: 1, Blobs: 1, Refs: 1}) {
				t.Fatalf("successful import returned unexpected summary: %+v", got.summary)
			}
		}
	}
	if successes != 1 {
		t.Fatalf("expected exactly one import to win, got %d successes", successes)
	}

	var jobs, steps, events, projections, blobs, refs int
	checks := []struct {
		query string
		value *int
	}{
		{"SELECT COUNT(*) FROM jobs WHERE workspace_id=?", &jobs},
		{"SELECT COUNT(*) FROM steps s JOIN jobs j ON j.id=s.job WHERE j.workspace_id=?", &steps},
		{"SELECT COUNT(*) FROM session_events e JOIN jobs j ON j.id=CASE WHEN instr(e.session_id, ':')>0 THEN substr(e.session_id,1,instr(e.session_id,':')-1) ELSE e.session_id END WHERE j.workspace_id=?", &events},
		{"SELECT COUNT(*) FROM session_event_search_projection p JOIN session_events e ON e.id=p.event_id JOIN jobs j ON j.id=CASE WHEN instr(e.session_id, ':')>0 THEN substr(e.session_id,1,instr(e.session_id,':')-1) ELSE e.session_id END WHERE j.workspace_id=?", &projections},
		{"SELECT COUNT(*) FROM artifact_blobs WHERE workspace_id=?", &blobs},
		{"SELECT COUNT(*) FROM artifact_refs WHERE workspace_id=?", &refs},
	}
	for _, check := range checks {
		if err := first.DB.QueryRow(check.query, "destination-ws").Scan(check.value); err != nil {
			t.Fatal(err)
		}
	}
	if jobs != 1 || events != 1 || projections != 1 || blobs != 1 || refs != 1 {
		t.Fatalf("concurrent import left partial/inconsistent data: jobs=%d steps=%d events=%d projections=%d blobs=%d refs=%d",
			jobs, steps, events, projections, blobs, refs)
	}
}
