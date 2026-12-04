#!/usr/bin/env bash
# 手机端绑定层构建脚本的公共部分（被 build-mobile-android.sh / build-mobile-ios.sh / build-mobile-harmony.sh source）。
# 产物放在 dist/mobile/（不进 git）。版本号规则同 scripts/build.sh。
#
# 注意：macOS 自带 bash 3.2 会把紧跟在 $变量 后面的中文字节当成变量名的一部分，变量后接中文一律写 ${V}。

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CORE="$ROOT/lemuni-drive-core"
MOBILE="$CORE/mobile"
OUT="${LMD_MOBILE_OUT:-$ROOT/dist/mobile}"
HEAVY="$ROOT/scripts/heavy.sh"
export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
export GOFLAGS="${GOFLAGS:--mod=readonly}"

mobile_version() {
  local v="${LMD_VERSION:-}"
  if [ -z "$v" ]; then
    v="$(git -C "$ROOT" describe --tags --match 'v*' --always --dirty 2>/dev/null || true)"
    case "$v" in
      v[0-9]*) v="${v#v}" ;;
      *) v="0.0.0-dev" ;;
    esac
  fi
  echo "${v#v}"
}

VERSION="$(mobile_version)"
COMMIT="$(git -C "$ROOT" rev-parse --short=12 HEAD 2>/dev/null || echo unknown)"
DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
VPKG="github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version"
LDFLAGS="-s -w -X ${VPKG}.Version=${VERSION} -X ${VPKG}.Commit=${COMMIT} -X ${VPKG}.Date=${DATE}"

log() { echo "==> $*"; }
die() { echo "错误：$*" >&2; exit 1; }

# ensure_gomobile 按 mobile/go.mod 里固定的 golang.org/x/mobile 版本编译 gomobile 与 gobind，放进 PATH。
ensure_gomobile() {
  local bin="$OUT/.tools/bin"
  mkdir -p "$bin"
  (cd "$MOBILE" && go build -o "$bin/gomobile" golang.org/x/mobile/cmd/gomobile && go build -o "$bin/gobind" golang.org/x/mobile/cmd/gobind) \
    || die "编译 gomobile 失败"
  export PATH="$bin:$PATH"
}

# expect_symbols 文件 符号列表文件 实际导出列表：逐个核对，缺一个就失败。
expect_symbols() {
  local what="$1" want="$2" have="$3" missing=0 s
  while IFS= read -r s; do
    [ -z "$s" ] && continue
    if ! grep -qx -- "$s" "$have"; then
      echo "  缺少导出符号：${s}（${what}）" >&2
      missing=1
    fi
  done < "$want"
  [ "$missing" -eq 0 ] || die "${what} 的导出符号不完整"
  log "${what}：$(wc -l < "$want" | tr -d ' ') 个导出符号齐全"
}
