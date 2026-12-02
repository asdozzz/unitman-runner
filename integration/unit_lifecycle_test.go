//go:build integration

// Package integration содержит интеграционные тесты, которые реально
// поднимают контейнер юнита через Docker Compose. Запускаются только по
// отдельной команде `make test-integration` на локальном хосте с sysbox.
package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"runner/temporal/activity/unit"
)

const (
	testIDPrefix  = "unitman-it-"
	sharedNetwork = "unitman_default"

	composeUpTimeout   = 10 * time.Minute
	composeDownTimeout = 2 * time.Minute
	dockerCmdTimeout   = 30 * time.Second
)

// TestUnitContainerLifecycle проверяет полный цикл реального контейнера:
// подготовку файлов и томов, запуск, готовность, выполнение команд,
// пересоздание контейнера с сохранением /app и полную уборку.
func TestUnitContainerLifecycle(t *testing.T) {
	requireIntegrationEnv(t)

	repoRoot := repositoryRoot(t)
	originalDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("не удалось определить рабочий каталог: %v", err)
	}
	if err := os.Chdir(repoRoot); err != nil {
		t.Fatalf("не удалось перейти в корень раннера %s: %v", repoRoot, err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(originalDir); err != nil {
			t.Logf("не удалось вернуть рабочий каталог %s: %v", originalDir, err)
		}
	})

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	unitID := testIDPrefix + suffix
	unitName := testIDPrefix + "unit-" + suffix
	projectName := testIDPrefix + "proj-" + suffix

	projectDir := filepath.Join(repoRoot, "projects", projectName)
	unitPath := filepath.Join(projectDir, "units", unitID)
	containerName := unitName + "." + projectName
	volumes := unit.UnitVolumes(unitID)

	if err := os.MkdirAll(unitPath, 0o755); err != nil {
		t.Fatalf("не удалось создать каталог юнита: %v", err)
	}
	// compose монтирует ../../mainBranch/.git read-only. Без существующего
	// каталога Docker создаст его от root, и уборка temp-дерева упадёт.
	if err := os.MkdirAll(filepath.Join(projectDir, "mainBranch", ".git"), 0o755); err != nil {
		t.Fatalf("не удалось создать mainBranch/.git: %v", err)
	}

	networkCreated := ensureSharedNetwork(t)

	var cleanupOnce sync.Once
	cleanup := func() {
		cleanupOnce.Do(func() {
			composeDownBestEffort(t, unitPath)
			removeVolumesWithRetry(t, unitPath, unitID)
			if err := os.RemoveAll(projectDir); err != nil {
				t.Logf("не удалось удалить каталог юнита %s: %v", projectDir, err)
			}
			// projects/ — общий каталог; удаляем только если он опустел.
			_ = os.Remove(filepath.Join(repoRoot, "projects"))
			if networkCreated {
				removeNetworkBestEffort(t)
			}
		})
	}
	// LIFO: сначала диагностика (при падении), затем уборка, затем возврат cwd.
	t.Cleanup(cleanup)
	t.Cleanup(func() {
		if t.Failed() {
			dumpDiagnostics(t, unitPath, containerName)
		}
	})

	if _, err := unit.PrepareUnitFiles(unitPath); err != nil {
		t.Fatalf("не удалось подготовить compose-файлы: %v", err)
	}
	if err := unit.EnsureUnitSeedDir(unitPath); err != nil {
		t.Fatalf("не удалось создать seed-каталоги: %v", err)
	}

	entries := [][2]string{
		{"UNITMAN_UNIT_ID", unitID},
		{"UNITMAN_UNIT_NAME", unitName},
		{"UNITMAN_PROJECT_NAME", projectName},
		{"UNITMAN_BRANCH_NAME", "main"},
		{"UNITMAN_UNIT_IMAGE", integrationImage()},
		{"UNITMAN_IDE_IMAGE", integrationIdeImage()},
		{"COMPOSE_PROJECT_NAME", unitName + "_" + projectName},
		{"UNITMAN_UNIT_APP_VOLUME", volumes.App},
		{"UNITMAN_UNIT_DOCKER_VOLUME", volumes.Docker},
		{"UNITMAN_MEMORY_LIMIT", integrationMemoryLimit()},
		{"UNITMAN_REGISTRY_HOST", integrationRegistryHost()},
	}
	if err := unit.WriteUnitEnvFile(unitPath, entries); err != nil {
		t.Fatalf("не удалось записать .env: %v", err)
	}
	if _, err := unit.EnsureUnitVolumes(unitPath, unitID); err != nil {
		t.Fatalf("не удалось создать external-тома: %v", err)
	}

	runCompose(t, unitPath, composeUpTimeout, "up", "-d")
	if err := unit.WaitUnitReady(unitPath); err != nil {
		t.Fatalf("юнит не стал готов: %v", err)
	}

	if out := mustExecInUnit(t, unitPath, "docker info >/dev/null 2>&1 && echo inner-docker-ok"); !strings.Contains(out, "inner-docker-ok") {
		t.Fatalf("внутренний dockerd недоступен, вывод: %q", out)
	}
	if out := mustExecInUnit(t, unitPath, "echo persist > /app/.integration-persist && cat /app/.integration-persist"); strings.TrimSpace(out) != "persist" {
		t.Fatalf("не удалось записать маркер в /app, вывод: %q", out)
	}

	// down без -v удаляет контейнер, но external-тома должны пережить это.
	runCompose(t, unitPath, composeDownTimeout, "down")
	waitContainerGone(t, containerName)

	runCompose(t, unitPath, composeUpTimeout, "up", "-d")
	if err := unit.WaitUnitReady(unitPath); err != nil {
		t.Fatalf("юнит не стал готов после пересоздания: %v", err)
	}
	if out := mustExecInUnit(t, unitPath, "cat /app/.integration-persist"); strings.TrimSpace(out) != "persist" {
		t.Fatalf("данные /app не сохранились между пересозданиями, вывод: %q", out)
	}

	cleanup()

	if names := dockerLines(t, "ps", "-a", "--filter", "name="+containerName, "--format", "{{.Names}}"); len(names) != 0 {
		t.Fatalf("после уборки остались контейнеры: %v", names)
	}
	for _, volume := range volumes.Names() {
		if found := dockerLines(t, "volume", "ls", "-q", "--filter", "name="+volume); len(found) != 0 {
			t.Fatalf("после уборки остался том %s: %v", volume, found)
		}
	}
	if _, err := os.Stat(unitPath); !os.IsNotExist(err) {
		t.Fatalf("каталог юнита не удалён: %s (err=%v)", unitPath, err)
	}
}

