#!/bin/bash
# 界面自测（docs/desktop.md §11 的鸿蒙对应）：在 hdc 连着的真机上以自测模式启动（不启动内核，用固定示例数据），
# 依次离屏渲染各场景（卡片、列表、分屏、加载骨架与「较慢」、空目录与失败、存储总览、存储桶、外观设置、同名冲突、
# 手机布局……）× 深浅色 × 中英文，PNG 与 report.json 写在应用沙箱 files/selftest，取回到本机。
#   scripts/selftest.sh [输出目录]      默认 out/selftest
# 需要：签名配置（signing.local.json，见 README）、已解锁的设备。没有设备时只能编译，不能出图（不开模拟器）。
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/env.sh
OUT="${1:-out/selftest}"
BUNDLE=cn.lemonit.lemunidrive
SANDBOX=/data/storage/el2/base/haps/entry/files/selftest

if [ -z "$("$HDC" list targets 2>/dev/null | grep -v '\[Empty\]' || true)" ]; then
  echo "没有连着的设备（hdc list targets 为空）：自测需要真机" >&2
  exit 2
fi

scripts/build.sh debug --install
"$HDC" shell aa force-stop "$BUNDLE" >/dev/null
"$HDC" shell "rm -rf /data/app/el2/100/base/$BUNDLE/haps/entry/files/selftest" >/dev/null 2>&1 || true
"$HDC" shell hilog -r >/dev/null 2>&1 || true
"$HDC" shell aa start -a EntryAbility -b "$BUNDLE" --ps selftest 1

echo "== 等待自测完成（日志：hdc shell hilog -x | grep 'selftest'）"
for i in $(seq 1 180); do
  if "$HDC" shell hilog -x 2>/dev/null | grep -q "selftest done"; then
    break
  fi
  sleep 2
done

rm -rf "$OUT"
mkdir -p "$OUT"
"$HDC" file recv -b "$BUNDLE" "$SANDBOX" "$OUT"
"$HDC" shell aa force-stop "$BUNDLE" >/dev/null
# hdc 会把目录本身也取下来
if [ -d "$OUT/selftest" ]; then
  mv "$OUT"/selftest/* "$OUT"/ && rmdir "$OUT/selftest"
fi
python3 - "$OUT/report.json" <<'EOF'
import json, sys
r = json.load(open(sys.argv[1], encoding="utf-8"))
bad = [i for i in r["items"] if not i["ok"]]
print("场景 %d 个，失败 %d 个" % (len(r["items"]), len(bad)))
for i in bad:
    print("  %s：%s" % (i["name"], i["error"]))
sys.exit(1 if bad else 0)
EOF
echo "截图在 $OUT"
