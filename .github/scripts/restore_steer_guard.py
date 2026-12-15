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

# A stale EventLog attempt may be reconciled only after the old Step has stopped.
unknown_test = Path("plugins/orchestrate/dag/unknown_tool_recovery_test.go")
unknown_source = unknown_test.read_text()
old = '''\tif !ok {
\t\tt.Fatal("expected generation zero to start")
\t}
\tif err := d.ResetPersistently("a", generationResetterStub{generation: 1}); err != nil {'''
new = '''\tif !ok {
\t\tt.Fatal("expected generation zero to start")
\t}
\tif applied, err := d.TransitionAtGeneration("a", started.Generation, Failed, "", "old attempt stopped", nil); err != nil || !applied {
\t\tt.Fatalf("finish old generation before Steer: applied=%t err=%v", applied, err)
\t}
\tif err := d.ResetPersistently("a", generationResetterStub{generation: 1}); err != nil {'''
if unknown_source.count(old) != 1:
    raise SystemExit("unknown_tool_recovery_test.go: expected one stale replay reset anchor")
unknown_test.write_text(unknown_source.replace(old, new, 1))

# A running attempt must be rejected by Steer; the generation CAS test starts from a stopped attempt.
sqlite_test = Path("plugins/store/sqlite/step_resume_test.go")
sqlite_source = sqlite_test.read_text()
old = '''if err := store.SaveStep(job, "a", "coder", "work", "running", "", "", nil); err != nil {
\t\tt.Fatalf("save initial generation: %v", err)
\t}
\tgenerations, err := store.ResetSteps(job, []string{"a"})'''
new = '''if err := store.SaveStep(job, "a", "coder", "work", "failed", "", "old attempt stopped", nil); err != nil {
\t\tt.Fatalf("save stopped generation: %v", err)
\t}
\tgenerations, err := store.ResetSteps(job, []string{"a"})'''
if sqlite_source.count(old) != 1:
    raise SystemExit("step_resume_test.go: expected one stale CAS reset anchor")
sqlite_test.write_text(sqlite_source.replace(old, new, 1))

# Resume of a completed Job is a read-only retrieval of its durable result; cancelled Jobs stay terminal.
app_file = Path("plugins/orchestrate/loop/app.go")
app_source = app_file.read_text()
old = '''\tswitch status {
\tcase "running", "claimed", "failed":
\t\t// Running may be a crashed execution; claimed has not started side effects.
\tcase "queued":'''
new = '''\tswitch status {
\tcase "done":
\t\treader, ok := a.Store.(interface {
\t\t\tJobResult(string) (string, json.RawMessage, string, error)
\t\t})
\t\tif !ok {
\t\t\treturn "", fmt.Errorf("resume %s: store cannot read the durable terminal result", jobID)
\t\t}
\t\t_, raw, _, err := reader.JobResult(jobID)
\t\tif err != nil {
\t\t\treturn "", fmt.Errorf("resume %s: read durable terminal result: %w", jobID, err)
\t\t}
\t\tif len(raw) == 0 || string(raw) == "null" {
\t\t\treturn "", nil
\t\t}
\t\tvar value string
\t\tif err := json.Unmarshal(raw, &value); err != nil {
\t\t\treturn "", fmt.Errorf("resume %s: decode durable terminal result: %w", jobID, err)
\t\t}
\t\treturn value, nil
\tcase "running", "claimed", "failed":
\t\t// Running may be a crashed execution; claimed has not started side effects.
\tcase "cancelled":
\t\treturn "", fmt.Errorf("resume %s: cancelled Job cannot be restarted", jobID)
\tcase "queued":'''
if app_source.count(old) != 1:
    raise SystemExit("app.go: expected one terminal Resume status switch")
app_file.write_text(app_source.replace(old, new, 1))


