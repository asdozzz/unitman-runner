package opencode

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runner/temporal/activity/workspace"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeExecutor struct {
	answer  OpenCodeAnswer
	err     error
	panic   interface{}
	calls   int
	block   bool
	lastReq OpenCodeRequest
}

func (f *fakeExecutor) Execute(ctx context.Context, req OpenCodeRequest) (OpenCodeAnswer, error) {
	f.calls++
	f.lastReq = req
	if f.panic != nil {
		panic(f.panic)
	}
	if f.block {
		<-ctx.Done()
		return OpenCodeAnswer{}, ctx.Err()
	}
	return f.answer, f.err
}

func validCommand() HodCommand {
	return HodCommand{
		Prompt: "Создай юнит",
		URL:    "https://opencode.internal/api",
		Model:  "gpt-5-codex",
		ApiKey: "sk-super-secret",
	}
}

func TestActivityAnswer(t *testing.T) {
	session := "sess_01"
	executor := &fakeExecutor{answer: OpenCodeAnswer{SessionID: &session, Text: "Готово"}}
	acts := &Activities{OpenCode: executor}

	result, err := acts.VipolnitHodOpenCodeActivity(context.Background(), validCommand())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.Success || result.Kind != KindAnswer {
		t.Fatalf("unexpected result: %+v", result)
	}
	if result.Answer == nil || *result.Answer != "Готово" {
		t.Fatalf("unexpected answer: %+v", result.Answer)
	}
	if result.Questions == nil || len(result.Questions) != 0 {
		t.Fatalf("questions must be an empty array: %#v", result.Questions)
	}
	if result.ExternalSessionID == nil || *result.ExternalSessionID != session {
		t.Fatalf("unexpected session: %+v", result.ExternalSessionID)
	}
}

func TestActivityKeepsKnownSession(t *testing.T) {
	executor := &fakeExecutor{answer: OpenCodeAnswer{Text: "Готово"}}
	acts := &Activities{OpenCode: executor}
	cmd := validCommand()
	cmd.SessionID = "sess_from_previous_turn"

	result, err := acts.VipolnitHodOpenCodeActivity(context.Background(), cmd)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.ExternalSessionID == nil || *result.ExternalSessionID != cmd.SessionID {
		t.Fatalf("known session was lost: %+v", result.ExternalSessionID)
	}
}

func TestActivityQuestionReturnsImmediately(t *testing.T) {
	executor := &fakeExecutor{answer: OpenCodeAnswer{Questions: []Vopros{
		{ID: "q1", Text: "Окружение?", Options: []Variant{{ID: "o1", Label: "stage"}}},
	}}}
	acts := &Activities{OpenCode: executor}

	started := time.Now()
	result, err := acts.VipolnitHodOpenCodeActivity(context.Background(), validCommand())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if time.Since(started) > time.Second {
		t.Fatal("question turn must not wait for an answer")
	}
	if !result.Success || result.Kind != KindQuestion || len(result.Questions) != 1 {
		t.Fatalf("unexpected result: %+v", result)
	}
	if result.Answer != nil || result.ErrorKey != nil {
		t.Fatalf("question must not carry answer/error: %+v", result)
	}
}

func TestActivityUnexpectedResponse(t *testing.T) {
	executor := &fakeExecutor{err: fmt.Errorf("%w: no choices", ErrUnexpectedResponse)}
	acts := &Activities{OpenCode: executor}

	result, err := acts.VipolnitHodOpenCodeActivity(context.Background(), validCommand())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Kind != KindError || result.ErrorKey == nil || *result.ErrorKey != ErrorKeyUnexpectedKind {
		t.Fatalf("unexpected result: %+v", result)
	}
	if result.ErrorMessage == nil || !strings.Contains(*result.ErrorMessage, "no choices") {
		t.Fatalf("real error text must be preserved: %+v", result.ErrorMessage)
	}
}

