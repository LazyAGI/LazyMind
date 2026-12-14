# Code style: Python (flake8) + Go (gofmt). Mirrors algorithm/lazyllm Makefile pattern.
.PHONY: help lint install-flake8 install-golangci-lint lint-python lint-go lint-state-backend-boundary lint-workflow-naming lint-migration-immutability lint-test-locations test test-hermetic test-hermetic-setup test-hermetic-check featured-check skills-build skills-materialize skills-verify-lock build up up-build kong-refresh local-pandoc local-runtime-manager-build lazymind-cli-build assistant-bridge-start assistant-bridge-stop assistant-bridge-status local-up local-up-lan local-down local-clean local-reset local-win-doctor local-win-build local-win-up local-win-up-lan local-win-down local-win-status local-win-clean local-win-reset down clear reset-kb reset-all fresh-start compose-host-permissions file-watcher-dirs file-watcher-build file-watcher-run file-watcher-start file-watcher-stop desktop-dev desktop-dev-down desktop-darwin-arm64 desktop-darwin-arm64-dmg desktop-darwin-arm64-clean desktop-windows-x64 desktop-windows-x64-installer desktop-windows-x64-clean desktop-cache-clean desktop-clean
.DEFAULT_GOAL := help

LOCAL_CONFIG_ENV ?= local/config.env
LOCAL_CONFIG_ENV_EXAMPLE ?= local/config.env.example
_LOCAL_CONFIG_TARGETS := local-runtime-manager-build localup local-up local-up-lan local-down local-clean local-reset reset-kb reset-all fresh-start
ifeq ($(LAZYMIND_ASSISTANT_DEPLOYMENT),local)
_LOCAL_CONFIG_TARGETS += assistant-bridge-start assistant-bridge-stop assistant-bridge-status codex-workflow-install
endif
_NEEDS_LOCAL_CONFIG := $(filter $(_LOCAL_CONFIG_TARGETS),$(MAKECMDGOALS))
ifneq (,$(_NEEDS_LOCAL_CONFIG))
_LOCAL_CONFIG_BOOTSTRAP := $(shell if [ ! -f "$(LOCAL_CONFIG_ENV)" ]; then mkdir -p "$(dir $(LOCAL_CONFIG_ENV))"; cp "$(LOCAL_CONFIG_ENV_EXAMPLE)" "$(LOCAL_CONFIG_ENV)"; fi)
ifneq (,$(wildcard $(LOCAL_CONFIG_ENV)))
include $(LOCAL_CONFIG_ENV)
export $(shell sed -n 's/^\([A-Za-z_][A-Za-z0-9_]*\)=.*/\1/p' $(LOCAL_CONFIG_ENV))
endif
endif

# Use legacy Docker builder by default to avoid pulling moby/buildkit:buildx-stable-1 from Docker Hub
# (which often times out in restricted networks). Override with: make up DOCKER_BUILDKIT=1
export DOCKER_BUILDKIT ?= 1
PYTHON ?= python3
PIP ?= $(PYTHON) -m pip
.PHONY: model-catalog
model-catalog:
	$(PYTHON) frontend/scripts/generate_upstream_model_catalog.py

GO ?= go
LOCAL_BUILD_DIR := $(CURDIR)/local/build
override export LAZYMIND_LOCAL_BUILD_ROOT := $(LOCAL_BUILD_DIR)
override LOCAL_RUNTIME_MANAGER_BIN := $(LOCAL_BUILD_DIR)/bin/local-runtime-manager
override LOCAL_RUNTIME_MANAGER_WIN_BIN := $(LOCAL_BUILD_DIR)/bin/local-runtime-manager.exe
LOCAL_PANDOC_BIN := $(LOCAL_BUILD_DIR)/bin/pandoc
LOCAL_PANDOC_ENV :=
HOST_UNAME_S := $(shell uname -s 2>/dev/null)
HOST_UNAME_M := $(shell uname -m 2>/dev/null)
HOST_UNAME_GOARCH := $(if $(filter arm64 aarch64,$(HOST_UNAME_M)),arm64,$(if $(filter x86_64 amd64,$(HOST_UNAME_M)),amd64,unsupported))
HOST_IS_WSL := $(if $(and $(filter Linux,$(HOST_UNAME_S)),$(or $(WSL_INTEROP),$(WSL_DISTRO_NAME))),1,0)
_HOST_GO_BUILD := $(GO)
ifeq ($(OS),Windows_NT)
LAZYMIND_CLI_FILENAME := lazymind.exe
HOST_GOOS := windows
HOST_WINDOWS_ARCH := $(strip $(if $(PROCESSOR_ARCHITEW6432),$(PROCESSOR_ARCHITEW6432),$(PROCESSOR_ARCHITECTURE)))
HOST_GOARCH := $(if $(filter AMD64 amd64 x86_64,$(HOST_WINDOWS_ARCH)),amd64,$(if $(filter ARM64 arm64 aarch64,$(HOST_WINDOWS_ARCH)),arm64,unsupported))
_HOST_DOCKER_USER_FLAG :=
_HOST_DOCKER_PREFIX := MSYS_NO_PATHCONV=1
else ifeq ($(HOST_IS_WSL),1)
LAZYMIND_CLI_FILENAME := lazymind.exe
HOST_GOOS := windows
HOST_GOARCH := $(HOST_UNAME_GOARCH)
_HOST_DOCKER_USER_FLAG := --user "$$(id -u):$$(id -g)"
_HOST_DOCKER_PREFIX :=
_HOST_GO_BUILD := CGO_ENABLED=0 GOOS="$(HOST_GOOS)" GOARCH="$(HOST_GOARCH)" $(GO)
else
LAZYMIND_CLI_FILENAME := lazymind
HOST_GOOS := $(if $(filter Darwin,$(HOST_UNAME_S)),darwin,$(if $(filter Linux,$(HOST_UNAME_S)),linux,unsupported))
HOST_GOARCH := $(HOST_UNAME_GOARCH)
ifeq ($(HOST_GOOS)-$(HOST_GOARCH),darwin-arm64)
LOCAL_PANDOC_ENV := LAZYMIND_PANDOC_PATH="$(LOCAL_PANDOC_BIN)"
endif
_HOST_DOCKER_USER_FLAG := --user "$$(id -u):$$(id -g)"
_HOST_DOCKER_PREFIX :=
endif
override LAZYMIND_CLI_BIN := $(LOCAL_BUILD_DIR)/bin/$(LAZYMIND_CLI_FILENAME)
LOCAL_WIN_SCRIPT := $(CURDIR)/local/scripts/local-win.ps1
DESKTOP_WIN_SCRIPT := $(CURDIR)/desktop/scripts/build-windows-x64.ps1
LAZYMIND_LOCAL_DOWN_TIMEOUT ?= 150s
LAZYMIND_ASSISTANT_DEPLOYMENT ?= compose
_COMPOSE_ASSISTANT_ORIGIN = http://localhost:$(LAZYMIND_FRONTEND_PORT)
_COMPOSE_ASSISTANT_ENV = LAZYMIND_RUNTIME_PROFILE=compose-bridge LAZYMIND_ASSISTANT_ORIGIN="$(_COMPOSE_ASSISTANT_ORIGIN)"
_COMPOSE_ASSISTANT_CLIENT_ARGS = --client-id "compose:$(CURDIR):$(LAZYMIND_FRONTEND_PORT)" --server-url "$(_COMPOSE_ASSISTANT_ORIGIN)"
_LOCAL_ASSISTANT_COMMAND = LAZYMIND_ASSISTANT_WSL="$(HOST_IS_WSL)" "$(LOCAL_RUNTIME_MANAGER_BIN)" assistant-bridge
comma := ,