# Restore PR54's persisted-plan identity check inside the same SQLite transaction
# that advances generations. Runtime SQLite resets must never clear a row whose
# immutable definition differs from the in-memory DAG snapshot.
replace_once(
    "plugins/orchestrate/dag/dag.go",
    "type GenerationStepResetter interface {\n\tResetSteps(job string, ids []string) (map[string]int64, error)\n}\n",
    "type GenerationStepResetter interface {\n\tResetSteps(job string, ids []string) (map[string]int64, error)\n}\n\n"
    "type GenerationStepDefinitionResetter interface {\n\tResetStepsWithDefinitions(job string, steps []PlanStep) (map[string]int64, error)\n}\n",
)
replace_once(
    "plugins/orchestrate/dag/dag.go",
    "\tids := make([]string, 0, len(affected))\n\tfor _, step := range affected {\n\t\tids = append(ids, step.ID)\n\t}\n\tgenerations, err := resetter.ResetSteps(d.JobID, ids)",
    "\tids := make([]string, 0, len(affected))\n\tdefinitions := make([]PlanStep, 0, len(affected))\n\tfor _, step := range affected {\n\t\tids = append(ids, step.ID)\n\t\tdefinitions = append(definitions, PlanStep{ID: step.ID, Agent: step.Agent, Input: step.Input, DependsOn: append([]string(nil), step.DependsOn...)})\n\t}\n\tvar generations map[string]int64\n\tvar err error\n\tif checked, ok := resetter.(GenerationStepDefinitionResetter); ok {\n\t\tgenerations, err = checked.ResetStepsWithDefinitions(d.JobID, definitions)\n\t} else {\n\t\tgenerations, err = resetter.ResetSteps(d.JobID, ids)\n\t}",
)
sqlite_file = Path("plugins/store/sqlite/store.go")
sqlite_source = sqlite_file.read_text()
marker = "func (s *Store) ResetSteps(job string, ids []string) (map[string]int64, error) {"
if sqlite_source.count(marker) != 1:
    raise SystemExit("store.go: expected one ResetSteps implementation")
method = """func (s *Store) ResetStepsWithDefinitions(job string, steps []dag.PlanStep) (map[string]int64, error) {
	if strings.TrimSpace(job) == "" || len(steps) == 0 {
		return nil, fmt.Errorf("job ID and at least one Step definition are required")
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, fmt.Errorf("begin definition-checked Step reset: %w", err)
	}
	defer tx.Rollback()

	generations := make(map[string]int64, len(steps))
	seen := make(map[string]struct{}, len(steps))
	for _, step := range steps {
		if strings.TrimSpace(step.ID) == "" {
			return nil, fmt.Errorf("Step ID must not be empty")
		}
		if _, ok := seen[step.ID]; ok {
			return nil, fmt.Errorf("duplicate Step ID %q", step.ID)
		}
		seen[step.ID] = struct{}{}

		var agent, input, dependsOn, status string
		if err := tx.QueryRow(`SELECT agent,input,depends_on,status FROM steps WHERE job=? AND id=?`, job, step.ID).
			Scan(&agent, &input, &dependsOn, &status); err != nil {
			return nil, fmt.Errorf("inspect persisted Step %s before reset: %w", step.ID, err)
		}
		expectedDependsOn := strings.Join(step.DependsOn, ",")
		if agent != step.Agent || input != step.Input || dependsOn != expectedDependsOn {
			return nil, fmt.Errorf("persisted Step %s definition differs from in-memory DAG", step.ID)
		}
		if status == "running" {
			return nil, fmt.Errorf("cannot reset running Step %s for job %s", step.ID, job)
		}
		result, err := tx.Exec(`UPDATE steps SET generation=generation+1,status='pending',output='',error='',updated_at=?
			WHERE job=? AND id=? AND status!='running'`, time.Now().Unix(), job, step.ID)
		if err != nil {
			return nil, fmt.Errorf("reset Step %s: %w", step.ID, err)
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("inspect reset Step %s: %w", step.ID, err)
		}
		if changed != 1 {
			return nil, fmt.Errorf("cannot reset Step %s for job %s", step.ID, job)
		}
		var generation int64
		if err := tx.QueryRow("SELECT generation FROM steps WHERE job=? AND id=?", job, step.ID).Scan(&generation); err != nil {
			return nil, fmt.Errorf("read reset generation for Step %s: %w", step.ID, err)
		}
		generations[step.ID] = generation
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit definition-checked Step reset: %w", err)
	}
	return generations, nil
}

"""
sqlite_file.write_text(sqlite_source.replace(marker, method + marker, 1))

app_file = Path("plugins/orchestrate/loop/app.go")
app_source = app_file.read_text()
if app_source.count('return "", fmt.Errorf("resume %s: cancelled Job cannot be restarted", jobID)') != 1:
    raise SystemExit("app.go: cancelled Resume branch anchor missing")
app_file.write_text(app_source.replace(
    'return "", fmt.Errorf("resume %s: cancelled Job cannot be restarted", jobID)',
    'return "", fmt.Errorf("任务 %s 已被取消，不能重新启动", jobID)',
    1,
))

test_file = Path("plugins/orchestrate/dag/dag_test.go")
test_source = test_file.read_text()
func_start = test_source.find("func TestGenerationTransitionRejectsStaleExecutionAfterReset")
func_end = test_source.find("\nfunc ", func_start + 1)
if func_start < 0 or func_end < 0:
    raise SystemExit("dag_test.go: stale-generation test not found")
