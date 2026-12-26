package sqlite

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

func decodeMemoryImportJSONTokenWalk(data []byte, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := consumeMemoryImportJSONValueTokenWalk(decoder, 0); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return json.Unmarshal(data, dst)
}

func consumeMemoryImportJSONValueTokenWalk(decoder *json.Decoder, depth int) error {
	if depth > memoryImportMaxJSONDepth {
		return errors.New("excessive nesting")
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
		seen := make(map[string]struct{})
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return err
			}
			key := keyToken.(string)
			folded := foldMemoryImportJSONKey(key)
			if _, exists := seen[folded]; exists {
				return errors.New("duplicate JSON object key")
			}
			seen[folded] = struct{}{}
			if err := consumeMemoryImportJSONValueTokenWalk(decoder, depth+1); err != nil {
				return err
			}
		}
		_, err := decoder.Token()
		return err
	case '[':
		for decoder.More() {
			if err := consumeMemoryImportJSONValueTokenWalk(decoder, depth+1); err != nil {
				return err
			}
		}
		_, err := decoder.Token()
		return err
	default:
		return errors.New("unexpected delimiter")
	}
}

func TestMemoryImportJSONScannerMatchesDuplicateKeyCorpus(t *testing.T) {
	cases := []struct {
		name string
		json string
		bad  bool
	}{
		{name: "ordinary nested", json: "{\"type\":\"job\",\"job\":{\"id\":\"a\",\"metadata\":{\"x\":[1,true,null,\"s\"]}}}"},
		{name: "escaped key alias", json: "{\"a\":1,\"" + "\\u0061" + "\":2}", bad: true},
		{name: "unicode simple fold", json: "{\"status\":\"done\",\"" + "\\u017fTATUS" + "\":\"failed\"}", bad: true},
		{name: "case alias nested", json: "{\"job\":{\"id\":\"a\",\"ID\":\"b\"}}", bad: true},
		{name: "duplicate nested unknown", json: "{\"metadata\":{\"x\":1,\"x\":2}}", bad: true},
		{name: "escaped strings", json: "{\"text\":\"a\\\\b\",\"key\":\"value\"}"},
		{name: "array objects", json: "[{\"a\":1},{\"a\":2}]"},
		{name: "trailing value", json: "{} {}", bad: true},
		{name: "invalid escape", json: "{\"x\":\"\\q\"}", bad: true},
		{name: "trailing comma", json: "{\"x\":1,}", bad: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got, baseline any
			err := decodeMemoryImportJSON([]byte(tc.json), &got)
			baselineErr := decodeMemoryImportJSONTokenWalk([]byte(tc.json), &baseline)
			if (err != nil) != tc.bad {
				t.Fatalf("scanner result err=%v, want bad=%v", err, tc.bad)
			}
			if (baselineErr != nil) != tc.bad {
				t.Fatalf("token-walk result err=%v, want bad=%v", baselineErr, tc.bad)
			}
			if err == nil && !reflect.DeepEqual(got, baseline) {
				t.Fatalf("decoded values differ: scanner=%#v token-walk=%#v", got, baseline)
			}
		})
	}
}

func BenchmarkDecodeMemoryImportJSON(b *testing.B) {
	data := []byte("{\"type\":\"session_event\",\"event\":{\"event_id\":\"event-0000000000000001\",\"session_id\":\"job-0000000000000001:step\",\"seq\":12,\"kind\":\"tool_call\",\"time\":\"2026-12-06T12:34:56.123456789Z\",\"payload\":\"tool output\",\"metadata\":{\"provider\":\"example\",\"model\":\"model-v1\",\"labels\":[\"a\",\"b\",\"c\"]}}}")
	b.Run("token-walk", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			var record memoryExportRecord
			if err := decodeMemoryImportJSONTokenWalk(data, &record); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("byte-scan", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			var record memoryExportRecord
			if err := decodeMemoryImportJSON(data, &record); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func TestMemoryImportJSONScannerRejectsExcessiveNesting(t *testing.T) {
	input := strings.Repeat("[", memoryImportMaxJSONDepth+1) + "null" + strings.Repeat("]", memoryImportMaxJSONDepth+1)
	var value any
	if err := decodeMemoryImportJSON([]byte(input), &value); err == nil || !strings.Contains(err.Error(), "JSON nesting exceeds") {
		t.Fatalf("expected nesting rejection, got %v", err)
	}
}