func TestActivityExecutionError(t *testing.T) {
	secret := validCommand().ApiKey
	executor := &fakeExecutor{err: errors.New("connection refused: " + secret)}
	acts := &Activities{OpenCode: executor}

	result, err := acts.VipolnitHodOpenCodeActivity(context.Background(), validCommand())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Kind != KindError || result.ErrorKey == nil || *result.ErrorKey != ErrorKeyTurnFailed {
		t.Fatalf("unexpected result: %+v", result)
	}
	if result.Questions == nil || len(result.Questions) != 0 {
		t.Fatalf("questions must be an empty array: %#v", result.Questions)
	}
	if result.ErrorMessage == nil || !strings.Contains(*result.ErrorMessage, "connection refused") {
		t.Fatalf("real error text must be preserved: %+v", result.ErrorMessage)
	}
	if strings.Contains(*result.ErrorMessage, secret) {
		t.Fatalf("api key must be redacted: %q", *result.ErrorMessage)
	}
}

func TestActivityPanicBecomesError(t *testing.T) {
	executor := &fakeExecutor{panic: "boom"}
	acts := &Activities{OpenCode: executor}

	result, err := acts.VipolnitHodOpenCodeActivity(context.Background(), validCommand())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Kind != KindError || result.ErrorKey == nil || *result.ErrorKey != ErrorKeyTurnFailed {
		t.Fatalf("unexpected result: %+v", result)
	}
	if result.ErrorMessage == nil || !strings.Contains(*result.ErrorMessage, "panic") {
		t.Fatalf("panic text must be preserved: %+v", result.ErrorMessage)
	}
}

func TestActivityCancellation(t *testing.T) {
	executor := &fakeExecutor{block: true}
	acts := &Activities{OpenCode: executor}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var result HodResult
	var err error
	go func() {
		result, err = acts.VipolnitHodOpenCodeActivity(ctx, validCommand())
		close(done)
	}()

	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("activity did not stop after context cancellation")
	}

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got result=%+v err=%v", result, err)
	}
}

func TestActivityWithoutExecutorReturnsError(t *testing.T) {
	acts := &Activities{}

	result, err := acts.VipolnitHodOpenCodeActivity(context.Background(), validCommand())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Kind != KindError || result.ErrorKey == nil || *result.ErrorKey != ErrorKeyTurnFailed {
		t.Fatalf("unexpected result: %+v", result)
	}
	if result.ErrorMessage == nil || !strings.Contains(*result.ErrorMessage, "not configured") {
		t.Fatalf("executor error text must be preserved: %+v", result.ErrorMessage)
	}
}

func TestPrevratitRezultatBranches(t *testing.T) {
	session := "  sess  "
	text := "  ответ  "

	result := prevratitRezultat(OpenCodeAnswer{SessionID: &session, Text: text})
	if result.Kind != KindAnswer || result.Answer == nil || *result.Answer != text {
		t.Fatalf("unexpected answer result: %+v", result)
	}
	if result.ExternalSessionID == nil || *result.ExternalSessionID != "  sess  " {
		t.Fatalf("unexpected session: %+v", result.ExternalSessionID)
	}

	question := prevratitRezultat(OpenCodeAnswer{
		SessionID: &session,
		Text:      "и текст, и вопрос",
		Questions: []Vopros{{ID: "q1", Text: "Выбор?"}},
	})
	if question.Kind != KindQuestion || len(question.Questions) != 1 || question.Answer != nil {
		t.Fatalf("question must win over text: %+v", question)
	}

	empty := prevratitRezultat(OpenCodeAnswer{})
	if empty.Kind != KindError || empty.ErrorKey == nil || *empty.ErrorKey != ErrorKeyUnexpectedKind {
		t.Fatalf("unexpected empty result: %+v", empty)
	}

	blankSession := ""
	noSession := prevratitRezultat(OpenCodeAnswer{SessionID: &blankSession, Text: "ok"})
	if noSession.ExternalSessionID != nil {
		t.Fatalf("blank session must become null: %+v", noSession.ExternalSessionID)
	}
}

