package config

import "strings"

// Переменные релизной сборки. Значения подставляются линкером:
//
//	go build -ldflags "-X runner/config.BuildVersion=v1.2.3 \
//	  -X runner/config.BuildCommit=<sha> \
//	  -X runner/config.BuildDate=<RFC3339>"
var (
	BuildVersion = "dev"
	BuildCommit  = "unknown"
	BuildDate    = "unknown"

	// UnitImageRepository и IdeImageRepository — репозитории образов юнита и IDE
	// внутри реестра установки. Тег задаётся UnitImageTag, а при пустом
	// значении берётся BuildVersion.
	UnitImageRepository = "unitman/unit"
	IdeImageRepository  = "unitman/ide"
	UnitImageTag        = ""

	// WorkspaceImageRepository и WorkspaceIdeImageRepository — репозитории
	// предсобранных образов workspace и его IDE. Тег общий — UnitImageTag.
	WorkspaceImageRepository    = "unitman/workspace"
	WorkspaceIdeImageRepository = "unitman/workspace-ide"

	// UpdateRepository — OCI-образ релиза, из которого `runner update` берёт
	// новый бинарь. Подставляется линкером при релизной сборке.
	UpdateRepository = "ghcr.io/owner/unitman-release"

	// ImagePrefix — единственный источник ссылок на предсобранные образы
	// (unit, ide, workspace, workspace-ide). В релизной сборке фиксируется
	// ldflags (например, ghcr.io/<owner>), поэтому все установки тянут образы
	// из одного места. Локальный реестр используется только как
	// pull-through-прокси Docker Hub и не хранит наши образы. Пустое значение
	// оставлено для dev-сборок: тогда возвращается короткое имя репозитория.
	ImagePrefix = ""
)

// UnitImageRef возвращает ссылку на образ юнита.
func (c Configuration) UnitImageRef() string {
	return c.imageRef(UnitImageRepository)
}

// IdeImageRef возвращает ссылку на образ IDE.
func (c Configuration) IdeImageRef() string {
	return c.imageRef(IdeImageRepository)
}

// WorkspaceImageRef возвращает ссылку на образ workspace.
func (c Configuration) WorkspaceImageRef() string {
	return c.imageRef(WorkspaceImageRepository)
}

// WorkspaceIdeImageRef возвращает ссылку на образ IDE workspace.
func (c Configuration) WorkspaceIdeImageRef() string {
	return c.imageRef(WorkspaceIdeImageRepository)
}

// imageRef собирает ссылку на предсобранный образ из ImagePrefix.
//
// ImagePrefix — единственный источник ссылок на образы unit/ide/workspace:
// в релизной сборке он фиксируется ldflags (ghcr.io/<owner>). Локальный
// реестр используется только как pull-through-прокси Docker Hub и никогда
// не хранит наши образы. Пустой ImagePrefix оставлен для dev-сборок: тогда
// возвращается короткое имя репозитория (unitman/unit:<tag>), которое docker
// находит в локальном кэше без обращения к сети.
func (Configuration) imageRef(repository string) string {
	tag := strings.TrimSpace(UnitImageTag)
	if tag == "" {
		tag = BuildVersion
	}

	repo := strings.TrimLeft(strings.TrimSpace(repository), "/")
	prefix := strings.TrimRight(strings.TrimSpace(ImagePrefix), "/")
	if prefix == "" {
		return repo + ":" + tag
	}

	// repository = unitman/workspace -> <prefix>/unitman-workspace:<tag>
	name := strings.TrimPrefix(repo, "unitman/")

	return prefix + "/unitman-" + name + ":" + tag
}