block = test_source[func_start:func_end]
old = '\tif err := d.ResetPersistently("a", generationResetterStub{generation: 1}); err != nil {'
new = (
    '\tif applied, err := d.TransitionAtGeneration("a", started.Generation, Failed, "", "old attempt stopped", nil); err != nil || !applied {\n'
    '\t\tt.Fatalf("stop old generation before reset: applied=%t err=%v", applied, err)\n'
    '\t}\n'
    + old
)
if block.count(old) != 1:
    raise SystemExit("dag_test.go: stale-generation reset anchor missing or ambiguous")
test_source = test_source[:func_start] + block.replace(old, new, 1) + test_source[func_end:]
test_file.write_text(test_source)


# Existing Steer fixtures persisted coder/work but constructed DAGs without those
# immutable fields. Make the in-memory plans accurately represent the durable plan.
test_file = Path("plugins/orchestrate/loop/app_steer_test.go")
test_source = test_file.read_text()
replace_test = [
    (
        'dag.New("job3", []*dag.Step{{ID: "a", Status: dag.Done, Output: "a-output"}, {ID: "b", Status: dag.Done, Output: "b-output", DependsOn: []string{"a"}}})',
        'dag.New("job3", []*dag.Step{{ID: "a", Agent: "coder", Input: "work", Status: dag.Done, Output: "a-output"}, {ID: "b", Agent: "coder", Input: "work", Status: dag.Done, Output: "b-output", DependsOn: []string{"a"}}})',
    ),
    (
        'dag.New("job4", []*dag.Step{{ID: "a"}})',
        'dag.New("job4", []*dag.Step{{ID: "a", Agent: "coder", Input: "work"}})',
    ),
    (
        'dag.New("replan-steer", []*dag.Step{{ID: "a", Status: dag.Done, Output: "durable output"}})',
        'dag.New("replan-steer", []*dag.Step{{ID: "a", Agent: "coder", Input: "work", Status: dag.Done, Output: "durable output"}})',
    ),
    (
        'dag.New("steer-before-replan", []*dag.Step{{ID: "a", Status: dag.Failed, Error: "old failure"}})',
        'dag.New("steer-before-replan", []*dag.Step{{ID: "a", Agent: "coder", Input: "work", Status: dag.Failed, Error: "old failure"}})',
    ),
]
for old_fixture, new_fixture in replace_test:
    count = test_source.count(old_fixture)
    if count != (2 if "replan-steer" in old_fixture else 1):
        raise SystemExit(f"app_steer_test.go: expected fixture count mismatch for {old_fixture!r}: {count}")
    test_source = test_source.replace(old_fixture, new_fixture)
test_file.write_text(test_source)


# Keep the persisted dependency graph identical to the in-memory DAG fixture.
replace_once(
    "plugins/orchestrate/loop/app_steer_test.go",
    '\tfor _, id := range []string{"a", "b"} {\n'
    '\t\tif err := store.SaveStep("job3", id, "coder", "work", "done", id+"-output", "", nil); err != nil {\n'
    '\t\t\tt.Fatal(err)\n'
    '\t\t}\n'
    '\t}',
    '\tif err := store.SaveStep("job3", "a", "coder", "work", "done", "a-output", "", nil); err != nil {\n'
    '\t\tt.Fatal(err)\n'
    '\t}\n'
    '\tif err := store.SaveStep("job3", "b", "coder", "work", "done", "b-output", "", []string{"a"}); err != nil {\n'
    '\t\tt.Fatal(err)\n'
    '\t}',
)


