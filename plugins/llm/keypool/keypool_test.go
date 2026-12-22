package keypool

import (
	"errors"
	"strings"
	"testing"
)

func TestReportStoresSafeErrorClass(t *testing.T) {
	p := New([]KeyEntry{{ID: "primary", Value: "secret-key"}})
	providerBody := "provider-error-body-secret-marker"
	p.Report("secret-key", &RetryableError{Status: 429, Err: errors.New(providerBody)})

	status := p.Status()
	if len(status) != 1 {
		t.Fatalf("got %d key statuses, want 1", len(status))
	}
	if status[0].LastErr != "http_429" {
		t.Fatalf("LastErr = %q, want http_429", status[0].LastErr)
	}
	if strings.Contains(status[0].LastErr, providerBody) {
		t.Fatalf("provider response body leaked into LastErr: %q", status[0].LastErr)
	}

	p.Report("secret-key", nil)
	if got := p.Status()[0].LastErr; got != "" {
		t.Fatalf("LastErr after success = %q, want empty", got)
	}
}

func TestReportUsesGenericClassWithoutHTTPStatus(t *testing.T) {
	p := New([]KeyEntry{{ID: "primary", Value: "secret-key"}})
	p.Report("secret-key", &RetryableError{Err: errors.New("transport failure")})

	if got := p.Status()[0].LastErr; got != "retryable_error" {
		t.Fatalf("LastErr = %q, want retryable_error", got)
	}
}
}
