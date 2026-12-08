package sqlite

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

type artifactBenchmarkRecord struct {
	ID      string `json:"id"`
	SHA256  string `json:"sha256"`
	Content []byte `json:"content"`
}

// repeatArtifactText creates an exact-size text fixture without relying on
// assumptions about the length of the repeated pattern.
func repeatArtifactText(pattern string, size int) []byte {
	repeats := (size + len(pattern) - 1) / len(pattern)
	return []byte(strings.Repeat(pattern, repeats))[:size]
}

// artifactBenchmarkPayloads creates deterministic synthetic payload shapes.
// These are for relative measurements, not a substitute for real artifacts.
func artifactBenchmarkPayloads() map[string][]byte {
	payloads := make(map[string][]byte)
	for _, size := range []int{16 << 10, 256 << 10, 1 << 20} {
		payloads[fmt.Sprintf("source-%dKiB", size/1024)] = repeatArtifactText(
			"package example\n\nfunc Process(input string) (string, error) {\n\treturn input, nil\n}\n", size)
		payloads[fmt.Sprintf("patch-%dKiB", size/1024)] = repeatArtifactText(
			"diff --git a/file.go b/file.go\n--- a/file.go\n+++ b/file.go\n@@ -1,2 +1,3 @@\n+// benchmark fixture\n", size)
		payloads[fmt.Sprintf("report-%dKiB", size/1024)] = repeatArtifactText(
			"{\"suite\":\"unit\",\"test\":\"TestExample\",\"status\":\"passed\"}\n", size)
		binary := make([]byte, size)
		_, _ = rand.New(rand.NewSource(int64(size))).Read(binary)
		payloads[fmt.Sprintf("binary-%dKiB", size/1024)] = binary
	}
	return payloads
}

