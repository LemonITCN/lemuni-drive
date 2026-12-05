#!/usr/bin/env bash
# Git for Windows 默认按 CRLF 检出：下一行让 bash 忽略行尾的 \r（行尾的 # 不能删；其他系统上这行什么也不做）
(set -o igncr) 2>/dev/null && set -o igncr; #
# LemuniDrive Windows 客户端构建（docs/desktop.md §13）。在 Windows 上用 Git Bash 运行（CI 的 windows-2025 运行器同样）；
# macOS / Linux 上装了 .NET SDK 也能跑编译、单元测试与组装（安装包与自测只能在 Windows 上做）。
#
# 用法：scripts/build-windows.sh [选项]
#   --arch x64|arm64|all   只出某个架构（默认 all）
#   --version V            版本号（默认同 scripts/build.sh：git describe，去掉开头的 v；没有标签时 0.0.0-dev）
#   --core-dir DIR         用已经编好的内核：DIR/windows-amd64/lemuni-drive.exe 与 DIR/windows-arm64/lemuni-drive.exe
#                          （CI 用交叉编译任务的产物）；不给时调用 scripts/build.sh --skip-web 现编
#   --installer            用 Inno Setup 6.3+（ISCC.exe）出安装包 LemuniDrive-<版本>-windows-<架构>-setup.exe，
#                          内置 WebView2 运行库引导程序与 WinFsp 安装包（下载后校验微软 / WinFsp 的代码签名）
#   --selftest             用本机架构那一份跑 LemuniDrive.exe --selftest，截图与 report.json 放在 <输出目录>/selftest-<架构>/
#   --test                 只编译并运行界面的单元测试（lemuni-drive-windows/Tests，任意系统）
#   --require-sign         没有签名证书就失败（发版用）
# 代码签名（scripts/win-sign.ps1，只在 Windows 上做）：LemuniDrive.exe、lemuni-drive-core.exe、安装包与卸载程序都用
#   固定的 20 年自签证书「LemuniDrive Code Signing」（指纹 A3CFC9FD…F8AB，与发版、GitHub Secrets WINDOWS_CERT_PFX_BASE64 同一张）。
#   证书取 LEMUNI_WIN_CERT_PFX + LEMUNI_WIN_CERT_PASSWORD，没有时取 ~/.lemuni-drive-secrets/windows/codesign.pfx 与 codesign.pass；
#   都没有（CI）时不签名并打印提示。
# 环境变量：
#   OUT       输出目录（默认 lemuni-drive-windows/dist，已在 .gitignore）
#   DOTNET    dotnet 命令（默认 PATH 里的 dotnet，没有时用 ~/.dotnet/dotnet）
#   ISCC      Inno Setup 编译器路径（默认在 PATH 与 Program Files 里找）
#   GOPROXY   同 scripts/build.sh
# 重型构建：本机多个智能体并行开发时，外面套 scripts/heavy.sh（全机串行）。
#
# 产物（<输出目录>/）：
#   LemuniDrive-<版本>-windows-<架构>/            组装好的程序目录：LemuniDrive.exe（+ .config）、WebView2 的 3 个程序集与本架构的
#                                                WebView2Loader.dll、lemuni-drive-core.exe、bin\lemuni-drive.cmd、Resources\、LICENSE
#   LemuniDrive-<版本>-windows-<架构>-portable.zip  免安装版
#   LemuniDrive-<版本>-windows-<架构>-setup.exe    安装包（--installer；按用户安装，不需要管理员）
#   SHA256SUMS-windows
# 界面是 AnyCPU 的 .NET Framework 4.8 程序，同一个 LemuniDrive.exe 在 x64 与 ARM64 上都原生运行；两个包只是内核与 WebView2Loader 的架构不同。
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/.." && pwd)"
WIN="$ROOT/lemuni-drive-windows"

ARCH=all
VERSION=""
CORE_DIR=""
INSTALLER=0
SELFTEST=0
TEST_ONLY=0
REQUIRE_SIGN=0
while [ $# -gt 0 ]; do
  case "$1" in
    --arch) ARCH="${2:-}"; shift ;;
    --version) VERSION="${2:-}"; shift ;;
    --core-dir) CORE_DIR="${2:-}"; shift ;;
    --installer) INSTALLER=1 ;;
    --selftest) SELFTEST=1 ;;
    --test) TEST_ONLY=1 ;;
    --require-sign) REQUIRE_SIGN=1 ;;
    -h|--help) sed -n '4,/^set -euo pipefail/p' "$0" | sed '$d'; exit 0 ;;
    *) echo "未知参数：$1" >&2; exit 2 ;;
  esac
  shift
