#!/usr/bin/env bash
# 在没有 GTK / WebKitGTK 开发包的机器上（例如 macOS）对整个工作区做类型检查：
#   lemuni-drive-linux/scripts/check-anywhere.sh            # cargo check（目标 x86_64-unknown-linux-gnu）
#   lemuni-drive-linux/scripts/check-anywhere.sh clippy     # cargo clippy
#
# 原理：cargo check 只做类型检查、不链接，-sys 库的构建脚本只向 pkg-config 要版本号。这里生成一组只有版本号的
# 假 .pc 文件喂给它们，Linux 目标的标准库用 rustup 装（rustup target add x86_64-unknown-linux-gnu）。
# 只用于开发时快速发现编译错误；真正的编译、单元测试与自测在 Linux（CI 或 scripts/build-linux-gui.sh）上做。
set -euo pipefail
HERE="$(cd "$(dirname "$0")/.." && pwd)"
MODE="${1:-check}"
TARGET="${LEMUNI_CHECK_TARGET:-x86_64-unknown-linux-gnu}"
PC="$(mktemp -d "${TMPDIR:-/tmp}/lemuni-fakepc.XXXXXX")"
trap 'rm -rf "$PC"' EXIT
for name in glib-2.0 gobject-2.0 gio-2.0 gio-unix-2.0 gmodule-2.0 cairo cairo-gobject pango pangocairo \
  gdk-pixbuf-2.0 graphene-gobject-1.0 graphene-1.0 harfbuzz gtk4 gtk4-x11 gtk4-wayland gtk4-unix-print \
  webkitgtk-6.0 javascriptcoregtk-6.0 libsoup-3.0 gtk+-3.0 gdk-3.0 atk webkit2gtk-4.1 javascriptcoregtk-4.1 \
  webkit2gtk-web-extension-4.1; do
  printf 'Name: %s\nDescription: stub\nVersion: 99.0.0\nLibs:\nCflags:\n' "$name" > "$PC/$name.pc"
done
export PKG_CONFIG_PATH="$PC" PKG_CONFIG_LIBDIR="$PC" PKG_CONFIG_ALLOW_CROSS=1
cd "$HERE"
# 分开检查：辅助程序打开了更高的 GTK 特性（WebKitGTK 6.0 需要），一起检查会让特性合并，掩盖主程序用了 4.6 之后的接口
cargo "$MODE" -p lemuni-drive-linux -p lemuni-kit --all-targets --target "$TARGET" "${@:2}"
cargo "$MODE" -p lemuni-drive-webview --target "$TARGET" "${@:2}"
cargo "$MODE" -p lemuni-drive-webview41 --target "$TARGET" "${@:2}"
