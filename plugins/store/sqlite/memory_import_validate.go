package sqlite

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/thkx/loom/kernel/eventlog"
)

const (
	memoryImportMaxLineBytes          = 8 << 20 // 8 MiB per JSONL record.
	memoryImportMaxRecords            = 1_000_000
	memoryImportMaxIdentityFieldBytes = 1 << 10  // 1 KiB per retained identity field.
	memoryImportMaxIdentityBytes      = 64 << 20 // 64 MiB total retained identity bytes.
	memoryImportMaxJSONDepth          = 1000     // Keep archive nesting well below encoding/json's hard limit.
)

type memoryImportStepKey struct {
	jobID  string
	stepID string
}

type memoryImportEventSequenceKey struct {
	sessionID string
	seq       int
}

type memoryImportIdentityBudget struct {
	used int64
}

func (b *memoryImportIdentityBudget) add(values ...string) error {
	for _, value := range values {
		length := int64(len(value))
		if length > memoryImportMaxIdentityFieldBytes {
			return fmt.Errorf("memory export identity field exceeds %d-byte limit", memoryImportMaxIdentityFieldBytes)
		}
		if b.used > memoryImportMaxIdentityBytes-length {
			return fmt.Errorf("memory export identities exceed %d-byte aggregate limit", memoryImportMaxIdentityBytes)
		}
		b.used += length
	}
	return nil
}

// foldMemoryImportJSONKey mirrors encoding/json's field-name folding so
// duplicate detection catches Unicode simple-fold aliases as well as ASCII
// case variants.
func foldMemoryImportJSONKey(key string) string {
	var folded strings.Builder
	folded.Grow(len(key))
	for _, r := range key {
		if 'a' <= r && r <= 'z' {
			r -= 'a' - 'A'
		} else if !('A' <= r && r <= 'Z') {
			r = foldMemoryImportJSONRune(r)
		}
		folded.WriteRune(r)
	}
	return folded.String()
}

func foldMemoryImportJSONRune(r rune) rune {
	for {
		next := unicode.SimpleFold(r)
		if next <= r {
			return next
		}
		r = next
	}
}

// decodeMemoryImportJSON rejects duplicate object keys before decoding into
// structs. encoding/json otherwise silently accepts duplicate keys and lets the
// later value overwrite the earlier one, which makes signed/checksummed archive
// records ambiguous to independent readers.
type memoryImportJSONScanner struct {
	data []byte
	pos  int
}

func scanMemoryImportJSONKeys(data []byte) error {
	s := memoryImportJSONScanner{data: data}
	s.skipSpace()
	if err := s.value(0); err != nil {
		return err
	}
	s.skipSpace()
	if s.pos != len(s.data) {
		return fmt.Errorf("multiple JSON values")
	}
	return nil
}

func (s *memoryImportJSONScanner) skipSpace() {
	for s.pos < len(s.data) {
		switch s.data[s.pos] {
		case ' ', '\t', '\n', '\r':
			s.pos++
		default:
			return
		}
	}
}

func (s *memoryImportJSONScanner) stringEnd() (int, error) {
	if s.pos >= len(s.data) || s.data[s.pos] != '"' {
		return 0, fmt.Errorf("expected JSON string")
	}
	start := s.pos
	s.pos++
	for s.pos < len(s.data) {
		switch s.data[s.pos] {
		case '"':
			s.pos++
			return s.pos, nil
		case '\\':
			value, next, err := memoryImportUnicodeEscape(s.data, s.pos)
			if err != nil {
				if s.pos+1 < len(s.data) && s.data[s.pos+1] == 'u' {
					return 0, err
				}
				s.pos += 2
				continue
			}
			s.pos = next
			switch {
			case 0xD800 <= value && value <= 0xDBFF:
				low, after, err := memoryImportUnicodeEscape(s.data, s.pos)
				if err != nil || low < 0xDC00 || low > 0xDFFF {
					return 0, fmt.Errorf("unpaired high surrogate in JSON string at byte %d", s.pos)
				}
				s.pos = after
			case 0xDC00 <= value && value <= 0xDFFF:
				return 0, fmt.Errorf("unpaired low surrogate in JSON string at byte %d", s.pos)
			}
		default:
			s.pos++
		}
	}
	return 0, fmt.Errorf("unterminated JSON string at byte %d", start)
}