func TestNormalizeQuestions(t *testing.T) {
	description := "  "
	questions := normalizeQuestions([]Vopros{
		{Options: nil},
		{ID: "q1", Text: "Первый", Options: []Variant{{Label: ""}, {ID: "o1", Label: "ok", Description: &description}}},
		{ID: "q1", Text: "", Options: []Variant{{ID: "o1"}, {ID: "o1", Label: "dup"}}},
	})

	if questions[0].ID != "q1" {
		t.Fatalf("missing question id was not generated: %+v", questions[0])
	}
	if questions[0].Options == nil {
		t.Fatal("options must not be nil")
	}
	if questions[1].Options[0].ID == "" || questions[1].Options[0].Label == "" {
		t.Fatalf("option id/label was not filled: %+v", questions[1].Options[0])
	}
	if questions[2].ID == "q1" {
		t.Fatalf("duplicate question id was not renamed: %+v", questions[2])
	}
	if questions[2].Options[0].ID == questions[2].Options[1].ID {
		t.Fatalf("duplicate option id was not renamed: %+v", questions[2].Options)
	}
}

func TestSobratSoobsheniyaKeepsHistoryAndAppendsPrompt(t *testing.T) {
	cmd := validCommand()
	cmd.History = []Replika{{Role: "user", Text: "старое"}, {Role: "assistant", Text: "ответ"}}

	messages := sobratSoobsheniya(cmd)
	if len(messages) != 3 {
		t.Fatalf("unexpected messages: %+v", messages)
	}
	if messages[0].Text != "старое" || messages[1].Text != "ответ" || messages[2].Text != cmd.Prompt {
		t.Fatalf("unexpected order: %+v", messages)
	}
}

// prepareUnitDirs создаёт каталоги юнитов по схеме раннера и возвращает их пути.
func prepareUnitDirs(t *testing.T, root string, units ...UnitRef) []string {
	t.Helper()

	dirs := make([]string, 0, len(units))
	for _, unit := range units {
		dir := filepath.Join(root, "projects", unit.ProjectID, "units", unit.UnitID)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatalf("cannot create unit dir: %v", err)
		}
		dirs = append(dirs, dir)
	}

	return dirs
}

func TestActivityResolvesUnitDirectoriesInOrder(t *testing.T) {
	root := t.TempDir()
	units := []UnitRef{
		{ProjectID: "project-1", UnitID: "unit-1"},
		{ProjectID: "project-1", UnitID: "unit-2"},
	}
	dirs := prepareUnitDirs(t, root, units...)

	executor := &fakeExecutor{answer: OpenCodeAnswer{Text: "Готово"}}
	acts := &Activities{WorkDir: root, OpenCode: executor}
	cmd := validCommand()
	cmd.Units = units

	result, err := acts.VipolnitHodOpenCodeActivity(context.Background(), cmd)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Kind != KindAnswer {
		t.Fatalf("unexpected result: %+v", result)
	}
	if executor.lastReq.WorkDir != dirs[0] {
		t.Fatalf("cwd must be the first unit: got %q want %q", executor.lastReq.WorkDir, dirs[0])
	}
	if len(executor.lastReq.Roots) != 1 || executor.lastReq.Roots[0] != dirs[1] {
		t.Fatalf("additional roots must keep order: %+v", executor.lastReq.Roots)
	}
}

