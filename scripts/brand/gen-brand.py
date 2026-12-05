#!/usr/bin/env python3
"""生成 LemuniDrive 全部端的应用图标与品牌标（结果入库；改图标只改本文件里的图形再跑一次）。

图形：深色微渐变底 + 柠檬黄到柠檬绿的渐变云朵，云朵正中镂空一个鼠标箭头（2026-12-05 定稿，design/icon-draft/A2.svg）。
坐标都在 1024×1024 画布里。生成：
  scripts/brand/icon.svg               满版方块（无圆角，系统自己裁切）
  scripts/brand/icon-rounded.svg       圆角方块（Web、Linux、Windows、界面里的品牌标）
  lemuni-drive-macos/Packaging/AppIcon.icns   按 macOS 图标网格（824 方块 + 投影）
  lemuni-drive-ios/.../AppIcon.png     1024 满版、不透明
  lemuni-drive-harmony/.../app_icon.png（AppScope 与 entry 两份）
  lemuni-drive-windows/.../LemuniDrive.ico    16–256 多尺寸
  lemuni-drive-linux/packaging/cn.lemonit.LemuniDrive.svg 与托盘位图 tray-<尺寸>.argb
  lemuni-drive-web/public/favicon.svg 与 src/components/brand/Logo.vue
  lemuni-drive-windows/LemuniDrive/Theme/BrandMark.g.cs（界面里画品牌标，类 LemuniDrive.BrandMark）
  lemuni-drive-android/.../ic_launcher_foreground.xml、ic_launcher_background.xml、ic_launcher_monochrome.xml、ic_logo.xml

依赖：rsvg-convert、magick（ImageMagick）、iconutil（macOS 自带）。用法：python3 scripts/brand/gen-brand.py
"""
import os
import re
import shutil
import subprocess
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(os.path.dirname(HERE))

# ---------- 图形 ----------
BG_TOP, BG_BOTTOM = "#252A26", "#141714"
GRAD = [(0, "#FFE94A"), (0.5, "#C9E64B"), (1, "#4FD65A")]
GRAD_FROM, GRAD_TO = (260, 290), (800, 690)  # 渐变方向（左上黄 → 右下绿）
# 云朵：平底，左小圆、中大圆、右圆（已整体上移 30）
CLOUD = "M692 674 L345 674 A112 112 0 0 1 348 450 A172 172 0 0 1 691.1 430 A122 122 0 0 1 692 674 Z"
# 鼠标箭头（镂空）：原始形状按 scale 0.88、平移 (478, 406) 放进云朵正中
_CUR = "M0 0 L0 150 Q0 164 12 158 L48 138 L80 196 Q85 205 95 200 L112 190 Q121 185 116 175 L84 119 L125 108 Q137 104 128 95 L18 -8 Q0 -22 0 0 Z"
CUR_K, CUR_T = 0.88, (478, 406)


def _xf(path, k, tx, ty):
    out = []
    for tok in re.findall(r"[A-Za-z]|-?[\d.]+", path):
        out.append(tok)
    res, i, cmd, coords = [], 0, "", []
    nums = []
    for tok in out:
        if tok.isalpha():
            if cmd:
                res.append((cmd, nums))
            cmd, nums = tok, []
        else:
            nums.append(float(tok))
    res.append((cmd, nums))
    s = []
    r2 = lambda v: "%g" % round(v, 2)
    for c, n in res:
        if c == "A":  # rx ry 旋转 大弧 方向 x y：半径按比例缩放，终点做变换
            s.append("A" + " ".join([r2(n[0] * k), r2(n[1] * k), r2(n[2]), "%d" % n[3], "%d" % n[4], r2(n[5] * k + tx), r2(n[6] * k + ty)]))
            continue
        pts = [(n[j] * k + tx, n[j + 1] * k + ty) for j in range(0, len(n), 2)]
        s.append(c + " ".join("%s %s" % (r2(x), r2(y)) for x, y in pts))
    return " ".join(s)


CURSOR = _xf(_CUR, CUR_K, *CUR_T)
GLYPH = CLOUD + " " + CURSOR  # 奇偶填充：箭头处镂空


def grad_svg(gid="c"):
    stops = "".join('<stop offset="%g" stop-color="%s"/>' % (o, c) for o, c in GRAD)
    return ('<linearGradient id="%s" gradientUnits="userSpaceOnUse" x1="%d" y1="%d" x2="%d" y2="%d">%s</linearGradient>'
            % (gid, GRAD_FROM[0], GRAD_FROM[1], GRAD_TO[0], GRAD_TO[1], stops))


def bg_svg():
    return ('<linearGradient id="bg" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="%s"/>'
            '<stop offset="1" stop-color="%s"/></linearGradient>' % (BG_TOP, BG_BOTTOM))


def svg(rx=0, glyph_only=False):
    defs = grad_svg() + ("" if glyph_only else bg_svg())
    back = "" if glyph_only else '<rect width="1024" height="1024"%s fill="url(#bg)"/>' % (' rx="%d"' % rx if rx else "")
    return ('<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1024 1024"><defs>%s</defs>%s'
            '<path d="%s" fill="url(#c)" fill-rule="evenodd"/></svg>\n' % (defs, back, GLYPH))


