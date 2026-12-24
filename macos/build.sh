#!/bin/bash
# 构建、签名、安装 AgentBoard.app（阶段 A：Go app-api Helper + 纯 CLT 原生顶栏 App MVP）。
# 在项目根目录运行：bash macos/build.sh [--install-cli]
set -euo pipefail
cd "$(dirname "$0")/.."

ROOT="$(pwd)"
MACOS="$ROOT/macos"
BUILD="$MACOS/build"
APP_NAME="AgentBoard"
BUNDLE_ID="local.agentboard.app"
STAGING="$BUILD/${APP_NAME}.app"
ICON_SRC="$MACOS/Assets/AppIcon.png"
ICON_GEN="$MACOS/Assets/gen_icon.swift"
DEST="$HOME/Applications/${APP_NAME}.app"
INSTALL_CLI=0
for arg in "$@"; do
  case "$arg" in
    --install-cli) INSTALL_CLI=1 ;;
    *) echo "[错误] 未知参数：$arg（支持 --install-cli）" >&2; exit 2 ;;
  esac
done

ARCH="$(uname -m)"
TARGET="${ARCH}-apple-macosx14.2"

# 1. 工具链预检
if ! command -v swiftc >/dev/null 2>&1; then
  echo "[错误] 找不到 swiftc。请安装 Command Line Tools（DEVELOPER_DIR=/Library/Developer/CommandLineTools）。" >&2
  exit 1
fi
if ! command -v go >/dev/null 2>&1 && [ -x /opt/homebrew/bin/go ]; then
  export PATH="/opt/homebrew/bin:$PATH"
fi
if ! command -v go >/dev/null 2>&1; then
  echo "[错误] 找不到 go（需要 Go 1.24+）。" >&2
  exit 1
fi
mkdir -p "$BUILD"

# 2. 图标：仓库里没有 AppIcon.png 时用 gen_icon.swift 生成
if [ ! -f "$ICON_SRC" ]; then
  echo "[构建] 生成 AppIcon.png"
  swiftc -O "$ICON_GEN" -o "$BUILD/gen_icon"
  "$BUILD/gen_icon" "$ICON_SRC"
fi

# 3. 双构建产物：Helper（-tags appapi）+ 可选公共 CLI（默认无 tag）
echo "[构建] Go Helper（-tags appapi）"
go build -tags appapi -o "$BUILD/agentboard-helper" ./cmd/agentboard
if [ "$INSTALL_CLI" -eq 1 ] || [ -e "$HOME/.local/bin/agentboard" ]; then
  echo "[构建] 公共 CLI/MCP（默认构建，不含 app-api）"
  mkdir -p "$HOME/.local/bin"
  # 显式清空环境 GOFLAGS 传入的构建标签，防止把 Helper 的接口装进公共 CLI。
  go build -tags='' -o "$HOME/.local/bin/.agentboard.tmp.$$" ./cmd/agentboard
  chmod 755 "$HOME/.local/bin/.agentboard.tmp.$$"
  mv -f "$HOME/.local/bin/.agentboard.tmp.$$" "$HOME/.local/bin/agentboard"
fi

