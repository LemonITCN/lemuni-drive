// 生成 macOS 应用图标 AppIcon.icns（scripts/build-macos.sh 调用）。
// 图形与 Web 的品牌标（lemuni-drive-web/src/components/brand/Logo.vue）一致：深色圆角方块 + 黄色云朵轮廓与两道横线，
// 按 macOS 图标网格留白（1024 画布里 824 的方块）并带轻微投影；各尺寸用 Core Graphics 现画，再用 iconutil 打包。
//
// 用法：swift make-macos-icon.swift <输出 .icns 路径>
// 只依赖系统自带的 iconutil；不打开任何窗口。
import AppKit

let args = CommandLine.arguments
guard args.count == 2 else {
    FileHandle.standardError.write("用法：swift make-macos-icon.swift <输出 .icns 路径>\n".data(using: .utf8)!)
    exit(2)
}
let output = URL(fileURLWithPath: args[1])

/// 把 64×64 的 SVG 坐标（y 向下）画到 px 大小的画布。
func render(_ px: Int) -> Data {
    let cs = CGColorSpace(name: CGColorSpace.sRGB)!
    let ctx = CGContext(data: nil, width: px, height: px, bitsPerComponent: 8, bytesPerRow: 0, space: cs,
                        bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)!
    let s = CGFloat(px)
    let inset = s * 100 / 1024
    let side = s - inset * 2
    // y 向下的坐标系，与 SVG 一致
    ctx.translateBy(x: 0, y: s)
    ctx.scaleBy(x: 1, y: -1)
    let box = CGRect(x: inset, y: inset * 0.9, width: side, height: side)
    let radius = side * 0.2237
    ctx.saveGState()
    ctx.setShadow(offset: CGSize(width: 0, height: s * 0.008), blur: s * 0.02, color: CGColor(gray: 0, alpha: 0.35))
    ctx.addPath(CGPath(roundedRect: box, cornerWidth: radius, cornerHeight: radius, transform: nil))
    ctx.setFillColor(CGColor(srgbRed: 0x1d / 255, green: 0x24 / 255, blue: 0x30 / 255, alpha: 1))
    ctx.fillPath()
    ctx.restoreGState()
    // 顶部一层很淡的高光
    ctx.saveGState()
    ctx.addPath(CGPath(roundedRect: box, cornerWidth: radius, cornerHeight: radius, transform: nil))
    ctx.clip()
    let grad = CGGradient(colorsSpace: cs, colors: [CGColor(gray: 1, alpha: 0.10), CGColor(gray: 1, alpha: 0)] as CFArray, locations: [0, 1])!
    ctx.drawLinearGradient(grad, start: CGPoint(x: 0, y: box.minY), end: CGPoint(x: 0, y: box.midY), options: [])
    ctx.restoreGState()

    let k = side / 64
    func p(_ x: CGFloat, _ y: CGFloat) -> CGPoint { CGPoint(x: box.minX + x * k, y: box.minY + y * k) }
    ctx.setStrokeColor(CGColor(srgbRed: 0xf2 / 255, green: 0xd5 / 255, blue: 0x4a / 255, alpha: 1))
    ctx.setLineWidth(4.5 * k)
    ctx.setLineCap(.round)
    ctx.setLineJoin(.round)
    // 云朵：M14 40 a10 10 0 0 1 3-19.5 A14 14 0 0 1 44 18 a11 11 0 0 1 6 21
    let cloud = CGMutablePath()
    cloud.move(to: p(14, 40))
    arc(cloud, from: (14, 40), to: (17, 20.5), r: 10, k: k, origin: box.origin)
    arc(cloud, from: (17, 20.5), to: (44, 18), r: 14, k: k, origin: box.origin)
    arc(cloud, from: (44, 18), to: (50, 39), r: 11, k: k, origin: box.origin)
    ctx.addPath(cloud)
    ctx.strokePath()
    ctx.move(to: p(20, 46)); ctx.addLine(to: p(44, 46))
    ctx.move(to: p(24, 38)); ctx.addLine(to: p(40, 38))
    ctx.strokePath()
    let rep = NSBitmapImageRep(cgImage: ctx.makeImage()!)
    return rep.representation(using: .png, properties: [:])!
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

let iconset = FileManager.default.temporaryDirectory.appendingPathComponent("LemuniDrive-\(UUID().uuidString).iconset")
try! FileManager.default.createDirectory(at: iconset, withIntermediateDirectories: true)
for s in [16, 32, 128, 256, 512] {
    try! render(s).write(to: iconset.appendingPathComponent("icon_\(s)x\(s).png"))
    try! render(s * 2).write(to: iconset.appendingPathComponent("icon_\(s)x\(s)@2x.png"))
}
if ProcessInfo.processInfo.environment["ICON_PNG"] != nil {
    try? render(1024).write(to: URL(fileURLWithPath: ProcessInfo.processInfo.environment["ICON_PNG"]!))
}
let p = Process()
p.executableURL = URL(fileURLWithPath: "/usr/bin/iconutil")
p.arguments = ["-c", "icns", iconset.path, "-o", output.path]
try! p.run()
p.waitUntilExit()
try? FileManager.default.removeItem(at: iconset)
if p.terminationStatus != 0 {
    FileHandle.standardError.write("iconutil 失败（退出码 \(p.terminationStatus)）\n".data(using: .utf8)!)
    exit(1)
}
