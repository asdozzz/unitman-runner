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

	// ImagePrefix — префикс реестра, откуда хост раннера тянет предсобранные
	// образы напрямую (например, ghcr.io/<owner>). Локальный реестр бэкенда —
	// pull-through proxy и не принимает push, поэтому в релизе образы берутся
	// из GHCR, а не из локального реестра. Пустое значение — старый путь через
	// registryHost (dev/офлайн).
	ImagePrefix = ""
)

// UnitImageRef возвращает ссылку на образ юнита для реестра установки.
func (c Configuration) UnitImageRef() string {
	return c.imageRef(UnitImageRepository)
}

// IdeImageRef возвращает ссылку на образ IDE для реестра установки.
func (c Configuration) IdeImageRef() string {
	return c.imageRef(IdeImageRepository)
}

// WorkspaceImageRef возвращает ссылку на образ workspace. В релизе берётся
// из ImagePrefix (GHCR, хост тянет напрямую), иначе — из локального реестра.
func (c Configuration) WorkspaceImageRef() string {
	return c.workspaceImageRef(WorkspaceImageRepository)
}

// WorkspaceIdeImageRef возвращает ссылку на образ IDE workspace.
func (c Configuration) WorkspaceIdeImageRef() string {
	return c.workspaceImageRef(WorkspaceIdeImageRepository)
}

func (c Configuration) workspaceImageRef(repository string) string {
	prefix := strings.TrimRight(strings.TrimSpace(ImagePrefix), "/")
	if prefix == "" {
		return c.imageRef(repository)
	}

	tag := strings.TrimSpace(UnitImageTag)
	if tag == "" {
		tag = BuildVersion
	}

	// repository = unitman/workspace -> ghcr.io/<owner>/unitman-workspace:<tag>
	name := strings.TrimPrefix(strings.TrimLeft(strings.TrimSpace(repository), "/"), "unitman/")

	return prefix + "/unitman-" + name + ":" + tag
}

func (c Configuration) imageRef(repository string) string {
	tag := strings.TrimSpace(UnitImageTag)
	if tag == "" {
		tag = BuildVersion
	}

	host := strings.TrimRight(strings.TrimSpace(c.RegistryHost), "/")
	repo := strings.TrimLeft(strings.TrimSpace(repository), "/")

	return host + "/" + repo + ":" + tag
}