// memoryImportUnicodeEscape parses one complete JSON \\uXXXX escape at offset.
func memoryImportUnicodeEscape(data []byte, offset int) (uint16, int, error) {
	if offset+6 > len(data) || data[offset] != '\\' || data[offset+1] != 'u' {
		return 0, offset, fmt.Errorf("invalid Unicode escape at byte %d", offset)
	}
	decoded, err := hex.DecodeString(string(data[offset+2 : offset+6]))
	if err != nil || len(decoded) != 2 {
		return 0, offset, fmt.Errorf("invalid Unicode escape at byte %d", offset)
	}
	return uint16(decoded[0])<<8 | uint16(decoded[1]), offset + 6, nil
}

func (s *memoryImportJSONScanner) value(depth int) error {
	if depth > memoryImportMaxJSONDepth {
		return fmt.Errorf("JSON nesting exceeds %d levels", memoryImportMaxJSONDepth)
	}
	s.skipSpace()
	if s.pos >= len(s.data) {
		return fmt.Errorf("unexpected end of JSON")
	}
	switch s.data[s.pos] {
	case '{':
		s.pos++
		s.skipSpace()
		seen := make(map[string]struct{})
		if s.pos < len(s.data) && s.data[s.pos] == '}' {
			s.pos++
			return nil
		}
		for {
			s.skipSpace()
			start := s.pos
			end, err := s.stringEnd()
			if err != nil {
				return err
			}
			var key string
			if err := json.Unmarshal(s.data[start:end], &key); err != nil {
				return err
			}
			folded := foldMemoryImportJSONKey(key)
			if _, exists := seen[folded]; exists {
				return fmt.Errorf("duplicate JSON object key %q", key)
			}
			seen[folded] = struct{}{}
			s.skipSpace()
			if s.pos >= len(s.data) || s.data[s.pos] != ':' {
				return fmt.Errorf("expected colon after JSON object key")
			}
			s.pos++
			if err := s.value(depth + 1); err != nil {
				return err
			}
			s.skipSpace()
			if s.pos >= len(s.data) {
				return fmt.Errorf("unterminated JSON object")
			}
			if s.data[s.pos] == '}' {
				s.pos++
				return nil
			}
			if s.data[s.pos] != ',' {
				return fmt.Errorf("expected comma in JSON object")
			}
			s.pos++
		}
	case '[':
		s.pos++
		s.skipSpace()
		if s.pos < len(s.data) && s.data[s.pos] == ']' {
			s.pos++
			return nil
		}
		for {
			if err := s.value(depth + 1); err != nil {
				return err
			}
			s.skipSpace()
			if s.pos >= len(s.data) {
				return fmt.Errorf("unterminated JSON array")
			}
			if s.data[s.pos] == ']' {
				s.pos++
				return nil
			}
			if s.data[s.pos] != ',' {
				return fmt.Errorf("expected comma in JSON array")
			}
			s.pos++
		}
	case '"':
		_, err := s.stringEnd()
		return err
	default:
		start := s.pos
		for s.pos < len(s.data) {
			switch s.data[s.pos] {
			case ' ', '\t', '\n', '\r', ',', ']', '}':
				if start == s.pos {
					return fmt.Errorf("invalid JSON value")
				}
				return nil
			default:
				s.pos++
			}
		}
		if start == s.pos {
			return fmt.Errorf("invalid JSON value")
		}
		return nil
	}
}

func decodeMemoryImportJSON(data []byte, dst any) error {
	if !utf8.Valid(data) {
		return errors.New("memory export JSON is not valid UTF-8")
	}
	if err := scanMemoryImportJSONKeys(data); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return nil
}

type validatedMemoryExport struct {
	Header        memoryExportHeader
	Summary       ExportSummary
	ContentDigest string
}

// validateMemoryExport performs the complete read-only validation pass for a
// Memory Export JSONL archive. It accepts V2 and V3; execution_mode is
// provenance only and must never be used as the imported job's execution mode.
func validateMemoryExport(r io.Reader) (validatedMemoryExport, error) {
	return walkMemoryExport(r, nil)
}

