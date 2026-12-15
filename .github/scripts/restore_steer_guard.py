from pathlib import Path


def replace_once(path: str, old: str, new: str) -> None:
    file = Path(path)
    source = file.read_text()
    count = source.count(old)
    if count != 1:
        raise SystemExit(f"{path}: expected one patch anchor, found {count}")
    file.write_text(source.replace(old, new, 1))


# PR54 introduced a second generation field and a callback-based ResetWith API.
# PR106 already owns generation updates through ResetPersistently + SQLite CAS.
dag_file = Path("plugins/orchestrate/dag/dag.go")
dag_source = dag_file.read_text()
duplicate_field = "\tGeneration int64 // increments on Steer so old event history cannot satisfy a new execution\n"
if dag_source.count(duplicate_field) != 1:
    raise SystemExit("dag.go: expected the PR54 duplicate Generation field exactly once")
dag_source = dag_source.replace(duplicate_field, "", 1)
reset_marker = "func (d *DAG) Reset(id string) {"
reset_start = dag_source.find(reset_marker)
if reset_start < 0 or dag_source.find(reset_marker, reset_start + 1) >= 0:
    raise SystemExit("dag.go: expected exactly one in-memory Reset method")
next_function = dag_source.find("\nfunc ", reset_start)
if next_function < 0:
    raise SystemExit("dag.go: could not find end of in-memory Reset method")
reset_impl = """func (d *DAG) Reset(id string) {
    d.mu.Lock()
    defer d.mu.Unlock()
    if d.finished {
        return
    }
    if step, ok := d.index[id]; ok {
        step.Status, step.Output, step.Error = Pending, "", ""
    }
    for _, step := range d.downstreamLocked(id) {
        step.Status, step.Output, step.Error = Pending, "", ""
    }
}
"""
dag_source = dag_source[:reset_start] + reset_impl + dag_source[next_function + 1:]
legacy_reset = "func (d *DAG) Reset(id string) error {"
legacy_start = dag_source.find(legacy_reset)
if legacy_start >= 0:
    legacy_end = dag_source.find("\nfunc ", legacy_start)
    if legacy_end < 0:
        raise SystemExit("dag.go: could not find end of legacy error-returning Reset")
    dag_source = dag_source[:legacy_start] + dag_source[legacy_end + 1:]

dag_file.write_text(dag_source)

# PR54's reconciliation helper used an older exported name. Reuse PR106's
# generation-aware public identity accessor instead of restoring a duplicate API.
reconcile_file = Path("plugins/orchestrate/loop/app_reconcile.go")
reconcile_source = reconcile_file.read_text()
if reconcile_source.count("dag.StepSessionID(") != 2:
    raise SystemExit("app_reconcile.go: expected two legacy StepSessionID references")
reconcile_file.write_text(reconcile_source.replace("dag.StepSessionID(", "dag.SessionIDForStep("))

# Keep the regression intent, but exercise the persistent reset API used by runtime.
test_file = Path("plugins/orchestrate/dag/dag_test.go")
test_source = test_file.read_text()
test_source = test_source.replace(
    'if err := d.Reset("a"); err == nil {',
    'if err := d.ResetPersistently("a", generationResetterStub{generation: 1}); err == nil {',
)
test_source = test_source.replace(
    'if err := d.Reset("missing"); err == nil {',
    'if err := d.ResetPersistently("missing", generationResetterStub{generation: 1}); err == nil {',
)
if "if err := d.Reset(" in test_source:
    raise SystemExit("dag_test.go: found an unconverted error-returning Reset assertion")

# Replace PR54's removed TrySetRunning test with the generation-aware atomic claim API.
old_claim_test = """func TestTrySetRunningRevalidatesPendingDependencies(t *testing.T) {
	d, err := New("job-claim", []*Step{
		{ID: "a"},
		{ID: "b", DependsOn: []string{"a"}},
	})
	if err != nil {
		t.Fatalf("new DAG: %v", err)
	}
	if d.TrySetRunning("b") {
		t.Fatal("step with incomplete dependency must not be claimed")
	}
	d.SetDone("a", "result")
	if !d.TrySetRunning("b") {
		t.Fatal("step with completed dependency should be claimed")
	}
	if d.TrySetRunning("b") {
		t.Fatal("already-running step must not be claimed twice")
	}
}
"""
new_claim_test = """func TestStartStepRevalidatesPendingDependencies(t *testing.T) {
	d, err := New("job-claim", []*Step{
		{ID: "a"},
		{ID: "b", DependsOn: []string{"a"}},
	})
	if err != nil {
		t.Fatalf("new DAG: %v", err)
	}
	if _, ok := d.StartStep("b"); ok {
		t.Fatal("step with incomplete dependency must not be claimed")
	}
	d.SetDone("a", "result")
	if _, ok := d.StartStep("b"); !ok {
		t.Fatal("step with completed dependency should be claimed")
	}
	if _, ok := d.StartStep("b"); ok {
		t.Fatal("already-running step must not be claimed twice")
	}
}
"""
if old_claim_test not in test_source:
    raise SystemExit("dag_test.go: expected legacy TrySetRunning test not found")
test_source = test_source.replace(old_claim_test, new_claim_test)
test_file.write_text(test_source)

