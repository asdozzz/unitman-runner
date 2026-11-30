package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"runner/temporal/activity/unit"
)

func TestCLIBaseURL(t *testing.T) {
	cases := map[string]string{
		"https://example.test/v1":                   "https://example.test/v1",
		"https://example.test/v1/":                  "https://example.test/v1",
		"https://example.test/v1/chat/completions":  "https://example.test/v1",
		"https://example.test/v1/chat/completions/": "https://example.test/v1",
	}
	for in, want := range cases {
		if got := cliBaseURL(in); got != want {
			t.Fatalf("cliBaseURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCLICommandUsesSessionOnlyWhenContinuing(t *testing.T) {
	req := OpenCodeRequest{
		SessionID: "sess_1",
		URL:       "https://example.test/v1",
		Model:     "gpt-5-codex",
		APIKey:    "sk-secret",
		WorkDir:   "/work/unit",
		Messages: []Replika{
			{Role: "user", Text: "старое"},
			{Role: "assistant", Text: "ответ"},
			{Role: "user", Text: "новое"},
		},
	}

	command := cliCommand(req, true)
	for _, want := range []string{
		"opencode run",
		"--format json",
		"--auto",
		"--model unitman/main",
		"--session sess_1",
		"новое",
	} {
		if !strings.Contains(command, want) {
			t.Fatalf("command %q does not contain %q", command, want)
		}
	}
	if strings.Contains(command, "История диалога") {
		t.Fatalf("continued session must not replay history: %q", command)
	}

	fresh := cliCommand(req, false)
	if strings.Contains(fresh, "--session") {
		t.Fatalf("fresh session must not pass --session: %q", fresh)
	}
	if !strings.Contains(fresh, "История диалога") {
		t.Fatalf("fresh session must replay history: %q", fresh)
	}
}

func TestCLIConfigJSONUsesCustomProvider(t *testing.T) {
	req := OpenCodeRequest{
		URL:    "https://example.test/v1/chat/completions",
		Model:  "gpt-5-codex",
		APIKey: "sk-secret",
	}

	raw, err := cliConfigJSON(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var config struct {
		Provider map[string]struct {
			NPM     string `json:"npm"`
			Options struct {
				BaseURL string `json:"baseURL"`
				APIKey  string `json:"apiKey"`
			} `json:"options"`
			Models map[string]struct {
				ID string `json:"id"`
			} `json:"models"`
		} `json:"provider"`
	}
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		t.Fatalf("cannot decode config: %v", err)
	}

	provider, ok := config.Provider["unitman"]
	if !ok {
		t.Fatalf("unitman provider is missing: %s", raw)
	}
	if provider.NPM != "@ai-sdk/openai-compatible" {
		t.Fatalf("unexpected provider package: %q", provider.NPM)
	}
	if provider.Options.BaseURL != "https://example.test/v1" {
		t.Fatalf("unexpected baseURL: %q", provider.Options.BaseURL)
	}
	if provider.Options.APIKey != "sk-secret" {
		t.Fatalf("unexpected apiKey: %q", provider.Options.APIKey)
	}
	if provider.Models["main"].ID != "gpt-5-codex" {
		t.Fatalf("unexpected model: %+v", provider.Models)
	}
}

func TestCLIConfigJSONReadOnlyDeniesEditsAndGitWrite(t *testing.T) {
	// Read-only ход по юниту: запрещены правка файлов и запись в git.
	readOnly := OpenCodeRequest{
		URL:       "https://example.test/v1",
		Model:     "gpt-5-codex",
		APIKey:    "sk-secret",
		ReadOnly:  true,
		DenyEdits: true,
	}

	raw, err := cliConfigJSON(readOnly)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var config struct {
		Permission *struct {
			Edit string            `json:"edit"`
			Bash map[string]string `json:"bash"`
		} `json:"permission"`
	}
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		t.Fatalf("cannot decode config: %v", err)
	}

	if config.Permission == nil {
		t.Fatalf("read-only config must contain permission section: %s", raw)
	}
	if config.Permission.Edit != "deny" {
		t.Fatalf("edit must be denied for unit read-only turn: %s", raw)
	}
	for _, command := range []string{"git push*", "git commit*"} {
		if config.Permission.Bash[command] != "deny" {
			t.Fatalf("bash %q must be denied: %s", command, raw)
		}
	}

	// Read-only workspace: правки в рабочей копии разрешены, запись в git нет.
	workspace := readOnly
	workspace.DenyEdits = false

	raw, err = cliConfigJSON(workspace)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Повторный unmarshal в ту же структуру: сбрасываем Permission, чтобы
	// значения прошлого разбора не выдали себя за значения этого.
	config.Permission = nil
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		t.Fatalf("cannot decode config: %v", err)
	}
	if config.Permission == nil {
		t.Fatalf("read-only workspace config must contain permission section: %s", raw)
	}
	if config.Permission.Edit != "" {
		t.Fatalf("edit must stay allowed for read-only workspace: %s", raw)
	}
	if config.Permission.Bash["git push*"] != "deny" || config.Permission.Bash["git commit*"] != "deny" {
		t.Fatalf("git write must be denied for read-only workspace: %s", raw)
	}

	// RW-ход не содержит секцию permission: правки разрешены по умолчанию.
	rw := readOnly
	rw.ReadOnly = false
	rw.DenyEdits = false

	raw, err = cliConfigJSON(rw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(raw, "permission") {
		t.Fatalf("rw config must not contain permission section: %s", raw)
	}
}

func TestCLIPromptReadOnlyForbidsFileEdits(t *testing.T) {
	unit := OpenCodeRequest{
		URL:       "https://example.test/v1",
		Model:     "gpt-5-codex",
		APIKey:    "sk-secret",
		ReadOnly:  true,
		DenyEdits: true,
		Messages:  []Replika{{Role: "user", Text: "проверь тесты"}},
	}

	prompt := cliPrompt(unit, false)
	if !strings.Contains(prompt, cliReadOnlyInstruction) {
		t.Fatalf("read-only instruction is missing: %q", prompt)
	}
	if strings.Contains(cliReadOnlyInstruction, "Можно менять файлы") {
		t.Fatalf("read-only instruction must not allow file edits: %q", cliReadOnlyInstruction)
	}

	workspace := unit
	workspace.DenyEdits = false

	prompt = cliPrompt(workspace, false)
	if !strings.Contains(prompt, cliGitWriteInstruction) {
		t.Fatalf("git write instruction is missing: %q", prompt)
	}
	if strings.Contains(prompt, cliReadOnlyInstruction) {
		t.Fatalf("workspace read-only prompt must not forbid file edits: %q", prompt)
	}
}

func TestCLIExecutorRunsOpenCodeInUnitContainer(t *testing.T) {
	output := strings.Join([]string{
		`{"type":"step_start","sessionID":"ses_1","part":{"id":"p1","type":"step-start"}}`,
		`{"type":"text","sessionID":"ses_1","part":{"id":"p2","type":"text","text":"Готово"}}`,
		`{"type":"step_finish","sessionID":"ses_1","part":{"id":"p3","type":"step-finish"}}`,
	}, "\n")

	var (
		gotUnitPath string
		gotCommand  string
		gotOpts     unit.UnitExecOptions
	)
	executor := &CLIExecutor{ExecUnit: func(_ context.Context, unitPath, command string, opts unit.UnitExecOptions) (string, error) {
		gotUnitPath = unitPath
		gotCommand = command
		gotOpts = opts
		return output, nil
	}}

	answer, err := executor.Execute(context.Background(), OpenCodeRequest{
		URL:     "https://example.test/v1",
		Model:   "gpt-5-codex",
		APIKey:  "sk-secret",
		WorkDir: "/work/unit",
		Messages: []Replika{
			{Role: "user", Text: "привет"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if answer.Text != "Готово" {
		t.Fatalf("unexpected answer: %q", answer.Text)
	}
	if answer.SessionID == nil || *answer.SessionID != "ses_1" {
		t.Fatalf("unexpected session: %+v", answer.SessionID)
	}
	if gotUnitPath != "/work/unit" {
		t.Fatalf("unexpected unit path: %q", gotUnitPath)
	}
	if gotOpts.WorkDir != unitContainerAppDir {
		t.Fatalf("unexpected container workdir: %q", gotOpts.WorkDir)
	}
	// Ход по юниту не задаёт сервис явно: UnitExec подставит "unit".
	if gotOpts.Service != "" {
		t.Fatalf("unexpected compose service: %q", gotOpts.Service)
	}
	if !strings.Contains(gotCommand, "opencode run") {
		t.Fatalf("opencode run is missing: %q", gotCommand)
	}
	if !strings.Contains(strings.Join(gotOpts.Env, "\n"), "OPENCODE_CONFIG_CONTENT=") {
		t.Fatalf("config env is missing: %#v", gotOpts.Env)
	}
	if !strings.Contains(strings.Join(gotOpts.Env, "\n"), "OPENCODE_DISABLE_AUTOUPDATE=1") {
		t.Fatalf("autoupdate env is missing: %#v", gotOpts.Env)
	}
}

func TestCLIExecutorPassesReadOnlyPermissionToContainer(t *testing.T) {
	var (
		gotCommand string
		gotOpts    unit.UnitExecOptions
	)
	executor := &CLIExecutor{ExecUnit: func(_ context.Context, _ string, command string, opts unit.UnitExecOptions) (string, error) {
		gotCommand = command
		gotOpts = opts
		return `{"type":"text","sessionID":"ses_1","part":{"id":"p1","type":"text","text":"Готово"}}`, nil
	}}

	_, err := executor.Execute(context.Background(), OpenCodeRequest{
		URL:       "https://example.test/v1",
		Model:     "gpt-5-codex",
		APIKey:    "sk-secret",
		WorkDir:   "/work/unit",
		ReadOnly:  true,
		DenyEdits: true,
		Messages:  []Replika{{Role: "user", Text: "привет"}},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	env := strings.Join(gotOpts.Env, "\n")
	if !strings.Contains(env, `"permission"`) {
		t.Fatalf("permission config is missing: %#v", gotOpts.Env)
	}
	if !strings.Contains(env, `"edit":"deny"`) {
		t.Fatalf("edit must be denied in config: %#v", gotOpts.Env)
	}
	// Инструкция уходит в промпте — позиционным аргументом команды.
	if !strings.Contains(gotCommand, cliReadOnlyInstruction) {
		t.Fatalf("read-only instruction is missing in prompt: %q", gotCommand)
	}
}

func TestCLIExecutorRunsOpenCodeInWorkspaceContainer(t *testing.T) {
	output := `{"type":"text","sessionID":"ses_ws","part":{"id":"p1","type":"text","text":"Готово"}}`

	var gotOpts unit.UnitExecOptions
	executor := &CLIExecutor{ExecUnit: func(_ context.Context, _ string, _ string, opts unit.UnitExecOptions) (string, error) {
		gotOpts = opts
		return output, nil
	}}

	answer, err := executor.Execute(context.Background(), OpenCodeRequest{
		URL:       "https://example.test/v1",
		Model:     "gpt-5-codex",
		APIKey:    "sk-secret",
		WorkDir:   "/work/workspace",
		Workspace: true,
		Messages: []Replika{
			{Role: "user", Text: "привет"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if answer.Text != "Готово" {
		t.Fatalf("unexpected answer: %q", answer.Text)
	}
	// Workspace-ход исполняется в сервисе "workspace" и в каталоге /workspace.
	if gotOpts.Service != workspaceComposeService {
		t.Fatalf("unexpected compose service: %q", gotOpts.Service)
	}
	if gotOpts.WorkDir != workspaceContainerDir {
		t.Fatalf("unexpected container workdir: %q", gotOpts.WorkDir)
	}
}

func TestCLIExecutorParsesStructuredQuestion(t *testing.T) {
	questionJSON := `{"questions":[{"id":"q1","text":"Окружение?","allowFreeText":true,"options":[{"id":"o1","label":"stage"}]}]}`
	output := `{"type":"text","sessionID":"ses_1","part":{"id":"p1","type":"text","text":` + strconvQuote(questionJSON) + `}}`

	executor := &CLIExecutor{ExecUnit: func(context.Context, string, string, unit.UnitExecOptions) (string, error) {
		return output, nil
	}}

	answer, err := executor.Execute(context.Background(), OpenCodeRequest{
		URL:      "https://example.test/v1",
		Model:    "gpt-5-codex",
		APIKey:   "sk-secret",
		WorkDir:  "/work/unit",
		Messages: []Replika{{Role: "user", Text: "привет"}},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(answer.Questions) != 1 {
		t.Fatalf("unexpected questions: %+v", answer.Questions)
	}
	if answer.Questions[0].Text != "Окружение?" {
		t.Fatalf("unexpected question text: %+v", answer.Questions[0])
	}
}

func TestCLIExecutorReturnsEventError(t *testing.T) {
	output := `{"type":"error","sessionID":"ses_1","error":{"name":"UnknownError","data":{"message":"Model not found: unitman/main"}}}`

	executor := &CLIExecutor{ExecUnit: func(context.Context, string, string, unit.UnitExecOptions) (string, error) {
		return output, nil
	}}

	_, err := executor.Execute(context.Background(), OpenCodeRequest{
		URL:      "https://example.test/v1",
		Model:    "gpt-5-codex",
		APIKey:   "sk-secret",
		WorkDir:  "/work/unit",
		Messages: []Replika{{Role: "user", Text: "привет"}},
	})
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "Model not found") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCLIExecutorRecreatesLostSession(t *testing.T) {
	var commands []string
	executor := &CLIExecutor{ExecUnit: func(_ context.Context, _ string, command string, _ unit.UnitExecOptions) (string, error) {
		if command == skillSyncCommand {
			return "", nil
		}
		commands = append(commands, command)
		if len(commands) == 1 {
			return "", errors.New(`Session not found: sess_old`)
		}
		return `{"type":"text","sessionID":"ses_new","part":{"id":"p1","type":"text","text":"Готово"}}`, nil
	}}

	answer, err := executor.Execute(context.Background(), OpenCodeRequest{
		SessionID: "sess_old",
		URL:       "https://example.test/v1",
		Model:     "gpt-5-codex",
		APIKey:    "sk-secret",
		WorkDir:   "/work/unit",
		Messages: []Replika{
			{Role: "user", Text: "старое"},
			{Role: "assistant", Text: "ответ"},
			{Role: "user", Text: "новое"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if answer.Text != "Готово" || answer.SessionID == nil || *answer.SessionID != "ses_new" {
		t.Fatalf("unexpected answer: %+v", answer)
	}
	if len(commands) != 2 {
		t.Fatalf("expected two attempts, got %d", len(commands))
	}
	if !strings.Contains(commands[0], "--session sess_old") {
		t.Fatalf("first attempt must continue the old session: %q", commands[0])
	}
	if strings.Contains(commands[1], "--session") {
		t.Fatalf("second attempt must start a new session: %q", commands[1])
	}
	if !strings.Contains(commands[1], "История диалога") {
		t.Fatalf("second attempt must replay history: %q", commands[1])
	}
}

func TestParseCLIOutputIgnoresLogLines(t *testing.T) {
	output := strings.Join([]string{
		`timestamp=2026-11-15T10:28:34.304Z level=INFO message=stream`,
		`{"type":"text","sessionID":"ses_1","part":{"id":"p1","type":"text","text":"Ответ"}}`,
		`not json at all`,
	}, "\n")

	answer, err := parseCLIOutput(output)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if answer.Text != "Ответ" {
		t.Fatalf("unexpected text: %q", answer.Text)
	}
	if answer.SessionID == nil || *answer.SessionID != "ses_1" {
		t.Fatalf("unexpected session: %+v", answer.SessionID)
	}
}

func strconvQuote(value string) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func TestCLIPromptArtifactInstructionOnlyWhenDirSet(t *testing.T) {
	base := OpenCodeRequest{
		URL:      "https://example.test/v1",
		Model:    "gpt-5-codex",
		APIKey:   "sk-secret",
		Messages: []Replika{{Role: "user", Text: "сделай план"}},
	}

	without := cliPrompt(base, false)
	if strings.Contains(without, cliArtifactInstruction("/workspace/out")) {
		t.Fatalf("artifact instruction must be absent without ArtifactDir: %q", without)
	}

	withDir := base
	withDir.ArtifactDir = "/workspace/out"
	prompt := cliPrompt(withDir, false)
	if !strings.Contains(prompt, "/workspace/out") {
		t.Fatalf("artifact directory is missing from prompt: %q", prompt)
	}
	if !strings.Contains(prompt, "автоматически прикрепляются") {
		t.Fatalf("artifact instruction is missing: %q", prompt)
	}

	// Стабильный путь для навыка «Положи в артефакты» и запрет менять имя.
	if !strings.Contains(prompt, "/workspace/unitman_artifacts/current") {
		t.Fatalf("stable artifact path is missing from prompt: %q", prompt)
	}
	if !strings.Contains(prompt, "не меняя расширение") {
		t.Fatalf("existing-file copy rule is missing from prompt: %q", prompt)
	}
}

func TestCLIPromptArtifactComposesWithReadOnlyInstructions(t *testing.T) {
	unit := OpenCodeRequest{
		URL:         "https://example.test/v1",
		Model:       "gpt-5-codex",
		APIKey:      "sk-secret",
		ReadOnly:    true,
		DenyEdits:   true,
		ArtifactDir: "/workspace/out",
		Messages:    []Replika{{Role: "user", Text: "проверь тесты"}},
	}

	prompt := cliPrompt(unit, false)
	for _, want := range []string{"/workspace/out", cliReadOnlyInstruction, cliQuestionInstruction} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt is missing %q: %q", want, prompt)
		}
	}

	// Инструкция артефактов идёт до read-only/ git-инструкции.
	if strings.Index(prompt, "/workspace/out") > strings.Index(prompt, cliReadOnlyInstruction) {
		t.Fatalf("artifact instruction must precede the read-only instruction: %q", prompt)
	}

	workspace := unit
	workspace.DenyEdits = false
	prompt = cliPrompt(workspace, false)
	if !strings.Contains(prompt, cliGitWriteInstruction) {
		t.Fatalf("git write instruction is missing: %q", prompt)
	}
	if !strings.Contains(prompt, "/workspace/out") {
		t.Fatalf("artifact instruction is missing for workspace: %q", prompt)
	}
}

func TestCLIConfigJSONIncludesSkillsInstructions(t *testing.T) {
	raw, err := cliConfigJSON(OpenCodeRequest{
		URL:    "https://example.test/v1",
		Model:  "gpt-5-codex",
		APIKey: "sk-secret",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var config struct {
		Provider map[string]struct {
			NPM string `json:"npm"`
		} `json:"provider"`
		Instructions []string `json:"instructions"`
	}
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		t.Fatalf("cannot decode config: %v", err)
	}
	if len(config.Instructions) != 1 || config.Instructions[0] != skillsIndexPath {
		t.Fatalf("unexpected instructions: %#v", config.Instructions)
	}
	if _, ok := config.Provider["unitman"]; !ok {
		t.Fatalf("provider was lost: %s", raw)
	}
}

func TestCLIExecutorSyncsSkillsBeforeTurn(t *testing.T) {
	var (
		commands []string
		opts     []unit.UnitExecOptions
	)
	executor := &CLIExecutor{ExecUnit: func(_ context.Context, _ string, command string, o unit.UnitExecOptions) (string, error) {
		commands = append(commands, command)
		opts = append(opts, o)
		if command == skillSyncCommand {
			return "", nil
		}
		return `{"type":"text","sessionID":"ses_1","part":{"id":"p1","type":"text","text":"Готово"}}`, nil
	}}

	_, err := executor.Execute(context.Background(), OpenCodeRequest{
		URL:       "https://example.test/v1",
		Model:     "gpt-5-codex",
		APIKey:    "sk-secret",
		WorkDir:   "/work/workspace",
		Workspace: true,
		Messages:  []Replika{{Role: "user", Text: "привет"}},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(commands) != 2 {
		t.Fatalf("expected sync + run, got %#v", commands)
	}
	if commands[0] != skillSyncCommand {
		t.Fatalf("first command must be skills sync, got %q", commands[0])
	}
	if !strings.Contains(commands[1], "opencode run") {
		t.Fatalf("second command must be opencode run, got %q", commands[1])
	}
	if opts[0].Service != workspaceComposeService || opts[0].WorkDir != workspaceContainerDir {
		t.Fatalf("sync must run in the workspace service/dir: %+v", opts[0])
	}
}

func TestCLIExecutorSkillsSyncFailureDoesNotFailTurn(t *testing.T) {
	var syncErr error
	executor := &CLIExecutor{
		ExecUnit: func(_ context.Context, _ string, command string, _ unit.UnitExecOptions) (string, error) {
			if command == skillSyncCommand {
				return "sync failed", errors.New("sync failed")
			}
			return `{"type":"text","sessionID":"ses_1","part":{"id":"p1","type":"text","text":"Готово"}}`, nil
		},
		OnSkillSync: func(err error) { syncErr = err },
	}

	answer, err := executor.Execute(context.Background(), OpenCodeRequest{
		URL:      "https://example.test/v1",
		Model:    "gpt-5-codex",
		APIKey:   "sk-secret",
		WorkDir:  "/work/unit",
		Messages: []Replika{{Role: "user", Text: "привет"}},
	})
	if err != nil {
		t.Fatalf("skill sync failure must not fail the turn: %v", err)
	}
	if answer.Text != "Готово" {
		t.Fatalf("unexpected answer: %q", answer.Text)
	}
	if syncErr == nil {
		t.Fatal("OnSkillSync must receive the sync error")
	}
}

func TestCLICommandIncludesAgent(t *testing.T) {
	req := OpenCodeRequest{
		URL:         "https://example.test/v1",
		Model:       "gpt-5-codex",
		APIKey:      "sk-secret",
		WorkDir:     "/work/unit",
		AgentName:   "unitman-build",
		AgentPrompt: "Ты — build-агент.",
		Messages:    []Replika{{Role: "user", Text: "привет"}},
	}

	command := cliCommand(req, false)
	if !strings.Contains(command, "--agent unitman-build") {
		t.Fatalf("command must select the agent: %q", command)
	}

	legacy := cliCommand(OpenCodeRequest{
		URL:      "https://example.test/v1",
		Model:    "gpt-5-codex",
		APIKey:   "sk-secret",
		WorkDir:  "/work/unit",
		Messages: []Replika{{Role: "user", Text: "привет"}},
	}, false)
	if strings.Contains(legacy, "--agent") {
		t.Fatalf("legacy command must not pass --agent: %q", legacy)
	}
}

func TestCLIConfigJSONAgentConfig(t *testing.T) {
	raw, err := cliConfigJSON(OpenCodeRequest{
		URL:         "https://example.test/v1",
		Model:       "gpt-5-codex",
		APIKey:      "sk-secret",
		AgentName:   "unitman-build",
		AgentPrompt: "Ты — build-агент.",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var config struct {
		Agent map[string]struct {
			Mode       string `json:"mode"`
			Prompt     string `json:"prompt"`
			Permission *struct {
				Edit string `json:"edit"`
			} `json:"permission"`
		} `json:"agent"`
	}
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		t.Fatalf("cannot decode config: %v", err)
	}

	agent, ok := config.Agent["unitman-build"]
	if !ok {
		t.Fatalf("agent config is missing: %s", raw)
	}
	if agent.Mode != "primary" {
		t.Fatalf("unexpected agent mode: %q", agent.Mode)
	}
	if agent.Prompt != "Ты — build-агент." {
		t.Fatalf("unexpected agent prompt: %q", agent.Prompt)
	}
	if agent.Permission != nil {
		t.Fatalf("build agent must not deny edits: %+v", agent.Permission)
	}
}

func TestCLIConfigJSONAgentDenyEdits(t *testing.T) {
	req := OpenCodeRequest{
		URL:            "https://example.test/v1",
		Model:          "gpt-5-codex",
		APIKey:         "sk-secret",
		AgentName:      "unitman-plan",
		AgentPrompt:    "Ты — plan-агент.",
		AgentDenyEdits: true,
		Messages:       []Replika{{Role: "user", Text: "привет"}},
	}

	raw, err := cliConfigJSON(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var config struct {
		Agent map[string]struct {
			Permission *struct {
				Edit string            `json:"edit"`
				Bash map[string]string `json:"bash"`
			} `json:"permission"`
		} `json:"agent"`
		Permission *struct {
			Edit string `json:"edit"`
		} `json:"permission"`
	}
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		t.Fatalf("cannot decode config: %v", err)
	}

	agent, ok := config.Agent["unitman-plan"]
	if !ok || agent.Permission == nil {
		t.Fatalf("plan agent must contain permission: %s", raw)
	}
	if agent.Permission.Edit != "deny" {
		t.Fatalf("plan agent must deny edits: %+v", agent.Permission)
	}
	if agent.Permission.Bash["git push*"] != "deny" || agent.Permission.Bash["git commit*"] != "deny" {
		t.Fatalf("plan agent must deny git writes: %+v", agent.Permission.Bash)
	}
	if config.Permission == nil || config.Permission.Edit != "deny" {
		t.Fatalf("global permission must deny edits: %s", raw)
	}

	if !strings.Contains(cliPrompt(req, false), cliReadOnlyInstruction) {
		t.Fatal("plan prompt must include the read-only instruction")
	}
}

func TestCLIConfigJSONRejectsInvalidAgentName(t *testing.T) {
	_, err := cliConfigJSON(OpenCodeRequest{
		URL:       "https://example.test/v1",
		Model:     "gpt-5-codex",
		APIKey:    "sk-secret",
		AgentName: "bad agent!",
	})
	if err == nil {
		t.Fatal("invalid agent name must be rejected")
	}
}
