package ctl

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thkx/loom/plugins/store/sqlite"
)

func TestTokenBudgetPageShowsDurableSnapshotAndUnknownReservations(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "budget.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()

	if err := store.ConfigureTokenBudget(t.Context(), tokenBudgetAccount, 2000); err != nil {
		t.Fatal(err)
	}
	if err := store.ReserveTokenBudget(t.Context(), tokenBudgetAccount, "unknown-attempt", 1000); err != nil {
		t.Fatal(err)
	}
	if err := store.SettleTokenBudget(t.Context(), "unknown-attempt", nil); err != nil {
		t.Fatal(err)
	}
	if err := store.ReserveTokenBudget(t.Context(), tokenBudgetAccount, "reserved-attempt", 1000); err != nil {
		t.Fatal(err)
	}

	server := &SubmissionServer{TokenBudget: store}
	recorder := httptest.NewRecorder()
	server.handleTokenBudgetPage(recorder, httptest.NewRequest(http.MethodGet, "/ui/budget", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	for _, want := range []string{"Durable token budget", "2000", "Unknown", "unknown-attempt", "unknown", "reserved-attempt", "confirm-stopped"} {
		if !strings.Contains(recorder.Body.String(), want) {
			t.Errorf("budget page does not contain %q: %s", want, recorder.Body.String())
		}
	}
	if recorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", recorder.Header().Get("Cache-Control"))
	}
}

func TestTokenBudgetPageRequiresReaderAndGET(t *testing.T) {
	server := &SubmissionServer{}
	recorder := httptest.NewRecorder()
	server.handleTokenBudgetPage(recorder, httptest.NewRequest(http.MethodGet, "/ui/budget", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing store status = %d, want 503", recorder.Code)
	}

	store, err := sqlite.Open(filepath.Join(t.TempDir(), "budget.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	server.TokenBudget = store
	recorder = httptest.NewRecorder()
	server.handleTokenBudgetPage(recorder, httptest.NewRequest(http.MethodPost, "/ui/budget", nil))
	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", recorder.Code)
	}
}