# Exercise the real Agent-call window: Steer must not publish a new generation
# while the prior Agent invocation is still blocked in external work.
replace_once(
    "plugins/orchestrate/loop/app_steer_test.go",
    '\t"testing"\n',
    '\t"testing"\n\t"time"\n',
)
steer_test = Path("plugins/orchestrate/loop/app_steer_test.go")
steer_source = steer_test.read_text()
steer_source += """

type blockingSteerAgent struct {
	started chan struct{}
	release chan struct{}
}

func (r *blockingSteerAgent) Run(ctx context.Context, sess *session.Session, input string) (string, error) {
	close(r.started)
	<-r.release
	return "completed:" + input, nil
}

func TestSteerRejectsWhileAgentCallIsInFlight(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.JobStart("blocked-steer", "test in-flight Steer", "", ""); err != nil {
		t.Fatal(err)
	}

	d, err := dag.New("blocked-steer", []*dag.Step{{ID: "a", Agent: "blocking", Input: "work"}})
	if err != nil {
		t.Fatal(err)
	}
	app := &App{Store: store}
	app.trackDAG("blocked-steer", d)
	defer app.untrackDAG("blocked-steer")

	runner := &blockingSteerAgent{started: make(chan struct{}), release: make(chan struct{})}
	exec := &dag.Executor{Agents: map[string]dag.AgentRunner{"blocking": runner}, Saver: store}
	runDone := make(chan error, 1)
	go func() {
		_, runErr := exec.Run(context.Background(), d)
		runDone <- runErr
	}()

	select {
	case <-runner.started:
	case <-time.After(5 * time.Second):
		t.Fatal("Agent call did not reach its deterministic blocking point")
	}

	if err := app.Steer("blocked-steer", SteerOptions{Step: "a"}); err == nil {
		t.Fatal("Steer must reject a reset while the old Agent call is still in flight")
	}
	state, _ := d.State("a")
	if state.Status != dag.Running || state.Generation != 0 {
		t.Fatalf("rejected Steer changed in-memory execution: %+v", state)
	}
	rows, err := store.LoadSteps("blocked-steer")
	if err != nil {
		t.Fatal(err)
	}
	if rows["a"].Status != string(dag.Running) || rows["a"].Generation != 0 {
		t.Fatalf("rejected Steer changed durable execution: %+v", rows["a"])
	}

	close(runner.release)
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("original Agent execution failed after release: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("original Agent execution did not finish after release")
	}
	state, _ = d.State("a")
	if state.Status != dag.Done || state.Generation != 0 {
		t.Fatalf("original generation did not complete cleanly: %+v", state)
	}
}
"""
steer_test.write_text(steer_source)


# Reject reset based on the live DAG state before touching SQLite. Step execution
# marks Running in memory before the Agent call; durable status is intentionally
# left Pending until a terminal transition is committed.
replace_once(
    "plugins/orchestrate/dag/dag.go",
    '\taffected := []*Step{d.index[id]}\n'
    '\taffected = append(affected, d.downstreamLocked(id)... )',
    '\taffected := []*Step{d.index[id]}\n'
    '\taffected = append(affected, d.downstreamLocked(id)... )',
) if False else None
replace_once(
    "plugins/orchestrate/dag/dag.go",
    '\taffected := []*Step{d.index[id]}\n'
    '\taffected = append(affected, d.downstreamLocked(id)...)\n'
    '\tids := make([]string, 0, len(affected))',
    '\taffected := []*Step{d.index[id]}\n'
    '\taffected = append(affected, d.downstreamLocked(id)...)\n'
    '\tfor _, step := range affected {\n'
    '\t\tif step.Status == Running {\n'
    '\t\t\treturn fmt.Errorf("cannot Steer job %s while affected Step %s is running", d.JobID, step.ID)\n'
    '\t\t}\n'
    '\t}\n'
    '\tids := make([]string, 0, len(affected))',
)
# The SQLite row remains Pending while an Agent call is in flight; assert that
# Steer's rejection preserves that durable pre-execution state and generation.
replace_once(
    "plugins/orchestrate/loop/app_steer_test.go",
    'if err := app.Steer("blocked-steer", SteerOptions{Step: "a"}); err == nil {\n'
    '\t\tt.Fatal("Steer must reject a reset while the old Agent call is still in flight")\n'
    '\t}',
    'if err := app.Steer("blocked-steer", SteerOptions{Step: "a"}); err == nil {\n'
    '\t\tt.Fatal("Steer must reject a reset while the old Agent call is still in flight")\n'
    '\t} else if !strings.Contains(err.Error(), "is running") {\n'
    '\t\tt.Fatalf("Steer rejected for an unexpected reason: %v", err)\n'
    '\t}',
)
replace_once(
    "plugins/orchestrate/loop/app_steer_test.go",
    '\tif rows["a"].Status != string(dag.Running) || rows["a"].Generation != 0 {\n'
    '\t\tt.Fatalf("rejected Steer changed durable execution: %+v", rows["a"])\n'
    '\t}',
    '\tif rows["a"].Status != string(dag.Pending) || rows["a"].Generation != 0 {\n'
    '\t\tt.Fatalf("rejected Steer changed durable pre-execution state: %+v", rows["a"])\n'
    '\t}',
)
replace_once(
    "plugins/orchestrate/loop/app_steer_test.go",
    '\t"testing"\n\t"time"\n',
    '\t"strings"\n\t"testing"\n\t"time"\n',
)
