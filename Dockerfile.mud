# 1. Build Stage
FROM golang:1.26-alpine AS builder

WORKDIR /app

# 安裝編譯所需的工具
RUN apk add --no-cache make git

# 複製依賴文件（mudos/ 為 Go module 根目錄）
COPY mudos/go.mod mudos/go.sum ./mudos/
RUN cd mudos && go mod download

# 複製源碼
COPY . .

# 編譯多世界 Gateway (bin/mud)
RUN make mud
# 平台帳號管理工具（建立管理者帳號用，見 docs/platform-accounts.md）
RUN cd mudos && CGO_ENABLED=0 go build -o ../bin/platformctl ./cmd/platformctl

# 映像包含 mudlib/worlds/ 下的所有世界；範本（_ 開頭）與 worldctl 的暫存、備份除外
RUN rm -rf mudlib/worlds/_* mudlib/worlds/.[!.]*

# 2. Final Stage (符合 k8s mud.yaml: non-root 10001、readOnlyRootFilesystem、port 7860)
FROM alpine:latest

WORKDIR /app

# 安裝運行時必要的套件。git 供併入玩家世界使用（-world-uploads 非 off 時必須有）
RUN apk add --no-cache libc6-compat ca-certificates git

# 複製執行檔、統一 Web 前端與唯讀 mudlib（與 data/ 平行分離）
COPY --from=builder /app/bin/mud /app/bin/mud
COPY --from=builder /app/bin/platformctl /app/bin/platformctl
COPY --from=builder /app/scripts/docker-entrypoint.sh /app/bin/docker-entrypoint.sh
COPY --from=builder /app/web /app/web
COPY --from=builder /app/mudlib/worlds /app/mudlib/worlds
COPY --from=builder /app/mudlib/common /app/mudlib/common

ARG MUD_COMMIT=dev

# 注入目前 commit hash 到 web UI；各世界資料目錄由 Gateway 啟動時建立於 /app/data/<world_id>
RUN if [ -f /app/web/index.html ]; then \
      sed -i \
        -e "s|<title>MudHub Multi-World Platform</title>|<title>MudHub (${MUD_COMMIT})</title>|" \
        -e "s|\(<span id=\"build-version\"[^>]*>\)[^<]*</span>|\1${MUD_COMMIT}</span>|" \
        /app/web/index.html; \
    fi && \
    mkdir -p /app/data && \
    chown -R 10001:10001 /app && chmod -R a+rX /app && chmod +x /app/bin/mud /app/bin/docker-entrypoint.sh

USER 10001:10001

VOLUME ["/app/data"]

# mud.yaml service / readinessProbe / livenessProbe 使用 7860 連接埠
EXPOSE 7860

# -data 是資料根目錄，Gateway 會自行加上 /<world_id>。
# 跨服通訊預設關閉。要提供或加入 Hub，在 CMD 加上 "-federation-hub" 或 "-federation-url"
# （見 docs/federation.md）。節點金鑰存於 /app/data/node.key，請備份。
# 入口程式先用環境變數 MUD_ADMIN_PASSWORD 建立管理者帳號 wade（已存在則略過），
# 再附上 -admins wade 啟動 Gateway。
ENTRYPOINT ["/app/bin/docker-entrypoint.sh"]
CMD ["./bin/mud", "-worlds", "mudlib/worlds", "-common", "mudlib/common", "-data", "/app/data", "-static", "web", "-port", "7860"]
