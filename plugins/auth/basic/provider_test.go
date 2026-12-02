package basic

import (
	"context"
	"testing"

	"github.com/thkx/loom/kernel/api"
	"github.com/thkx/loom/plugins/store/sqlite"
)

// fakeStore is an in-memory Store so these tests don't need a real SQLite file.
type fakeStore struct {
	byName map[string]sqlite.UserRow
}

func newFakeStore() *fakeStore { return &fakeStore{byName: map[string]sqlite.UserRow{}} }

func (f *fakeStore) CreateUser(u sqlite.UserRow) error {
	if _, exists := f.byName[u.Name]; exists {
		return errAlreadyExists{u.Name}
	}
	f.byName[u.Name] = u
	return nil
}

func (f *fakeStore) UserByName(name string) (sqlite.UserRow, error) {
	u, ok := f.byName[name]
	if !ok {
		return sqlite.UserRow{}, errNotFound{name}
	}
	return u, nil
}

type errAlreadyExists struct{ name string }

func (e errAlreadyExists) Error() string { return "user already exists: " + e.name }

type errNotFound struct{ name string }

func (e errNotFound) Error() string { return "user not found: " + e.name }

func TestCreateUserThenAuthenticateSucceeds(t *testing.T) {
	p := &Provider{Store: newFakeStore(), Iterations: testIterations}
	if err := p.CreateUser("u1", "alice", "member", "correct-password"); err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	u, err := p.Authenticate(context.Background(), "alice:correct-password")
	if err != nil {
		t.Fatalf("Authenticate failed: %v", err)
	}
	if u.ID != "u1" || u.Name != "alice" || u.Role != "member" {
		t.Errorf("unexpected user: %+v", u)
	}
}

func TestAuthenticateRejectsWrongPassword(t *testing.T) {
	p := &Provider{Store: newFakeStore(), Iterations: testIterations}
	if err := p.CreateUser("u1", "alice", "member", "correct-password"); err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	_, err := p.Authenticate(context.Background(), "alice:wrong-password")
	if err == nil {
		t.Fatal("expected an error for the wrong password")
	}
}

func TestAuthenticateRejectsUnknownUser(t *testing.T) {
	p := &Provider{Store: newFakeStore(), Iterations: testIterations}
	_, err := p.Authenticate(context.Background(), "nonexistent:anything")
	if err == nil {
		t.Fatal("expected an error for an unknown user")
	}
}

func TestAuthenticateUnknownUserAndWrongPasswordGiveTheSameErrorMessage(t *testing.T) {
	// 防止用户名枚举：不管是用户不存在还是密码错误，返回的错误消息应该完全一样，
	// 不能让攻击者通过错误消息的差异判断出"这个用户名存在"。
	p := &Provider{Store: newFakeStore(), Iterations: testIterations}
	if err := p.CreateUser("u1", "alice", "member", "correct-password"); err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	_, err1 := p.Authenticate(context.Background(), "alice:wrong-password")
	_, err2 := p.Authenticate(context.Background(), "nonexistent:anything")
	if err1 == nil || err2 == nil {
		t.Fatal("expected both calls to fail")
	}
	if err1.Error() != err2.Error() {
		t.Errorf("expected identical error messages to avoid username enumeration, got %q and %q",
			err1.Error(), err2.Error())
	}
}

func TestAuthenticateRejectsMalformedCredential(t *testing.T) {
	p := &Provider{Store: newFakeStore(), Iterations: testIterations}
	_, err := p.Authenticate(context.Background(), "no-colon-here")
	if err == nil {
		t.Fatal("expected an error for a credential without a colon separator")
	}
}

func TestCanApproveAllowsAdminAndApproverRoles(t *testing.T) {
	p := &Provider{Store: newFakeStore()}
	for _, role := range []string{"admin", "approver"} {
		ok, err := p.CanApprove(context.Background(), api.User{Role: role}, "write_file")
		if err != nil {
			t.Fatalf("unexpected error for role %s: %v", role, err)
		}
		if !ok {
			t.Errorf("expected role %s to be allowed to approve", role)
		}
	}
}

func TestCanApproveDeniesMemberRole(t *testing.T) {
	p := &Provider{Store: newFakeStore()}
	ok, err := p.CanApprove(context.Background(), api.User{Role: "member"}, "write_file")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ok {
		t.Error("expected the member role to be denied approval rights")
	}
}

func TestCreateUserRejectsDuplicateName(t *testing.T) {
	p := &Provider{Store: newFakeStore(), Iterations: testIterations}
	if err := p.CreateUser("u1", "alice", "member", "pw1"); err != nil {
		t.Fatalf("first CreateUser failed: %v", err)
	}
	if err := p.CreateUser("u2", "alice", "admin", "pw2"); err == nil {
		t.Error("expected an error when creating a user with a name that already exists")
	}
}
