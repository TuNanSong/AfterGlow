DEBUG_DB ?= ./data/afterglow-debug-v3.db

.PHONY: test test-backend build build-agents build-macos-companion install-macos-companion deploy-validate run-debug docker-build clean

test:
	cd frontend && ([ -d node_modules ] || npm ci) && npm run check:routes && npm test && npm run build
	rm -rf backend/internal/webui/dist && cp -r frontend/dist backend/internal/webui/dist
	cd backend && go vet ./... && go test -race -v ./...

test-backend:
	cd backend && go vet ./... && go test -race -v ./...

build:
	cd frontend && npm ci && npm run build
	rm -rf backend/internal/webui/dist && cp -r frontend/dist backend/internal/webui/dist
	mkdir -p backend/bin
	cd backend && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ./bin/afterglow ./cmd/afterglow
	cd backend && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ./bin/afterglow-mcp ./cmd/afterglow-mcp
	cd backend && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ./bin/afterglow-companion ./cmd/afterglow-companion

build-agents:
	mkdir -p backend/bin
	cd backend && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ./bin/afterglow ./cmd/afterglow
	cd backend && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ./bin/afterglow-mcp ./cmd/afterglow-mcp
	cd backend && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ./bin/afterglow-companion ./cmd/afterglow-companion

build-macos-companion:
	bash scripts/build-macos-companion.sh --package

install-macos-companion:
	bash scripts/build-macos-companion.sh --install

deploy-validate:
	bash -n deploy/tencent-cloud-deploy.sh
	bash -n deploy/backup-sqlite.sh
	bash -n deploy/restore-drill.sh
	bash scripts/test-deployment.sh
	@set -eu; \
	if [ -n "$(COMPOSE_BIN)" ]; then set -- "$(COMPOSE_BIN)"; \
	elif command -v docker >/dev/null 2>&1; then set -- docker compose; \
	elif command -v docker-compose >/dev/null 2>&1; then set -- docker-compose; \
	else echo "未找到 Compose，指定 COMPOSE_BIN 或安装 Compose v2.24.4+ 后重试"; exit 1; fi; \
	"$$@" -f deploy/docker-compose.yml config --quiet; \
	AFTERGLOW_DOMAIN=afterglow.example.com "$$@" -f deploy/docker-compose.yml -f deploy/docker-compose.caddy.yml config --quiet; \
	"$$@" -f deploy/docker-compose.yml -f deploy/docker-compose.debug.yml config --quiet; \
	echo "三组 Compose 配置校验通过"

run-debug: build
	AFTERGLOW_ADDR=127.0.0.1:8080 \
	AFTERGLOW_DB_PATH="$(DEBUG_DB)" \
	AFTERGLOW_DEBUG_WORKBENCH=true \
	./backend/bin/afterglow

docker-build:
	docker build -f deploy/Dockerfile -t afterglow:local .

clean:
	rm -rf backend/bin frontend/dist release
