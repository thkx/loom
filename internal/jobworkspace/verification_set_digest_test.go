package jobworkspace

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func verificationArtifact(path, content string) VerificationArtifact {
	sum := sha256.Sum256([]byte(content))
	return VerificationArtifact{Path: path, Bytes: []byte(content), SHA256: hex.EncodeToString(sum[:])}
}

func TestVerificationArtifactSetDigestIsOrderIndependentAndContentBound(t *testing.T) {
	a := verificationArtifact("README.md", "readme")
	b := verificationArtifact("src/main.go", "package main")
	first, err := VerificationArtifactSetDigest([]VerificationArtifact{a, b})
	if err != nil {
		t.Fatal(err)
	}
	reordered, err := VerificationArtifactSetDigest([]VerificationArtifact{b, a})
	if err != nil {
		t.Fatal(err)
	}
	if first != reordered {
		t.Fatalf("artifact set digest depends on input order: %s != %s", first, reordered)
	}
	changed, err := VerificationArtifactSetDigest([]VerificationArtifact{a, verificationArtifact("src/main.go", "package other")})
	if err != nil {
		t.Fatal(err)
	}
	if first == changed {
		t.Fatal("artifact set digest did not change when artifact content changed")
	}
}

func TestVerificationArtifactSetDigestRejectsAmbiguousOrInvalidSets(t *testing.T) {
	valid := verificationArtifact("README.md", "readme")
	cases := []struct {
		name string
		set  []VerificationArtifact
	}{
		{name: "empty", set: nil},
		{name: "duplicate path", set: []VerificationArtifact{valid, valid}},
		{name: "unsafe path", set: []VerificationArtifact{verificationArtifact("../escape", "x")}},
		{name: "digest mismatch", set: []VerificationArtifact{{Path: "README.md", Bytes: []byte("changed"), SHA256: valid.SHA256}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := VerificationArtifactSetDigest(tc.set); err == nil {
				t.Fatal("expected artifact set validation error")
			}
		})
	}
}