# 4. Swift 编译（无 Xcode 纯 CLT，-parse-as-library）
echo "[构建] Swift App（${TARGET}）"
swiftc -O -parse-as-library -swift-version 5 -target "$TARGET" \
  -framework AppKit -framework SwiftUI -framework CoreServices \
  -framework QuickLookUI -framework ServiceManagement \
  "$MACOS"/Sources/Core/*.swift "$MACOS"/Sources/UI/*.swift \
  -o "$BUILD/AgentBoard"

# 5. 拼 .app 与图标
rm -rf "$STAGING"
mkdir -p "$STAGING/Contents/MacOS" "$STAGING/Contents/Helpers" "$STAGING/Contents/Resources"
cp "$BUILD/AgentBoard" "$STAGING/Contents/MacOS/AgentBoard"
cp "$BUILD/agentboard-helper" "$STAGING/Contents/Helpers/agentboard"
chmod 755 "$STAGING/Contents/MacOS/AgentBoard" "$STAGING/Contents/Helpers/agentboard"
cp "$MACOS/Info.plist" "$STAGING/Contents/Info.plist"
plutil -lint "$STAGING/Contents/Info.plist"

ICONSET="$BUILD/AppIcon.iconset"
rm -rf "$ICONSET"
mkdir -p "$ICONSET"
for spec in "16:16" "16:32" "32:32" "32:64" "128:128" "128:256" "256:256" "256:512" "512:512" "512:1024"; do
  base="${spec%%:*}"
  px="${spec##*:}"
  name="icon_${base}x${base}.png"
  [ "$px" -ne "$base" ] && name="icon_${base}x${base}@2x.png"
  sips -z "$px" "$px" "$ICON_SRC" --out "$ICONSET/$name" >/dev/null
done
iconutil -c icns "$ICONSET" -o "$STAGING/Contents/Resources/AppIcon.icns"

# 6. 签名（由内向外；新版 macOS 证书用 SHA-1；设置 AGENTBOARD_SIGN_IDENTITY 时绝不悄悄降级）
SIGN_IDENTITY="${AGENTBOARD_SIGN_IDENTITY:-}"
if [ -n "$SIGN_IDENTITY" ]; then
  if ! security find-certificate -c "$SIGN_IDENTITY" >/dev/null 2>&1; then
    echo "[错误] 登录钥匙串里没有签名证书「${SIGN_IDENTITY}」。" >&2
    echo "修复：在「钥匙串访问」创建代码签名证书并设为「始终信任」，或取消 AGENTBOARD_SIGN_IDENTITY 使用 ad-hoc 签名。" >&2
    exit 1
  fi
  SIGN_TARGET="$(security find-certificate -c "$SIGN_IDENTITY" -Z | awk '/^SHA-1 hash:/{print $3; exit}')"
  if [ -z "$SIGN_TARGET" ]; then
    echo "[错误] 无法读取证书「${SIGN_IDENTITY}」的 SHA-1。" >&2
    exit 1
  fi
else
  SIGN_TARGET="-"
fi
sign_target() {
  if ! codesign --force --sign "$SIGN_TARGET" "$@"; then
    if [ -n "$SIGN_IDENTITY" ]; then
      echo "[错误] 签名失败；若报 CSSMERR_TP_NOT_TRUSTED，请在钥匙串访问把证书「${SIGN_IDENTITY}」设为始终信任后重试。" >&2
    fi
    exit 1
  fi
}
echo "[签名] 由内向外（${SIGN_IDENTITY:-ad-hoc}）"
sign_target --identifier "local.agentboard.helper" "$STAGING/Contents/Helpers/agentboard"
sign_target --identifier "$BUNDLE_ID" "$STAGING"
codesign --verify --strict "$STAGING/Contents/Helpers/agentboard"
codesign --verify --strict "$STAGING"
echo "[验签] 逐层严格验签通过"

# 7. 优雅替换运行中的旧 App（按安装路径精准匹配，不误杀测试实例）；临时副本原子切换；删 staging 防双图标
if pgrep -f "$DEST/Contents/MacOS/$APP_NAME" >/dev/null 2>&1; then
  echo "[安装] 检测到已安装的 $DEST 正在运行，发送退出信号并等待…"
  pkill -TERM -f "$DEST/Contents/MacOS/$APP_NAME" 2>/dev/null || true
  for _ in $(seq 1 10); do
    sleep 0.3
    pgrep -f "$DEST/Contents/MacOS/$APP_NAME" >/dev/null 2>&1 || break
  done
  if pgrep -f "$DEST/Contents/MacOS/$APP_NAME" >/dev/null 2>&1; then
    echo "[错误] $DEST 仍在运行，请手动退出后重试（不热覆盖运行中的 App）。" >&2
    exit 1
  fi
fi
mkdir -p "$HOME/Applications"
TMP_DEST="${DEST}.new.$$"
OLD_DEST="${DEST}.old.$$"
rm -rf "$TMP_DEST" "$OLD_DEST"
ditto "$STAGING" "$TMP_DEST"
if [ -e "$DEST" ]; then
  mv "$DEST" "$OLD_DEST"
fi
if mv "$TMP_DEST" "$DEST"; then
  rm -rf "$OLD_DEST"
else
  [ -e "$OLD_DEST" ] && mv "$OLD_DEST" "$DEST"
  echo "[错误] 安装切换失败，已保留原安装。" >&2
  exit 1
fi
rm -rf "$STAGING"
echo "[ok] 已安装到 $DEST"

# 8. SwiftBar 只读冲突提示（遵循 XDG_CONFIG_HOME，读取实际插件名，绝不改用户配置）
CONFIG="${XDG_CONFIG_HOME:-$HOME/.config}/agentboard/config.toml"
PLUGIN_NAME=""
if [ -f "$CONFIG" ]; then
  PLUGIN_NAME="$(sed -nE 's/^[[:space:]]*swiftbar_plugin[[:space:]]*=[[:space:]]*"([^"]+)".*/\1/p' "$CONFIG" | head -n 1)"
fi
if [ -n "$PLUGIN_NAME" ] || pgrep -x SwiftBar >/dev/null 2>&1; then
  echo "[提示] 检测到旧的 SwiftBar 顶栏（swiftbar_plugin=${PLUGIN_NAME:-未设} 或 SwiftBar 进程）。为避免双角标，可平滑下线："
  echo "       1) 注释掉 $CONFIG 里的 swiftbar_plugin 这一行"
  if [ -n "$PLUGIN_NAME" ]; then
    echo "       2) 运行：open -g \"swiftbar://disableplugin?name=${PLUGIN_NAME}\" 停用旧插件"
  else
    echo "       2) 在 SwiftBar 设置里停用 agentboard 插件"
  fi
fi