// requireIntegrationEnv проверяет предпосылки и мягко пропускает тест, если
// хост не готов к запуску реальных контейнеров.
func requireIntegrationEnv(t *testing.T) {
	t.Helper()

	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker CLI не найден в PATH")
	}
	if out, err := runDocker("compose", "version"); err != nil {
		t.Skipf("docker compose v2 недоступен: %v (%s)", err, out)
	}
	if out, err := runDocker("info", "--format", "{{json .Runtimes}}"); err != nil {
		t.Skipf("Docker daemon недоступен: %v (%s)", err, out)
	} else {
		runtimes := map[string]json.RawMessage{}
		if err := json.Unmarshal([]byte(out), &runtimes); err != nil {
			t.Skipf("не удалось разобрать список Docker runtimes: %v (%s)", err, out)
		}
		if _, ok := runtimes["sysbox-runc"]; !ok {
			t.Skip("runtime sysbox-runc не найден: установите sysbox (https://github.com/nestybox/sysbox)")
		}
	}
	if out, err := runDocker("image", "inspect", integrationImage()); err != nil {
		t.Skipf("образ %s не найден: выполните `make images-dev` (%s)", integrationImage(), out)
	}
}

// repositoryRoot возвращает корень unitman-runner. go test запускает пакет
// с рабочим каталогом пакета, поэтому корень — это его родитель.
func repositoryRoot(t *testing.T) string {
	t.Helper()

	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("не удалось определить рабочий каталог: %v", err)
	}

	root := filepath.Dir(wd)
	composePath := filepath.Join(root, "temporal", "activity", "unit", "docker-dind", "compose.dind.yaml")
	if _, err := os.Stat(composePath); err != nil {
		t.Fatalf("не найден шаблон %s: %v", composePath, err)
	}

	return root
}

func integrationImage() string {
	if value := strings.TrimSpace(os.Getenv("UNITMAN_TEST_UNIT_IMAGE")); value != "" {
		return value
	}

	return "unitman/unit:dev"
}

func integrationIdeImage() string {
	if value := strings.TrimSpace(os.Getenv("UNITMAN_TEST_IDE_IMAGE")); value != "" {
		return value
	}

	return "unitman/ide:dev"
}

func integrationMemoryLimit() string {
	if value := strings.TrimSpace(os.Getenv("UNITMAN_TEST_MEMORY_LIMIT")); value != "" {
		return value
	}

	return "3g"
}

func integrationRegistryHost() string {
	if value := strings.TrimSpace(os.Getenv("UNITMAN_TEST_REGISTRY_HOST")); value != "" {
		return value
	}

	return "http://127.0.0.1:5000"
}