# ---------------------------------------------------------------------------
# Mirror profile: cn (domestic/default) or intl (international).
# Selects which .env.mirrors.<profile> file to load for all build-time source
# URLs (Docker Hub mirror, PyPI, APT, Alpine, npm, Go proxy, GitHub proxy).
#
# Priority (highest → lowest):
#   1. Command-line:  make up MIRROR_PROFILE=intl
#   2. .env file:     MIRROR_PROFILE=intl  (or any individual VAR=value)
#   3. Profile file:  .env.mirrors.cn / .env.mirrors.intl
#   4. Makefile ?=:   hard-coded domestic fallbacks below
#
# Usage without Makefile (docker compose directly):
#   docker compose --env-file .env.mirrors.intl up -d
# ---------------------------------------------------------------------------
# Load .env once to discover MIRROR_PROFILE without requiring POSIX utilities.
ifneq (,$(wildcard .env))
include .env
endif
MIRROR_PROFILE ?= cn
_MIRROR_ENV_FILE := .env.mirrors.$(MIRROR_PROFILE)
ifneq (,$(wildcard $(_MIRROR_ENV_FILE)))
include $(_MIRROR_ENV_FILE)
endif
# Load .env after the profile so individual variable overrides in .env win.
ifneq (,$(wildcard .env))
include .env
endif
_ENV_EXPORT_VARS := $(filter MIRROR_PROFILE LAZYMIND_% LAZYLLM_% LANGFUSE_% OTEL_% PIP_% UV_% NPM_% ELECTRON_% DOCKER_% APT_% ALPINE_% GOPROXY GOSUMDB GITHUB_% MILVUS_% MINIO_% POSTGRES_% REDIS_% OPENSEARCH_%,$(.VARIABLES))
export $(_ENV_EXPORT_VARS)

# ---------------------------------------------------------------------------
# Compose project (optional). Pass -p only when COMPOSE_PROJECT is set.
# Usage: make up                           →  docker compose up -d
#        make up COMPOSE_PROJECT=myproj    →  docker compose -p myproj up -d
#        make down                         →  docker compose down
#        make down COMPOSE_PROJECT=myproj  →  docker compose -p myproj down
#        make local-up                     → use local host-process runtime
# ---------------------------------------------------------------------------
_COMPOSE_PROJECT_FLAG := $(if $(COMPOSE_PROJECT),-p $(COMPOSE_PROJECT),)
_COMPOSE_DEFAULT := DOCKER_BUILDKIT=$(DOCKER_BUILDKIT) docker compose $(_COMPOSE_PROJECT_FLAG)
_COMPOSE := DOCKER_BUILDKIT=$(DOCKER_BUILDKIT) docker compose $(_COMPOSE_PROJECT_FLAG)
_SKILL_BUNDLER_RUN := $(_COMPOSE_DEFAULT) --profile tools run --rm --build $(_HOST_DOCKER_USER_FLAG) skill-bundler
_SKILL_BUNDLER_ARGS := \
	--sources /workspace/skills/builtin-sources.yaml \
	--lock /workspace/skills/builtin-skills.lock.json \
	--cache /workspace/skills/.runtime/cache \
	--output /workspace/skills/.runtime/builtin-skills \
	--featured-sources /workspace/skills/featured \
	--featured-output /workspace/skills/.runtime/featured-skills

# ---------------------------------------------------------------------------
# Scan / file-watcher process
# ---------------------------------------------------------------------------
# file-watcher runs in compose by default. Host mode is kept for local
# debugging and disables the compose file-watcher service on make up.
# Keep its writable roots under the compose volume root by default.
# Do not export this default for local runtime: runtime-manager owns local paths.
LAZYMIND_FILE_WATCHER_BASE_ROOT ?= ./data/scan
LAZYMIND_FILE_WATCHER_BASE_ROOT_ABS := $(abspath $(LAZYMIND_FILE_WATCHER_BASE_ROOT))
export LAZYMIND_FILE_WATCHER_MODE ?= container

_COMPOSE_WATCH_TARGETS := up up-build file-watcher-dirs file-watcher-build file-watcher-run file-watcher-start file-watcher-stop
_NEEDS_COMPOSE_WATCH_CONFIG := $(filter $(_COMPOSE_WATCH_TARGETS),$(MAKECMDGOALS))
ifneq (,$(_NEEDS_COMPOSE_WATCH_CONFIG))
# Compose/file-watcher defaults only. Local runtime paths are resolved by
# local-runtime-manager so make local-up/local-down/local-reset do not inherit
# Makefile-derived watch paths.
ifeq ($(OS),Windows_NT)
  export LAZYMIND_FILE_WATCHER_HOST_PATH_STYLE ?= windows
  export LAZYMIND_FILE_WATCHER_WATCH_HOST_DIR  ?= $(USERPROFILE)/Documents/LazyMind
else
  export LAZYMIND_FILE_WATCHER_HOST_PATH_STYLE ?= posix
  export LAZYMIND_FILE_WATCHER_WATCH_HOST_DIR  ?= $(HOME)/Documents/LazyMind
endif

_LAZYMIND_FW_WATCH_HOST_DIR_RAW := $(LAZYMIND_FILE_WATCHER_WATCH_HOST_DIR)
_LAZYMIND_FW_WATCH_HOST_DIR_ABS := $(abspath $(_LAZYMIND_FW_WATCH_HOST_DIR_RAW))
override LAZYMIND_FILE_WATCHER_WATCH_HOST_DIR := $(if $(filter windows,$(LAZYMIND_FILE_WATCHER_HOST_PATH_STYLE)),$(_LAZYMIND_FW_WATCH_HOST_DIR_RAW),$(_LAZYMIND_FW_WATCH_HOST_DIR_ABS))
export SCAN_CONTROL_PLANE_LOCAL_FS_PUBLIC_ROOT := $(LAZYMIND_FILE_WATCHER_WATCH_HOST_DIR)
endif
LAZYMIND_FILE_WATCHER_DIR := backend/file-watcher
LAZYMIND_FILE_WATCHER_BIN := $(LAZYMIND_FILE_WATCHER_DIR)/file_watcher
LAZYMIND_FILE_WATCHER_CONFIG := $(LAZYMIND_FILE_WATCHER_DIR)/configs/agent.yaml
LAZYMIND_FILE_WATCHER_PID := $(LAZYMIND_FILE_WATCHER_BASE_ROOT_ABS)/run/file_watcher.pid
LAZYMIND_FILE_WATCHER_CONSOLE_LOG := $(LAZYMIND_FILE_WATCHER_BASE_ROOT_ABS)/logs/file_watcher.console.log

# ---------------------------------------------------------------------------
# Environment variables (override via: make up VAR=value, or set in .env)
# Only variables that users are likely to change are listed here.
# Internal service URLs, version pins, and fixed paths are hardcoded in docker-compose.yml.
# ---------------------------------------------------------------------------

# Auth — credentials and secrets (change in production)
export LAZYMIND_DATABASE_URL ?= postgresql+psycopg://app:app@db:5432/app
export LAZYMIND_JWT_SECRET ?= dev-secret-change-me
export LAZYMIND_BOOTSTRAP_ADMIN_USERNAME ?= admin
export LAZYMIND_BOOTSTRAP_ADMIN_PASSWORD ?= admin
export LAZYMIND_RESET_ALGO_ON_STARTUP ?= false
export LAZYMIND_RESET_ALL_ON_STARTUP ?= false
export LAZYLLM_ALGO_REGISTER_POLICY ?= none
# Local source runtime includes RAG by default. Override with
# `make local-up LAZYMIND_RAG_ENABLED=false` to skip initial RAG dependencies.
# Users can install RAG later from Settings; completed manual installs stay enabled.
export LAZYMIND_RAG_ENABLED ?= true
export LAZYMIND_DYNAMIC_PROMPT_MODULES ?= true
# Short flags for local development (also accept the full environment names).
# Explicit short flags take precedence when both forms are supplied.
ifneq ($(strip $(ENABLE_RAG)),)
override LAZYMIND_RAG_ENABLED := $(ENABLE_RAG)
export LAZYMIND_RAG_ENABLED
endif
ifneq ($(strip $(DYNAMIC_PROMPT)),)
override LAZYMIND_DYNAMIC_PROMPT_MODULES := $(DYNAMIC_PROMPT)
export LAZYMIND_DYNAMIC_PROMPT_MODULES
endif