replace_once(
    "plugins/orchestrate/dag/dag.go",
    "\taffected = append(affected, d.downstreamLocked(id)...)\n\tids := make([]string, 0, len(affected))",
    "\taffected = append(affected, d.downstreamLocked(id)...)\n"
    "\tfor _, step := range affected {\n"
    "\t\tif step.Status == Running {\n"
    '\t\t\treturn fmt.Errorf("cannot Steer job %s while affected step %s is running", d.JobID, step.ID)\n'
    "\t\t}\n"
    "\t}\n"
    "\tids := make([]string, 0, len(affected))",
)

replace_once(
    "plugins/store/sqlite/store.go",
    "\tfor _, id := range ids {\n"
    "\t\tresult, err := tx.Exec(`UPDATE steps\n"
    "\t\t\tSET generation=generation+1, status='pending', output='', error='', updated_at=?\n"
    "\t\t\tWHERE job=? AND id=?`, time.Now().Unix(), job, id)",
    "\tfor _, id := range ids {\n"
    "\t\tvar status string\n"
    '\t\tif err := tx.QueryRow("SELECT status FROM steps WHERE job=? AND id=?", job, id).Scan(&status); err != nil {\n'
    '\t\t\treturn nil, fmt.Errorf("inspect Step %s before reset: %w", id, err)\n'
    "\t\t}\n"
    '\t\tif status == "running" {\n'
    '\t\t\treturn nil, fmt.Errorf("cannot reset running Step %s for job %s", id, job)\n'
    "\t\t}\n"
    "\t\tresult, err := tx.Exec(`UPDATE steps\n"
    "\t\t\tSET generation=generation+1, status='pending', output='', error='', updated_at=?\n"
    "\t\t\tWHERE job=? AND id=? AND status!='running'`, time.Now().Unix(), job, id)",
)

test_file = Path("plugins/orchestrate/dag/dag_test.go")
source = test_file.read_text()
anchor = (
    '\tstarted, ok := d.StartStep("a")\n'
    '\tif !ok {\n'
    '\t\tt.Fatal("expected initial Step execution to start")\n'
    '\t}\n'
    '\tif err := d.ResetPersistently("a", generationResetterStub{generation: 1}); err != nil {'
)
replacement = (
    '\tstarted, ok := d.StartStep("a")\n'
    '\tif !ok {\n'
    '\t\tt.Fatal("expected initial Step execution to start")\n'
    '\t}\n'
    '\tif applied, err := d.TransitionAtGeneration("a", started.Generation, Failed, "", "execution stopped", nil); err != nil || !applied {\n'
    '\t\tt.Fatalf("finish old generation before Steer: applied=%t err=%v", applied, err)\n'
    '\t}\n'
    '\tif err := d.ResetPersistently("a", generationResetterStub{generation: 1}); err != nil {'
)
if source.count(anchor) != 2:
    raise SystemExit(f"dag_test.go: expected two stale-generation anchors, found {source.count(anchor)}")
source = source.replace(anchor, replacement)
insert_before = "func TestDAGCompletionAndSteerShareTransitionBarrier"
test = """func TestResetPersistentlyRejectsRunningAffectedSteps(t *testing.T) {
\ttests := []struct {
\t\tname  string
\t\tsteps []*Step
\t\tstart string
\t\treset string
\t}{
\t\t{name: "target", steps: []*Step{{ID: "a"}}, start: "a", reset: "a"},
\t\t{name: "downstream", steps: []*Step{{ID: "a", Status: Done}, {ID: "b", DependsOn: []string{"a"}}}, start: "b", reset: "a"},
\t}
\tfor _, tt := range tests {
\t\tt.Run(tt.name, func(t *testing.T) {
\t\t\td, err := New("running-steer", tt.steps)
\t\t\tif err != nil { t.Fatal(err) }
\t\t\tif _, ok := d.StartStep(tt.start); !ok { t.Fatalf("could not start %s", tt.start) }
\t\t\tif err := d.ResetPersistently(tt.reset, generationResetterStub{generation: 1}); err == nil {
\t\t\t\tt.Fatal("Steer unexpectedly reset an affected running Step")
\t\t\t}
\t\t\tstate, _ := d.State(tt.start)
\t\t\tif state.Status != Running || state.Generation != 0 {
\t\t\t\tt.Fatalf("rejected Steer changed running Step: %+v", state)
\t\t\t}
\t\t})
\t}
}

"""
if source.count(insert_before) != 1:
    raise SystemExit("dag_test.go: test insertion anchor is not unique")
test_file.write_text(source.replace(insert_before, test + insert_before, 1))

sqlite_test = Path("plugins/store/sqlite/dag_plan_atomic_test.go")
source = sqlite_test.read_text()
source += """

func TestResetStepsRejectsRunningStepAtomically(t *testing.T) {
\tstore, err := Open(":memory:")
\tif err != nil { t.Fatal(err) }
\tdefer store.Close()
\tif err := store.SaveStep("job-running", "step-a", "agent", "", "running", "", "", nil); err != nil {
\t\tt.Fatal(err)
\t}
\tif _, err := store.ResetSteps("job-running", []string{"step-a"}); err == nil {
\t\tt.Fatal("expected running Step reset to be rejected")
\t}
\tvar status string
\tvar generation int64
\tif err := store.DB.QueryRow("SELECT status,generation FROM steps WHERE job=? AND id=?", "job-running", "step-a").Scan(&status, &generation); err != nil {
\t\tt.Fatal(err)
\t}
\tif status != "running" || generation != 0 {
\t\tt.Fatalf("rejected reset changed durable Step: status=%q generation=%d", status, generation)
\t}
}
"""
sqlite_test.write_text(source)
