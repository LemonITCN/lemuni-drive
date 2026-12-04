#!/usr/bin/env bash
# 本地与 CI 共用的无头版构建脚本。
#
#   scripts/build.sh [选项] [系统/架构 ...]
#
# 选项：
#   --version V      版本号（默认取 git describe，去掉开头的 v；没有标签时为 0.0.0-dev）
#   --skip-web       不重新构建前端（直接用 lemuni-drive-core/internal/web/dist 里已有的产物）
#   --package        同时打发布包（tar.gz / Windows zip）并生成 SHA256SUMS，输出到 dist/
#   --package-only   不编译，只把 dist/build/<系统>-<架构>/ 里已有的程序打包（CI 先在 macOS 上签名再打包时用）
#   --out DIR        输出目录（默认仓库根目录 dist/）
#
# 不带系统/架构时只编本机平台。例：
#   scripts/build.sh                                   # 本机调试版 dist/lemuni-drive
#   scripts/build.sh --package linux/amd64 windows/arm64
#   scripts/build.sh --package all                     # 全部官方平台（与 selfupdate.Supported 一致）
#
# Linux / FreeBSD / Windows / macOS 一律 CGO_ENABLED=0 静态编译。签名不在这里做：
# release.yml 用 releasesign 对 SHA256SUMS 签名（私钥只在 GitHub Secrets）。
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
CORE="$ROOT/lemuni-drive-core"
WEB="$ROOT/lemuni-drive-web"
OUT="$ROOT/dist"
VERSION=""
SKIP_WEB=0
PACKAGE=0
COMPILE=1
TARGETS=()

ALL_TARGETS=(linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64 freebsd/amd64 freebsd/arm64)

while [ $# -gt 0 ]; do
  case "$1" in
    --version) VERSION="$2"; shift 2 ;;
    --skip-web) SKIP_WEB=1; shift ;;
    --package) PACKAGE=1; shift ;;
    --package-only) PACKAGE=1; COMPILE=0; SKIP_WEB=1; shift ;;
    --out) OUT="$2"; shift 2 ;;
    -h|--help) sed -n '2,20p' "$0"; exit 0 ;;
    all) TARGETS+=("${ALL_TARGETS[@]}"); shift ;;
    */*) TARGETS+=("$1"); shift ;;
    *) echo "不认识的参数：$1" >&2; exit 2 ;;
  esac
done

if [ -z "$VERSION" ]; then
  VERSION="$(git -C "$ROOT" describe --tags --match 'v*' --always --dirty 2>/dev/null || true)"
  case "$VERSION" in
    v[0-9]*) VERSION="${VERSION#v}" ;;
    *) VERSION="0.0.0-dev" ;;
  esac
fi
VERSION="${VERSION#v}"
COMMIT="$(git -C "$ROOT" rev-parse --short=12 HEAD 2>/dev/null || echo unknown)"
DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)"

if [ ${#TARGETS[@]} -eq 0 ]; then
  TARGETS=("$(cd "$CORE" && go env GOOS)/$(cd "$CORE" && go env GOARCH)")
fi

if [ "$SKIP_WEB" -eq 0 ]; then
  echo "构建前端 ..."
  (cd "$WEB" && { [ -d node_modules ] || npm ci; } && npm run build:embed)
fi
if [ "$COMPILE" -eq 1 ] && [ ! -f "$CORE/internal/web/dist/index.html" ]; then
  echo "警告：internal/web/dist 里没有前端产物，程序将只提供占位页" >&2
fi

mkdir -p "$OUT"
PKG="github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version"
LDFLAGS="-s -w -X ${PKG}.Version=${VERSION} -X ${PKG}.Commit=${COMMIT} -X ${PKG}.Date=${DATE}"

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$@"; else shasum -a 256 "$@"; fi
}

PACKAGES=()
for t in "${TARGETS[@]}"; do
  goos="${t%/*}"; goarch="${t#*/}"
  exe="lemuni-drive"; [ "$goos" = windows ] && exe="lemuni-drive.exe"
  if [ "$PACKAGE" -eq 0 ] && [ ${#TARGETS[@]} -eq 1 ]; then
    bin="$OUT/$exe"
  else
    bin="$OUT/build/$goos-$goarch/$exe"
  fi
  mkdir -p "$(dirname "$bin")"
  if [ "$COMPILE" -eq 1 ]; then
    echo "编译 $goos/$goarch -> ${bin#"$ROOT"/}"
    (cd "$CORE" && CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" go build -trimpath -ldflags "$LDFLAGS" -o "$bin" ./cmd/lemuni-drive)
  elif [ ! -f "$bin" ]; then
    echo "缺少 ${bin#"$ROOT"/}（--package-only 需要先编译）" >&2
    exit 1
  fi

  if [ "$PACKAGE" -eq 1 ]; then
    name="lemuni-drive-${VERSION}-${goos}-${goarch}"
    stage="$OUT/build/stage/$name"
    rm -rf "$stage"; mkdir -p "$stage"
    cp "$bin" "$stage/"
    chmod +x "$stage/$exe"
    cp "$ROOT/LICENSE" "$ROOT/README.md" "$stage/"
    if [ "$goos" = windows ]; then
      (cd "$OUT/build/stage" && rm -f "$OUT/$name.zip" && zip -qr "$OUT/$name.zip" "$name")
      PACKAGES+=("$name.zip")
    else
      COPYFILE_DISABLE=1 tar -C "$OUT/build/stage" -czf "$OUT/$name.tar.gz" "$name"
      PACKAGES+=("$name.tar.gz")
    fi
  fi
done

if [ "$PACKAGE" -eq 1 ]; then
  (cd "$OUT" && sha256 "${PACKAGES[@]}" | LC_ALL=C sort -k2 > SHA256SUMS)
  rm -rf "$OUT/build/stage"
  echo "发布包与 SHA256SUMS 已写到 ${OUT}/"
fi