# Core database
export LAZYMIND_CORE_DATABASE_URL ?= postgresql+psycopg://root:123456@db:5432/core

# OCR routing is selected per-request via the model provider UI (DynamicPDFReader).
# Use LAZYMIND_DEPLOY_MINERU to deploy built-in MinerU profile.
# PaddleOCR compose profile is temporarily disabled (needs GPU).
export LAZYMIND_DEPLOY_MINERU ?= 0
# export LAZYMIND_DEPLOY_PADDLEOCR ?= 0
# Editable PPT export (Playwright ppt-export sidecar). true/false; default false → browser screenshot PPTX.
# Shorthand: OUTPUT_EDITABLE_PPT=true is accepted as an alias.
export LAZYMIND_OUTPUT_EDITABLE_PPT ?= false
ifneq ($(strip $(OUTPUT_EDITABLE_PPT)),)
export LAZYMIND_OUTPUT_EDITABLE_PPT := $(OUTPUT_EDITABLE_PPT)
endif
# Vector / segment stores — override to use external services (skips built-in profile)
export LAZYMIND_MILVUS_URI ?= http://milvus:19530
export LAZYMIND_OPENSEARCH_URI ?= https://opensearch:9200
export LAZYMIND_OPENSEARCH_USER ?= admin
export LAZYMIND_OPENSEARCH_PASSWORD ?= LazyRAG_OpenSearch123!

# Dashboard toggles (set to 1 to enable Attu / OpenSearch Dashboards)
export LAZYMIND_ENABLE_STORE_DASHBOARDS ?= 0
export LAZYMIND_ENABLE_MILVUS_DASHBOARD ?= $(LAZYMIND_ENABLE_STORE_DASHBOARDS)
export LAZYMIND_ENABLE_OPENSEARCH_DASHBOARD ?= $(LAZYMIND_ENABLE_STORE_DASHBOARDS)

# Chat tuning
export LAZYMIND_MAX_CONCURRENCY ?= 10
export LAZYMIND_LLM_PRIORITY ?= 0
export LAZYMIND_ENABLE_ROUTER ?= true

# Tracing (set LAZYLLM_TRACE_ENABLED=0 to disable; requires LANGFUSE_* keys when enabled)
export LAZYLLM_TRACE_ENABLED ?= 1
export LAZYLLM_TRACE_BACKEND ?= local

# MinIO credentials (used by built-in Milvus profile)
export MINIO_ACCESS_KEY ?= minioadmin
export MINIO_SECRET_KEY ?= minioadmin

# Pluggable parent images for the algorithm Dockerfile's multi-stage chain:
#
#   FROM ${BASE_LAZYLLM_IMAGE}  AS mineru     # base_env: apt + lazyllm[rag] + requirements, no code
#   FROM ${BASE_LAZYMIND_IMAGE} AS base_code  # base_code: base_env + COPY lazyllm + algorithm code
#
# Defaults wire up the in-tree chain: base_env -> base_code -> algorithm.
# Override with an external prebuilt image tag to skip heavy build stages
# (useful for CI cache reuse), e.g.:
#   BASE_LAZYMIND_IMAGE=registry.example.com/lazymind/base_code:latest
export BASE_LAZYLLM_IMAGE ?= base_env
export BASE_LAZYMIND_IMAGE ?= base_code
# export BASE_LAZYMIND_IMAGE ?= registry.cn-sh-01.sensecore.cn/ai-expert-service/lazymind-base:2026.05.15.beta

# model config path
export LAZYMIND_MODEL_CONFIG_PATH ?= dynamic

# Frontend port (default 8090; override if the port is occupied, e.g. by Cursor)
export LAZYMIND_FRONTEND_PORT ?= 8090

# Python dirs to lint (exclude submodule algorithm/lazyllm via .flake8)
PYTHON_DIRS := algorithm backend evo

# Go dirs to lint
GO_DIRS := backend/core local/local-proxy local/local-runtime-manager local/lazymind-cli
GO_MODULE_DIRS := backend/core backend/scan-control-plane backend/file-watcher local/local-proxy local/local-runtime-manager local/lazymind-cli tests/backend/core
GOLANGCI_LINT_VERSION ?= v2.12.2
GOLANGCI_LINT ?= $(shell command -v golangci-lint 2>/dev/null || printf '%s/bin/golangci-lint' "$$($(GO) env GOPATH)")

help:
	@echo "LazyMind Make targets:"
	@echo "  make up         - Start Docker services"
	@echo "                    file-watcher runs in compose by default"
	@echo "                    Use LAZYMIND_FILE_WATCHER_MODE=host for host-process debugging"
	@echo "                    Use SERVICES=svc1,svc2 to start specific services only"
	@echo "  make up-build   - Build images, start Docker services, and restart Kong"
	@echo "  make assistant-bridge-start/stop/status - Manage the optional Compose Assistant Bridge"
	@echo "  make kong-refresh - Restart Kong only (fixes 上游服务错误 / Kong 502 after a partial compose rebuild)"
	@echo "                    Use SERVICES=svc1,svc2 to target specific services"
	@echo "  make local-up - Build/start local LazyMind without containers"
	@echo "                    Test deployment: make localup DYNAMIC_PROMPT=false ENABLE_RAG=false"
	@echo "                    Defaults: DYNAMIC_PROMPT=true ENABLE_RAG=true; installed RAG stays enabled"
	@echo "  make local-up-lan - Build/start local LazyMind for LAN access with local admin auto-login enabled"
	@echo "  make desktop-dev - Start source Electron + Desktop Vite HMR against a running make local-up"
	@echo "  make desktop-dev-down - Stop Desktop dev processes without stopping Local Runtime"
	@echo "  make desktop-darwin-arm64 - Build Darwin arm64 Desktop app"
	@echo "  make desktop-darwin-arm64-dmg - Build a Developer ID-signed Darwin arm64 DMG"
	@echo "  make desktop-darwin-arm64-clean - Remove Darwin arm64 Desktop build outputs"
	@echo "  make desktop-windows-x64 - Build Windows x64 Desktop portable ZIP"
	@echo "  make desktop-windows-x64-installer - Build Windows x64 per-user installer"
	@echo "  make desktop-windows-x64-clean - Remove Windows x64 Desktop build outputs"
	@echo "  make desktop-cache-clean - Remove repo-local Desktop caches, if any"
	@echo "  make desktop-clean - Remove all Desktop generated outputs"
	@echo "  make local-down - Stop local LazyMind runtime"
	@echo "  make local-win-up / local-win-down - Start/stop local LazyMind from PowerShell on Windows"
	@echo "  make local-win-doctor - Check native Windows local-runtime prerequisites"
	@echo "  make local-clean - Remove repo-local local/build application artifacts"
	@echo "  make local-reset - Stop local runtime, clear user-path runtime data, and remove local/build"
	@echo "  make down       - Stop Cloud/Kong compose services"
	@echo "                    Use SERVICES=svc1,svc2 to stop specific services only"
	@echo "  make build      - Build compose services (mineru profile only when needed)"
	@echo "                    Use SERVICES=svc1,svc2 to build specific services"
	@echo "                    Use LAZYMIND_ENABLE_STORE_DASHBOARDS=1 to add Attu/OpenSearch Dashboards for built-in stores"
	@echo "                    Use LAZYMIND_OUTPUT_EDITABLE_PPT=true (or OUTPUT_EDITABLE_PPT=true) to start Playwright editable PPTX export"
	@echo "  make file-watcher-start - Rebuild and start host file-watcher"
	@echo "  make file-watcher-stop  - Stop host file-watcher started by Makefile"
	@echo "  make lint       - Run Python flake8 and Go gofmt checks"
	@echo "  make test       - Run project test script"
	@echo "  make test-hermetic - Prepare an isolated host test env and run the same scope as make test"
	@echo "  make test-hermetic-setup - Prepare the uv-managed Python test env and check Node/Go"
	@echo "  make test-hermetic-check - Check uv, fnm/nvm, Node 20, Go 1.24.0, and the test venv"
	@echo "  make featured-check - Strictly validate featured Skill content, locales, and assets"
	@echo "  make skills-build - Package platform Skills, download linked Skills, and build runtime catalogs/assets"
	@echo "  make skills-materialize - Build locked Skill previews and featured assets without downloading remote Skills"
	@echo "  make clear      - Stop services, remove volumes, clear Python cache"
	@echo "  make reset-kb   - Stop services, wipe KB data (Milvus, OpenSearch, uploads, lazyllm DB tables)"
	@echo "                    Set LAZYMIND_RESET_ALGO_ON_STARTUP=true to also clear algo state on next startup"
	@echo "  make reset-all  - Stop services, wipe ALL persistent data (KB + users, auth, Redis, etc.)"
	@echo "                    Equivalent to a clean first-run state"
	@echo "  make fresh-start - reset-kb + up with LAZYMIND_RESET_ALGO_ON_STARTUP=true (standard clean restart)"
	@echo ""
	@echo "Mirror profile (build-time source URLs):"
	@echo "  make up MIRROR_PROFILE=cn    - Use domestic mirrors (default: Aliyun/goproxy.cn/daocloud)"
	@echo "  make up MIRROR_PROFILE=intl  - Use international mirrors (Docker Hub/PyPI/golang.org)"
	@echo "  Set MIRROR_PROFILE=intl in .env for a persistent override."
	@echo "  Without Makefile: docker compose --env-file .env.mirrors.intl up -d"

