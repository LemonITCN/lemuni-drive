#!/usr/bin/env bash
# LemuniDrive Linux 图形客户端（lemuni-drive-linux，Rust + GTK 4）的构建、自测与打包（docs/desktop.md §5、§11、§13）。
# 只能在 Linux 上运行（需要 GTK 4 开发包；WebKitGTK 6.0 / 4.1 开发包有哪个编哪个登录页辅助程序）。
#
#   scripts/build-linux-gui.sh [选项]
#
# 选项：
#   --version V      版本号（默认取 git describe，去掉开头的 v；没有标签时为 0.0.0-dev）
#   --out DIR        输出目录（默认 lemuni-drive-linux/dist/）
#   --core FILE      直接用这个内核程序（否则用 scripts/build.sh 编当前架构的无头版，需要 Go）
#   --bin-dir DIR    直接用这个目录里已经编好的 LemuniDrive、lemuni-drive-webview、lemuni-drive-webview41（不调用 cargo）
#   --formats LIST   要打的包，逗号分隔：deb,rpm,appimage（默认全部；工具不在时跳过并提示）
#   --selftest       在 Xvfb 里跑 LemuniDrive --selftest，截图与 report.json 写到 <输出目录>/selftest-<架构>
#   --no-package     只编译与组装（配合 --selftest 用）
#
# 布局（§5）：/opt/lemuni-drive/{LemuniDrive, lemuni-drive-core, lemuni-drive-webview, lemuni-drive-webview41}，
# deb / rpm 另建 /usr/bin/lemuni-drive → 内核（命令行工具）与 /usr/bin/LemuniDrive、菜单项、图标、AppStream 元数据。
# AppImage 内是同一套 /opt/lemuni-drive，使用系统的 GTK 4（不打包 GTK）；外壳用 AppImage 官方 type2 运行时（固定版本 + SHA-256）。
#
# 重型编译（cargo）经 scripts/heavy.sh 串行；不需要 root，不启动 Docker。
#
# 脚本注意：macOS 自带 bash 3.2 会把紧跟在 $变量 后面的中文字节当成变量名的一部分，变量后接中文一律写 ${V}。
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
LINUX="$ROOT/lemuni-drive-linux"
OUT="$LINUX/dist"
VERSION=""
CORE_BIN=""
BIN_DIR=""
FORMATS="deb,rpm,appimage"
SELFTEST=0
PACKAGE=1

# AppImage type2 运行时（https://github.com/AppImage/type2-runtime/releases/tag/20251108），SHA-256 取自 GitHub 的发布文件摘要
RUNTIME_TAG="20251108"
RUNTIME_SHA256_x86_64="2fca8b443c92510f1483a883f60061ad09b46b978b2631c807cd873a47ec260d"
RUNTIME_SHA256_aarch64="00cbdfcf917cc6c0ff6d3347d59e0ca1f7f45a6df1a428a0d6d8a78664d87444"

while [ $# -gt 0 ]; do
  case "$1" in
    --version) VERSION="$2"; shift 2 ;;
    --out) OUT="$2"; shift 2 ;;
    --core) CORE_BIN="$2"; shift 2 ;;
    --bin-dir) BIN_DIR="$2"; shift 2 ;;
    --formats) FORMATS="$2"; shift 2 ;;
    --selftest) SELFTEST=1; shift ;;
    --no-package) PACKAGE=0; shift ;;
    -h|--help) sed -n '2,24p' "$0"; exit 0 ;;
    *) echo "不认识的参数：$1" >&2; exit 2 ;;
  esac
done

[ "$(uname -s)" = Linux ] || { echo "只能在 Linux 上运行（本机没有 GTK 时可用 lemuni-drive-linux/scripts/check-anywhere.sh 做类型检查）" >&2; exit 2; }

if [ -z "$VERSION" ]; then
  VERSION="$(git -C "$ROOT" describe --tags --match 'v*' --always --dirty 2>/dev/null || true)"
  case "$VERSION" in
    v[0-9]*) VERSION="${VERSION#v}" ;;
    *) VERSION="0.0.0-dev" ;;
  esac