// walkMemoryExport validates an archive and optionally visits each data record.
// Callers that write during the visit must do so inside a transaction: the final
// checksum is verified only after all records have been visited.
func walkMemoryExport(r io.Reader, visit func(memoryExportRecord) error) (validatedMemoryExport, error) {
	var archive validatedMemoryExport
	if r == nil {
		return archive, errors.New("memory import reader is required")
	}

	reader := bufio.NewReader(r)
	hasher := sha256.New()
	lineNumber := 0
	// Reuse one bounded line buffer across records. The caller fully consumes
	// each returned slice before invoking readLine again, avoiding a 4 KiB
	// allocation for every record in both the preflight and apply passes.
	lineBuffer := make([]byte, 0, 4096)
	readLine := func() ([]byte, error) {
		line := lineBuffer[:0]
		for {
			fragment, err := reader.ReadSlice('\n')
			if len(line)+len(fragment) > memoryImportMaxLineBytes {
				return nil, fmt.Errorf("memory export record exceeds %d-byte limit", memoryImportMaxLineBytes)
			}
			line = append(line, fragment...)
			if err == nil {
				lineNumber++
				return line, nil
			}
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			if errors.Is(err, io.EOF) {
				if len(line) == 0 {
					return nil, io.EOF
				}
				return nil, errors.New("memory export contains an unterminated JSONL record")
			}
			return nil, err
		}
	}

	headerLine, err := readLine()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return archive, errors.New("memory export is empty")
		}
		return archive, err
	}
	if err := decodeMemoryImportJSON(bytes.TrimSpace(headerLine), &archive.Header); err != nil {
		return archive, fmt.Errorf("decode memory export header: %w", err)
	}
	if archive.Header.Type != "header" || (archive.Header.Version != 2 && archive.Header.Version != 3) ||
		strings.TrimSpace(archive.Header.WorkspaceID) == "" {
		return archive, errors.New("unsupported or invalid memory export header")
	}
	var identityBudget memoryImportIdentityBudget
	if strings.ContainsRune(archive.Header.WorkspaceID, '\x00') {
		return archive, errors.New("memory export workspace identity contains NUL")
	}
	if err := identityBudget.add(archive.Header.WorkspaceID); err != nil {
		return archive, fmt.Errorf("memory export workspace identity: %w", err)
	}
	_, _ = hasher.Write(headerLine)
	records := 1

	jobIDs := make(map[string]struct{})
	stepIDs := make(map[memoryImportStepKey]struct{})
	eventIDs := make(map[string]struct{})
	eventSequences := make(map[memoryImportEventSequenceKey]struct{})
	phase := 0 // job=1, step=2, event=3
	checksumSeen := false

	for {
		line, readErr := readLine()
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return archive, readErr
		}

		var record memoryExportRecord
		if err := decodeMemoryImportJSON(bytes.TrimSpace(line), &record); err != nil {
			return archive, fmt.Errorf("decode memory export record %d: %w", lineNumber, err)
		}

		if record.Type == "checksum" {
			if checksumSeen || record.Checksum == nil || record.Job != nil || record.Step != nil || record.Event != nil {
				return archive, errors.New("invalid or duplicate memory export checksum record")
			}
			checksumSeen = true
			if record.Checksum.Algorithm != "sha256" || record.Checksum.Records != records {
				return archive, errors.New("memory export checksum metadata mismatch")
			}
			expected, err := hex.DecodeString(record.Checksum.Digest)
			if err != nil || len(expected) != sha256.Size || subtle.ConstantTimeCompare(expected, hasher.Sum(nil)) != 1 {
				return archive, errors.New("memory export checksum mismatch")
			}
			if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
				if err == nil {
					return archive, errors.New("data found after memory export checksum")
				}
				return archive, err
			}
			archive.ContentDigest = hex.EncodeToString(hasher.Sum(nil))
			break
		}

		if checksumSeen {
			return archive, errors.New("data found after memory export checksum")
		}
		switch record.Type {
		case "job":
			if phase > 1 || record.Job == nil || record.Step != nil || record.Event != nil || record.Checksum != nil {
				return archive, fmt.Errorf("invalid job record at line %d", lineNumber)
			}
			phase = 1
			job := *record.Job
			// Session ownership encodes IDs as "<job-id>:<step>". A colon in
			// the job ID is ambiguous, and NUL breaks SQLite's string-length
			// based prefix checks used by workspace-scoped event queries.
			if strings.TrimSpace(job.ID) == "" || strings.ContainsAny(job.ID, ":\x00") ||
				job.WorkspaceID != archive.Header.WorkspaceID {
				return archive, fmt.Errorf("job record at line %d has invalid identity or workspace", lineNumber)
			}
			if err := identityBudget.add(job.ID); err != nil {
				return archive, fmt.Errorf("job %q: %w", job.ID, err)
			}
			if archive.Header.Version == 3 && job.ExecutionMode != "live" && job.ExecutionMode != "archive" {
				return archive, fmt.Errorf("job %q has invalid execution_mode %q", job.ID, job.ExecutionMode)
			}
			if _, exists := jobIDs[job.ID]; exists {
				return archive, fmt.Errorf("duplicate job ID %q", job.ID)
			}
			jobIDs[job.ID] = struct{}{}
			archive.Summary.Jobs++

		case "step":
			if phase > 2 || record.Step == nil || record.Job != nil || record.Event != nil || record.Checksum != nil {
				return archive, fmt.Errorf("invalid step record at line %d", lineNumber)
			}
			phase = 2
			step := *record.Step
			if strings.TrimSpace(step.Job) == "" || strings.TrimSpace(step.ID) == "" ||
				strings.ContainsRune(step.Job, '\x00') || strings.ContainsRune(step.ID, '\x00') {
				return archive, fmt.Errorf("step record at line %d has invalid identity", lineNumber)
			}
			if _, exists := jobIDs[step.Job]; !exists {
				return archive, fmt.Errorf("step %q references unknown job %q", step.ID, step.Job)
			}
			if err := identityBudget.add(step.Job, step.ID); err != nil {
				return archive, fmt.Errorf("step identity: %w", err)
			}
			key := memoryImportStepKey{jobID: step.Job, stepID: step.ID}
			if _, exists := stepIDs[key]; exists {
				return archive, fmt.Errorf("duplicate step ID %q for job %q", step.ID, step.Job)
			}
			stepIDs[key] = struct{}{}
			archive.Summary.Steps++

		case "session_event":
			if record.Event == nil || record.Job != nil || record.Step != nil || record.Checksum != nil {
				return archive, fmt.Errorf("invalid session event record at line %d", lineNumber)
			}
			phase = 3
			event := *record.Event
			if strings.TrimSpace(event.ID) == "" || strings.TrimSpace(event.SessionID) == "" ||
				strings.ContainsRune(event.ID, '\x00') || strings.ContainsRune(event.SessionID, '\x00') ||
				event.Seq < 0 || event.Time.IsZero() {
				return archive, fmt.Errorf("session event at line %d has invalid identity or timestamp", lineNumber)
			}
			jobID := eventlog.JobIDFromSessionID(event.SessionID)
			if _, exists := jobIDs[jobID]; !exists {
				return archive, fmt.Errorf("session event %q references unknown job %q", event.ID, jobID)
			}
			if _, exists := eventIDs[event.ID]; exists {
				return archive, fmt.Errorf("duplicate session event ID %q", event.ID)
			}
			if err := identityBudget.add(event.ID, event.SessionID); err != nil {
				return archive, fmt.Errorf("session event identity: %w", err)
			}
			seqKey := memoryImportEventSequenceKey{sessionID: event.SessionID, seq: event.Seq}
			if _, exists := eventSequences[seqKey]; exists {
				return archive, fmt.Errorf("duplicate sequence %d for session %q", event.Seq, event.SessionID)
			}
			eventIDs[event.ID] = struct{}{}
			eventSequences[seqKey] = struct{}{}
			archive.Summary.Events++

		default:
			return archive, fmt.Errorf("unknown memory export record type %q at line %d", record.Type, lineNumber)
		}

		_, _ = hasher.Write(line)
		records++
		if records > memoryImportMaxRecords {
			return archive, fmt.Errorf("memory export exceeds %d-record limit", memoryImportMaxRecords)
		}
		if visit != nil {
			if err := visit(record); err != nil {
				return archive, fmt.Errorf("apply memory export record %d: %w", lineNumber, err)
			}
		}
	}

	if !checksumSeen {
		return archive, errors.New("memory export checksum record is missing")
	}
	return archive, nil
}