# Require flake8 to be installed (e.g. in a venv). Do not auto pip-install to avoid PEP 668 errors.
install-flake8:
	@for pkg in flake8 flake8-quotes flake8-bugbear flake8-tidy-imports; do \
		case $$pkg in \
			flake8) mod="flake8" ;; \
			flake8-quotes) mod="flake8_quotes" ;; \
			flake8-bugbear) mod="bugbear" ;; \
			flake8-tidy-imports) mod="flake8_tidy_imports" ;; \
		esac; \
		$(PYTHON) -c "import importlib.util, sys; sys.exit(0 if importlib.util.find_spec('$$mod') else 1)" \
			|| $(PIP) install $$pkg; \
	done

install-golangci-lint:
	@if [ ! -x "$(GOLANGCI_LINT)" ]; then \
		echo "Installing golangci-lint $(GOLANGCI_LINT_VERSION) to $(GOLANGCI_LINT)..."; \
		mkdir -p "$$(dirname "$(GOLANGCI_LINT)")"; \
		GOBIN="$$(dirname "$(GOLANGCI_LINT)")" $(GO) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION); \
	fi

lint-python: install-flake8
	@echo "🐍 Linting Python ($(PYTHON_DIRS))..."
	@$(PYTHON) -m flake8 $(PYTHON_DIRS)

lint-go:
	@echo "🔷 Linting Go ($(GO_DIRS))..."
	@FMT=$$(gofmt -l -s $(GO_DIRS) 2>/dev/null); \
	if [ -n "$$FMT" ]; then \
		echo "❌ Go files not formatted (run: gofmt -w -s $(GO_DIRS)):"; \
		echo "$$FMT"; \
		exit 1; \
	fi
	@echo "✅ Go fmt OK."

lint-state-backend-boundary: install-golangci-lint
	@echo "🔒 Checking state backend Redis boundary..."
	@set -e; for dir in $(GO_MODULE_DIRS); do \
		if [ -f "$$dir/go.mod" ]; then \
			echo "Checking Redis boundary in $$dir..."; \
			(cd "$$dir" && "$(GOLANGCI_LINT)" run --config "$(CURDIR)/.golangci.yml" --enable-only depguard --tests=false ./...); \
		fi; \
	done
	@echo "✅ State backend boundary OK."

lint-workflow-naming:
	@python3 scripts/check_workflow_naming.py

lint-migration-immutability:
	@python3 scripts/check_migration_immutability.py

lint-test-locations:
	@python3 scripts/check_test_locations.py

lint: lint-python lint-go lint-state-backend-boundary lint-workflow-naming lint-migration-immutability lint-test-locations

test:
	@./tests/run-all.sh

test-hermetic-setup:
	@./tests/test-hermetic-env.sh setup

test-hermetic-check:
	@./tests/test-hermetic-env.sh check

test-hermetic:
	@./tests/test-hermetic-run.sh

featured-check:
	@$(_SKILL_BUNDLER_RUN) \
		--check-featured \
		--featured-sources /workspace/skills/featured

skills-build:
	@$(_SKILL_BUNDLER_RUN) $(_SKILL_BUNDLER_ARGS)

skills-materialize:
	@$(_SKILL_BUNDLER_RUN) $(_SKILL_BUNDLER_ARGS) --frozen-lockfile --catalog-only

skills-verify-lock:
	@$(_SKILL_BUNDLER_RUN) $(_SKILL_BUNDLER_ARGS) --verify-lock-artifacts

# Only mineru has build:; paddleocr/milvus/opensearch use image: only, so only needed for up.
_need_mineru := $(filter 1 true TRUE yes YES on ON,$(LAZYMIND_DEPLOY_MINERU))
# _need_paddleocr := $(filter 1 true TRUE yes YES on ON,$(LAZYMIND_DEPLOY_PADDLEOCR))  # needs GPU
_need_editable_ppt := $(filter true TRUE,$(LAZYMIND_OUTPUT_EDITABLE_PPT))
# Deploy milvus/opensearch only when URI exactly matches the built-in services; external URIs = no deployment
_builtin_milvus_uris := http://milvus:19530 http://milvus:19530/
_builtin_opensearch_uris := https://opensearch:9200 https://opensearch:9200/
_need_milvus := $(filter $(strip $(LAZYMIND_MILVUS_URI)),$(_builtin_milvus_uris))
_need_opensearch := $(filter $(strip $(LAZYMIND_OPENSEARCH_URI)),$(_builtin_opensearch_uris))
_enable_milvus_dashboard := $(filter 1 true TRUE yes YES on ON,$(LAZYMIND_ENABLE_MILVUS_DASHBOARD))
_enable_opensearch_dashboard := $(filter 1 true TRUE yes YES on ON,$(LAZYMIND_ENABLE_OPENSEARCH_DASHBOARD))
_need_milvus_dashboard := $(and $(_need_milvus),$(_enable_milvus_dashboard))
_need_opensearch_dashboard := $(and $(_need_opensearch),$(_enable_opensearch_dashboard))

