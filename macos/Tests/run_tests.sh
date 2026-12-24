#!/bin/bash
# 纯 CLT 无 Xcode 的 Swift 逻辑测试入口：swiftc 编译 Sources/Core/*.swift + Tests/SmokeTests.swift 并运行。
set -euo pipefail
cd "$(dirname "$0")/.."

ARCH="$(uname -m)"
TARGET="${ARCH}-apple-macosx14.2"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

# 纯 CLT 铁律：任何 SwiftUI View 都不允许用 @State / @Observable（本机无 Xcode，缺 SwiftUIMacros）。
if grep -rnE '@State|@Observable|@[[:alnum:]_]+\.(State|Observable)([^[:alnum:]_]|$)' Sources; then
  echo "[错误] 源码中出现被禁用的 @State 或 @Observable（本机 CLT 缺失 SwiftUIMacros）" >&2
  exit 1
elif [ "$?" -ne 1 ]; then
  echo "[错误] 无法扫描 Swift 源码" >&2
  exit 1
fi

swiftc -O -parse-as-library -swift-version 5 -target "$TARGET" \
  Sources/Core/*.swift \
  Tests/SmokeTests.swift \
  -o "$TMP/smoke_tests"

"$TMP/smoke_tests"