done
case "$ARCH" in
  all) ARCHES=(x64 arm64) ;;
  x64|arm64) ARCHES=("$ARCH") ;;
  *) echo "--arch 只能是 x64、arm64 或 all" >&2; exit 2 ;;
esac

IS_WINDOWS=0
case "$(uname -s)" in MINGW*|MSYS*|CYGWIN*) IS_WINDOWS=1 ;; esac
winpath() { if [ $IS_WINDOWS = 1 ]; then cygpath -w "$1"; else printf '%s' "$1"; fi; }

# ---------- 代码签名证书（固定的一张，见文件头） ----------
SIGN=0
if [ -z "${LEMUNI_WIN_CERT_PFX:-}" ] && [ -f "$HOME/.lemuni-drive-secrets/windows/codesign.pfx" ] && [ -f "$HOME/.lemuni-drive-secrets/windows/codesign.pass" ]; then
  LEMUNI_WIN_CERT_PFX="$HOME/.lemuni-drive-secrets/windows/codesign.pfx"
  LEMUNI_WIN_CERT_PASSWORD="$(cat "$HOME/.lemuni-drive-secrets/windows/codesign.pass")"
fi
if [ -n "${LEMUNI_WIN_CERT_PFX:-}" ] && [ $IS_WINDOWS = 1 ]; then
  [ -f "$LEMUNI_WIN_CERT_PFX" ] || { echo "签名证书不存在：${LEMUNI_WIN_CERT_PFX}" >&2; exit 1; }
  LEMUNI_WIN_CERT_PFX="$(winpath "$LEMUNI_WIN_CERT_PFX")"
  export LEMUNI_WIN_CERT_PFX LEMUNI_WIN_CERT_PASSWORD
  SIGN=1
elif [ $REQUIRE_SIGN = 1 ]; then
  echo "发布版本必须用固定证书签名：在 Windows 上运行，并设置 LEMUNI_WIN_CERT_PFX / LEMUNI_WIN_CERT_PASSWORD" >&2; exit 1
else
  echo "注意：没有签名证书或不在 Windows 上，程序与安装包不签名，只能用于 CI 与自测" >&2
fi
SIGN_PS1="$(winpath "$HERE/win-sign.ps1")"
sign_files() {
  [ $SIGN = 1 ] || return 0
  local args=() f
  for f in "$@"; do args+=("$(winpath "$f")"); done
  powershell.exe -NoProfile -ExecutionPolicy Bypass -File "$SIGN_PS1" "${args[@]}"
}

DOTNET="${DOTNET:-}"
if [ -z "$DOTNET" ]; then
  if command -v dotnet >/dev/null 2>&1; then DOTNET=dotnet
  elif [ -x "$HOME/.dotnet/dotnet" ]; then DOTNET="$HOME/.dotnet/dotnet"
  else echo "没有找到 dotnet（装 .NET SDK 8 或更新，或用 DOTNET 指定）" >&2; exit 1
  fi
fi

# ---------- 单元测试（纯逻辑，任意系统） ----------
echo "界面单元测试 …"
"$DOTNET" run --project "$(winpath "$WIN/Tests/LemuniDrive.Tests.csproj")" -c Release -nologo
[ $TEST_ONLY = 1 ] && exit 0

# ---------- 版本 ----------
if [ -z "$VERSION" ]; then
  VERSION="$(git -C "$ROOT" describe --tags --match 'v*' --always --dirty 2>/dev/null || true)"
  case "$VERSION" in
    v[0-9]*) VERSION="${VERSION#v}" ;;
    *) VERSION="0.0.0-dev" ;;
  esac
fi
V="${VERSION#v}"
# 程序集版本只能是数字：去掉预发布与构建后缀（0.3.0-beta.2 → 0.3.0）
VNUM="${V%%[-+]*}"
case "$VNUM" in *[!0-9.]*|'') echo "版本号格式不对：${V}" >&2; exit 1 ;; esac

OUT="${OUT:-$WIN/dist}"
mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
echo "LemuniDrive Windows 客户端 ${V}（${ARCHES[*]}），输出到 ${OUT}"