# Start/build profile flags are mode-aware. Cleanup profiles are intentionally exhaustive.
_COMPOSE_PROFILES := $(strip $(if $(_need_mineru),--profile mineru) $(if $(_need_editable_ppt),--profile editable-ppt) $(if $(_need_milvus),--profile milvus) $(if $(_need_opensearch),--profile opensearch) $(if $(_need_milvus_dashboard),--profile milvus-dashboard) $(if $(_need_opensearch_dashboard),--profile opensearch-dashboard))
_CLEANUP_COMPOSE_PROFILE_NAMES := mineru,paddleocr,editable-ppt,milvus,opensearch,milvus-dashboard,opensearch-dashboard,file-watcher-artifact
_COMPOSE_FILE_WATCHER_SCALE := $(if $(filter container,$(LAZYMIND_FILE_WATCHER_MODE)),,--scale file-watcher=0)
_COMPOSE_DOWN_ACTION := $(if $(SERVICES),stop,down)
_COMPOSE_DOWN_SERVICES := $(if $(SERVICES),$(subst $(comma), ,$(SERVICES)),)
_COMPOSE_BIND_CRITICAL_READ_PATHS := \
	backend/scan-control-plane/migrations \
	backend/scan-control-plane/scripts \
	backend/file-watcher/configs \
	db-init \
	kong/plugins \
	workflows \
	scripts/db-bootstrap.sh \
	kong.yml \
	redis-users.acl
_COMPOSE_BIND_BEST_EFFORT_READ_PATHS := \
	algorithm \
	api/backend \
	evo

# Only init submodules when not yet cloned; if already present (even with different commit), do nothing. Never recursive.
_SUBMODULE_INIT = @git submodule status | grep -q '^-' && git submodule update --init || true

build: skills-materialize
	$(_SUBMODULE_INIT)
	@$(MAKE) --no-print-directory compose-host-permissions
	@$(_COMPOSE) $(strip $(if $(_need_mineru),--profile mineru)) build \
		$(if $(SERVICES),$(subst $(comma), ,$(SERVICES)),)

# Skip node_modules: ppt-export named volume may leave a root-owned mountpoint under workflows/.
compose-host-permissions:
	@echo "🔐 Ensuring compose bind mounts are readable by containers..."
	@dir="$(CURDIR)"; \
	while [ "$$dir" != "/" ] && [ "$$dir" != "$(HOME)" ]; do \
		echo "  parent execute: $$dir"; \
		chmod a+x "$$dir" 2>/dev/null || true; \
		dir="$$(dirname "$$dir")"; \
	done
	@echo "  repo root read/execute: ."
	@chmod a+rx .
	@for path in $(_COMPOSE_BIND_CRITICAL_READ_PATHS); do \
		if [ -e "$$path" ]; then \
			echo "  critical read: $$path"; \
			: "Skip node_modules: ppt-export named volume may leave a root-owned mountpoint under workflows."; \
			find "$$path" \( -name node_modules -o -name .git \) -prune -o -exec chmod a+rX {} +; \
		fi; \
	done
	@for path in $(_COMPOSE_BIND_BEST_EFFORT_READ_PATHS); do \
		if [ -e "$$path" ]; then \
			echo "  best-effort read: $$path"; \
			chmod -R a+rX "$$path" 2>/dev/null || true; \
		fi; \
	done

file-watcher-dirs:
	@mkdir -p "$(LAZYMIND_FILE_WATCHER_BASE_ROOT_ABS)" "$(LAZYMIND_FILE_WATCHER_BASE_ROOT_ABS)/staging" "$(LAZYMIND_FILE_WATCHER_BASE_ROOT_ABS)/snapshots" "$(LAZYMIND_FILE_WATCHER_BASE_ROOT_ABS)/logs" "$(LAZYMIND_FILE_WATCHER_BASE_ROOT_ABS)/run" "$(LAZYMIND_FILE_WATCHER_WATCH_HOST_DIR)"

file-watcher-build: file-watcher-stop file-watcher-dirs
	@echo "🔨 Rebuilding file-watcher..."
	@rm -f "$(LAZYMIND_FILE_WATCHER_BIN)"
	@cd "$(LAZYMIND_FILE_WATCHER_DIR)" && $(GO) build -o file_watcher ./cmd/main.go
	@echo "✅ file-watcher built: $(LAZYMIND_FILE_WATCHER_BIN)"

file-watcher-stop:
	@if [ -f "$(LAZYMIND_FILE_WATCHER_PID)" ]; then \
		pid=$$(cat "$(LAZYMIND_FILE_WATCHER_PID)"); \
		if [ -n "$$pid" ] && kill -0 "$$pid" 2>/dev/null; then \
			echo "🛑 Stopping file-watcher ($$pid)..."; \
			kill "$$pid"; \
			for i in 1 2 3 4 5; do \
				kill -0 "$$pid" 2>/dev/null || break; \
				sleep 1; \
			done; \
			if kill -0 "$$pid" 2>/dev/null; then \
				echo "⚠️  file-watcher still running ($$pid), please stop it manually if needed."; \
			fi; \
		fi; \
		rm -f "$(LAZYMIND_FILE_WATCHER_PID)"; \
	fi

file-watcher-run: file-watcher-stop file-watcher-dirs
	@echo "🚀 Starting file-watcher (LAZYMIND_FILE_WATCHER_BASE_ROOT=$(LAZYMIND_FILE_WATCHER_BASE_ROOT_ABS))..."
	@LAZYMIND_FILE_WATCHER_BASE_ROOT="$(LAZYMIND_FILE_WATCHER_BASE_ROOT_ABS)" nohup sh -c 'cd "$(LAZYMIND_FILE_WATCHER_DIR)" && exec ./file_watcher -config configs/agent.yaml' >> "$(LAZYMIND_FILE_WATCHER_CONSOLE_LOG)" 2>&1 & echo $$! > "$(LAZYMIND_FILE_WATCHER_PID)"
	@sleep 1
	@pid=$$(cat "$(LAZYMIND_FILE_WATCHER_PID)"); \
	if kill -0 "$$pid" 2>/dev/null; then \
		echo "✅ file-watcher started ($$pid), log: $(LAZYMIND_FILE_WATCHER_CONSOLE_LOG)"; \
	else \
		echo "❌ file-watcher failed to start. Recent log:"; \
		tail -n 80 "$(LAZYMIND_FILE_WATCHER_CONSOLE_LOG)" 2>/dev/null || true; \
		rm -f "$(LAZYMIND_FILE_WATCHER_PID)"; \
		exit 1; \
	fi

file-watcher-start: file-watcher-build
	@$(MAKE) --no-print-directory file-watcher-run

up: skills-materialize
	@if [ "$(LAZYMIND_FILE_WATCHER_MODE)" = "container" ]; then \
		$(MAKE) --no-print-directory file-watcher-stop; \
		$(MAKE) --no-print-directory file-watcher-dirs; \
	else \
		$(MAKE) --no-print-directory file-watcher-build; \
	fi
	$(_SUBMODULE_INIT)
	@$(MAKE) --no-print-directory compose-host-permissions
	@$(_COMPOSE) $(_COMPOSE_PROFILES) up $(_COMPOSE_FILE_WATCHER_SCALE) -d \
		$(if $(SERVICES),$(subst $(comma), ,$(SERVICES)),)
	@$(MAKE) --no-print-directory kong-refresh
	@if [ "$(LAZYMIND_FILE_WATCHER_MODE)" != "container" ]; then \
		$(MAKE) --no-print-directory file-watcher-run; \
	else \
		echo "✅ file-watcher container enabled"; \
	fi

down:
	@echo "🛑 Stopping default Cloud/Kong compose stack, if present..."
	@COMPOSE_PROFILES="$(_CLEANUP_COMPOSE_PROFILE_NAMES)" $(_COMPOSE_DEFAULT) $(_COMPOSE_DOWN_ACTION) \
		$(_COMPOSE_DOWN_SERVICES) || true

