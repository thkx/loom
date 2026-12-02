package perm

import (
	"context"
	"testing"
)

func TestImplicitIdentityAuthenticateIgnoresCredentialAndSucceeds(t *testing.T) {
	var id ImplicitIdentity
	u, err := id.Authenticate(context.Background(), "anything-at-all")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if u.ID == "" || u.Role != "admin" {
		t.Errorf("expected a fixed admin user, got %+v", u)
	}
}

func TestImplicitIdentityAuthenticateReturnsSameUserRegardlessOfInput(t *testing.T) {
	var id ImplicitIdentity
	u1, _ := id.Authenticate(context.Background(), "")
	u2, _ := id.Authenticate(context.Background(), "some-other-credential")
	if u1 != u2 {
		t.Errorf("expected the same implicit user every time, got %+v and %+v", u1, u2)
	}
}

func TestImplicitIdentityCanApproveAlwaysTrue(t *testing.T) {
	var id ImplicitIdentity
	u, _ := id.Authenticate(context.Background(), "")
	ok, err := id.CanApprove(context.Background(), u, "any_tool")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Error("expected CanApprove to always return true for personal profile")
	}
}
