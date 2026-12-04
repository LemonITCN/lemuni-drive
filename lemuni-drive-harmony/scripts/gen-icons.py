#!/usr/bin/env python3
"""生成鸿蒙端的图标资源（结果入库，改了图标再跑一次）：

1. entry/src/main/ets/theme/Icons.ets：界面图标。取 Web 界面同一套自绘图标
   （lemuni-drive-web/src/components/icons/icons.ts，24x24 描边），把 path / circle / rect / ellipse
   转成 ArkUI Path 能画的路径；fill="currentColor" 的部分单独放进 *Fill 路径（实心画）。
2. AppScope 与 entry 的 app_icon.png：应用图标（与 Web 的 Logo 同图形），需要 Pillow。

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


def gen_png():
    try:
        from PIL import Image, ImageDraw
    except ImportError:
        print("没有 Pillow，跳过 app_icon.png", file=sys.stderr)
        return
    size = 1024
    s = size / 64.0
    img = Image.new("RGBA", (size, size), (0, 0, 0, 0))
    d = ImageDraw.Draw(img)
    # 鸿蒙桌面自己加圆角遮罩：铺满整张不透明方图
    d.rectangle([0, 0, size - 1, size - 1], fill=(29, 36, 48, 255))
    yellow = (242, 213, 74, 255)
    w = int(4.5 * s)

    import math

    def arc(p0, r, p1, large, sweep, n=64):
        """SVG 圆弧（端点参数）转成折线点（坐标按 64 网格，返回像素）。"""
        x0, y0 = p0
        x1, y1 = p1
        dx, dy = (x0 - x1) / 2, (y0 - y1) / 2
        r = max(r, math.hypot(dx, dy))
        k = math.sqrt(max(0.0, (r * r - dx * dx - dy * dy) / (dx * dx + dy * dy)))
        if large == sweep:
            k = -k
        cx, cy = k * dy + (x0 + x1) / 2, -k * dx + (y0 + y1) / 2
        a0 = math.atan2(y0 - cy, x0 - cx)
        a1 = math.atan2(y1 - cy, x1 - cx)
        da = a1 - a0
        if sweep and da < 0:
            da += 2 * math.pi
        if not sweep and da > 0:
            da -= 2 * math.pi
        return [((cx + r * math.cos(a0 + da * i / n)) * s, (cy + r * math.sin(a0 + da * i / n)) * s) for i in range(n + 1)]
    # 云（Logo.vue：M14 40 a10 10 0 0 1 3-19.5 A14 14 0 0 1 44 18 a11 11 0 0 1 6 21）
    pts = arc((14, 40), 10, (17, 20.5), 0, 1) + arc((17, 20.5), 14, (44, 18), 0, 1) + arc((44, 18), 11, (50, 39), 0, 1)
    def stroke(points):
        # 沿折线逐像素盖圆点：圆头圆角、没有折线接缝
        r = w / 2
        for (ax, ay), (bx, by) in zip(points, points[1:]):
            n = max(1, int(math.hypot(bx - ax, by - ay)))
            for i in range(n + 1):
                x, y = ax + (bx - ax) * i / n, ay + (by - ay) * i / n
                d.ellipse([x - r, y - r, x + r, y + r], fill=yellow)
    stroke(pts)
    for (x0, x1, y) in ((20, 44, 46), (24, 40, 38)):
        stroke([(x0 * s, y * s), (x1 * s, y * s)])
    for p in ("AppScope/resources/base/media/app_icon.png", "entry/src/main/resources/base/media/app_icon.png"):
        img.save(os.path.join(ROOT, p))
    print("app_icon.png 已生成")


if __name__ == "__main__":
    gen_ets()
    gen_png()