up-build: skills-materialize
	@if [ "$(LAZYMIND_FILE_WATCHER_MODE)" = "container" ]; then \
		$(MAKE) --no-print-directory file-watcher-stop; \
		$(MAKE) --no-print-directory file-watcher-dirs; \
	else \
		$(MAKE) --no-print-directory file-watcher-build; \
	fi
	$(_SUBMODULE_INIT)
	@$(MAKE) --no-print-directory compose-host-permissions
	@$(_COMPOSE) $(_COMPOSE_PROFILES) up $(_COMPOSE_FILE_WATCHER_SCALE) --build -d \
		$(if $(SERVICES),$(subst $(comma), ,$(SERVICES)),)
	@$(MAKE) --no-print-directory kong-refresh
	@if [ "$(LAZYMIND_FILE_WATCHER_MODE)" != "container" ]; then \
		$(MAKE) --no-print-directory file-watcher-run; \
	else \
		echo "✅ file-watcher container enabled"; \
	fi

# rbac-auth keepalives the auth-service IP. Recreating auth/core/chat reuses
# that IP for another container; Kong then POSTs /auth/authorize there, gets
# 404, and the UI shows 上游服务错误 (2000110 / HTTP 502).
kong-refresh:
	@if $(_COMPOSE) $(_COMPOSE_PROFILES) ps -q kong >/dev/null 2>&1; then \
		$(_COMPOSE) $(_COMPOSE_PROFILES) restart kong; \
		echo "✅ restarted kong (drop stale rbac-auth sockets)"; \
	fi

local-runtime-manager-build:
	@mkdir -p "$(dir $(LOCAL_RUNTIME_MANAGER_BIN))"
	@cd local/local-runtime-manager && $(GO) build -buildvcs=false -o "$(LOCAL_RUNTIME_MANAGER_BIN)" .

PNPM ?= pnpm
.PHONY: workflow-connectors-build
workflow-connectors-build:
	@if command -v "$(PNPM)" >/dev/null 2>&1 && node -e 'const [major,minor] = process.versions.node.split(".").map(Number); process.exit(major > 22 || major === 22 && minor >= 19 ? 0 : 1)' 2>/dev/null; then \
		"$(PNPM)" --dir integrations/codex-workflow install --frozen-lockfile --prefer-offline && \
		"$(PNPM)" --dir integrations/codex-workflow build && \
		"$(PNPM)" --dir integrations/workbuddy-workflow/connector install --frozen-lockfile --prefer-offline && \
		"$(PNPM)" --dir integrations/workbuddy-workflow/connector build && \
		"$(PNPM)" --dir integrations/dsh-workflow install --frozen-lockfile --prefer-offline && \
		"$(PNPM)" --dir integrations/dsh-workflow bundle && \
		"$(PNPM)" --dir integrations/dsh-workflow stage-connectors "$(abspath $(dir $(LAZYMIND_CLI_BIN)))"; \
	else \
		$(_HOST_DOCKER_PREFIX) docker run --rm $(_HOST_DOCKER_USER_FLAG) \
			-e COREPACK_HOME=/tmp/corepack -e npm_config_store_dir=/tmp/pnpm-store \
			-v "$(CURDIR):/src" -w /src "$(DOCKER_MIRROR)node:22.22.2" sh -ec '\
				corepack pnpm@10.0.0 --dir integrations/codex-workflow install --frozen-lockfile --prefer-offline; \
				corepack pnpm@10.0.0 --dir integrations/codex-workflow build; \
				corepack pnpm@10.0.0 --dir integrations/workbuddy-workflow/connector install --frozen-lockfile --prefer-offline; \
				corepack pnpm@10.0.0 --dir integrations/workbuddy-workflow/connector build; \
				corepack pnpm@10.0.0 --dir integrations/dsh-workflow install --frozen-lockfile --prefer-offline; \
				corepack pnpm@10.0.0 --dir integrations/dsh-workflow bundle; \
				corepack pnpm@10.0.0 --dir integrations/dsh-workflow stage-connectors /src/local/build/bin'; \
	fi

lazymind-cli-build: workflow-connectors-build
	@mkdir -p "$(dir $(LAZYMIND_CLI_BIN))"
	@if command -v "$(GO)" >/dev/null 2>&1; then \
		cd local/lazymind-cli && $(_HOST_GO_BUILD) build -buildvcs=false -o "$(LAZYMIND_CLI_BIN)" ./cmd/lazymind; \
	elif [ "$(HOST_GOOS)" != "unsupported" ] && [ "$(HOST_GOARCH)" != "unsupported" ]; then \
		echo "🔨 Building the host Assistant Bridge with Docker ($(HOST_GOOS)/$(HOST_GOARCH))..."; \
		$(_HOST_DOCKER_PREFIX) docker run --rm \
			$(_HOST_DOCKER_USER_FLAG) \
			-e CGO_ENABLED=0 -e GOOS="$(HOST_GOOS)" -e GOARCH="$(HOST_GOARCH)" \
			-e GOCACHE=/tmp/go-cache -e GOMODCACHE=/tmp/go-mod \
			-e GOPROXY="$(GOPROXY)" -e GOSUMDB="$(GOSUMDB)" \
			-v "$(CURDIR):/src" -w /src/local/lazymind-cli \
			"$(DOCKER_MIRROR)golang:1.25.11" \
			go build -buildvcs=false -o "/src/local/build/bin/$(LAZYMIND_CLI_FILENAME)" ./cmd/lazymind; \
	else \
		echo "❌ This host platform is not supported by the Docker Assistant Bridge builder."; \
		exit 1; \
	fi

# The desktop connect action and this development entry point share the installed Connector.
.PHONY: codex-workflow-install
codex-workflow-install: assistant-bridge-start
ifeq ($(LAZYMIND_ASSISTANT_DEPLOYMENT),local)
	@$(_LOCAL_ASSISTANT_COMMAND) connect
else ifeq ($(HOST_IS_WSL),1)
	@sh local/scripts/assistant-bridge-wsl.sh connect
else
	@$(_COMPOSE_ASSISTANT_ENV) "$(LAZYMIND_CLI_BIN)" internal agent codex connect
endif

assistant-bridge-start: lazymind-cli-build
ifeq ($(LAZYMIND_ASSISTANT_DEPLOYMENT),local)
	@$(_LOCAL_ASSISTANT_COMMAND) start
else ifeq ($(HOST_IS_WSL),1)
	@sh local/scripts/assistant-bridge-wsl.sh start
else
	@if [ "$(LAZYMIND_CLI_FILENAME)" = "lazymind.exe" ]; then rm -f "$(LOCAL_BUILD_DIR)/bin/lazymind"; fi
	@$(_COMPOSE_ASSISTANT_ENV) "$(LAZYMIND_CLI_BIN)" assistant start $(_COMPOSE_ASSISTANT_CLIENT_ARGS) >/dev/null
endif
	@echo "✅ Assistant Bridge 已启动，可在设置 → 外部 Agent 集成中启用本机能力"

assistant-bridge-stop:
ifeq ($(LAZYMIND_ASSISTANT_DEPLOYMENT),local)
	@if [ -x "$(LOCAL_RUNTIME_MANAGER_BIN)" ]; then \
		$(_LOCAL_ASSISTANT_COMMAND) stop; \
	else \
		echo "No Local Runtime manager found. Unable to verify Assistant Bridge shutdown." >&2; \
		exit 1; \
	fi
else ifeq ($(HOST_IS_WSL),1)
	@sh local/scripts/assistant-bridge-wsl.sh stop
else
	@if [ -x "$(LAZYMIND_CLI_BIN)" ]; then \
		$(_COMPOSE_ASSISTANT_ENV) "$(LAZYMIND_CLI_BIN)" assistant stop $(_COMPOSE_ASSISTANT_CLIENT_ARGS); \
	else \
		echo "No Assistant Bridge launcher found. Unable to verify shutdown." >&2; \
		exit 1; \
	fi
