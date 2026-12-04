// 生成 iOS 应用图标（1024 × 1024，不透明，系统自己裁圆角）：App/Assets.xcassets/AppIcon.appiconset/AppIcon.png。
// 图形与 Mac 端 scripts/make-macos-icon.swift、Web 品牌标一致：深色底 + 黄色云朵轮廓与两道横线。
//
// 用法：swift scripts/make-ios-icon.swift <输出 PNG 路径>
import CoreGraphics
import Foundation
import ImageIO
import UniformTypeIdentifiers

let args = CommandLine.arguments
guard args.count == 2 else {
    FileHandle.standardError.write("用法：swift make-ios-icon.swift <输出 PNG 路径>\n".data(using: .utf8)!)
    exit(2)
}

func render(_ px: Int) -> CGImage {
    let cs = CGColorSpace(name: CGColorSpace.sRGB)!
    let ctx = CGContext(data: nil, width: px, height: px, bitsPerComponent: 8, bytesPerRow: 0, space: cs,
                        bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue)!
    let s = CGFloat(px)
    ctx.translateBy(x: 0, y: s)
    ctx.scaleBy(x: 1, y: -1)
    let box = CGRect(x: 0, y: 0, width: s, height: s)
    ctx.setFillColor(CGColor(srgbRed: 0x1d / 255, green: 0x24 / 255, blue: 0x30 / 255, alpha: 1))
    ctx.fill(box)
    let grad = CGGradient(colorsSpace: cs, colors: [CGColor(gray: 1, alpha: 0.10), CGColor(gray: 1, alpha: 0)] as CFArray, locations: [0, 1])!
    ctx.drawLinearGradient(grad, start: CGPoint(x: 0, y: 0), end: CGPoint(x: 0, y: s / 2), options: [])
    // 图形占画布中间 80%
    let inner = box.insetBy(dx: s * 0.1, dy: s * 0.1)
    let k = inner.width / 64
    func p(_ x: CGFloat, _ y: CGFloat) -> CGPoint { CGPoint(x: inner.minX + x * k, y: inner.minY + y * k) }
    ctx.setStrokeColor(CGColor(srgbRed: 0xf2 / 255, green: 0xd5 / 255, blue: 0x4a / 255, alpha: 1))
    ctx.setLineWidth(4.5 * k)
    ctx.setLineCap(.round)
    ctx.setLineJoin(.round)
    let cloud = CGMutablePath()
    cloud.move(to: p(14, 40))
    arc(cloud, from: (14, 40), to: (17, 20.5), r: 10, k: k, origin: inner.origin)
    arc(cloud, from: (17, 20.5), to: (44, 18), r: 14, k: k, origin: inner.origin)
    arc(cloud, from: (44, 18), to: (50, 39), r: 11, k: k, origin: inner.origin)
    ctx.addPath(cloud)
    ctx.strokePath()
    ctx.move(to: p(20, 46)); ctx.addLine(to: p(44, 46))
    ctx.move(to: p(24, 38)); ctx.addLine(to: p(40, 38))
    ctx.strokePath()
    return ctx.makeImage()!
}

/// SVG 的圆弧（large-arc 0、sweep 1）：求圆心后用 addArc 画（y 向下坐标里 sweep 1 是顺时针，对应 CG 的 clockwise: false）。
func arc(_ path: CGMutablePath, from a: (CGFloat, CGFloat), to b: (CGFloat, CGFloat), r: CGFloat, k: CGFloat, origin: CGPoint) {
    let (x1, y1) = a, (x2, y2) = b
    let mx = (x1 + x2) / 2, my = (y1 + y2) / 2
    let dx = x2 - x1, dy = y2 - y1
    let d = (dx * dx + dy * dy).squareRoot()
    let rr = max(r, d / 2)
    let h = (rr * rr - (d / 2) * (d / 2)).squareRoot()
    // sweep=1、large=0：圆心在弦的右手侧（y 向下坐标）
    let cx = mx - h * dy / d, cy = my + h * dx / d
    let a1 = atan2(y1 - cy, x1 - cx), a2 = atan2(y2 - cy, x2 - cx)
    path.addArc(center: CGPoint(x: origin.x + cx * k, y: origin.y + cy * k), radius: rr * k, startAngle: a1, endAngle: a2, clockwise: false)
}

let url = URL(fileURLWithPath: args[1]) as CFURL
let dst = CGImageDestinationCreateWithURL(url, UTType.png.identifier as CFString, 1, nil)!
CGImageDestinationAddImage(dst, render(1024), nil)
guard CGImageDestinationFinalize(dst) else {
    FileHandle.standardError.write("写入 PNG 失败\n".data(using: .utf8)!)
    exit(1)
}