func TestActivityMissingUnitDirectoryReturnsError(t *testing.T) {
	root := t.TempDir()
	prepareUnitDirs(t, root, UnitRef{ProjectID: "project-1", UnitID: "unit-1"})

	executor := &fakeExecutor{answer: OpenCodeAnswer{Text: "Готово"}}
	acts := &Activities{WorkDir: root, OpenCode: executor}
	cmd := validCommand()
	cmd.Units = []UnitRef{
		{ProjectID: "project-1", UnitID: "unit-1"},
		{ProjectID: "project-1", UnitID: "unit-missing"},
	}

	result, err := acts.VipolnitHodOpenCodeActivity(context.Background(), cmd)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Kind != KindError || result.ErrorKey == nil || *result.ErrorKey != ErrorKeyUnitDirectoryNotFound {
		t.Fatalf("unexpected result: %+v", result)
	}
	if result.Questions == nil || len(result.Questions) != 0 {
		t.Fatalf("questions must be an empty array: %#v", result.Questions)
	}
	if result.ErrorMessage == nil || !strings.Contains(*result.ErrorMessage, "not found") {
		t.Fatalf("missing directory text must be preserved: %+v", result.ErrorMessage)
	}
	if executor.calls != 0 {
		t.Fatal("open code must not run when any unit directory is missing")
	}
}

func TestActivityLegacyProjectUnitPair(t *testing.T) {
	root := t.TempDir()
	dirs := prepareUnitDirs(t, root, UnitRef{ProjectID: "project-1", UnitID: "unit-1"})

	projectID, unitID := "project-1", "unit-1"
	executor := &fakeExecutor{answer: OpenCodeAnswer{Text: "Готово"}}
	acts := &Activities{WorkDir: root, OpenCode: executor}
	cmd := validCommand()
	cmd.ProjectID = &projectID
	cmd.UnitID = &unitID

	if _, err := acts.VipolnitHodOpenCodeActivity(context.Background(), cmd); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if executor.lastReq.WorkDir != dirs[0] {
		t.Fatalf("legacy pair must resolve to the unit dir: got %q want %q", executor.lastReq.WorkDir, dirs[0])
	}
	if len(executor.lastReq.Roots) != 0 {
		t.Fatalf("legacy pair must not add roots: %+v", executor.lastReq.Roots)
	}
}

func TestResolveWorkDirsPrefersUnitsOverLegacy(t *testing.T) {
	root := t.TempDir()
	units := []UnitRef{{ProjectID: "project-2", UnitID: "unit-2"}}
	dirs := prepareUnitDirs(t, root, units...)

	projectID, unitID := "project-1", "unit-1"
	acts := &Activities{WorkDir: root}
	cmd := HodCommand{
		Units:     units,
		ProjectID: &projectID,
		UnitID:    &unitID,
	}

	cwd, roots, err := acts.resolveWorkDirs(cmd)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cwd != dirs[0] || len(roots) != 0 {
		t.Fatalf("Units must win over legacy fields: cwd=%q roots=%+v", cwd, roots)
	}
}

func TestResolveWorkDirsWithoutUnitsUsesWorkRoot(t *testing.T) {
	root := t.TempDir()
	acts := &Activities{WorkDir: root}

	cwd, roots, err := acts.resolveWorkDirs(validCommand())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cwd != root || len(roots) != 0 {
		t.Fatalf("free session must work in runner root: cwd=%q roots=%+v", cwd, roots)
	}
}

func TestResolveWorkDirsFreeSessionUsesProjectRoot(t *testing.T) {
	root := t.TempDir()
	projectDir := filepath.Join(root, "projects", "project-1")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatalf("cannot create project dir: %v", err)
	}

	projectID := "project-1"
	acts := &Activities{WorkDir: root}

	cwd, roots, err := acts.resolveWorkDirs(HodCommand{ProjectID: &projectID})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cwd != projectDir || len(roots) != 0 {
		t.Fatalf("free session must work in project root: cwd=%q roots=%+v", cwd, roots)
	}
}

func TestResolveWorkDirsRejectsPathTraversal(t *testing.T) {
	root := t.TempDir()
	acts := &Activities{WorkDir: root}

	for _, unit := range []UnitRef{
		{ProjectID: "..", UnitID: "unit-1"},
		{ProjectID: "../escape", UnitID: "unit-1"},
		{ProjectID: "project-1", UnitID: "../escape"},
		{ProjectID: "project-1", UnitID: "nested/unit"},
		{ProjectID: "", UnitID: "unit-1"},
	} {
		if _, _, err := acts.resolveWorkDirs(HodCommand{Units: []UnitRef{unit}}); err == nil {
			t.Fatalf("expected error for unit %+v", unit)
		}
	}
}