func sortedArtifactBenchmarkPayloadNames(payloads map[string][]byte) []string {
	names := make([]string, 0, len(payloads))
	for name := range payloads {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func openArtifactBenchmarkStore(b *testing.B) (*Store, string) {
	b.Helper()
	path := filepath.Join(b.TempDir(), "artifact-bench.db")
	store, err := Open(path)
	if err != nil {
		b.Fatalf("open benchmark store: %v", err)
	}
	if _, err := store.DB.Exec(`CREATE TABLE artifact_bench (
		id TEXT PRIMARY KEY,
		sha256 BLOB NOT NULL,
		content BLOB NOT NULL
	)`); err != nil {
		_ = store.Close()
		b.Fatalf("create benchmark table: %v", err)
	}
	return store, path
}

func reportArtifactDatabaseSize(b *testing.B, store *Store, dbPath string) {
	b.Helper()
	b.StopTimer()
	var busy, logFrames, checkpointedFrames int
	if err := store.DB.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointedFrames); err != nil {
		b.Fatalf("checkpoint benchmark database before measuring size: %v", err)
	}
	if busy != 0 {
		b.Fatalf("WAL checkpoint remained busy: busy=%d log=%d checkpointed=%d", busy, logFrames, checkpointedFrames)
	}
	for _, item := range []struct{ suffix, metric string }{
		{"", "db-file-B"},
		{"-wal", "wal-file-B"},
	} {
		if info, err := os.Stat(dbPath + item.suffix); err == nil {
			b.ReportMetric(float64(info.Size()), item.metric)
		}
	}
}

func BenchmarkArtifactBlobSQLiteWrite(b *testing.B) {
	payloads := artifactBenchmarkPayloads()
	for _, name := range sortedArtifactBenchmarkPayloadNames(payloads) {
		payload := payloads[name]
		b.Run(name, func(b *testing.B) {
			store, path := openArtifactBenchmarkStore(b)
			defer store.Close()
			digest := sha256.Sum256(payload)
			b.SetBytes(int64(len(payload)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				tx, err := store.DB.Begin()
				if err != nil {
					b.Fatal(err)
				}
				// Reuse a bounded row so benchmark calibration (b.N) does not
				// create an unbounded database proportional to the benchmark duration.
				// This measures repeated BLOB write cost, not archive growth.
				_, err = tx.Exec(`INSERT INTO artifact_bench(id, sha256, content) VALUES(?,?,?)
					ON CONFLICT(id) DO UPDATE SET sha256=excluded.sha256, content=excluded.content`,
					"artifact", digest[:], payload)
				if err != nil {
					_ = tx.Rollback()
					b.Fatal(err)
				}
				if err := tx.Commit(); err != nil {
					b.Fatal(err)
				}
			}
			reportArtifactDatabaseSize(b, store, path)
		})
	}
}

func BenchmarkArtifactBlobSQLiteRead(b *testing.B) {
	payloads := artifactBenchmarkPayloads()
	for _, name := range sortedArtifactBenchmarkPayloadNames(payloads) {
		payload := payloads[name]
		b.Run(name, func(b *testing.B) {
			store, path := openArtifactBenchmarkStore(b)
			defer store.Close()
			digest := sha256.Sum256(payload)
			if _, err := store.DB.Exec("INSERT INTO artifact_bench(id, sha256, content) VALUES(?,?,?)",
				"artifact", digest[:], payload); err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(payload)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				var got []byte
				if err := store.DB.QueryRow("SELECT content FROM artifact_bench WHERE id=?", "artifact").Scan(&got); err != nil {
					b.Fatal(err)
				}
				if len(got) != len(payload) {
					b.Fatalf("read %d bytes, want %d", len(got), len(payload))
				}
			}
			reportArtifactDatabaseSize(b, store, path)
		})
	}
}

func BenchmarkArtifactBlobJSONLBase64(b *testing.B) {
	payloads := artifactBenchmarkPayloads()
	for _, name := range sortedArtifactBenchmarkPayloadNames(payloads) {
		payload := payloads[name]
		b.Run(name, func(b *testing.B) {
			record := artifactBenchmarkRecord{
				ID: "artifact", SHA256: fmt.Sprintf("%x", sha256.Sum256(payload)), Content: payload,
			}
			b.SetBytes(int64(len(payload)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := json.Marshal(record); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkArtifactBlobSQLiteCorpusFootprint keeps a fixed set of distinct
// payloads in SQLite and reports the resulting database/WAL footprint. Repeated
// iterations upsert the same content-addressed rows, so calibration does not
// grow the database. This is a payload-only fixture, not the proposed
// production artifact/reference schema or a filesystem-CAS comparison.
func BenchmarkArtifactBlobSQLiteCorpusFootprint(b *testing.B) {
	payloads := artifactBenchmarkPayloads()
	names := sortedArtifactBenchmarkPayloadNames(payloads)

	store, path := openArtifactBenchmarkStore(b)
	defer store.Close()
	if _, err := store.DB.Exec(`CREATE TABLE artifact_corpus (
		sha256 BLOB PRIMARY KEY,
		content BLOB NOT NULL
	)`); err != nil {
		b.Fatalf("create corpus table: %v", err)
	}

	var logicalBytes int64
	for _, name := range names {
		logicalBytes += int64(len(payloads[name]))
	}
	b.SetBytes(logicalBytes)
	b.ReportMetric(float64(len(names)), "unique-blobs")
	b.ReportMetric(float64(logicalBytes), "logical-corpus-B")
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		tx, err := store.DB.Begin()
		if err != nil {
			b.Fatal(err)
		}
		for _, name := range names {
			payload := payloads[name]
			digest := sha256.Sum256(payload)
			if _, err := tx.Exec(`INSERT INTO artifact_corpus(sha256, content) VALUES(?,?)
				ON CONFLICT(sha256) DO UPDATE SET content=excluded.content`, digest[:], payload); err != nil {
				_ = tx.Rollback()
				b.Fatalf("write corpus item %q: %v", name, err)
			}
		}
		if err := tx.Commit(); err != nil {
			b.Fatal(err)
		}
	}

	b.StopTimer()
	var storedBlobs int
	if err := store.DB.QueryRow("SELECT COUNT(*) FROM artifact_corpus").Scan(&storedBlobs); err != nil {
		b.Fatalf("count stored corpus blobs: %v", err)
	}
	if storedBlobs != len(names) {
		b.Fatalf("stored %d unique blobs, want %d", storedBlobs, len(names))
	}
	b.ReportMetric(float64(storedBlobs), "stored-blobs")
	reportArtifactDatabaseSize(b, store, path)
}

// The following archive-format benchmarks are deliberately isolated from the
// production export/import path. They compare wire-format CPU, allocations, and
// encoded size for the same deterministic payload before a V4 format is chosen.
type artifactArchiveHeader struct {
	Type   string `json:"type"`
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
	Size   int    `json:"size"`
}

type artifactArchiveChunk struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Index int    `json:"index"`
	Count int    `json:"count"`
	Data  string `json:"data"`
}

func writeArtifactBase64JSONL(w *bytes.Buffer, payload []byte) error {
	record := artifactBenchmarkRecord{
		ID: "artifact", SHA256: fmt.Sprintf("%x", sha256.Sum256(payload)), Content: payload,
	}
	return json.NewEncoder(w).Encode(record)
}

func writeArtifactChunkedJSONL(w *bytes.Buffer, payload []byte, chunkSize int) error {
	if chunkSize <= 0 {
		return fmt.Errorf("chunk size must be positive")
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(payload))
	count := (len(payload) + chunkSize - 1) / chunkSize
	header := artifactArchiveHeader{Type: "artifact_blob", ID: "artifact", SHA256: digest, Size: len(payload)}
	if err := json.NewEncoder(w).Encode(header); err != nil {
		return err
	}
	encoder := json.NewEncoder(w)
	for index, offset := 0, 0; offset < len(payload); index, offset = index+1, offset+chunkSize {
		end := offset + chunkSize
		if end > len(payload) {
			end = len(payload)
		}
		chunk := artifactArchiveChunk{
			Type: "artifact_blob_chunk", ID: "artifact", Index: index, Count: count,
			Data: base64.RawStdEncoding.EncodeToString(payload[offset:end]),
		}
		if err := encoder.Encode(chunk); err != nil {
			return err
		}
	}
	return nil
}

func writeArtifactFramed(w io.Writer, payload []byte) error {
	return writeArtifactFramedWithID(w, "artifact", payload)
}

func writeArtifactFramedWithID(w io.Writer, id string, payload []byte) error {
	header, err := json.Marshal(artifactArchiveHeader{
		Type: "artifact_blob", ID: id,
		SHA256: fmt.Sprintf("%x", sha256.Sum256(payload)), Size: len(payload),
	})
	if err != nil {
		return err
	}
	if uint64(len(header)) > uint64(^uint32(0)) {
		return fmt.Errorf("artifact metadata header too large")
	}
	var prefix [4]byte
	binary.BigEndian.PutUint32(prefix[:], uint32(len(header)))
	if _, err := w.Write(prefix[:]); err != nil {
		return err
	}
	if _, err := w.Write(header); err != nil {
		return err
	}
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(payload)))
	if _, err := w.Write(size[:]); err != nil {
		return err
	}
	_, err = w.Write(payload)
	return err
}

// readArtifactFull is io.ReadFull with a bounded no-progress guard. A hostile
// Reader that repeatedly returns (0, nil) must not be able to hang archive
// validation indefinitely.
func readArtifactFull(r io.Reader, buf []byte) (int, error) {
	n := 0
	emptyReads := 0
	for n < len(buf) {
		nr, err := r.Read(buf[n:])
		if nr > 0 {
			n += nr
			emptyReads = 0
		}
		if n == len(buf) {
			return n, nil
		}
		if err != nil {
			if err == io.EOF && n > 0 {
				err = io.ErrUnexpectedEOF
			}
			return n, err
		}
		if nr == 0 {
			emptyReads++
			if emptyReads >= 100 {
				return n, io.ErrNoProgress
			}
		}
	}
	return n, nil
}

// copyArtifactN copies exactly n bytes while bounding consecutive empty reads.
// io.CopyN can otherwise spin forever when a hostile Reader returns (0, nil).
func copyArtifactN(dst io.Writer, src io.Reader, n int64) (int64, error) {
	if n < 0 {
		return 0, fmt.Errorf("negative copy length")
	}
	buf := make([]byte, 32<<10)
	var written int64
	emptyReads := 0
	for written < n {
		want := int64(len(buf))
		if remaining := n - written; remaining < want {
			want = remaining
		}
		nr, readErr := src.Read(buf[:int(want)])
		if nr > 0 {
			emptyReads = 0
			nw, writeErr := dst.Write(buf[:nr])
			written += int64(nw)
			if writeErr != nil {
				return written, writeErr
			}
			if nw != nr {
				return written, io.ErrShortWrite
			}
		} else if readErr == nil {
			emptyReads++
			if emptyReads >= 100 {
				return written, io.ErrNoProgress
			}
		}
		if readErr != nil {
			if readErr == io.EOF && written < n {
				return written, io.ErrUnexpectedEOF
			}
			if written == n {
				return written, nil
			}
			return written, readErr
		}
	}
	return written, nil
}

// readArtifactFramed reads exactly one bounded candidate frame. It streams
// payload bytes to dst while hashing them; it never allocates by payload size.
// canonicalArtifactJSONKey maps each rune to the smallest rune in its
// Unicode SimpleFold cycle. EqualFold-equivalent keys therefore share a map
// key without pairwise comparisons.
func canonicalArtifactJSONKey(key string) string {
	var canonical strings.Builder
	canonical.Grow(len(key))
	for _, r := range key {
		minimum := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			if next < minimum {
				minimum = next
			}
		}
		canonical.WriteRune(minimum)
	}
	return canonical.String()
}

// Archive-level headers/trailers and whole-archive checksums are intentionally
// outside this single-frame helper.
func validateArtifactMetadataJSON(metadata []byte) error {
	if !utf8.Valid(metadata) {
		return fmt.Errorf("metadata is not valid UTF-8")
	}
	decoder := json.NewDecoder(bytes.NewReader(metadata))
	decoder.UseNumber()
	if err := consumeArtifactJSONValue(decoder, 0); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		if err == nil {
			return fmt.Errorf("metadata contains trailing JSON")
		}
		return err
	}
	return nil
}

func consumeArtifactJSONValue(decoder *json.Decoder, depth int) error {
	if depth > 64 {
		return fmt.Errorf("metadata JSON nesting exceeds limit")
	}
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delimiter, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delimiter {
	case '{':
		keys := make(map[string]struct{})
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := keyToken.(string)
			if !ok {
				return fmt.Errorf("metadata object key is not a string")
			}
			canonical := canonicalArtifactJSONKey(key)
			if _, exists := keys[canonical]; exists {
				return fmt.Errorf("duplicate or ambiguous metadata key %q", key)
			}
			keys[canonical] = struct{}{}
			if err := consumeArtifactJSONValue(decoder, depth+1); err != nil {
				return err
			}
		}
		end, err := decoder.Token()
		if err != nil || end != json.Delim('}') {
			return fmt.Errorf("invalid metadata object termination")
		}
	case '[':
		for decoder.More() {
			if err := consumeArtifactJSONValue(decoder, depth+1); err != nil {
				return err
			}
		}
		end, err := decoder.Token()
		if err != nil || end != json.Delim(']') {
			return fmt.Errorf("invalid metadata array termination")
		}
	default:
		return fmt.Errorf("unexpected metadata delimiter %q", delimiter)
	}
	return nil
}

