package sqlite

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"
)

// scanMemoryImportJSONKeys is an isolated benchmark candidate for replacing
// Decoder.Token traversal. The normal json.Unmarshal remains the authoritative
// syntax/type decoder after this allocation-light duplicate-key scan.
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
			s.pos += 2
		default:
			s.pos++
		}
	}
	return 0, fmt.Errorf("unterminated JSON string at byte %d", start)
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

func decodeMemoryImportJSONScanned(data []byte, dst any) error {
	if err := scanMemoryImportJSONKeys(data); err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}

func TestMemoryImportJSONScannerMatchesDuplicateKeyCorpus(t *testing.T) {
	cases := []struct {
		name string
		json string
		bad  bool
	}{
		{name: "ordinary nested", json: `{"type":"job","job":{"id":"a","metadata":{"x":[1,true,null,"s"]}}}`},
		{name: "escaped key alias", json: "{\"a\":1,\"" + "\\u0061" + "\":2}", bad: true},
		{name: "unicode simple fold", json: "{\"status\":\"done\",\"" + "\\u017fTATUS" + "\":\"failed\"}", bad: true},
		{name: "case alias nested", json: `{"job":{"id":"a","ID":"b"}}`, bad: true},
		{name: "duplicate nested unknown", json: `{"metadata":{"x":1,"x":2}}`, bad: true},
		{name: "escaped strings", json: "{\"text\":\"escaped " + "\\" + "\" quote and " + "\\\\" + " slash\",\"key\":\"value\"}"},
		{name: "array objects", json: `[{"a":1},{"a":2}]`},
		{name: "trailing value", json: `{} {}`, bad: true},
		{name: "invalid escape", json: "{\"x\":\"" + "\\" + "q\"}", bad: true},
		{name: "trailing comma", json: `{"x":1,}`, bad: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got any
			err := decodeMemoryImportJSONScanned([]byte(tc.json), &got)
			if (err != nil) != tc.bad {
				t.Fatalf("scanner result err=%v, want bad=%v", err, tc.bad)
			}
		})
	}
}

func BenchmarkDecodeMemoryImportJSON(b *testing.B) {
	data := []byte(`{"type":"session_event","event":{"event_id":"event-0000000000000001","session_id":"job-0000000000000001:step","seq":12,"kind":"tool_call","time":"2026-12-06T12:34:56.123456789Z","payload":"{\\"tool\\":\\"read_file\\",\\"path\\":\\"internal/example.go\\"}","metadata":{"provider":"example","model":"model-v1","labels":["a","b","c"]}}}`)
	b.Run("token-walk", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			var record memoryExportRecord
			if err := decodeMemoryImportJSON(data, &record); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("byte-scan", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			var record memoryExportRecord
			if err := decodeMemoryImportJSONScanned(data, &record); err != nil {
				b.Fatal(err)
			}
		}
	})
	_ = bytes.MinRead
}