func TestHodCommandDecodesBackendUnitPayload(t *testing.T) {
	raw := `{
		"SessionId": null,
		"Prompt": "Поправь сборку",
		"Answers": [],
		"History": [],
		"Url": "https://opencode.internal/api",
		"Model": "gpt-5-codex",
		"ApiKey": "sk-secret",
		"Units": [
			{"ProjectId": "project-1", "UnitId": "unit-1"},
			{"ProjectId": "project-2", "UnitId": "unit-2"}
		],
		"ProjectId": "project-1",
		"UnitId": "unit-1"
	}`

	var cmd HodCommand
	if err := json.Unmarshal([]byte(raw), &cmd); err != nil {
		t.Fatalf("cannot decode backend payload: %v", err)
	}

	if cmd.SessionID != "" {
		t.Fatalf("null SessionId must decode into empty string: %q", cmd.SessionID)
	}
	if len(cmd.Units) != 2 ||
		cmd.Units[0] != (UnitRef{ProjectID: "project-1", UnitID: "unit-1"}) ||
		cmd.Units[1] != (UnitRef{ProjectID: "project-2", UnitID: "unit-2"}) {
		t.Fatalf("units must keep order: %+v", cmd.Units)
	}
	if cmd.ProjectID == nil || *cmd.ProjectID != "project-1" {
		t.Fatalf("legacy ProjectId was not decoded: %+v", cmd.ProjectID)
	}
	if cmd.UnitID == nil || *cmd.UnitID != "unit-1" {
		t.Fatalf("legacy UnitId was not decoded: %+v", cmd.UnitID)
	}
}

func TestHodCommandSerializationUsesArrays(t *testing.T) {
	data, err := json.Marshal(HodCommand{})
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	if !strings.Contains(string(data), `"Answers":[]`) ||
		!strings.Contains(string(data), `"History":[]`) ||
		!strings.Contains(string(data), `"Units":[]`) {
		t.Fatalf("Answers/History/Units must be []: %s", data)
	}
}

func TestHodResultSerializationNeverHasNullQuestions(t *testing.T) {
	for _, result := range []HodResult{
		errorResult(ErrorKeyTurnFailed),
		{Success: true, Kind: KindAnswer, Questions: nil},
	} {
		data, err := json.Marshal(result)
		if err != nil {
			t.Fatalf("marshal failed: %v", err)
		}
		if !strings.Contains(string(data), `"Questions":[]`) {
			t.Fatalf("Questions must be []: %s", data)
		}
	}
}

func TestHodResultSerializationIncludesErrorMessage(t *testing.T) {
	result := errorResultWithMessage(ErrorKeyTurnFailed, "opencode: connection refused")

	data, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	if !strings.Contains(string(data), `"ErrorMessage":"opencode: connection refused"`) {
		t.Fatalf("ErrorMessage must be serialized: %s", data)
	}
}

func TestPodpis(t *testing.T) {
	token := "workflow-1"
	content := `[{"command":"x"}]`
	secret := "secret"

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(token))
	mac.Write([]byte(content))
	expected := hex.EncodeToString(mac.Sum(nil))

	if got := podpis(token, content, secret); got != expected {
		t.Fatalf("unexpected signature: got %s want %s", got, expected)
	}
	if podpis(token, content, secret) != strings.ToLower(podpis(token, content, secret)) {
		t.Fatal("signature must be lowercase hex")
	}
}

func TestObrezatTekst(t *testing.T) {
	valid := strings.Repeat("a", stepResponseLimit+10)
	if got := obrezatTekst(valid); len(got) != stepResponseLimit {
		t.Fatalf("unexpected length: %d", len(got))
	}

	invalid := "ok\xff\xfe"
	if got := obrezatTekst(invalid); !strings.HasPrefix(got, "ok") {
		t.Fatalf("invalid UTF-8 was not fixed: %q", got)
	}
}

