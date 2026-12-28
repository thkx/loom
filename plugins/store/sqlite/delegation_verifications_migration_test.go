package sqlite

import (
	"testing"
)

func TestEnsureDelegationVerificationRunningStatusMigratesLegacyRows(t *testing.T) {
	store := openDelegationStore(t)
	defer store.Close()

	if _, err := store.DB.Exec("PRAGMA foreign_keys=OFF"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec("DROP INDEX idx_delegation_verifications_task"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec("DROP TABLE delegation_verifications"); err != nil {
		t.Fatal(err)
	}
	_, err := store.DB.Exec(`CREATE TABLE delegation_verifications (
		id TEXT PRIMARY KEY,
		parent_job TEXT NOT NULL, tool_call_id TEXT NOT NULL, task_id TEXT NOT NULL,
		child_job TEXT NOT NULL, artifact_ref TEXT NOT NULL, artifact_sha256 TEXT NOT NULL,
		criterion TEXT NOT NULL, command TEXT NOT NULL, args_json TEXT NOT NULL,
		executor TEXT NOT NULL, isolated INTEGER NOT NULL,
		status TEXT NOT NULL CHECK (status IN ('passed', 'failed', 'error')),
		exit_code INTEGER NOT NULL, stdout TEXT NOT NULL, stderr TEXT NOT NULL,
		stdout_sha256 TEXT NOT NULL, stderr_sha256 TEXT NOT NULL,
		stdout_truncated INTEGER NOT NULL, stderr_truncated INTEGER NOT NULL,
		error TEXT NOT NULL, started_at INTEGER NOT NULL, finished_at INTEGER NOT NULL
	)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.DB.Exec(`INSERT INTO delegation_verifications VALUES
		('legacy','parent','call','task','child','artifact','digest','criterion','go','[]',
		'*local.Executor',0,'passed',0,'out','','out-hash','err-hash',0,0,'',1000,2000)`)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureDelegationVerificationRunningStatus(store.DB); err != nil {
		t.Fatal(err)
	}
	var status, command, definition string
	if err := store.DB.QueryRow("SELECT status,command FROM delegation_verifications WHERE id='legacy'").Scan(&status, &command); err != nil {
		t.Fatal(err)
	}
	if status != "passed" || command != "go" {
		t.Fatalf("legacy verification was not preserved: status=%q command=%q", status, command)
	}
	if err := store.DB.QueryRow("SELECT sql FROM sqlite_master WHERE type='table' AND name='delegation_verifications'").Scan(&definition); err != nil {
		t.Fatal(err)
	}
	if !containsSQLToken(definition, "'running'") || !containsSQLToken(definition, "'unknown'") {
		t.Fatalf("upgraded verification table does not allow recovery states: %s", definition)
	}
}

func containsSQLToken(definition, token string) bool {
	for i := 0; i+len(token) <= len(definition); i++ {
		if definition[i:i+len(token)] == token {
			return true
		}
	}
	return false
}
