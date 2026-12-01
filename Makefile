#backend
DATE   := $(shell date +%Y%m%d)
USER := $(shell whoami)

COMMIT := $(shell git rev-parse --short=8 HEAD)
VERSION := $(COMMIT)-$(DATE)

TOP=$(shell pwd)
OUT=$(TOP)/bin

# 🚀 智慧路徑偵測：優先使用系統環境，找不到才用預設值
DETECTED_GOROOT := $(shell go env GOROOT 2>/dev/null)
GOROOT ?= $(DETECTED_GOROOT)
ifeq ($(GOROOT),)
    GOROOT := /usr/local/go-1.26.2
endif

# 🚀 根據 GOROOT 是否存在來決定 Go 執行檔路徑
GO_EXE := $(shell if [ -f $(GOROOT)/bin/go ]; then echo $(GOROOT)/bin/go; else echo go; fi)

# 環境變數配置 (移除強制 GOROOT 以相容 CI)
GO_FLAGS := -ldflags="-s -w"
# 沒有套件使用 cgo：產生靜態執行檔，Windows 版可直接交叉編譯
COMMON_ENV := CGO_ENABLED=0
ENVW := $(COMMON_ENV) GOOS=windows GOARCH=amd64

# 核心測試使用的埠號（避開 run-mud 的 8080）
TEST_PORT ?= 28765

# 發行包內容：執行檔不內嵌資源，需附上網頁與世界。範本世界不打包
DIST_DIR ?= $(TOP)/dist
DIST_VERSION ?= $(COMMIT)
DIST_CMDS := mud mudhub platformctl worldctl
DIST_CONTENT := web mudlib/common mudlib/worlds LICENSE README.md README.zh-TW.md

K8S_DOCKER_IMAGE ?= wadefs/mud-hub:latest
K8S_DOCKERFILE ?= Dockerfile.mud
K8S_DIR ?= $(HOME)/src/Simba/k8s
K8S_MANIFEST ?= tenants/wade/mud.yaml

.PHONY: all clean clean-txt test test-go test-driver test-worlds test-fs fsmud fsmud.exe mud mud.exe mudhub mudhub.exe platformctl platformctl.exe worldctl worldctl.exe dist run-mud dev-admin run-fs push push-github k8s-build k8s-push k8s log

all: mud mud.exe mudhub mudhub.exe fsmud fsmud.exe

# 🚀 推送到 GitHub (乾淨的原始碼)
push-github:
	@echo "📤 Pushing to origin (GitHub)..."
	@git push origin main

# 🚀 建置、推送 K8s (多世界 Gateway) Docker image 並發 PR 更新 mud.yaml
k8s-build:
	@echo "🐳 Building K8s Docker image $(K8S_DOCKER_IMAGE) using $(K8S_DOCKERFILE) (commit $(COMMIT))..."
	@docker build --build-arg MUD_COMMIT=$(COMMIT) -f $(K8S_DOCKERFILE) -t $(K8S_DOCKER_IMAGE) .

k8s-push: k8s-build
	@echo "📤 Pushing $(K8S_DOCKER_IMAGE) to Docker Hub..."
	@docker push $(K8S_DOCKER_IMAGE)

k8s: k8s-push
	@K8S_DOCKER_IMAGE="$(K8S_DOCKER_IMAGE)" \
	 K8S_DIR="$(K8S_DIR)" \
	 K8S_MANIFEST="$(K8S_MANIFEST)" \
	 MUD_COMMIT="$(COMMIT)" \
	 bash scripts/k8s-pr.sh

clean-txt:
	@ rm -f *txt *log

push: clean-txt push-github

$(OUT):
	@mkdir -p $(OUT)

# 編譯 Linux 版本 (Go 專案位於 mudos/)
fsmud: $(OUT)
	@echo "🔨 Building $@ (Linux Standard)..."
	@cd mudos && $(GO_EXE) mod tidy && $(COMMON_ENV) $(GO_EXE) build $(GO_FLAGS) -o $(OUT)/$@ ./cmd/fsmud
	@ls -l $(OUT)/$@

mudhub: $(OUT)
	@echo "🔨 Building $@ (Linux Pure)..."
	@cd mudos && $(GO_EXE) mod tidy && $(COMMON_ENV) $(GO_EXE) build $(GO_FLAGS) -o $(OUT)/$@ ./cmd/fsmud
	@ls -l $(OUT)/$@

mud: $(OUT)
	@echo "🔨 Building $@ (Linux Multi-World Gateway)..."
	@cd mudos && $(GO_EXE) mod tidy && $(COMMON_ENV) $(GO_EXE) build $(GO_FLAGS) -o $(OUT)/$@ ./cmd/mud
	@ls -l $(OUT)/$@

# 編譯 Windows 版本 (.exe)
fsmud.exe: $(OUT)
	@echo "🔨 Building $@ (Windows Standard)..."
	@cd mudos && $(GO_EXE) mod tidy && $(ENVW) $(GO_EXE) build $(GO_FLAGS) -o $(OUT)/$@ ./cmd/fsmud
	@ls -l $(OUT)/$@

