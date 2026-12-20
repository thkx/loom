package sqlite

import "testing"

func TestEnsureDelegationVerificationArtifactSetIsIdempotent(t *testing.T) {
	store := openDelegationStore(t)
	defer store.Close()

	for i := 0; i < 2; i++ {
		if err := ensureDelegationVerificationArtifactSet(store.DB); err != nil {
			t.Fatalf("migration pass %d: %v", i+1, err)
		}
	}
	for _, column := range []string{"artifact_set_sha256", "artifact_count"} {
		var found bool
		rows, err := store.DB.Query("PRAGMA table_info(delegation_verifications)")
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var cid, notNull, primaryKey int
			var name, typ string
			var defaultValue any
			if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &primaryKey); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			if name == column {
				found = true
			}
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		if !found {
			t.Fatalf("verification table is missing %q", column)
		}
	}
	var table string
	if err := store.DB.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name='delegation_verification_artifacts'").Scan(&table); err != nil {
		t.Fatalf("artifact manifest table missing: %v", err)
	}
}
