package sqlite

import (
	"database/sql"
	"errors"
	"testing"
)

func TestCreateUserThenUserByNameRoundTrip(t *testing.T) {
	st := newTestStore(t)

	err := st.CreateUser(UserRow{
		ID: "u1", Name: "alice", Role: "admin",
		PasswordHash: "hash", Salt: "salt", Iterations: 100000,
	})
	if err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}

	got, err := st.UserByName("alice")
	if err != nil {
		t.Fatalf("UserByName failed: %v", err)
	}
	if got.ID != "u1" || got.Role != "admin" || got.PasswordHash != "hash" ||
		got.Salt != "salt" || got.Iterations != 100000 {
		t.Errorf("unexpected row: %+v", got)
	}
}

func TestUserByNameReturnsErrNoRowsForUnknownUser(t *testing.T) {
	st := newTestStore(t)
	_, err := st.UserByName("nonexistent")
	if !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("expected sql.ErrNoRows, got %v", err)
	}
}

func TestCreateUserRejectsDuplicateName(t *testing.T) {
	st := newTestStore(t)
	if err := st.CreateUser(UserRow{ID: "u1", Name: "alice", Role: "member",
		PasswordHash: "h1", Salt: "s1", Iterations: 1}); err != nil {
		t.Fatalf("first CreateUser failed: %v", err)
	}
	// Different ID, same name -- must be rejected by the UNIQUE index on name.
	err := st.CreateUser(UserRow{ID: "u2", Name: "alice", Role: "admin",
		PasswordHash: "h2", Salt: "s2", Iterations: 1})
	if err == nil {
		t.Error("expected an error when creating a second user with the same name")
	}
}

func TestCreateUserRejectsDuplicateID(t *testing.T) {
	st := newTestStore(t)
	if err := st.CreateUser(UserRow{ID: "u1", Name: "alice", Role: "member",
		PasswordHash: "h1", Salt: "s1", Iterations: 1}); err != nil {
		t.Fatalf("first CreateUser failed: %v", err)
	}
	// Same ID (the PRIMARY KEY), different name -- must be rejected too.
	err := st.CreateUser(UserRow{ID: "u1", Name: "bob", Role: "admin",
		PasswordHash: "h2", Salt: "s2", Iterations: 1})
	if err == nil {
		t.Error("expected an error when creating a second user with the same ID")
	}
}
