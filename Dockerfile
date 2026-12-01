# 1. Build Stage
FROM golang:1.26-alpine AS builder

WORKDIR /app

# 安裝編譯所需的工具
RUN apk add --no-cache make git

# 複製依賴文件
COPY mudos/go.mod mudos/go.sum ./mudos/
RUN cd mudos && go mod download

# 複製源碼
COPY . .

# 編譯 Linux 純淨版驅動 (bin/mudhub)
RUN make mudhub

# 2. Final Stage
FROM alpine:latest

WORKDIR /app

# 安裝運行時必要的套件
RUN apk add --no-cache libc6-compat ca-certificates

# 從 Build Stage 複製編譯好的執行檔 bin/mudhub 與舊版世界 fs
COPY --from=builder /app/bin/mudhub /app/bin/mudhub
COPY --from=builder /app/mudlib/worlds/fantasy-space /app/fs

# 舊版世界不支援平台帳號，自帶的網頁也沒有平台登入畫面，因此關閉平台認證
# 建立啟動腳本：啟動 fs (port 4000)
RUN printf '#!/bin/sh\n\
echo "🚀 Starting Legacy FS on port 4000..."\n\
./bin/mudhub -platform-auth=false -mudlib fs -master /adm/obj/master.c -legacy --port 4000 &\n\
wait -n\n\
exit $?\n' > /app/start.sh && chmod +x /app/start.sh

# 開放 4000 (fs) 連接埠
EXPOSE 4000

# 啟動服務
CMD ["/app/start.sh"]