type capturedRequest struct {
	body     saveStepsRequest
	content  string
	runnerID string
	sign     string
}

func TestProgressSenderSendsFullSnapshotAndSignature(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []capturedRequest
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/runner/saveSteps" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		var body saveStepsRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("cannot decode body: %v", err)
		}
		mu.Lock()
		requests = append(requests, capturedRequest{
			body:     body,
			content:  body.StepsContent,
			runnerID: r.Header.Get("X-Runner-Id"),
			sign:     r.Header.Get("X-Runner-Signature"),
		})
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	p := newProgressSender(server.Client(), server.URL, "runner-1", "secret", "token-1")
	started := time.Now().Add(-5 * time.Second)
	p.addStep(context.Background(), "opencode model", "first", true, started)
	p.addStep(context.Background(), "opencode model", "second", false, started)
	p.publish(context.Background(), true, false)

	mu.Lock()
	defer mu.Unlock()
	if len(requests) == 0 {
		t.Fatal("no progress requests")
	}

	last := requests[len(requests)-1]
	if !last.body.Finished || last.body.Success {
		t.Fatalf("unexpected final flags: %+v", last.body)
	}
	if last.body.ResponseID != "token-1" {
		t.Fatalf("unexpected response id: %s", last.body.ResponseID)
	}
	if last.runnerID != "runner-1" {
		t.Fatalf("X-Runner-Id = %q, want runner-1", last.runnerID)
	}
	if last.sign != podpis("token-1", last.content, "secret") {
		t.Fatal("signature does not match token+stepsContent")
	}

	var steps []Step
	if err := json.Unmarshal([]byte(last.content), &steps); err != nil {
		t.Fatalf("stepsContent is not a JSON array: %v", err)
	}
	if len(steps) != 2 {
		t.Fatalf("snapshot must contain all steps, got %d", len(steps))
	}
	if steps[0].Command != "opencode model" || steps[1].Response != "second" {
		t.Fatalf("unexpected steps: %+v", steps)
	}
	for _, step := range steps {
		if step.UnixtimeStart == nil || *step.UnixtimeStart > step.Unixtime {
			t.Fatalf("invalid step times: %+v", step)
		}
	}
}