func readArtifactFramed(r io.Reader, dst io.Writer, maxMetadata, maxPayload uint64) (artifactArchiveHeader, error) {
	var header artifactArchiveHeader
	var prefix [4]byte
	if _, err := readArtifactFull(r, prefix[:]); err != nil {
		return header, fmt.Errorf("read metadata length: %w", err)
	}
	metadataLen := uint64(binary.BigEndian.Uint32(prefix[:]))
	if metadataLen == 0 || metadataLen > maxMetadata || metadataLen > uint64(^uint(0)>>1) {
		return header, fmt.Errorf("metadata length %d outside limit", metadataLen)
	}
	metadata := make([]byte, int(metadataLen))
	if _, err := readArtifactFull(r, metadata); err != nil {
		return header, fmt.Errorf("read metadata: %w", err)
	}
	if err := validateArtifactMetadataJSON(metadata); err != nil {
		return header, fmt.Errorf("validate metadata: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(metadata))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&header); err != nil {
		return header, fmt.Errorf("decode metadata: %w", err)
	}
	if header.Type != "artifact_blob" || header.ID == "" || header.Size < 0 {
		return header, fmt.Errorf("invalid artifact metadata")
	}
	if uint64(header.Size) > maxPayload {
		return header, fmt.Errorf("payload size %d exceeds limit", header.Size)
	}
	var sizeBytes [8]byte
	if _, err := readArtifactFull(r, sizeBytes[:]); err != nil {
		return header, fmt.Errorf("read payload length: %w", err)
	}
	payloadLen := binary.BigEndian.Uint64(sizeBytes[:])
	if payloadLen != uint64(header.Size) || payloadLen > maxPayload || payloadLen > uint64(^uint64(0)>>1) {
		return header, fmt.Errorf("payload length does not match bounded metadata size")
	}
	expected, err := hex.DecodeString(header.SHA256)
	if err != nil || len(expected) != sha256.Size {
		return header, fmt.Errorf("invalid SHA-256 metadata")
	}
	hash := sha256.New()
	written, err := copyArtifactN(io.MultiWriter(dst, hash), r, int64(payloadLen))
	if err != nil {
		return header, fmt.Errorf("read payload (%d/%d): %w", written, payloadLen, err)
	}
	if written != int64(payloadLen) || !bytes.Equal(hash.Sum(nil), expected) {
		return header, fmt.Errorf("payload length or SHA-256 mismatch")
	}
	var extra [1]byte
	n, err := readArtifactFull(r, extra[:])
	if n != 0 {
		return header, fmt.Errorf("trailing bytes after frame")
	}
	if err != io.EOF {
		if err != nil {
			return header, fmt.Errorf("check frame end: %w", err)
		}
		return header, fmt.Errorf("unexpected frame EOF state")
	}
	return header, nil
}

func BenchmarkArtifactArchiveEncoding(b *testing.B) {
	payloads := artifactBenchmarkPayloads()
	for _, name := range sortedArtifactBenchmarkPayloadNames(payloads) {
		payload := payloads[name]
		b.Run(name, func(b *testing.B) {
			b.Run("base64-jsonl", func(b *testing.B) {
				var output bytes.Buffer
				b.SetBytes(int64(len(payload)))
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					output.Reset()
					if err := writeArtifactBase64JSONL(&output, payload); err != nil {
						b.Fatal(err)
					}
				}
				b.StopTimer()
				b.ReportMetric(float64(output.Len()), "encoded-B")
			})
			for _, chunkSize := range []int{64 << 10, 256 << 10, 1 << 20} {
				b.Run(fmt.Sprintf("chunked-jsonl-%dKiB", chunkSize/1024), func(b *testing.B) {
					var output bytes.Buffer
					b.SetBytes(int64(len(payload)))
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						output.Reset()
						if err := writeArtifactChunkedJSONL(&output, payload, chunkSize); err != nil {
							b.Fatal(err)
						}
					}
					b.StopTimer()
					b.ReportMetric(float64(output.Len()), "encoded-B")
				})
			}
			b.Run("framed-binary", func(b *testing.B) {
				var output bytes.Buffer
				b.SetBytes(int64(len(payload)))
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					output.Reset()
					if err := writeArtifactFramed(&output, payload); err != nil {
						b.Fatal(err)
					}
				}
				b.StopTimer()
				b.ReportMetric(float64(output.Len()), "encoded-B")
			})
		})
	}
}

