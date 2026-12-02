start:
	docker compose up -d
	go build -o main .
	./main start

stop:
	./main stop
	docker compose down

logs:
	./main logs

DIND_IMAGE ?= unitman/unit:latest
DIND_DEV_IMAGE ?= unitman/unit:dev
DIND_DOCKERFILE ?= Dockerfile.Dind

IDE_IMAGE ?= unitman/ide:latest
IDE_DEV_IMAGE ?= unitman/ide:dev
IDE_CONTEXT ?= temporal/activity/unit/docker-dind/ide
IDE_DOCKERFILE ?= $(IDE_CONTEXT)/Dockerfile

# Dev-образы собираются под короткими именами unitman/<image>:dev. При пустом
# ImagePrefix раннер ссылается именно на них, и docker берёт образ из
# локального кэша без обращения к реестру.
WORKSPACE_IMAGE ?= unitman/workspace:latest
WORKSPACE_DEV_IMAGE ?= unitman/workspace:dev
WORKSPACE_CONTEXT ?= temporal/activity/workspace/docker-dind
WORKSPACE_DOCKERFILE ?= $(WORKSPACE_CONTEXT)/Dockerfile.temp

WORKSPACE_IDE_IMAGE ?= unitman/workspace-ide:latest
WORKSPACE_IDE_DEV_IMAGE ?= unitman/workspace-ide:dev
WORKSPACE_IDE_CONTEXT ?= $(WORKSPACE_CONTEXT)/ide
WORKSPACE_IDE_DOCKERFILE ?= $(WORKSPACE_IDE_CONTEXT)/Dockerfile

dind-build:
	docker build -f $(DIND_DOCKERFILE) -t $(DIND_IMAGE) .

dind-dev:
	docker build -f $(DIND_DOCKERFILE) -t $(DIND_DEV_IMAGE) .

dind-push:
	docker push $(DIND_IMAGE)

ide-build:
	docker build -f $(IDE_DOCKERFILE) -t $(IDE_IMAGE) $(IDE_CONTEXT)

ide-dev:
	docker build -f $(IDE_DOCKERFILE) -t $(IDE_DEV_IMAGE) $(IDE_CONTEXT)

ide-push:
	docker push $(IDE_IMAGE)

workspace-build:
	docker build -f $(WORKSPACE_DOCKERFILE) -t $(WORKSPACE_IMAGE) $(WORKSPACE_CONTEXT)

workspace-dev:
	docker build -f $(WORKSPACE_DOCKERFILE) -t $(WORKSPACE_DEV_IMAGE) $(WORKSPACE_CONTEXT)

workspace-push:
	docker push $(WORKSPACE_IMAGE)

workspace-ide-build:
	docker build -f $(WORKSPACE_IDE_DOCKERFILE) -t $(WORKSPACE_IDE_IMAGE) $(WORKSPACE_IDE_CONTEXT)

workspace-ide-dev:
	docker build -f $(WORKSPACE_IDE_DOCKERFILE) -t $(WORKSPACE_IDE_DEV_IMAGE) $(WORKSPACE_IDE_CONTEXT)

workspace-ide-push:
	docker push $(WORKSPACE_IDE_IMAGE)

# Собрать и отправить unit-образ с OpenCode в реестр установки.
dind: dind-build dind-push

# Собрать все предсобранные образы юнита и workspace локально для разработки.
images-dev: dind-dev ide-dev workspace-dev workspace-ide-dev

# Собрать и отправить все предсобранные образы юнита и workspace.
# Релизная публикация выполняется workflow unitman-release в GHCR; цели *-push
# оставлены для ручной публикации с явно заданным тегом.
images-push: dind-build dind-push ide-build ide-push workspace-build workspace-push workspace-ide-build workspace-ide-push

# Совместимый алиас для существующих скриптов и IDE-конфигураций.
dind-unit: dind

# Интеграционный тест жизненного цикла реального контейнера юнита.
# Требует локальный Docker с runtime sysbox-runc. Dev-образ юнита собирается
# автоматически при отсутствии. Без sysbox тест мягко скипается.
test-integration:
	@if [ -z "$$UNITMAN_TEST_UNIT_IMAGE" ] && ! docker image inspect $(DIND_DEV_IMAGE) >/dev/null 2>&1; then \
		echo "Образ $(DIND_DEV_IMAGE) не найден, собираю..."; \
		$(MAKE) dind-dev; \
	fi
	go test -tags=integration -count=1 -v -timeout 20m ./integration

# Удаляет контейнеры, тома и каталоги, оставшиеся после прерванных
# интеграционных тестов. Не трогает сеть unitman_default: её может
# использовать работающий раннер.
test-integration-clean:
	@ids="$$(docker ps -aq --filter 'name=unitman-it-')"; \
	if [ -n "$$ids" ]; then docker rm -f $$ids; fi
	@vols="$$(docker volume ls -q --filter 'name=unitman-it-')"; \
	if [ -n "$$vols" ]; then docker volume rm -f $$vols; fi
	@rm -rf projects/unitman-it-*