func TestProgressSenderRetriesServerErrors(t *testing.T) {
	var (
		mu    sync.Mutex
		calls int
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		current := calls
		mu.Unlock()
		if current == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	p := newProgressSender(server.Client(), server.URL, "runner-1", "", "token")
	p.publish(context.Background(), true, true)

	mu.Lock()
	defer mu.Unlock()
	if calls != 2 {
		t.Fatalf("expected one retry, got %d calls", calls)
	}
}

func TestProgressSenderDoesNotRetryBadRequest(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"status":"fail","data":{"message":"runner.invalid_signature"}}`)
	}))
	defer server.Close()

	p := newProgressSender(server.Client(), server.URL, "runner-1", "secret", "token")
	p.publish(context.Background(), true, true)

	if calls != 1 {
		t.Fatalf("4xx must not be retried, got %d calls", calls)
	}
}

func TestProgressSenderEmptySnapshotIsArray(t *testing.T) {
	var content string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body saveStepsRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("cannot decode body: %v", err)
		}
		content = body.StepsContent
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	p := newProgressSender(server.Client(), server.URL, "runner-1", "", "token")
	p.publish(context.Background(), true, false)

	if content != "[]" {
		t.Fatalf("empty snapshot must be [], got %q", content)
	}
}

func TestProgressSenderSendsFinalOnlyOnce(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	p := newProgressSender(server.Client(), server.URL, "runner-1", "", "token")
	p.publish(context.Background(), true, true)
	p.publish(context.Background(), true, true)

	if calls != 1 {
		t.Fatalf("final snapshot must be sent exactly once, calls=%d", calls)
	}
}

func TestProgressSenderCanceledContextStillSendsFinalSnapshot(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	p := newProgressSender(server.Client(), server.URL, "runner-1", "", "token")
	p.publish(ctx, true, false)

	if calls != 1 {
		t.Fatalf("final snapshot was not sent with detached context, calls=%d", calls)
	}
}

func TestProgressSenderSkipsWhenTokenIsEmpty(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	p := newProgressSender(server.Client(), server.URL, "runner-1", "", "")
	p.publish(context.Background(), true, false)

	if calls != 0 {
		t.Fatalf("progress without token must be skipped, calls=%d", calls)
	}
}

// ─── артефакты хода ──────────────────────────────────────────────────────────

// withArtifactWorkflow подменяет id workflow на время теста.
func withArtifactWorkflow(t *testing.T, id string) {
	t.Helper()
	previous := workflowIDFunc
	workflowIDFunc = func(context.Context) string { return id }
	t.Cleanup(func() { workflowIDFunc = previous })
}

// withWorkspaceExec подменяет исполнение команд workspace и копирование из
// контейнера. findOutput отдаётся на любую команду, содержащую "find ".
func withWorkspaceExec(t *testing.T, findOutput string) *[]string {
	t.Helper()

	commands := make([]string, 0, 8)
	previous := workspace.ExecCommandInWorkspace
	workspace.ExecCommandInWorkspace = func(_ context.Context, _, command, _ string, _ []string) (string, error) {
		commands = append(commands, command)
		// Сбор артефактов — shell-цикл с `wc -c` (BusyBox find без -printf).
		if strings.Contains(command, "wc -c") {
			return findOutput, nil
		}
		return "", nil
	}

	previousCopy := copyFileFromWorkspace
	copyFileFromWorkspace = func(_ context.Context, _, _, target string) (string, error) {
		return "", os.WriteFile(target, []byte("hello"), 0644)
	}

	t.Cleanup(func() {
		workspace.ExecCommandInWorkspace = previous
		copyFileFromWorkspace = previousCopy
	})

	return &commands
}

// artifactServer поднимает бэкенд артефактов с заданным статусом.
func artifactServer(t *testing.T, status int) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		_, _ = io.WriteString(w, `{"status":"success","data":{"fileId":"f-1","name":"plan.md","size":5,"contentType":"text/markdown"}}`)
	}))
	t.Cleanup(server.Close)

	return server
}

func workspaceActivities(root, backendURL string, executor *fakeExecutor) *Activities {
	return &Activities{
		WorkDir:    root,
		OpenCode:   executor,
		BackendURL: backendURL,
		RunnerID:   "runner-1",
		Secret:     "secret",
	}
}

func TestActivityWorkspaceTurnCollectsAndCleansArtifacts(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "workspaces", "ws-1"), 0755); err != nil {
		t.Fatalf("cannot create workspace dir: %v", err)
	}

	withArtifactWorkflow(t, "wf-artifacts-1")
	commands := withWorkspaceExec(t, "plan.md\t5\n")
	server := artifactServer(t, http.StatusOK)

	executor := &fakeExecutor{answer: OpenCodeAnswer{Text: "Готово"}}
	acts := workspaceActivities(root, server.URL, executor)

	cmd := validCommand()
	cmd.WorkspaceID = "ws-1"

	result, err := acts.VipolnitHodOpenCodeActivity(context.Background(), cmd)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Kind != KindAnswer || !result.Success {
		t.Fatalf("unexpected result: %+v", result)
	}
	if len(result.Attachments) != 1 || result.Attachments[0].FileID != "f-1" {
		t.Fatalf("artifact was not attached: %+v", result.Attachments)
	}
	if executor.lastReq.ArtifactDir != workspaceContainerDir+"/"+artifactDirName+"/wf-artifacts-1" {
		t.Fatalf("unexpected artifact dir: %q", executor.lastReq.ArtifactDir)
	}

	joined := strings.Join(*commands, "\n")
	if !strings.Contains(joined, "mkdir -p") || !strings.Contains(joined, artifactDirName) {
		t.Fatalf("outbox was not prepared:\n%s", joined)
	}
	if !strings.Contains(joined, "rm -rf") {
		t.Fatalf("outbox was not cleaned:\n%s", joined)
	}
	if !strings.Contains(joined, "wc -c") {
		t.Fatalf("outbox was not scanned:\n%s", joined)
	}

	// Стабильный симлинк current создаётся при подготовке и удаляется при очистке.
	if len(*commands) < 2 {
		t.Fatalf("unexpected command count: %d", len(*commands))
	}
	prep := (*commands)[0]
	if !strings.Contains(prep, "ln -sfn") || !strings.Contains(prep, artifactCurrentLinkPath) {
		t.Fatalf("stable artifact link was not prepared:\n%s", prep)
	}
	cleanup := (*commands)[len(*commands)-1]
	if !strings.Contains(cleanup, "rm -f") || !strings.Contains(cleanup, artifactCurrentLinkPath) {
		t.Fatalf("stable artifact link was not cleaned:\n%s", cleanup)
	}
}

func TestActivityUnitTurnNeverScansOutbox(t *testing.T) {
	root := t.TempDir()
	prepareUnitDirs(t, root, UnitRef{ProjectID: "project-1", UnitID: "unit-1"})

	withArtifactWorkflow(t, "wf-unit-1")
	commands := withWorkspaceExec(t, "plan.md\t5\n")
	server := artifactServer(t, http.StatusOK)

	executor := &fakeExecutor{answer: OpenCodeAnswer{Text: "Готово"}}
	acts := workspaceActivities(root, server.URL, executor)

	cmd := validCommand()
	cmd.Units = []UnitRef{{ProjectID: "project-1", UnitID: "unit-1"}}

	result, err := acts.VipolnitHodOpenCodeActivity(context.Background(), cmd)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Attachments) != 0 {
		t.Fatalf("unit turn must not attach artifacts: %+v", result.Attachments)
	}
	if executor.lastReq.ArtifactDir != "" {
		t.Fatalf("unit turn must not set artifact dir: %q", executor.lastReq.ArtifactDir)
	}
	if strings.Contains(strings.Join(*commands, "\n"), artifactDirName) {
		t.Fatalf("unit turn must not touch the outbox:\n%s", strings.Join(*commands, "\n"))
	}
}

func TestActivityArtifactUploadFailureIsNonFatal(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "workspaces", "ws-1"), 0755); err != nil {
		t.Fatalf("cannot create workspace dir: %v", err)
	}

	withArtifactWorkflow(t, "wf-artifacts-2")
	withWorkspaceExec(t, "plan.md\t5\n")
	server := artifactServer(t, http.StatusInternalServerError)

	executor := &fakeExecutor{answer: OpenCodeAnswer{Text: "Готово"}}
	acts := workspaceActivities(root, server.URL, executor)

	cmd := validCommand()
	cmd.WorkspaceID = "ws-1"

	result, err := acts.VipolnitHodOpenCodeActivity(context.Background(), cmd)
	if err != nil {
		t.Fatalf("artifact failure must not return an activity error: %v", err)
	}
	if result.Kind != KindAnswer || !result.Success {
		t.Fatalf("artifact failure must keep the turn successful: %+v", result)
	}
	if result.Attachments == nil || len(result.Attachments) != 0 {
		t.Fatalf("failed upload must yield empty attachments: %#v", result.Attachments)
	}
}

func TestHodResultSerializationNeverHasNullAttachments(t *testing.T) {
	data, err := json.Marshal(HodResult{Success: true, Kind: KindAnswer})
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	if !strings.Contains(string(data), `"Attachments":[]`) {
		t.Fatalf("Attachments must be []: %s", data)
	}
}
