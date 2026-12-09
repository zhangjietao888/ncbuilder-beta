#!/usr/bin/env bash
# 交叉编译实验工具（在装好 Go 1.25 的 Linux/Termux-proot 环境里执行）
set -e
cd "$(dirname "$0")/../.."   # 进入 nc 仓库根目录（需先把本仓库 code/patches 合入）
export GOPROXY=https://goproxy.cn,direct GOTOOLCHAIN=auto GOFLAGS=-mod=mod

# 1) 主机版：抓包器（Android 版用）
CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -o /tmp/sniffer_arm64 ./tools/sniffer_android.go
# 2) Android 版实验命令
CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -o /tmp/nc_arm64      ./cmd/a
CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -o /tmp/mockserver_arm64 ./cmd/mockserver
CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -o /tmp/replay2_arm64 ./cmd/replay2
CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -o /tmp/proxy2_arm64  ./cmd/proxy2
# 3) 主机版（在 proot 里直接跑）
CGO_ENABLED=0 go build -o /tmp/nc ./cmd/a
CGO_ENABLED=0 go build -o /tmp/mockserver ./cmd/mockserver
CGO_ENABLED=0 go build -o /tmp/replay2 ./cmd/replay2
CGO_ENABLED=0 go build -o /tmp/proxy2 ./cmd/proxy2
echo "built: /tmp/{nc,mockserver,replay2,proxy2} and *_arm64"