mudhub.exe: $(OUT)
	@echo "🔨 Building $@ (Windows Pure)..."
	@cd mudos && $(GO_EXE) mod tidy && $(ENVW) $(GO_EXE) build $(GO_FLAGS) -o $(OUT)/$@ ./cmd/fsmud
	@ls -l $(OUT)/$@

mud.exe: $(OUT)
	@echo "🔨 Building $@ (Windows Multi-World Gateway)..."
	@cd mudos && $(GO_EXE) mod tidy && $(ENVW) $(GO_EXE) build $(GO_FLAGS) -o $(OUT)/$@ ./cmd/mud
	@ls -l $(OUT)/$@

# 管理工具
platformctl worldctl: $(OUT)
	@echo "🔨 Building $@ (Linux)..."
	@cd mudos && $(COMMON_ENV) $(GO_EXE) build $(GO_FLAGS) -o $(OUT)/$@ ./cmd/$@
	@ls -l $(OUT)/$@

platformctl.exe worldctl.exe: $(OUT)
	@echo "🔨 Building $@ (Windows)..."
	@cd mudos && $(ENVW) $(GO_EXE) build $(GO_FLAGS) -o $(OUT)/$@ ./cmd/$(basename $@)
	@ls -l $(OUT)/$@

# 打包 Linux (.tar.gz) 與 Windows (.zip) 發行檔；網頁與世界內容取自 HEAD
dist: $(DIST_CMDS) $(addsuffix .exe,$(DIST_CMDS))
	@rm -rf $(DIST_DIR)
	@set -e; for os in linux windows; do \
	  name=mudhub-$$os-$(DIST_VERSION); stage=$(DIST_DIR)/$$name; \
	  mkdir -p $$stage/bin; \
	  git archive -o $(DIST_DIR)/content.tar HEAD -- $(DIST_CONTENT) ':(exclude,glob)mudlib/worlds/_*/**'; \
	  tar -xf $(DIST_DIR)/content.tar -C $$stage; rm $(DIST_DIR)/content.tar; \
	  ext=; if [ $$os = windows ]; then ext=.exe; fi; \
	  for c in $(DIST_CMDS); do cp $(OUT)/$$c$$ext $$stage/bin/; done; \
	  if [ $$os = windows ]; then (cd $(DIST_DIR) && zip -qr $$name.zip $$name); \
	  else tar -czf $(DIST_DIR)/$$name.tar.gz -C $(DIST_DIR) $$name; fi; \
	  rm -rf $$stage; \
	done
	@ls -l $(DIST_DIR)

# 執行測試
test-go:
	@echo "🧪 Running MudOS Go unit & gateway tests..."
	@cd mudos && $(GO_EXE) test -race ./...

test-driver: mudhub
	@echo "🧪 Running MudHub Core Tests on driver in isolation..."
	@MUD_TEST_MODE=1 $(OUT)/mudhub -platform-auth=false -mudlib testlib -master master.c --hub none --port $(TEST_PORT) > test-driver.txt 2>&1; \
	 rc=$$?; cat test-driver.txt; exit $$rc

test: test-driver

# 各世界的靜態檢查與 LPC 測試（自動找出 mudlib/worlds/ 下的世界）
test-worlds: mudhub
	@TEST_PORT=$(TEST_PORT) bash scripts/test-worlds.sh

# 正常執行伺服器
run-mud: log
	@ [ ! -f bin/mud ] && make mud || true
	@echo "🌐 Starting MudHub Multi-World Gateway..."
	@ ./bin/mud -worlds mudlib/worlds -common mudlib/common -data data -admins wade --hub none 2>&1 | tee log/run-mud.txt

# 建立本機的管理者帳號 wade（run-mud 以 -admins wade 啟動，登入後是 god）
# 密碼從終端機輸入，不會留在 shell 記錄；帳號已存在時會報錯，不影響既有帳號。
dev-admin: platformctl
	@ read -r -s -p "wade 的密碼（10 到 72 字元）：" pw; echo; \
	  printf '%s\n' "$$pw" | ./bin/platformctl -accounts data/platform/accounts.json create wade

# 正常執行 Legacy FS 伺服器
run-fs: log
	@ [ ! -f bin/mudhub ] && make mudhub || true
	@echo "🚀 Starting Legacy FS MudHub Server..."
	@ ./bin/mudhub -platform-auth=false -mudlib mudlib/worlds/fantasy-space -master /adm/obj/master.c -legacy 2>&1 | tee log/run-fs.txt

# 執行 Legacy FS 登入測試
test-fs: mudhub log
	@echo "🧪 Running Connection & Login Test on Legacy FS..."
	@cd mudos && $(GO_EXE) run ./cmd/test-fs/main.go -port $(TEST_PORT) > ../log/test-fs.txt 2>&1; \
	 rc=$$?; cat ../log/test-fs.txt; exit $$rc

log:
	@mkdir -p log

clean:
	@rm -rf *.log *txt $(OUT)/* $(DIST_DIR)