fi
VERSION="${VERSION#v}"
# deb / rpm 的版本号不能带 -：预发布后缀改成 ~（排在正式版之前）
PKGV="${VERSION//-/\~}"

case "$(uname -m)" in
  x86_64|amd64) ARCH=x86_64; DEBARCH=amd64; GOARCH=amd64 ;;
  aarch64|arm64) ARCH=aarch64; DEBARCH=arm64; GOARCH=arm64 ;;
  *) echo "不支持的架构：$(uname -m)" >&2; exit 2 ;;
esac

want() { case ",$FORMATS," in *",$1,"*) return 0 ;; *) return 1 ;; esac; }
sha256() { sha256sum "$@" | cut -d' ' -f1; }

mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
echo "LemuniDrive Linux 图形客户端 ${VERSION}（${ARCH}），输出到 ${OUT}"

# ---------- 1. 内核 ----------
if [ -z "$CORE_BIN" ]; then
  echo "编译内核 linux/${GOARCH} …"
  bash "$ROOT/scripts/build.sh" --skip-web --version "$VERSION" --out "$WORK/core" "linux/$GOARCH"
  CORE_BIN="$WORK/core/lemuni-drive"
fi
[ -x "$CORE_BIN" ] || { echo "没有内核程序：${CORE_BIN}" >&2; exit 1; }

# ---------- 2. 界面与登录页辅助程序 ----------
if [ -z "$BIN_DIR" ]; then
  BIN_DIR="$WORK/bin"
  mkdir -p "$BIN_DIR"
  TARGET="${CARGO_TARGET_DIR:-$LINUX/target}"
  # 主程序与辅助程序分开编：辅助程序打开了更高的 GTK 特性，一起编会让特性合并
  build_pkg() {
    (cd "$LINUX" && LEMUNI_VERSION="$VERSION" CARGO_TARGET_DIR="$TARGET" bash "$ROOT/scripts/heavy.sh" cargo build --release --locked -p "$1")
    install -m 0755 "$TARGET/release/$2" "$BIN_DIR/$2"
  }
  echo "编译界面 …"
  build_pkg lemuni-drive-linux LemuniDrive
  if pkg-config --exists webkitgtk-6.0 2>/dev/null; then
    echo "编译登录页辅助程序（WebKitGTK 6.0）…"
    build_pkg lemuni-drive-webview lemuni-drive-webview
  else
    echo "没有 webkitgtk-6.0 开发包，跳过 lemuni-drive-webview"
  fi
  if pkg-config --exists webkit2gtk-4.1 2>/dev/null; then
    echo "编译登录页辅助程序（WebKitGTK 4.1）…"
    build_pkg lemuni-drive-webview41 lemuni-drive-webview41
  else
    echo "没有 webkit2gtk-4.1 开发包，跳过 lemuni-drive-webview41"
  fi
fi
[ -x "$BIN_DIR/LemuniDrive" ] || { echo "没有界面程序：${BIN_DIR}/LemuniDrive" >&2; exit 1; }

# ---------- 3. 组装 ----------
ROOTFS="$WORK/root"
APP="$ROOTFS/opt/lemuni-drive"
mkdir -p "$APP" "$ROOTFS/usr/bin" "$ROOTFS/usr/share/applications" "$ROOTFS/usr/share/metainfo" "$ROOTFS/usr/share/doc/lemuni-drive"
install -m 0755 "$BIN_DIR/LemuniDrive" "$APP/LemuniDrive"
install -m 0755 "$CORE_BIN" "$APP/lemuni-drive-core"
for h in lemuni-drive-webview lemuni-drive-webview41; do
  if [ -x "$BIN_DIR/$h" ]; then install -m 0755 "$BIN_DIR/$h" "$APP/$h"; fi