// artifactCASPath maps a SHA-256 digest to a sharded filesystem path. This is
// a benchmark fixture, not a production storage implementation.
func syncArtifactDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	if err := dir.Sync(); err != nil {
		_ = dir.Close()
		return err
	}
	return dir.Close()
}

func prepareArtifactCASRoot(root string) error {
	if err := os.Mkdir(root, 0o700); err == nil {
		return syncArtifactDirectory(filepath.Dir(root))
	} else if !os.IsExist(err) {
		return err
	}
	return nil
}

func artifactCASPath(root string, payload []byte) (string, error) {
	digest := sha256.Sum256(payload)
	encoded := hex.EncodeToString(digest[:])
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	dir := filepath.Join(root, encoded[:2])
	if err := os.Mkdir(dir, 0o700); err == nil {
		if err := syncArtifactDirectory(root); err != nil {
			return "", err
		}
	} else if !os.IsExist(err) {
		return "", err
	}
	return filepath.Join(dir, encoded), nil
}

// writeArtifactCASFile models durable immutable CAS insertion: write a private
// temporary file, fsync its bytes, atomically publish it, then fsync its parent
// directory. The caller uses unique payloads in write benchmarks.
func writeArtifactCASFile(root string, payload []byte) error {
	target, err := artifactCASPath(root, payload)
	if err != nil {
		return err
	}
	if _, err := os.Stat(target); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".artifact-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		return err
	}
	dirFile, err := os.Open(dir)
	if err != nil {
		return err
	}
	if err := dirFile.Sync(); err != nil {
		_ = dirFile.Close()
		return err
	}
	return dirFile.Close()
}