// ensureSharedNetwork создаёт unitman_default, если её нет. Возвращает true,
// если сеть создана тестом: только такую сеть тест вправе удалять.
func ensureSharedNetwork(t *testing.T) bool {
	t.Helper()

	if _, err := runDocker("network", "inspect", sharedNetwork); err == nil {
		return false
	}

	if out, err := runDocker("network", "create", sharedNetwork); err != nil {
		t.Fatalf("не удалось создать сеть %s: %v (%s)", sharedNetwork, err, out)
	}

	return true
}

func removeNetworkBestEffort(t *testing.T) {
	t.Helper()

	if out, err := runDocker("network", "rm", sharedNetwork); err != nil {
		t.Logf("не удалось удалить созданную тестом сеть %s: %v (%s)", sharedNetwork, err, out)
	}
}

func runCompose(t *testing.T, dir string, timeout time.Duration, args ...string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	full := append([]string{"docker", "compose"}, args...)
	cmd := exec.CommandContext(ctx, full[0], full[1:]...)
	cmd.Dir = dir

	out, err := cmd.CombinedOutput()
	t.Logf("$ %s\n%s", strings.Join(full, " "), strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("команда %s завершилась ошибкой: %v", strings.Join(full, " "), err)
	}
}

func composeDownBestEffort(t *testing.T, dir string) {
	t.Helper()

	if _, err := os.Stat(filepath.Join(dir, "compose.yaml")); err != nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), composeDownTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "docker", "compose", "down", "-v", "--remove-orphans")
	cmd.Dir = dir

	out, err := cmd.CombinedOutput()
	t.Logf("cleanup: $ docker compose down -v --remove-orphans\n%s", strings.TrimSpace(string(out)))
	if err != nil {
		t.Logf("cleanup: compose down завершился ошибкой: %v", err)
	}
}

func removeVolumesWithRetry(t *testing.T, unitPath, unitID string) {
	t.Helper()

	for attempt := 1; attempt <= 15; attempt++ {
		if _, err := unit.RemoveUnitVolumes(unitPath, unitID); err == nil {
			return
		} else {
			t.Logf("cleanup: попытка %d удалить тома: %v", attempt, err)
		}
		time.Sleep(time.Second)
	}

	t.Logf("cleanup: не удалось удалить тома %s за 15 попыток", unitID)
}

func mustExecInUnit(t *testing.T, unitPath, command string) string {
	t.Helper()

	out, err := unit.ExecInUnitContainer(unitPath, command)
	if err != nil {
		t.Fatalf("команда в юните %q завершилась ошибкой: %v (%s)", command, err, out)
	}

	return out
}

func waitContainerGone(t *testing.T, containerName string) {
	t.Helper()

	deadline := time.Now().Add(time.Minute)
	for time.Now().Before(deadline) {
		if names := dockerLines(t, "ps", "-a", "--filter", "name="+containerName, "--format", "{{.Names}}"); len(names) == 0 {
			return
		}
		time.Sleep(time.Second)
	}

	t.Fatalf("контейнер %s не исчез после compose down", containerName)
}

func dumpDiagnostics(t *testing.T, unitPath, containerName string) {
	t.Helper()

	t.Logf("=== диагностика интеграционного теста ===")

	ctx, cancel := context.WithTimeout(context.Background(), composeDownTimeout)
	defer cancel()

	psCmd := exec.CommandContext(ctx, "docker", "compose", "ps", "-a")
	psCmd.Dir = unitPath
	if out, err := psCmd.CombinedOutput(); err == nil {
		t.Logf("$ docker compose ps -a\n%s", strings.TrimSpace(string(out)))
	}

	logsCmd := exec.CommandContext(ctx, "docker", "compose", "logs", "--no-color", "--tail=200", "unit")
	logsCmd.Dir = unitPath
	if out, err := logsCmd.CombinedOutput(); err == nil {
		t.Logf("$ docker compose logs unit\n%s", strings.TrimSpace(string(out)))
	}

	if out, err := runDocker("inspect", "--format", "{{json .State}}", containerName); err == nil {
		t.Logf("$ docker inspect %s\n%s", containerName, out)
	}
	if out, err := runDocker("exec", containerName, "sh", "-c", "tail -n 100 /var/log/dockerd.log 2>/dev/null || true"); err == nil && strings.TrimSpace(out) != "" {
		t.Logf("dockerd log:\n%s", out)
	}
}

func dockerLines(t *testing.T, args ...string) []string {
	t.Helper()

	out, err := runDocker(args...)
	if err != nil {
		t.Fatalf("команда docker %s завершилась ошибкой: %v (%s)", strings.Join(args, " "), err, out)
	}

	lines := []string{}
	for _, line := range strings.Split(out, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}

	return lines
}

func runDocker(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dockerCmdTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "docker", args...)
	out, err := cmd.CombinedOutput()

	return strings.TrimSpace(string(out)), err
}
