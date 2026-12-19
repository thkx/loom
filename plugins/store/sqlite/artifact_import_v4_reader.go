package sqlite

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

type artifactV4ReaderLimits struct {
	MaxMetadataBytes       uint32
	MaxRecords             int
	MaxEventBytes          int64
	MaxAggregateEventBytes int64
	MaxBlobBytes           int64
	MaxAggregateBlobBytes  int64
}

type artifactV4ReadSummary struct {
	Records     int
	Events      int
	Blobs       int
	EventBytes  int64
	BlobBytes   int64
	ContentHash [sha256.Size]byte
}

// walkArtifactV4Archive validates V4 framing and archive integrity while
// streaming payloads to visit. The visitor must consume payload before
// returning; any unread bytes are drained before the next frame. Payload
// memory is therefore controlled by the visitor, not by this reader.
func walkArtifactV4Archive(
	source io.Reader,
	limits artifactV4ReaderLimits,
	visit func(artifactV4Envelope, io.Reader, int64) error,
) (artifactV4ReadSummary, error) {
	var summary artifactV4ReadSummary
	if source == nil {
		return summary, errors.New("artifact V4 reader is required")
	}
	if limits.MaxMetadataBytes == 0 || limits.MaxRecords <= 0 ||
		limits.MaxEventBytes <= 0 || limits.MaxAggregateEventBytes <= 0 ||
		limits.MaxBlobBytes <= 0 || limits.MaxAggregateBlobBytes <= 0 {
		return summary, errors.New("artifact V4 reader limits must all be positive")
	}

	reader := bufio.NewReader(source)
	hasher := sha256.New()
	magic := make([]byte, len(artifactV4Magic))
	if _, err := io.ReadFull(reader, magic); err != nil {
		return summary, fmt.Errorf("read artifact V4 magic: %w", err)
	}
	if string(magic) != string(artifactV4Magic) {
		return summary, errors.New("invalid artifact V4 magic")
	}
	_, _ = hasher.Write(magic)

	for {
		var metadataLengthBytes [4]byte
		if _, err := io.ReadFull(reader, metadataLengthBytes[:]); err != nil {
			return summary, fmt.Errorf("read artifact V4 frame marker: %w", err)
		}
		metadataLength := binary.BigEndian.Uint32(metadataLengthBytes[:])
		if metadataLength == artifactV4TrailerMarker {
			var expected [sha256.Size]byte
			if _, err := io.ReadFull(reader, expected[:]); err != nil {
				return summary, fmt.Errorf("read artifact V4 trailer digest: %w", err)
			}
			actual := hasher.Sum(nil)
			if subtle.ConstantTimeCompare(expected[:], actual) != 1 {
				return summary, errors.New("artifact V4 archive checksum mismatch")
			}
			if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
				if err == nil {
					return summary, errors.New("data found after artifact V4 trailer")
				}
				return summary, fmt.Errorf("check artifact V4 physical EOF: %w", err)
			}
			copy(summary.ContentHash[:], actual)
			return summary, nil
		}
		if metadataLength == 0 || metadataLength > limits.MaxMetadataBytes {
			return summary, fmt.Errorf("artifact V4 metadata length %d exceeds limit %d", metadataLength, limits.MaxMetadataBytes)
		}
		if summary.Records >= limits.MaxRecords {
			return summary, fmt.Errorf("artifact V4 archive exceeds %d records", limits.MaxRecords)
		}
		_, _ = hasher.Write(metadataLengthBytes[:])
		metadata := make([]byte, int(metadataLength))
		if _, err := io.ReadFull(reader, metadata); err != nil {
			return summary, fmt.Errorf("read artifact V4 metadata: %w", err)
		}
		_, _ = hasher.Write(metadata)

		var envelope artifactV4Envelope
		if err := decodeArtifactV4JSON(metadata, &envelope); err != nil {
			return summary, fmt.Errorf("decode artifact V4 record %d: %w", summary.Records+1, err)
		}
		if err := validateArtifactV4EnvelopeShape(envelope); err != nil {
			return summary, fmt.Errorf("invalid artifact V4 record %d: %w", summary.Records+1, err)
		}

		var payloadLengthBytes [8]byte
		if _, err := io.ReadFull(reader, payloadLengthBytes[:]); err != nil {
			return summary, fmt.Errorf("read artifact V4 payload length: %w", err)
		}
		_, _ = hasher.Write(payloadLengthBytes[:])
		payloadLength := binary.BigEndian.Uint64(payloadLengthBytes[:])
		if payloadLength > uint64(^uint64(0)>>1) {
			return summary, errors.New("artifact V4 payload length exceeds supported range")
		}
		payloadSize := int64(payloadLength)
		switch envelope.Type {
		case "session_event":
			if payloadSize > limits.MaxEventBytes || summary.EventBytes > limits.MaxAggregateEventBytes-payloadSize {
				return summary, errors.New("artifact V4 event payload budget exceeded")
			}
			summary.Events++
			summary.EventBytes += payloadSize
		case "artifact_blob":
			if payloadSize > limits.MaxBlobBytes || summary.BlobBytes > limits.MaxAggregateBlobBytes-payloadSize {
				return summary, errors.New("artifact V4 blob payload budget exceeded")
			}
			summary.Blobs++
			summary.BlobBytes += payloadSize
		default:
			if payloadSize != 0 {
				return summary, fmt.Errorf("artifact V4 %q record must not contain a payload", envelope.Type)
			}
		}

		payload := &artifactV4CountingReader{
			reader: io.TeeReader(&io.LimitedReader{R: reader, N: payloadSize}, hasher),
		}
		if visit != nil {
			if err := visit(envelope, payload, payloadSize); err != nil {
				return summary, fmt.Errorf("visit artifact V4 record %d: %w", summary.Records+1, err)
			}
		}
		if _, err := io.Copy(io.Discard, payload); err != nil {
			return summary, fmt.Errorf("read artifact V4 payload: %w", err)
		}
		if payload.read != payloadSize {
			return summary, fmt.Errorf("truncated artifact V4 payload: expected %d bytes, got %d", payloadSize, payload.read)
		}
		summary.Records++
	}
}

