package pluginproc

import "testing"

func TestRingBufferTruncatesToMaxSize(t *testing.T) {
	r := &ringBuffer{max: 5}
	r.Write([]byte("abcdefgh"))
	if got := r.String(); got != "defgh" {
		t.Errorf("expected last 5 bytes 'defgh', got %q", got)
	}
}

func TestRingBufferAccumulatesAcrossWrites(t *testing.T) {
	r := &ringBuffer{max: 100}
	r.Write([]byte("abc"))
	r.Write([]byte("def"))
	if got := r.String(); got != "abcdef" {
		t.Errorf("expected accumulated 'abcdef', got %q", got)
	}
}

func TestRingBufferEmptyByDefault(t *testing.T) {
	r := &ringBuffer{max: 10}
	if got := r.String(); got != "" {
		t.Errorf("expected empty string, got %q", got)
	}
}