done
install -m 0644 "$ROOT/LICENSE" "$APP/LICENSE"
install -m 0644 "$ROOT/LICENSE" "$ROOTFS/usr/share/doc/lemuni-drive/copyright"
SVG="$LINUX/packaging/cn.lemonit.LemuniDrive.svg"
mkdir -p "$ROOTFS/usr/share/icons/hicolor/scalable/apps"
install -m 0644 "$SVG" "$ROOTFS/usr/share/icons/hicolor/scalable/apps/cn.lemonit.LemuniDrive.svg"
if command -v rsvg-convert >/dev/null 2>&1; then
  for size in 16 22 24 32 48 64 128 256 512; do
    d="$ROOTFS/usr/share/icons/hicolor/${size}x${size}/apps"
    mkdir -p "$d"
    rsvg-convert -w "$size" -h "$size" -o "$d/cn.lemonit.LemuniDrive.png" "$SVG"
  done
fi
sed 's|@EXEC@|/opt/lemuni-drive/LemuniDrive|' "$LINUX/packaging/cn.lemonit.LemuniDrive.desktop" > "$ROOTFS/usr/share/applications/cn.lemonit.LemuniDrive.desktop"
sed -e "s|@VERSION@|$VERSION|" -e "s|@DATE@|$(date -u +%Y-%m-%d)|" "$LINUX/packaging/cn.lemonit.LemuniDrive.metainfo.xml" > "$ROOTFS/usr/share/metainfo/cn.lemonit.LemuniDrive.metainfo.xml"
# 命令行工具：lemuni-drive 指向安装包里的内核（§5「命令行软链」）
ln -s ../../opt/lemuni-drive/lemuni-drive-core "$ROOTFS/usr/bin/lemuni-drive"
ln -s ../../opt/lemuni-drive/LemuniDrive "$ROOTFS/usr/bin/LemuniDrive"
chmod -R u+rwX,go+rX,go-w "$ROOTFS"
"$APP/LemuniDrive" --version
"$APP/lemuni-drive-core" version

# ---------- 4. 自测（Xvfb，离屏） ----------
if [ "$SELFTEST" = 1 ]; then
  DEST="$OUT/selftest-$ARCH"
  rm -rf "$DEST"
  mkdir -p "$DEST"
  echo "自测 …"
  set +e
  timeout 900 xvfb-run -a -s "-screen 0 1600x1000x24" dbus-run-session -- \
    env GSK_RENDERER=cairo NO_AT_BRIDGE=1 GTK_A11Y=none LEMUNI_CORE="$APP/lemuni-drive-core" \
    "$APP/LemuniDrive" --selftest "$DEST" > "$DEST/ui.log" 2>&1
  code=$?
  set -e
  grep '^selftest:' "$DEST/ui.log" | tail -n 5 || true
  if [ "$code" != 0 ]; then
    echo "自测没有全部通过（退出码 ${code}），截图、报告与日志在 ${DEST}" >&2
    exit 1
  fi
  echo "自测通过，截图与报告在 ${DEST}"
fi

[ "$PACKAGE" = 1 ] || exit 0

# ---------- 5. 打包 ----------
PRODUCED=()
if want deb; then
  if command -v dpkg-deb >/dev/null 2>&1; then
    DEB="lemuni-drive_${PKGV}_${DEBARCH}.deb"
    echo "打包 ${DEB}"
    mkdir -p "$ROOTFS/DEBIAN"
    KB="$(du -sk --exclude=DEBIAN "$ROOTFS" | cut -f1)"
    cat > "$ROOTFS/DEBIAN/control" <<EOF
Package: lemuni-drive
Version: $PKGV
Section: utils
Priority: optional
Architecture: $DEBARCH
Installed-Size: $KB
Depends: libgtk-4-1 (>= 4.6)
Recommends: fuse3, libwebkitgtk-6.0-4 | libwebkit2gtk-4.1-0, libgtk-4-media-gstreamer, gstreamer1.0-plugins-good, gstreamer1.0-plugins-bad, gstreamer1.0-libav
Maintainer: LemonIT.CN <https://github.com/LemonITCN/lemuni-drive>
Homepage: https://github.com/LemonITCN/lemuni-drive
Description: One client for all your storage
 LemuniDrive brings cloud drives, object storage, WebDAV, SFTP and local
 folders into one tree: browse, search, copy across storages, schedule sync
 and backup jobs, mount any storage as a local folder, and give AI clients
 precisely scoped access over MCP.
