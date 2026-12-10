package ctl

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLocalRequestGuardRejectsNonLoopbackHost(t *testing.T) {
	called := false
	handler := localRequestGuard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/execution?job=x", nil)
	req.Host = "attacker.example"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || called {
		t.Fatalf("non-loopback Host: status=%d called=%t, want 403 without dispatch", rec.Code, called)
	}
}

func TestLocalRequestGuardRejectsCrossSiteMutations(t *testing.T) {
	tests := []struct {
		name   string
		header string
		value  string
	}{
		{name: "origin", header: "Origin", value: "https://attacker.example"},
		{name: "fetch metadata", header: "Sec-Fetch-Site", value: "cross-site"},
		{name: "same-site sibling", header: "Sec-Fetch-Site", value: "same-site"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			handler := localRequestGuard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				called = true
				w.WriteHeader(http.StatusNoContent)
			}))
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/steer", nil)
			req.Host = "127.0.0.1:8787"
			req.Header.Set(tc.header, tc.value)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden || called {
				t.Fatalf("cross-site mutation: status=%d called=%t, want 403 without dispatch", rec.Code, called)
			}
		})
	}
}

func TestLocalRequestGuardAllowsLocalAndNonBrowserRequests(t *testing.T) {
	tests := []struct {
		name   string
		host   string
		origin string
		fetch  string
	}{
		{name: "local IP origin", host: "127.0.0.1:8787", origin: "http://127.0.0.1:8787"},
		{name: "localhost origin", host: "localhost:8787", origin: "http://localhost:8787", fetch: "same-origin"},
		{name: "CLI without browser headers", host: "127.0.0.1:8787"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			handler := localRequestGuard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				called = true
				w.WriteHeader(http.StatusNoContent)
			}))
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/steer", nil)
			req.Host = tc.host
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.fetch != "" {
				req.Header.Set("Sec-Fetch-Site", tc.fetch)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusNoContent || !called {
				t.Fatalf("local request: status=%d called=%t, want 204 and dispatch", rec.Code, called)
			}
		})
	}
}

func TestIsLoopbackRequestHost(t *testing.T) {
	for _, host := range []string{"127.0.0.1:8787", "localhost:8787", "[::1]:8787", "127.0.0.2"} {
		if !isLoopbackRequestHost(host) {
			t.Errorf("isLoopbackRequestHost(%q) = false, want true", host)
		}
	}
	for _, host := range []string{"attacker.example", "192.168.1.10:8787", "0.0.0.0:8787", "[::]:8787"} {
		if isLoopbackRequestHost(host) {
			t.Errorf("isLoopbackRequestHost(%q) = true, want false", host)
		}
	}
}


type nonLoopbackTestListener struct{}

func (nonLoopbackTestListener) Accept() (net.Conn, error) { return nil, nil }
func (nonLoopbackTestListener) Close() error              { return nil }
func (nonLoopbackTestListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4zero, Port: 8787}
}

func TestServeRejectsNonLoopbackListener(t *testing.T) {
	if err := (&Server{}).Serve(nonLoopbackTestListener{}); err == nil {
		t.Fatal("Serve must reject a listener bound to a non-loopback address")
	}
}