func openArtifactCASBenchmarkDB(b *testing.B, synchronous string) (*sql.DB, string) {
	b.Helper()
	if synchronous != "NORMAL" && synchronous != "FULL" {
		b.Fatalf("unsupported SQLite synchronous mode %q", synchronous)
	}
	path := filepath.Join(b.TempDir(), "artifact-cas.db")
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(" + synchronous + ")&_pragma=foreign_keys(ON)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		b.Fatalf("open isolated SQLite CAS benchmark database: %v", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE artifact_cas (
		sha256 BLOB PRIMARY KEY,
		content BLOB NOT NULL
	)`); err != nil {
		_ = db.Close()
		b.Fatalf("create isolated CAS benchmark table: %v", err)
	}
	return db, path
}

func reportArtifactCASDatabaseSize(b *testing.B, db *sql.DB, dbPath string) {
	b.Helper()
	b.StopTimer()
	var busy, logFrames, checkpointedFrames int
	if err := db.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointedFrames); err != nil {
		b.Fatalf("checkpoint isolated CAS database before measuring size: %v", err)
	}
	if busy != 0 {
		b.Fatalf("WAL checkpoint remained busy: busy=%d log=%d checkpointed=%d", busy, logFrames, checkpointedFrames)
	}
	for _, item := range []struct{ suffix, metric string }{
		{"", "db-file-B"},
		{"-wal", "wal-file-B"},
	} {
		if info, err := os.Stat(dbPath + item.suffix); err == nil {
			b.ReportMetric(float64(info.Size()), item.metric)
		}
	}
}

// BenchmarkArtifactBlobCASWrite compares durable immutable insertion per
// operation. SQLite uses WAL with NORMAL (the application's default) and FULL
// synchronous modes; filesystem CAS fsyncs the file and parent directory.
// Payload copying and SHA-256 calculation are timed for both backends.
func BenchmarkArtifactBlobCASWrite(b *testing.B) {
	payloads := artifactBenchmarkPayloads()
	for _, name := range sortedArtifactBenchmarkPayloadNames(payloads) {
		payload := payloads[name]
		b.Run(name, func(b *testing.B) {
			for _, synchronous := range []string{"NORMAL", "FULL"} {
				b.Run("sqlite-"+strings.ToLower(synchronous), func(b *testing.B) {
					db, _ := openArtifactCASBenchmarkDB(b, synchronous)
					defer db.Close()
					b.SetBytes(int64(len(payload)))
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						content := append([]byte(nil), payload...)
						binary.BigEndian.PutUint64(content[:8], uint64(i))
						digest := sha256.Sum256(content)
						tx, err := db.Begin()
						if err != nil {
							b.Fatal(err)
						}
						if _, err := tx.Exec("INSERT INTO artifact_cas(sha256, content) VALUES(?,?)", digest[:], content); err != nil {
							_ = tx.Rollback()
							b.Fatal(err)
						}
						if err := tx.Commit(); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
			b.Run("filesystem-cas-fsync", func(b *testing.B) {
				root := filepath.Join(b.TempDir(), "cas")
				if err := prepareArtifactCASRoot(root); err != nil {
					b.Fatal(err)
				}
				b.SetBytes(int64(len(payload)))
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					content := append([]byte(nil), payload...)
					binary.BigEndian.PutUint64(content[:8], uint64(i))
					if err := writeArtifactCASFile(root, content); err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}

// BenchmarkArtifactBlobCASRead compares verified reads of identical immutable
// payloads. Both paths materialize the payload and recompute SHA-256.
func BenchmarkArtifactBlobCASRead(b *testing.B) {
	payloads := artifactBenchmarkPayloads()
	for _, name := range sortedArtifactBenchmarkPayloadNames(payloads) {
		payload := payloads[name]
		b.Run(name, func(b *testing.B) {
			b.Run("sqlite-normal", func(b *testing.B) {
				db, _ := openArtifactCASBenchmarkDB(b, "NORMAL")
				defer db.Close()
				digest := sha256.Sum256(payload)
				if _, err := db.Exec("INSERT INTO artifact_cas(sha256, content) VALUES(?,?)", digest[:], payload); err != nil {
					b.Fatal(err)
				}
				b.SetBytes(int64(len(payload)))
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					var got []byte
					if err := db.QueryRow("SELECT content FROM artifact_cas WHERE sha256=?", digest[:]).Scan(&got); err != nil {
						b.Fatal(err)
					}
					actual := sha256.Sum256(got)
					if actual != digest {
						b.Fatal("SQLite CAS SHA-256 mismatch")
					}
				}
			})
			b.Run("filesystem-cas", func(b *testing.B) {
				root := filepath.Join(b.TempDir(), "cas")
				if err := prepareArtifactCASRoot(root); err != nil {
					b.Fatal(err)
				}
				if err := writeArtifactCASFile(root, payload); err != nil {
					b.Fatal(err)
				}
				path, err := artifactCASPath(root, payload)
				if err != nil {
					b.Fatal(err)
				}
				expected := sha256.Sum256(payload)
				b.SetBytes(int64(len(payload)))
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					got, err := os.ReadFile(path)
					if err != nil {
						b.Fatal(err)
					}
					actual := sha256.Sum256(got)
					if actual != expected {
						b.Fatal("filesystem CAS SHA-256 mismatch")
					}
				}
			})
		})
	}
}

// BenchmarkArtifactBlobCASCorpusFootprint stores the same 12 unique synthetic
// blobs in both backends. SQLite is checkpointed before measuring its database
// file; filesystem metrics sum payload file lengths, not allocated blocks,
// directory metadata, or filesystem journal space.
func BenchmarkArtifactBlobCASCorpusFootprint(b *testing.B) {
	payloads := artifactBenchmarkPayloads()
	names := sortedArtifactBenchmarkPayloadNames(payloads)
	var logicalBytes int64
	for _, name := range names {
		logicalBytes += int64(len(payloads[name]))
	}
	b.ReportMetric(float64(len(names)), "unique-blobs")
	b.ReportMetric(float64(logicalBytes), "logical-corpus-B")

	b.Run("sqlite-normal", func(b *testing.B) {
		db, path := openArtifactCASBenchmarkDB(b, "NORMAL")
		defer db.Close()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			tx, err := db.Begin()
			if err != nil {
				b.Fatal(err)
			}
			for _, name := range names {
				payload := payloads[name]
				digest := sha256.Sum256(payload)
				if _, err := tx.Exec("INSERT INTO artifact_cas(sha256, content) VALUES(?,?) ON CONFLICT(sha256) DO NOTHING", digest[:], payload); err != nil {
					_ = tx.Rollback()
					b.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				b.Fatal(err)
			}
		}
		b.StopTimer()
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM artifact_cas").Scan(&count); err != nil {
			b.Fatal(err)
		}
		if count != len(names) {
			b.Fatalf("SQLite CAS stored %d blobs, want %d", count, len(names))
		}
		reportArtifactCASDatabaseSize(b, db, path)
	})

	b.Run("filesystem-cas-fsync", func(b *testing.B) {
		root := filepath.Join(b.TempDir(), "cas")
		if err := prepareArtifactCASRoot(root); err != nil {
			b.Fatal(err)
		}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			for _, name := range names {
				if err := writeArtifactCASFile(root, payloads[name]); err != nil {
					b.Fatal(err)
				}
			}
		}
		b.StopTimer()
		var fileBytes int64
		var fileCount int
		err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			fileCount++
			fileBytes += info.Size()
			return nil
		})
		if err != nil {
			b.Fatal(err)
		}
		if fileCount != len(names) || fileBytes != logicalBytes {
			b.Fatalf("CAS corpus mismatch: files=%d bytes=%d, want files=%d bytes=%d", fileCount, fileBytes, len(names), logicalBytes)
		}
		b.ReportMetric(float64(fileCount), "cas-files")
		b.ReportMetric(float64(fileBytes), "cas-file-B")
	})
}

var artifactArchiveMagic = []byte("LOOMAR4\n")

const artifactArchiveTrailerMarker uint32 = ^uint32(0)

type artifactArchiveRecordInput struct {
	ID      string
	Payload []byte
}

type artifactArchiveLimits struct {
	MaxArchiveBytes       uint64
	MaxMetadataBytes      uint64
	MaxBlobBytes          uint64
	MaxAggregateBlobBytes uint64
	MaxRecords            uint64
}

// writeArtifactArchive writes a bounded-format candidate envelope. The SHA-256
// trailer covers the magic and every exact frame byte, but not the trailer.
func writeArtifactArchive(w io.Writer, records []artifactArchiveRecordInput) error {
	digest := sha256.New()
	checked := io.MultiWriter(w, digest)
	if _, err := checked.Write(artifactArchiveMagic); err != nil {
		return err
	}
	for _, record := range records {
		if err := writeArtifactFramedWithID(checked, record.ID, record.Payload); err != nil {
			return err
		}
	}
	var marker [4]byte
	binary.BigEndian.PutUint32(marker[:], artifactArchiveTrailerMarker)
	if _, err := w.Write(marker[:]); err != nil {
		return err
	}
	_, err := w.Write(digest.Sum(nil))
	return err
}

func addArtifactArchiveBytes(total, amount, limit uint64) (uint64, error) {
	if total > limit || amount > limit-total {
		return total, fmt.Errorf("archive byte limit exceeded")
	}
	return total + amount, nil
}

// readArtifactArchive verifies multiple blob frames, their identities, the
// whole-stream checksum trailer, and physical EOF. Payload bytes stream to dst;
// callers must use a private spool and discard it if any later frame fails.
func readArtifactArchive(r io.Reader, dst io.Writer, limits artifactArchiveLimits) ([]artifactArchiveHeader, error) {
	var headers []artifactArchiveHeader
	if limits.MaxArchiveBytes < uint64(len(artifactArchiveMagic)) || limits.MaxMetadataBytes == 0 ||
		limits.MaxBlobBytes == 0 || limits.MaxAggregateBlobBytes == 0 || limits.MaxRecords == 0 {
		return nil, fmt.Errorf("invalid artifact archive limits")
	}
	magic := make([]byte, len(artifactArchiveMagic))
	if _, err := readArtifactFull(r, magic); err != nil {
		return nil, fmt.Errorf("read archive magic: %w", err)
	}
	if !bytes.Equal(magic, artifactArchiveMagic) {
		return nil, fmt.Errorf("invalid artifact archive magic")
	}
	digest := sha256.New()
	_, _ = digest.Write(magic)
	totalBytes := uint64(len(magic))
	var aggregateBytes uint64
	seenIDs := make(map[string]struct{})
	seenDigests := make(map[string]struct{})

	for {
		var prefix [4]byte
		if _, err := readArtifactFull(r, prefix[:]); err != nil {
			return nil, fmt.Errorf("read frame or trailer marker: %w", err)
		}
		var err error
		totalBytes, err = addArtifactArchiveBytes(totalBytes, uint64(len(prefix)), limits.MaxArchiveBytes)
		if err != nil {
			return nil, err
		}
		metadataLen := uint64(binary.BigEndian.Uint32(prefix[:]))
		if metadataLen == uint64(artifactArchiveTrailerMarker) {
			totalBytes, err = addArtifactArchiveBytes(totalBytes, sha256.Size, limits.MaxArchiveBytes)
			if err != nil {
				return nil, err
			}
			var expected [sha256.Size]byte
			if _, err := readArtifactFull(r, expected[:]); err != nil {
				return nil, fmt.Errorf("read archive checksum trailer: %w", err)
			}
			if !bytes.Equal(digest.Sum(nil), expected[:]) {
				return nil, fmt.Errorf("archive checksum mismatch")
			}
			var extra [1]byte
			n, err := readArtifactFull(r, extra[:])
			if n != 0 {
				return nil, fmt.Errorf("trailing bytes after archive trailer")
			}
			if err == io.EOF {
				return headers, nil
			}
			if err != nil {
				return nil, fmt.Errorf("check archive EOF: %w", err)
			}
			return nil, fmt.Errorf("unexpected archive EOF state")
		}
		_, _ = digest.Write(prefix[:])
		if metadataLen == 0 || metadataLen > limits.MaxMetadataBytes || metadataLen > uint64(^uint(0)>>1) {
			return nil, fmt.Errorf("metadata length %d outside limit", metadataLen)
		}
		totalBytes, err = addArtifactArchiveBytes(totalBytes, metadataLen, limits.MaxArchiveBytes)
		if err != nil {
			return nil, err
		}
		metadata := make([]byte, int(metadataLen))
		if _, err := readArtifactFull(io.TeeReader(r, digest), metadata); err != nil {
			return nil, fmt.Errorf("read frame metadata: %w", err)
		}
		if err := validateArtifactMetadataJSON(metadata); err != nil {
			return nil, fmt.Errorf("validate frame metadata: %w", err)
		}
		var header artifactArchiveHeader
		decoder := json.NewDecoder(bytes.NewReader(metadata))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&header); err != nil {
			return nil, fmt.Errorf("decode frame metadata: %w", err)
		}
		if header.Type != "artifact_blob" || header.ID == "" || header.Size < 0 {
			return nil, fmt.Errorf("invalid artifact frame metadata")
		}
		if _, exists := seenIDs[header.ID]; exists {
			return nil, fmt.Errorf("duplicate artifact ID %q", header.ID)
		}
		if uint64(len(headers)) >= limits.MaxRecords {
			return nil, fmt.Errorf("artifact record count exceeds limit")
		}
		var sizeBytes [8]byte
		totalBytes, err = addArtifactArchiveBytes(totalBytes, uint64(len(sizeBytes)), limits.MaxArchiveBytes)
		if err != nil {
			return nil, err
		}
		if _, err := readArtifactFull(io.TeeReader(r, digest), sizeBytes[:]); err != nil {
			return nil, fmt.Errorf("read frame payload length: %w", err)
		}
		payloadLen := binary.BigEndian.Uint64(sizeBytes[:])
		if payloadLen != uint64(header.Size) || payloadLen > limits.MaxBlobBytes || payloadLen > uint64(^uint64(0)>>1) {
			return nil, fmt.Errorf("payload length does not match bounded metadata size")
		}
		totalBytes, err = addArtifactArchiveBytes(totalBytes, payloadLen, limits.MaxArchiveBytes)
		if err != nil {
			return nil, err
		}
		if aggregateBytes > limits.MaxAggregateBlobBytes || payloadLen > limits.MaxAggregateBlobBytes-aggregateBytes {
			return nil, fmt.Errorf("aggregate artifact payload limit exceeded")
		}
		aggregateBytes += payloadLen
		expected, err := hex.DecodeString(header.SHA256)
		if err != nil || len(expected) != sha256.Size {
			return nil, fmt.Errorf("invalid artifact SHA-256 metadata")
		}
		if _, exists := seenDigests[string(expected)]; exists {
			return nil, fmt.Errorf("duplicate artifact blob digest")
		}
		blobHash := sha256.New()
		written, err := copyArtifactN(io.MultiWriter(dst, blobHash, digest), r, int64(payloadLen))
		if err != nil {
			return nil, fmt.Errorf("read artifact payload (%d/%d): %w", written, payloadLen, err)
		}
		if written != int64(payloadLen) || !bytes.Equal(blobHash.Sum(nil), expected) {
			return nil, fmt.Errorf("artifact payload length or SHA-256 mismatch")
		}
		seenIDs[header.ID] = struct{}{}
		seenDigests[string(expected)] = struct{}{}
		headers = append(headers, header)
	}
}

// BenchmarkArtifactBlobSQLiteLargePayload measures modernc SQLite BLOB bind
// and Scan allocation costs beyond the existing 1 MiB fixture ceiling. Payload
// generation and initial insertion are outside the timed region. This remains
// a driver microbenchmark, not an end-to-end archive import measurement.
func BenchmarkArtifactBlobSQLiteLargePayload(b *testing.B) {
	for _, size := range []int{4 << 20, 16 << 20, 64 << 20} {
		b.Run(fmt.Sprintf("%dMiB", size>>20), func(b *testing.B) {
			payload := make([]byte, size)
			if _, err := rand.New(rand.NewSource(int64(size))).Read(payload); err != nil {
				b.Fatal(err)
			}
			digest := sha256.Sum256(payload)

			b.Run("write", func(b *testing.B) {
				store, _ := openArtifactBenchmarkStore(b)
				defer store.Close()
				b.SetBytes(int64(len(payload)))
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if _, err := store.DB.Exec(
						"INSERT INTO artifact_bench(id, sha256, content) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET sha256=excluded.sha256, content=excluded.content",
						"large-artifact", digest[:], payload,
					); err != nil {
						b.Fatal(err)
					}
				}
			})

			b.Run("read", func(b *testing.B) {
				store, _ := openArtifactBenchmarkStore(b)
				defer store.Close()
				if _, err := store.DB.Exec(
					"INSERT INTO artifact_bench(id, sha256, content) VALUES(?,?,?)",
					"large-artifact", digest[:], payload,
				); err != nil {
					b.Fatal(err)
				}
				b.SetBytes(int64(len(payload)))
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					var got []byte
					if err := store.DB.QueryRow(
						"SELECT content FROM artifact_bench WHERE id=?", "large-artifact",
					).Scan(&got); err != nil {
						b.Fatal(err)
					}
					if len(got) != len(payload) || sha256.Sum256(got) != digest {
						b.Fatal("SQLite BLOB read length or digest mismatch")
					}
				}
			})
		})
	}
}

// BenchmarkArtifactBlobSQLiteAggregatePayload reads and retains multiple
// BLOBs (4 and 16 x 16 MiB) in one read transaction. Unlike the single-BLOB benchmark, this
// intentionally keeps every scanned payload live until the iteration ends,
// exposing aggregate Go allocation pressure for import-like staging. Fixtures
// are synthetic and setup is outside the timed region.
func BenchmarkArtifactBlobSQLiteAggregatePayload(b *testing.B) {
	for _, count := range []int{4, 16} {
		const payloadSize = 16 << 20
		b.Run(fmt.Sprintf("%d-blobs-%dMiB-each", count, payloadSize>>20), func(b *testing.B) {
			store, _ := openArtifactBenchmarkStore(b)
			defer store.Close()

			payload := make([]byte, payloadSize)
			if _, err := rand.New(rand.NewSource(int64(count))).Read(payload); err != nil {
				b.Fatal(err)
			}
			digest := sha256.Sum256(payload)
			setupTx, err := store.DB.Begin()
			if err != nil {
				b.Fatal(err)
			}
			for i := 0; i < count; i++ {
				if _, err := setupTx.Exec(
					"INSERT INTO artifact_bench(id, sha256, content) VALUES(?,?,?)",
					fmt.Sprintf("aggregate-%02d", i), digest[:], payload,
				); err != nil {
					_ = setupTx.Rollback()
					b.Fatal(err)
				}
			}
			if err := setupTx.Commit(); err != nil {
				b.Fatal(err)
			}

			totalBytes := int64(count * payloadSize)
			b.SetBytes(totalBytes)
			b.ReportMetric(float64(count), "blobs/op")
			b.ReportMetric(float64(totalBytes), "payload-B/op")
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				tx, err := store.DB.Begin()
				if err != nil {
					b.Fatal(err)
				}
				retained := make([][]byte, 0, count)
				for blob := 0; blob < count; blob++ {
					var got []byte
					if err := tx.QueryRow(
						"SELECT content FROM artifact_bench WHERE id=?",
						fmt.Sprintf("aggregate-%02d", blob),
					).Scan(&got); err != nil {
						_ = tx.Rollback()
						b.Fatal(err)
					}
					if len(got) != payloadSize || sha256.Sum256(got) != digest {
						_ = tx.Rollback()
						b.Fatalf("blob %d length or digest mismatch", blob)
					}
					retained = append(retained, got)
				}
				if err := tx.Commit(); err != nil {
					b.Fatal(err)
				}
				if len(retained) != count {
					b.Fatalf("retained %d blobs, want %d", len(retained), count)
				}
			}
		})
	}
}

// BenchmarkArtifactBlobSQLiteAggregateWriteRollback measures a multi-BLOB
// transaction that writes synthetic payloads and then rolls back. It isolates
// SQLite bind/write/rollback costs and WAL effects without pretending to be a
// production V4 importer. Fixture generation is outside the timed region.
func BenchmarkArtifactBlobSQLiteAggregateWriteRollback(b *testing.B) {
	for _, count := range []int{4, 16} {
		const payloadSize = 16 << 20
		b.Run(fmt.Sprintf("%d-blobs-%dMiB-each", count, payloadSize>>20), func(b *testing.B) {
			store, path := openArtifactBenchmarkStore(b)
			defer store.Close()

			payloads := make([][]byte, count)
			digests := make([][sha256.Size]byte, count)
			for i := range payloads {
				payloads[i] = make([]byte, payloadSize)
				if _, err := rand.New(rand.NewSource(int64(i + count))).Read(payloads[i]); err != nil {
					b.Fatal(err)
				}
				digests[i] = sha256.Sum256(payloads[i])
			}

			totalBytes := int64(count * payloadSize)
			b.SetBytes(totalBytes)
			b.ReportMetric(float64(count), "blobs/op")
			b.ReportMetric(float64(totalBytes), "payload-B/op")
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				tx, err := store.DB.Begin()
				if err != nil {
					b.Fatal(err)
				}
				for blob := range payloads {
					if _, err := tx.Exec(
						"INSERT INTO artifact_bench(id, sha256, content) VALUES(?,?,?)",
						fmt.Sprintf("rollback-%02d", blob), digests[blob][:], payloads[blob],
					); err != nil {
						_ = tx.Rollback()
						b.Fatalf("insert blob %d: %v", blob, err)
					}
				}
				if err := tx.Rollback(); err != nil {
					b.Fatalf("rollback aggregate blob transaction: %v", err)
				}
			}
			b.StopTimer()
			var rows int
			if err := store.DB.QueryRow("SELECT COUNT(*) FROM artifact_bench").Scan(&rows); err != nil {
				b.Fatalf("count rows after rollback: %v", err)
			}
			if rows != 0 {
				b.Fatalf("rollback left %d rows, want 0", rows)
			}
			reportArtifactDatabaseSize(b, store, path)
		})
	}
}