EOF
    dpkg-deb --root-owner-group -Zxz --build "$ROOTFS" "$OUT/$DEB" >/dev/null
    rm -rf "$ROOTFS/DEBIAN"
    PRODUCED+=("$DEB")
  else
    echo "没有 dpkg-deb，跳过 .deb" >&2
  fi
fi
if want rpm; then
  if command -v rpmbuild >/dev/null 2>&1; then
    RPM="lemuni-drive-${PKGV}-1.${ARCH}.rpm"
    echo "打包 ${RPM}"
    TOP="$WORK/rpm"
    mkdir -p "$TOP/BUILD" "$TOP/RPMS" "$TOP/SOURCES" "$TOP/SPECS" "$TOP/SRPMS" "$TOP/BUILDROOT"
    sed "s|@VERSION@|$PKGV|" "$LINUX/packaging/lemuni-drive.spec" > "$TOP/SPECS/lemuni-drive.spec"
    rpmbuild -bb --quiet --target "$ARCH" --define "_topdir $TOP" --define "lmd_root $ROOTFS" "$TOP/SPECS/lemuni-drive.spec" >/dev/null
    found="$(find "$TOP/RPMS" -name '*.rpm' | head -n 1)"
    [ -n "$found" ] || { echo "rpmbuild 没有产出 rpm" >&2; exit 1; }
    cp "$found" "$OUT/$RPM"
    PRODUCED+=("$RPM")
  else
    echo "没有 rpmbuild，跳过 .rpm" >&2
  fi
fi
if want appimage; then
  if command -v mksquashfs >/dev/null 2>&1; then
    IMG="LemuniDrive-${VERSION}-linux-${ARCH}.AppImage"
    echo "打包 ${IMG}"
    APPDIR="$WORK/LemuniDrive.AppDir"
    mkdir -p "$APPDIR/usr/share"
    cp -a "$ROOTFS/opt" "$APPDIR/"
    cp -a "$ROOTFS/usr/share/icons" "$ROOTFS/usr/share/metainfo" "$APPDIR/usr/share/"
    sed 's|@EXEC@|LemuniDrive|' "$LINUX/packaging/cn.lemonit.LemuniDrive.desktop" > "$APPDIR/cn.lemonit.LemuniDrive.desktop"
    install -m 0644 "$SVG" "$APPDIR/cn.lemonit.LemuniDrive.svg"
    ln -s cn.lemonit.LemuniDrive.svg "$APPDIR/.DirIcon"
    cat > "$APPDIR/AppRun" <<'EOF'
#!/bin/sh
# 使用系统的 GTK 4；内核与登录页辅助程序在同一目录（界面按自己的位置找它们）
HERE="$(dirname "$(readlink -f "$0")")"
exec "$HERE/opt/lemuni-drive/LemuniDrive" "$@"
EOF
    chmod 0755 "$APPDIR/AppRun"
    RT="${APPIMAGE_RUNTIME:-}"
    if [ -z "$RT" ]; then
      RT="$WORK/runtime-$ARCH"
      curl -fsSL --retry 3 -o "$RT" "https://github.com/AppImage/type2-runtime/releases/download/${RUNTIME_TAG}/runtime-${ARCH}"
      eval "want_sha=\$RUNTIME_SHA256_${ARCH}"
      got_sha="$(sha256 "$RT")"
      [ "$got_sha" = "$want_sha" ] || { echo "AppImage 运行时校验失败：${got_sha}" >&2; exit 1; }
    fi
    mksquashfs "$APPDIR" "$WORK/app.squashfs" -root-owned -noappend -comp zstd -Xcompression-level 19 -b 1M -quiet >/dev/null
    cat "$RT" "$WORK/app.squashfs" > "$OUT/$IMG"
    chmod 0755 "$OUT/$IMG"
    PRODUCED+=("$IMG")
  else
    echo "没有 mksquashfs（squashfs-tools），跳过 .AppImage" >&2
  fi
fi

if [ ${#PRODUCED[@]} -gt 0 ]; then
  (cd "$OUT" && sha256sum "${PRODUCED[@]}" > "SHA256SUMS-linux-gui-$ARCH")
fi
echo "完成："
ls -l "$OUT"