def mac_svg():
    # macOS 图标网格：1024 画布里 824 的圆角方块，下方轻微投影
    inner = svg(rx=230).replace('<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1024 1024">', "").replace("</svg>\n", "")
    return ('<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1024 1024"><defs><filter id="sh" x="-10%%" y="-10%%" width="120%%" height="130%%">'
            '<feDropShadow dx="0" dy="10" stdDeviation="14" flood-color="#000" flood-opacity="0.32"/></filter></defs>'
            '<g filter="url(#sh)" transform="translate(100 92) scale(%g)">%s</g></svg>\n' % (824 / 1024, inner))


def write(rel, text):
    p = os.path.join(REPO, rel)
    os.makedirs(os.path.dirname(p), exist_ok=True)
    with open(p, "w", encoding="utf-8") as f:
        f.write(text)
    return p


def png(svg_path, px, out):
    subprocess.run(["rsvg-convert", "-w", str(px), "-h", str(px), svg_path, "-o", out], check=True)


def main():
    tmp = tempfile.mkdtemp()
    square = write("scripts/brand/icon.svg", svg())
    rounded = write("scripts/brand/icon-rounded.svg", svg(rx=230))
    mac = os.path.join(tmp, "mac.svg")
    open(mac, "w").write(mac_svg())

    # macOS
    iconset = os.path.join(tmp, "AppIcon.iconset")
    os.makedirs(iconset)
    for base in (16, 32, 128, 256, 512):
        png(mac, base, os.path.join(iconset, "icon_%dx%d.png" % (base, base)))
        png(mac, base * 2, os.path.join(iconset, "icon_%dx%d@2x.png" % (base, base)))
    subprocess.run(["iconutil", "-c", "icns", iconset, "-o", os.path.join(REPO, "lemuni-drive-macos/Packaging/AppIcon.icns")], check=True)

    # iOS：1024 满版，去掉透明通道
    ios = os.path.join(REPO, "lemuni-drive-ios/App/Assets.xcassets/AppIcon.appiconset/AppIcon.png")
    png(square, 1024, ios)
    subprocess.run(["magick", ios, "-background", BG_BOTTOM, "-alpha", "remove", "-alpha", "off", ios], check=True)

    # 鸿蒙：1024 满版（系统按形状裁切）
    for rel in ("lemuni-drive-harmony/AppScope/resources/base/media/app_icon.png",
                "lemuni-drive-harmony/entry/src/main/resources/base/media/app_icon.png"):
        png(square, 1024, os.path.join(REPO, rel))

    # Windows：圆角方块多尺寸 .ico
    sizes = [16, 20, 24, 32, 40, 48, 64, 128, 256]
    files = []
    for s in sizes:
        f = os.path.join(tmp, "w%d.png" % s)
        png(rounded, s, f)
        files.append(f)
    subprocess.run(["magick"] + files + [os.path.join(REPO, "lemuni-drive-windows/LemuniDrive/Resources/LemuniDrive.ico")], check=True)

    # Linux：桌面图标 SVG + 托盘位图（StatusNotifierItem 的 ARGB32，网络字节序）
    shutil.copyfile(rounded, os.path.join(REPO, "lemuni-drive-linux/packaging/cn.lemonit.LemuniDrive.svg"))
    for s in (16, 22, 24, 32, 48):
        f = os.path.join(tmp, "t%d.png" % s)
        png(rounded, s, f)
        rgba = subprocess.run(["magick", f, "-depth", "8", "RGBA:-"], check=True, capture_output=True).stdout
        argb = bytearray()
        for i in range(0, len(rgba), 4):
            r, g, b, a = rgba[i:i + 4]
            argb += bytes((a, r, g, b))
        with open(os.path.join(REPO, "lemuni-drive-linux/packaging/tray-%d.argb" % s), "wb") as fh:
            fh.write(argb)

    # Web
    shutil.copyfile(rounded, os.path.join(REPO, "lemuni-drive-web/public/favicon.svg"))
    write("lemuni-drive-web/src/components/brand/Logo.vue", """<script setup lang="ts">
// 品牌标：由 scripts/brand/gen-brand.py 生成，改图标请改那里
withDefaults(defineProps<{ size?: number }>(), { size: 28 })
const uid = `lg${Math.random().toString(36).slice(2, 8)}`
</script>

<template>
  <svg :width="size" :height="size" viewBox="0 0 1024 1024" aria-hidden="true">
    <defs>
      <linearGradient :id="uid + 'b'" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="%s" /><stop offset="1" stop-color="%s" /></linearGradient>
      <linearGradient :id="uid + 'c'" gradientUnits="userSpaceOnUse" x1="%d" y1="%d" x2="%d" y2="%d">%s</linearGradient>
    </defs>
    <rect width="1024" height="1024" rx="230" :fill="`url(#${uid}b)`" />
    <path d="%s" :fill="`url(#${uid}c)`" fill-rule="evenodd" />
  </svg>
</template>
""" % (BG_TOP, BG_BOTTOM, GRAD_FROM[0], GRAD_FROM[1], GRAD_TO[0], GRAD_TO[1],
       "".join('<stop offset="%g" stop-color="%s" />' % (o, c) for o, c in GRAD), GLYPH))

    # 安卓：自适应图标（108dp，安全区中间 66dp）+ 界面品牌标
    res = "lemuni-drive-android/app/src/main/res/drawable/"
    agrad = lambda x1, y1, x2, y2: (
        '<aapt:attr name="android:fillColor"><gradient android:type="linear" android:startX="%g" android:startY="%g" '
        'android:endX="%g" android:endY="%g">%s</gradient></aapt:attr>'
        % (x1, y1, x2, y2, "".join('<item android:offset="%g" android:color="#FF%s"/>' % (o, c[1:]) for o, c in GRAD)))
    head = ('<?xml version="1.0" encoding="utf-8"?>\n<!-- 由 scripts/brand/gen-brand.py 生成，改图标请改那里 -->\n'
            '<vector xmlns:android="http://schemas.android.com/apk/res/android" xmlns:aapt="http://schemas.android.com/aapt" '
            'android:width="%sdp" android:height="%sdp" android:viewportWidth="%s" android:viewportHeight="%s">\n')
    # 前景：把 1024 画布里的云朵放进 108 视口中间 72（外圈 18 是裁切余量）
    k, t = 72 / 1024, 18
    fg = _xf(GLYPH, k, t, t)
    gx = lambda p: (p[0] * k + t, p[1] * k + t)
    (a, b), (c, d) = gx(GRAD_FROM), gx(GRAD_TO)
    write(res + "ic_launcher_foreground.xml", head % (108, 108, 108, 108) +
          '  <path android:pathData="%s" android:fillType="evenOdd">%s</path>\n</vector>\n' % (fg, agrad(a, b, c, d)))
    write(res + "ic_launcher_monochrome.xml", head % (108, 108, 108, 108) +
          '  <path android:pathData="%s" android:fillType="evenOdd" android:fillColor="#FFFFFFFF"/>\n</vector>\n' % fg)
    write(res + "ic_launcher_background.xml", head % (108, 108, 108, 108) +
          '  <path android:pathData="M0 0 H108 V108 H0 Z">'
          '<aapt:attr name="android:fillColor"><gradient android:type="linear" android:startX="0" android:startY="0" android:endX="0" android:endY="108">'
          '<item android:offset="0" android:color="#FF%s"/><item android:offset="1" android:color="#FF%s"/></gradient></aapt:attr></path>\n</vector>\n'
          % (BG_TOP[1:], BG_BOTTOM[1:]))
    write(res + "ic_logo.xml", head % (64, 64, 1024, 1024) +
          '  <path android:pathData="M230 0 H794 A230 230 0 0 1 1024 230 V794 A230 230 0 0 1 794 1024 H230 A230 230 0 0 1 0 794 V230 A230 230 0 0 1 230 0 Z">'
          '<aapt:attr name="android:fillColor"><gradient android:type="linear" android:startX="0" android:startY="0" android:endX="0" android:endY="1024">'
          '<item android:offset="0" android:color="#FF%s"/><item android:offset="1" android:color="#FF%s"/></gradient></aapt:attr></path>\n'
          '  <path android:pathData="%s" android:fillType="evenOdd">%s</path>\n</vector>\n'
          % (BG_TOP[1:], BG_BOTTOM[1:], GLYPH, agrad(GRAD_FROM[0], GRAD_FROM[1], GRAD_TO[0], GRAD_TO[1])))
    # Windows 界面里画品牌标用的图形常量
    write("lemuni-drive-windows/LemuniDrive/Theme/BrandMark.g.cs", """// 由 scripts/brand/gen-brand.py 生成，改图标请改那里。
namespace LemuniDrive;

/// <summary>品牌标图形（1024 画布）：深色微渐变圆角底 + 黄绿渐变云朵，正中镂空鼠标箭头。</summary>
internal static class BrandMark
{
    public const double Size = 1024, Radius = 230;
    public const string BgTop = "%s", BgBottom = "%s";
    public static readonly (double Offset, string Color)[] Stops = { %s };
    public const double GradX1 = %d, GradY1 = %d, GradX2 = %d, GradY2 = %d;
    /// <summary>云朵与箭头，奇偶填充（F0）使箭头处镂空</summary>
    public const string Glyph = "F0 %s";
}
""" % (BG_TOP, BG_BOTTOM, ", ".join('(%g, "%s")' % (o, c) for o, c in GRAD),
       GRAD_FROM[0], GRAD_FROM[1], GRAD_TO[0], GRAD_TO[1], GLYPH))
    shutil.rmtree(tmp)
    print("已生成全部图标")


if __name__ == "__main__":
    main()
