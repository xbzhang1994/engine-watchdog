#!/bin/bash
# 交叉编译 linux/amd64 与 linux/arm64,每个架构输出一个可直接部署的文件夹。
set -e

VERSION=${1:-v1.0.0}
OUTPUT_DIR="dist"
BIN="engine-watchdog"

echo "构建 ${BIN} ${VERSION}"

rm -rf ${OUTPUT_DIR}
mkdir -p ${OUTPUT_DIR}

for ARCH in amd64 arm64; do
  DIR="${OUTPUT_DIR}/${BIN}-linux-${ARCH}"
  mkdir -p "${DIR}"

  echo "构建 linux/${ARCH}..."
  CGO_ENABLED=0 GOOS=linux GOARCH=${ARCH} go build \
    -trimpath -ldflags="-s -w -X main.version=${VERSION}" \
    -o "${DIR}/${BIN}" \
    ./cmd/engine-watchdog

  # 直接可用的配置(不需要再复制改名)
  cp configs/config.json               "${DIR}/"
  cp configs/settings.json             "${DIR}/"
  cp configs/engine-watchdog.service   "${DIR}/"
  cp configs/engine-watchdog.sh        "${DIR}/"
  cp configs/部署说明.txt               "${DIR}/"
  cp README.md                         "${DIR}/"

  chmod +x "${DIR}/${BIN}" "${DIR}/engine-watchdog.sh"
done

echo ""
echo "构建完成,产物目录:"
ls -1 ${OUTPUT_DIR}
echo ""
ls -lh ${OUTPUT_DIR}/*/${BIN}
