#!/usr/bin/env python3
"""生成鸿蒙端的图标资源（结果入库，改了图标再跑一次）：

1. entry/src/main/ets/theme/Icons.ets：界面图标。取 Web 界面同一套自绘图标
   （lemuni-drive-web/src/components/icons/icons.ts，24x24 描边），把 path / circle / rect / ellipse
   转成 ArkUI Path 能画的路径；fill="currentColor" 的部分单独放进 *Fill 路径（实心画）。
2. 应用图标 app_icon.png 不在这里生成，统一由仓库根目录的 scripts/brand/gen-brand.py 生成。

用法：python3 scripts/gen-icons.py
"""
import os
import re
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
REPO = os.path.dirname(ROOT)
SRC = os.path.join(REPO, "lemuni-drive-web", "src", "components", "icons", "icons.ts")
OUT = os.path.join(ROOT, "entry", "src", "main", "ets", "theme", "Icons.ets")


def num(s):
    v = float(s)
    return ("%.3f" % v).rstrip("0").rstrip(".") if v != int(v) else str(int(v))


def attrs(tag):
    return dict(re.findall(r'([a-z-]+)="([^"]*)"', tag))


def circle(cx, cy, r):
    cx, cy, r = float(cx), float(cy), float(r)
    return "M%s %sa%s %s 0 1 0 %s 0a%s %s 0 1 0 %s 0z" % (
        num(cx - r), num(cy), num(r), num(r), num(2 * r), num(r), num(r), num(-2 * r))


def ellipse(cx, cy, rx, ry):
    cx, cy, rx, ry = float(cx), float(cy), float(rx), float(ry)
    return "M%s %sa%s %s 0 1 0 %s 0a%s %s 0 1 0 %s 0z" % (
        num(cx - rx), num(cy), num(rx), num(ry), num(2 * rx), num(rx), num(ry), num(-2 * rx))


def rect(x, y, w, h, rx):
    x, y, w, h = float(x), float(y), float(w), float(h)
    rx = min(float(rx or 0), w / 2, h / 2)
    if rx <= 0:
        return "M%s %sh%sv%sh%sz" % (num(x), num(y), num(w), num(h), num(-w))
    return ("M%s %sh%sa%s %s 0 0 1 %s %sv%sa%s %s 0 0 1 %s %sh%sa%s %s 0 0 1 %s %sv%sa%s %s 0 0 1 %s %sz" % (
        num(x + rx), num(y), num(w - 2 * rx), num(rx), num(rx), num(rx), num(rx), num(h - 2 * rx),
        num(rx), num(rx), num(-rx), num(rx), num(-(w - 2 * rx)), num(rx), num(rx), num(-rx), num(-rx),
        num(-(h - 2 * rx)), num(rx), num(rx), num(rx), num(-rx)))


def convert(markup):
    stroke, fill = [], []
    for m in re.finditer(r"<(path|circle|rect|ellipse)\b([^>]*)/?>", markup):
        kind, a = m.group(1), attrs(m.group(2))
        if kind == "path":
            d = a.get("d", "")
        elif kind == "circle":
            d = circle(a["cx"], a["cy"], a["r"])
        elif kind == "ellipse":
            d = ellipse(a["cx"], a["cy"], a["rx"], a["ry"])
        else:
            d = rect(a.get("x", 0), a.get("y", 0), a["width"], a["height"], a.get("rx", 0))
        filled = a.get("fill") == "currentColor"
        (fill if filled else stroke).append(d)
        if filled and a.get("stroke") != "none":
            stroke.append(d)
    return " ".join(stroke), " ".join(fill)


def camel(name):
    parts = name.split("-")
    return parts[0] + "".join(p[:1].upper() + p[1:] for p in parts[1:])


def gen_ets():
    text = open(SRC, encoding="utf-8").read()
    items = re.findall(r"^\s*'?([a-z0-9-]+)'?:\s*'(.*)',?\s*$", text, re.M)
    lines = [
        "// 本文件由 scripts/gen-icons.py 生成，不要手改。",
        "// 图标与 Web 界面同一套（lemuni-drive-web/src/components/icons/icons.ts，24x24 描边）。",
        "",
        "/** 24x24 坐标的描边路径；*Fill 是要实心填充的部分（与描边一起画）。 */",
        "export class Icons {",
    ]
    for name, markup in items:
        stroke, fill = convert(markup)
        key = camel(name)
        lines.append("  static readonly %s: string = '%s';" % (key, stroke))
        if fill:
            lines.append("  static readonly %sFill: string = '%s';" % (key, fill))
    lines.append("}")
    lines.append("")
    with open(OUT, "w", encoding="utf-8") as f:
        f.write("\n".join(lines))
    print("Icons.ets: %d 个图标" % len(items))


if __name__ == "__main__":
    gen_ets()