endif

assistant-bridge-status:
ifeq ($(LAZYMIND_ASSISTANT_DEPLOYMENT),local)
	@$(_LOCAL_ASSISTANT_COMMAND) status
else ifeq ($(HOST_IS_WSL),1)
	@sh local/scripts/assistant-bridge-wsl.sh status
else
	@$(_COMPOSE_ASSISTANT_ENV) "$(LAZYMIND_CLI_BIN)" assistant status $(_COMPOSE_ASSISTANT_CLIENT_ARGS)
endif

desktop-dev:
	@bash desktop/scripts/desktop-dev.sh start

desktop-dev-down:
	@bash desktop/scripts/desktop-dev.sh stop

desktop-darwin-arm64:
	@bash desktop/scripts/build-darwin-arm64.sh

desktop-darwin-arm64-dmg:
	@LAZYMIND_DESKTOP_PACKAGE_KIND=dmg \
		LAZYMIND_DESKTOP_SIGNING_MODE=developer-id \
		bash desktop/scripts/build-darwin-arm64.sh

.PHONY: desktop-darwin-x64 desktop-darwin-x64-dmg desktop-darwin-x64-clean
desktop-darwin-x64:
	@bash desktop/scripts/build-darwin-x64.sh

desktop-darwin-x64-dmg:
	@LAZYMIND_DESKTOP_PACKAGE_KIND=dmg LAZYMIND_DESKTOP_SIGNING_MODE=developer-id bash desktop/scripts/build-darwin-x64.sh

desktop-darwin-x64-clean:
	@rm -rf "$(CURDIR)/desktop/build/darwin-x64" "$(CURDIR)/desktop/dist/mac" "$(CURDIR)/desktop/dist/LazyMind-darwin-x64.zip" "$(CURDIR)/desktop/dist/LazyMind-macos-x64.dmg"

desktop-darwin-arm64-clean:
	@echo "🧹 Removing Darwin arm64 Desktop generated outputs..."
	@for path in \
		"$(CURDIR)/desktop/build/darwin-arm64" \
		"$(CURDIR)/desktop/dist/mac-arm64" \
		"$(CURDIR)/desktop/dist/LazyMind-darwin-arm64.zip" \
		"$(CURDIR)/desktop/dist/LazyMind-macos-arm64.dmg"; do \
		if [ -e "$$path" ]; then \
			chflags -R nouchg "$$path" 2>/dev/null || true; \
			chmod -R u+rwX "$$path" 2>/dev/null || true; \
			rm -rf "$$path"; \
		fi; \
	done

desktop-windows-x64:
	@powershell.exe -NoProfile -ExecutionPolicy Bypass -File "$(DESKTOP_WIN_SCRIPT)" build

desktop-windows-x64-installer:
	@powershell.exe -NoProfile -ExecutionPolicy Bypass -File "$(DESKTOP_WIN_SCRIPT)" installer

desktop-windows-x64-clean:
	@powershell.exe -NoProfile -ExecutionPolicy Bypass -File "$(DESKTOP_WIN_SCRIPT)" clean

desktop-cache-clean:
	@echo "🧹 Removing repo-local Desktop caches, if any..."
	@for path in \
		"$(CURDIR)/desktop/cache"; do \
		if [ -e "$$path" ]; then \
			chflags -R nouchg "$$path" 2>/dev/null || true; \
			chmod -R u+rwX "$$path" 2>/dev/null || true; \
			rm -rf "$$path"; \
		fi; \
	done

ifeq ($(OS),Windows_NT)
desktop-clean:
	@powershell.exe -NoProfile -ExecutionPolicy Bypass -File "$(DESKTOP_WIN_SCRIPT)" clean-all
else
desktop-clean:
	@echo "🧹 Removing Desktop generated outputs..."
	@for path in \
		"$(CURDIR)/desktop/build" \
		"$(CURDIR)/desktop/dist" \
		"$(CURDIR)/desktop/electron/node_modules" \
		"$(CURDIR)/frontend/dist"; do \
		if [ -e "$$path" ]; then \
			chflags -R nouchg "$$path" 2>/dev/null || true; \
			chmod -R u+rwX "$$path" 2>/dev/null || true; \
			rm -rf "$$path"; \
		fi; \
	done
endif

local-pandoc:
ifeq ($(HOST_GOOS)-$(HOST_GOARCH),darwin-arm64)
	@node desktop/scripts/stage-pandoc.mjs "$(LOCAL_BUILD_DIR)" --target darwin-arm64
else
	@:
endif

.PHONY: localup
localup: local-up

local-up-lan: _LOCAL_NETWORK_ARGS := LAZYMIND_LOCAL_NETWORK_PROFILE=lan LAZYMIND_LOCAL_AUTO_LOGIN_ALLOW_LAN=true
local-up local-up-lan: skills-materialize local-pandoc local-runtime-manager-build
	@bridge_mode=stop; \
	if $(MAKE) --no-print-directory lazymind-cli-build; then \
		bridge_mode=start; \
	else \
		echo "Could not build the optional developer Assistant Bridge." >&2; \
	fi; \
	$(LOCAL_PANDOC_ENV) $(_LOCAL_NETWORK_ARGS) LAZYMIND_LOCAL_ASSISTANT_BRIDGE="$$bridge_mode" \
		LAZYMIND_ASSISTANT_WSL="$(HOST_IS_WSL)" "$(LOCAL_RUNTIME_MANAGER_BIN)" up

local-down:
	@if [ -x "$(LOCAL_RUNTIME_MANAGER_BIN)" ]; then \
		LAZYMIND_LOCAL_ASSISTANT_BRIDGE=stop LAZYMIND_ASSISTANT_WSL="$(HOST_IS_WSL)" "$(LOCAL_RUNTIME_MANAGER_BIN)" down; \
	else \
		echo "No Local Runtime manager found. Unable to verify Local Runtime or Assistant Bridge shutdown." >&2; \
		exit 1; \
	fi

local-clean:
	@echo "🧹 Removing repo-local application artifacts: $(LOCAL_BUILD_DIR)"
	@if [ -e "$(LOCAL_BUILD_DIR)" ]; then \
		chflags -R nouchg "$(LOCAL_BUILD_DIR)" 2>/dev/null || true; \
		chmod -R u+rwX "$(LOCAL_BUILD_DIR)" 2>/dev/null || true; \
		rm -rf "$(LOCAL_BUILD_DIR)"; \
	fi

local-reset: local-runtime-manager-build
	@if [ -x "$(LOCAL_RUNTIME_MANAGER_BIN)" ]; then \
		"$(LOCAL_RUNTIME_MANAGER_BIN)" reset --scope all || \
			echo "⚠️  Local Runtime manager reset timed out or failed"; \
	else \
		echo "ℹ️  No Local Runtime manager found; skipping reset"; \
	fi
	@$(MAKE) --no-print-directory local-clean
	@echo "✅ Local runtime reset. Run 'make local-up' to rebuild it."

# Native Windows lifecycle. Keep PowerShell semantics isolated from the POSIX
# local-* recipes so quoting, process control, and executable discovery do not mix.
local-win-doctor:
	@powershell.exe -NoProfile -ExecutionPolicy Bypass -File "$(LOCAL_WIN_SCRIPT)" doctor

local-win-build:
	@powershell.exe -NoProfile -ExecutionPolicy Bypass -File "$(LOCAL_WIN_SCRIPT)" build

local-win-up:
	@powershell.exe -NoProfile -ExecutionPolicy Bypass -File "$(LOCAL_WIN_SCRIPT)" up

local-win-up-lan:
	@powershell.exe -NoProfile -ExecutionPolicy Bypass -File "$(LOCAL_WIN_SCRIPT)" up-lan