# ---------- 1. 内核 lemuni-drive-core.exe（无头版的同一个程序） ----------
if [ -z "$CORE_DIR" ]; then
  TARGETS=()
  for a in "${ARCHES[@]}"; do
    [ "$a" = x64 ] && TARGETS+=(windows/amd64) || TARGETS+=(windows/arm64)
  done
  echo "编译内核 …"
  bash "$ROOT/scripts/build.sh" --skip-web --version "$V" --out "$WORK/core" "${TARGETS[@]}"
  # 只有一个目标时 build.sh 直接输出到 <out>/lemuni-drive.exe
  if [ ${#TARGETS[@]} -eq 1 ] && [ -f "$WORK/core/lemuni-drive.exe" ]; then
    mkdir -p "$WORK/core/build/windows-${TARGETS[0]#*/}"
    mv "$WORK/core/lemuni-drive.exe" "$WORK/core/build/windows-${TARGETS[0]#*/}/"
  fi
  CORE_DIR="$WORK/core/build"
fi

# ---------- 2. 界面 LemuniDrive.exe ----------
echo "编译界面 …"
"$DOTNET" build "$(winpath "$WIN/LemuniDrive/LemuniDrive.csproj")" -c Release -nologo -v minimal \
  -p:Version="$VNUM" -p:InformationalVersion="$V" -o "$(winpath "$WORK/ui")"

# ---------- 3. 组装与 zip ----------
WIN_TAR=/c/Windows/System32/tar.exe
make_zip() {
  rm -f "$OUT/$2"
  if command -v zip >/dev/null 2>&1; then
    (cd "$OUT" && zip -q -r -X "$2" "$1")
  elif [ -x "$WIN_TAR" ]; then
    (cd "$OUT" && "$WIN_TAR" -a -c -f "$2" "$1")
  else
    echo "没有 zip 也没有 Windows 的 tar.exe，无法打包 $2" >&2; exit 1
  fi
}

for a in "${ARCHES[@]}"; do
  goarch=amd64
  [ "$a" = arm64 ] && goarch=arm64
  name="LemuniDrive-$V-windows-$a"
  stage="$OUT/$name"
  rm -rf "$stage"
  mkdir -p "$stage/bin" "$stage/Resources" "$stage/runtimes/win-$a/native"
  for f in LemuniDrive.exe LemuniDrive.exe.config Microsoft.Web.WebView2.Core.dll Microsoft.Web.WebView2.Wpf.dll Microsoft.Web.WebView2.WinForms.dll; do
    [ -f "$WORK/ui/$f" ] || { echo "界面编译产物里缺少 ${f}" >&2; exit 1; }
    cp "$WORK/ui/$f" "$stage/"
  done
  loader="$WORK/ui/runtimes/win-$a/native/WebView2Loader.dll"
  [ -f "$loader" ] || { echo "界面编译产物里缺少 ${loader#$WORK/ui/}" >&2; exit 1; }
  cp "$loader" "$stage/runtimes/win-$a/native/"
  cp "$WORK/ui/Resources/LemuniDrive.ico" "$stage/Resources/"
  core="$CORE_DIR/windows-$goarch/lemuni-drive.exe"
  [ -f "$core" ] || { echo "没有找到内核 ${core}" >&2; exit 1; }
  cp "$core" "$stage/lemuni-drive-core.exe"
  printf '@echo off\r\n"%%~dp0..\\lemuni-drive-core.exe" %%*\r\n' > "$stage/bin/lemuni-drive.cmd"
  cp "$ROOT/LICENSE" "$stage/LICENSE"
  sign_files "$stage/LemuniDrive.exe" "$stage/lemuni-drive-core.exe"
  make_zip "$name" "$name-portable.zip"
  echo "  组装 ${name}（${name}-portable.zip）"
done

# ---------- 4. 安装包（Inno Setup，内置 WebView2 引导程序与 WinFsp） ----------
# fetch_signed <地址> <保存为> <签名者包含的文字>：下载并用 Authenticode 校验代码签名（不认可就失败，不把来路不明的程序打进安装包）
fetch_signed() {
  local url="$1" dst="$2" signer="$3"
  if [ ! -s "$dst" ]; then
    curl -fsSL --retry 3 -o "$dst.part" "$url"
    mv "$dst.part" "$dst"
  fi
  powershell.exe -NoProfile -Command "\$s = Get-AuthenticodeSignature -LiteralPath '$(winpath "$dst")'; if (\$s.Status -ne 'Valid' -or \$s.SignerCertificate.Subject -notlike '*${signer}*') { Write-Error ('签名校验失败：' + \$s.Status + ' ' + \$s.SignerCertificate.Subject); exit 1 }; Write-Output ('签名有效：' + \$s.SignerCertificate.Subject)"
}

if [ $INSTALLER = 1 ]; then
  [ $IS_WINDOWS = 1 ] || { echo "安装包只能在 Windows 上生成" >&2; exit 1; }
  ISCC="${ISCC:-}"
  if [ -z "$ISCC" ]; then
    for c in iscc ISCC.exe "/c/Program Files (x86)/Inno Setup 6/ISCC.exe" "/c/Program Files/Inno Setup 6/ISCC.exe"; do
      if command -v "$c" >/dev/null 2>&1; then ISCC="$(command -v "$c")"; break; fi
      if [ -x "$c" ]; then ISCC="$c"; break; fi
    done
  fi
  [ -n "$ISCC" ] || { echo "没有找到 Inno Setup 6（ISCC.exe）；装好后再试，或用 ISCC 指定路径" >&2; exit 1; }
  DL="$OUT/.download"
  mkdir -p "$DL"
  # WebView2 运行库的常青版引导程序（微软签名）与 WinFsp 2.0（Navimatics 签名，支持 x64 与 ARM64）
  fetch_signed "https://go.microsoft.com/fwlink/p/?LinkId=2124703" "$DL/MicrosoftEdgeWebview2Setup.exe" "Microsoft Corporation"
  fetch_signed "https://github.com/winfsp/winfsp/releases/download/v2.0/winfsp-2.0.23075.msi" "$DL/winfsp-2.0.23075.msi" "Navimatics"
  for a in "${ARCHES[@]}"; do
    name="LemuniDrive-$V-windows-$a"
    echo "  安装包 ${name}-setup.exe"
    # 安装包与卸载程序由 Inno Setup 调 win-sign.ps1 签名（$q 是引号，$f 是要签的文件）
    sign_args=()
    if [ $SIGN = 1 ]; then
      sign_args=("/Slemuni=powershell.exe -NoProfile -ExecutionPolicy Bypass -File \$q${SIGN_PS1}\$q \$f" "/DSignTool=lemuni")
    fi
    # /D 开头的参数不能让 Git Bash 当成路径改写
    MSYS2_ARG_CONV_EXCL='*' "$ISCC" /Q ${sign_args[@]+"${sign_args[@]}"} \
      "/DAppVersion=$V" "/DAppVersionNum=$VNUM" "/DArch=$a" \
      "/DSourceDir=$(winpath "$OUT/$name")" "/DOutputDir=$(winpath "$OUT")" \
      "/DWebView2Setup=$(winpath "$DL/MicrosoftEdgeWebview2Setup.exe")" "/DWinFspMsi=$(winpath "$DL/winfsp-2.0.23075.msi")" \
      "$(winpath "$WIN/installer/LemuniDrive.iss")"
  done
fi

# ---------- 校验和 ----------
(
  cd "$OUT"
  shopt -s nullglob
  files=(LemuniDrive-"$V"-windows-*.zip LemuniDrive-"$V"-windows-*-setup.exe)
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "${files[@]}" > SHA256SUMS-windows
  else shasum -a 256 "${files[@]}" > SHA256SUMS-windows
  fi
)

# ---------- 5. 自测 ----------
if [ $SELFTEST = 1 ]; then
  [ $IS_WINDOWS = 1 ] || { echo "自测只能在 Windows 上跑" >&2; exit 1; }
  native=x64
  case "${PROCESSOR_ARCHITEW6432:-${PROCESSOR_ARCHITECTURE:-}}" in *ARM64*|*arm64*) native=arm64 ;; esac
  name="LemuniDrive-$V-windows-$native"
  [ -d "$OUT/$name" ] || { echo "本机是 ${native}，但这次没有出 ${native} 的包（--arch）" >&2; exit 1; }
  dest="$OUT/selftest-$native"
  rm -rf "$dest"
  echo "自测（${native}）…"
  # LemuniDrive.exe 是窗口程序：用 PowerShell 的 Start-Process 等它退出并拿到退出码（最多 30 分钟，超时就结束它）；自测不显示任何窗口。
  # 不用 cmd 的 start /wait：Git Bash 传给 cmd 的引号会被转义成 \"，cmd 不认，曾在 CI 上卡满 1 小时。
  exe="$(winpath "$OUT/$name/LemuniDrive.exe")"
  out="$(winpath "$dest")"
  set +e
  powershell.exe -NoProfile -NonInteractive -Command "\$p = Start-Process -FilePath '$exe' -ArgumentList @('--selftest', '\"$out\"') -PassThru; \$null = \$p.Handle; if (-not \$p.WaitForExit(1800000)) { Stop-Process -Id \$p.Id -Force; Write-Output '自测超时（30 分钟）'; exit 124 }; exit \$p.ExitCode"
  code=$?
  set -e
  if [ -f "$dest/crash.txt" ]; then echo "自测崩溃：" >&2; cat "$dest/crash.txt" >&2; fi
  if [ -f "$dest/ui.log" ]; then echo "---- ui.log 最后 40 行 ----"; tail -n 40 "$dest/ui.log"; fi
  [ -f "$dest/report.json" ] || { echo "自测没有写出 report.json（退出码 ${code}）" >&2; exit 1; }
  echo "自测退出码 ${code}，报告：$dest/report.json"
  exit $code
fi