// decodeArtifactV4JSON rejects duplicate keys, invalid UTF-8, and unknown
// fields. The V4 wire contract is deliberately strict so a producer cannot
// smuggle ambiguous or silently ignored metadata into an imported archive.
func decodeArtifactV4JSON(data []byte, dst any) error {
	if !utf8.Valid(data) {
		return errors.New("artifact V4 metadata is not valid UTF-8")
	}
	if err := scanMemoryImportJSONKeys(data); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return nil
}

func validateArtifactV4EnvelopeShape(record artifactV4Envelope) error {
	present := 0
	for _, ok := range []bool{
		record.Header != nil,
		record.Job != nil,
		record.Step != nil,
		record.Event != nil,
		record.Provenance != nil,
		record.Blob != nil,
		record.Ref != nil,
	} {
		if ok {
			present++
		}
	}
	if present != 1 {
		return errors.New("record must contain exactly one typed payload")
	}
	switch record.Type {
	case "header":
		if record.Header == nil {
			return errors.New("header record has the wrong payload")
		}
	case "job":
		if record.Job == nil {
			return errors.New("job record has the wrong payload")
		}
	case "step":
		if record.Step == nil {
			return errors.New("step record has the wrong payload")
		}
	case "session_event":
		if record.Event == nil {
			return errors.New("session_event record has the wrong payload")
		}
	case "event_provenance":
		if record.Provenance == nil {
			return errors.New("event_provenance record has the wrong payload")
		}
	case "artifact_blob":
		if record.Blob == nil {
			return errors.New("artifact_blob record has the wrong payload")
		}
	case "artifact_ref":
		if record.Ref == nil {
			return errors.New("artifact_ref record has the wrong payload")
		}
	default:
		return fmt.Errorf("unknown record type %q", record.Type)
	}
	return nil
}

type artifactV4CountingReader struct {
	reader io.Reader
	read   int64
}

func (r *artifactV4CountingReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.read += int64(n)
	return n, err
}