local-win-down:
	@powershell.exe -NoProfile -ExecutionPolicy Bypass -File "$(LOCAL_WIN_SCRIPT)" down

local-win-status:
	@powershell.exe -NoProfile -ExecutionPolicy Bypass -File "$(LOCAL_WIN_SCRIPT)" status

local-win-clean:
	@powershell.exe -NoProfile -ExecutionPolicy Bypass -File "$(LOCAL_WIN_SCRIPT)" clean

local-win-reset:
	@powershell.exe -NoProfile -ExecutionPolicy Bypass -File "$(LOCAL_WIN_SCRIPT)" reset

clear:
	@if [ "$(LAZYMIND_FILE_WATCHER_MODE)" != "container" ]; then \
		$(MAKE) --no-print-directory file-watcher-stop; \
	fi
	@echo "🧹 Stopping containers and removing volumes (keeping built images/base cache)..."
	@COMPOSE_PROFILES="$(_CLEANUP_COMPOSE_PROFILE_NAMES)" $(_COMPOSE) down -v 2>/dev/null || true
	@echo "🧹 Clearing Python cache..."
	@find . -type d -name '__pycache__' ! -path '*/\.git/*' -exec rm -rf {} + 2>/dev/null || true
	@find . -type f -name '*.pyc' ! -path '*/\.git/*' -delete 2>/dev/null || true
	@echo "✅ Clear done."

# ---------------------------------------------------------------------------
# reset-kb: wipe knowledge-base data only (Milvus, OpenSearch, uploads, and
#           KB-related PostgreSQL tables).  User accounts, auth tokens, Redis,
#           conversations, and prompts are preserved. Conversation KB selectors
#           are cleared so old chats do not keep pointing at deleted KB ids.
#
# PostgreSQL tables cleared (core DB):
#   datasets, default_datasets, documents, tasks, upload_sessions,
#   uploaded_files, acl_kbs
# PostgreSQL tables cleared (app/lazyllm DB — lazyllm-managed):
#   lazyllm_documents, lazyllm_doc_service_tasks,
#   lazyllm_kb_documents, lazyllm_kb_algorithm
#
# After this, run: make up LAZYMIND_RESET_ALGO_ON_STARTUP=true
# ---------------------------------------------------------------------------
_KB_VOLUMES := milvus-etcd milvus-minio milvus-data opensearch-data rag-uploads
_ALL_VOLUMES := $(_KB_VOLUMES) pgdata redisdata sqlite-data

# SQL run inside the running db container (or via docker run if db is stopped).
# TRUNCATE … CASCADE handles FK dependencies automatically.
define _RESET_KB_SQL_CORE
TRUNCATE TABLE
  public.tasks,
  public.upload_sessions,
  public.uploaded_files,
  public.documents,
  public.acl_kbs,
  public.default_datasets,
  public.datasets
CASCADE;
endef
export _RESET_KB_SQL_CORE

define _RESET_KB_SQL_CONVERSATIONS
UPDATE public.conversations
SET search_config = '{}'
WHERE search_config IS NOT NULL AND search_config::text <> '{}';
endef
export _RESET_KB_SQL_CONVERSATIONS

# Drop all lazyllm-managed tables so SqlManager recreates them with the
# latest schema on next startup.  Must be done via psql BEFORE processor-server
# starts, because processor-server caches ORM metadata at startup and won't
# pick up schema changes if tables are dropped after it has already launched.
define _RESET_KB_SQL_APP
DROP TABLE IF EXISTS
  public.lazyllm_doc_node_group_status,
  public.lazyllm_doc_parse_state,
  public.lazyllm_kb_algorithm,
  public.lazyllm_kb_documents,
  public.lazyllm_knowledge_bases,
  public.lazyllm_doc_path_locks,
  public.lazyllm_documents,
  public.lazyllm_doc_service_tasks,
  public.lazyllm_callback_records,
  public.lazyllm_idempotency_records,
  public.lazyllm_node_group,
  public.lazyllm_algorithm,
  public.lazyllm_waiting_task_queue,
  public.lazyllm_finished_task_queue
CASCADE;
endef
export _RESET_KB_SQL_APP

reset-kb: local-runtime-manager-build
	@echo "🧹 Clearing Local Runtime KB state via local-runtime-manager..."
	@timeout "$(LAZYMIND_LOCAL_DOWN_TIMEOUT)" "$(LOCAL_RUNTIME_MANAGER_BIN)" reset --scope kb || \
		echo "⚠️  Local Runtime manager reset timed out or failed; continuing compose cleanup"
	@echo "⏹  Stopping remaining default Cloud/Kong compose services..."
	@COMPOSE_PROFILES="$(_CLEANUP_COMPOSE_PROFILE_NAMES)" $(_COMPOSE) down 2>/dev/null || true
	@echo "🗑  Removing KB volumes: $(_KB_VOLUMES)..."
	@for vol in $(_KB_VOLUMES); do \
		full="$$(docker volume ls -q | grep -E "(^|_)$${vol}$$" | head -1)"; \
		if [ -n "$$full" ]; then \
			docker volume rm "$$full" && echo "  removed $$full" || echo "  skip $$full (in use?)"; \
		else \
			echo "  skip $$vol (not found)"; \
		fi; \
	done
	@echo "✅ KB data cleared."

# ---------------------------------------------------------------------------
# reset-all: wipe ALL persistent data — equivalent to a clean first-run state.
#            Builds on reset-kb and additionally removes pgdata and redisdata.
# ---------------------------------------------------------------------------
reset-all: reset-kb
	@echo "🗑  Removing all remaining persistent volumes (pgdata, redisdata, caches)..."
	@echo "⏹  Stopping default Cloud/Kong compose stack and removing default volumes..."
	@COMPOSE_PROFILES="$(_CLEANUP_COMPOSE_PROFILE_NAMES)" $(_COMPOSE) down -v 2>/dev/null || true
	@for vol in $(_ALL_VOLUMES); do \
		matches="$$(docker volume ls -q | grep -E "(^|_)$${vol}$$" || true)"; \
		if [ -z "$$matches" ]; then \
			echo "  skip $$vol (not found)"; \
		else \
			for full in $$matches; do \
				docker volume rm "$$full" >/dev/null 2>&1 && echo "  removed $$full" || echo "  skip $$full (in use?)"; \
			done; \
		fi; \
	done
	@echo "🧹 Clearing all Local Runtime persistent state via local-runtime-manager..."
	@timeout "$(LAZYMIND_LOCAL_DOWN_TIMEOUT)" "$(LOCAL_RUNTIME_MANAGER_BIN)" reset --scope all || \
		echo "⚠️  Local Runtime manager full reset timed out or failed; continuing Python cache cleanup"
	@echo "🧹 Clearing Python cache..."
	@find . -type d -name '__pycache__' ! -path '*/\.git/*' -exec rm -rf {} + 2>/dev/null || true
	@find . -type f -name '*.pyc' ! -path '*/\.git/*' -delete 2>/dev/null || true
	@echo "✅ Python cache cleared."
	@echo "✅ Full reset done. All persistent data removed."

# ---------------------------------------------------------------------------
# fresh-start: reset-kb + up with LAZYMIND_RESET_ALGO_ON_STARTUP=true.
#
# This is the standard "wipe everything KB-related and restart clean" flow.
# reset-kb alone is not enough: lazyllm_* table schemas are only rebuilt by
# the algo service on startup when LAZYMIND_RESET_ALGO_ON_STARTUP=true.
# ---------------------------------------------------------------------------
fresh-start: reset-kb
	@echo "🚀 Rebuilding images and starting services with LAZYMIND_RESET_ALGO_ON_STARTUP=true..."
	@$(MAKE) --no-print-directory up-build LAZYMIND_RESET_ALGO_ON_STARTUP=true
