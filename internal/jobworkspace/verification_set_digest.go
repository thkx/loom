package jobworkspace

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
)

// VerificationArtifactSetDigest returns a deterministic digest for an exact
// artifact set. Input order is irrelevant; paths, byte lengths, and content
// digests are committed in canonical path order.
func VerificationArtifactSetDigest(artifacts []VerificationArtifact) (string, error) {
	if len(artifacts) == 0 || len(artifacts) > 64 {
		return "", errors.New("verification artifact set must contain between 1 and 64 artifacts")
	}
	ordered := append([]VerificationArtifact(nil), artifacts...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Path < ordered[j].Path })

	h := sha256.New()
	_, _ = h.Write([]byte("loom-verification-artifact-set-v1\x00"))
	var total int64
	for i, artifact := range ordered {
		if !validVerificationArtifactPath(artifact.Path) {
			return "", fmt.Errorf("verification artifact path %q must be a normalized relative workspace path", artifact.Path)
		}
		if i > 0 && ordered[i-1].Path == artifact.Path {
			return "", fmt.Errorf("verification artifact set contains duplicate path %q", artifact.Path)
		}
		if len(artifact.Bytes) > 8<<20 {
			return "", fmt.Errorf("verification artifact %q exceeds the 8 MiB capture limit", artifact.Path)
		}
		total += int64(len(artifact.Bytes))
		if total > 32<<20 {
			return "", errors.New("verification artifact set exceeds the 32 MiB aggregate limit")
		}
		sum := sha256.Sum256(artifact.Bytes)
		digest := hex.EncodeToString(sum[:])
		if digest != artifact.SHA256 {
			return "", fmt.Errorf("verification artifact %q bytes do not match the persisted digest", artifact.Path)
		}
		var length [8]byte
		binary.BigEndian.PutUint64(length[:], uint64(len(artifact.Path)))
		_, _ = h.Write(length[:])
		_, _ = h.Write([]byte(artifact.Path))
		binary.BigEndian.PutUint64(length[:], uint64(len(artifact.Bytes)))
		_, _ = h.Write(length[:])
		_, _ = h.Write(sum[:])
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
