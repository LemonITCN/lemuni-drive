// 生成 DMG 窗口背景（scripts/build-macos.sh 调用）：浅灰底、左右两个图标位之间一道细箭头、底部一行中英文安装提示。
// 窗口内容区 600×380 点；输出 1x 与 2x 两张 PNG，由 tiffutil 合成带 Retina 的 TIFF。
// 图标位置与 build-macos.sh 写给 dmgbuild 的设置一致：LemuniDrive.app 在 (160, 170)，Applications 在 (440, 170)。
//
// 用法：swift make-dmg-background.swift <输出 1x.png> <输出 2x.png>
// 只用 Core Graphics 离屏绘制，不打开任何窗口。
import AppKit

let args = CommandLine.arguments
guard args.count == 3 else {
    FileHandle.standardError.write("用法：swift make-dmg-background.swift <1x.png> <2x.png>\n".data(using: .utf8)!)
    exit(2)
}

let width: CGFloat = 600
let height: CGFloat = 380

func render(scale: CGFloat) -> Data {
    let cs = CGColorSpace(name: CGColorSpace.sRGB)!
    let pw = Int(width * scale), ph = Int(height * scale)
    let ctx = CGContext(data: nil, width: pw, height: ph, bitsPerComponent: 8, bytesPerRow: 0, space: cs,
                        bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)!
    ctx.scaleBy(x: scale, y: scale)
    // 坐标改成 y 向下，与 Finder 的图标坐标一致
    ctx.translateBy(x: 0, y: height)
    ctx.scaleBy(x: 1, y: -1)

    // 底色：很淡的竖向渐变
    let bg = CGGradient(colorsSpace: cs, colors: [
        CGColor(srgbRed: 0.965, green: 0.969, blue: 0.976, alpha: 1),
        CGColor(srgbRed: 0.925, green: 0.933, blue: 0.945, alpha: 1),
    ] as CFArray, locations: [0, 1])!
    ctx.drawLinearGradient(bg, start: CGPoint(x: 0, y: 0), end: CGPoint(x: 0, y: height), options: [])

    // 两个图标之间的箭头：细线 + 开口箭头
    let y: CGFloat = 170
    ctx.setStrokeColor(CGColor(srgbRed: 0.55, green: 0.58, blue: 0.62, alpha: 1))
    ctx.setLineWidth(2)
    ctx.setLineCap(.round)
    ctx.setLineJoin(.round)
    ctx.move(to: CGPoint(x: 252, y: y)); ctx.addLine(to: CGPoint(x: 346, y: y))
    ctx.move(to: CGPoint(x: 336, y: y - 8)); ctx.addLine(to: CGPoint(x: 347, y: y)); ctx.addLine(to: CGPoint(x: 336, y: y + 8))
    ctx.strokePath()

    // 底部提示：两行，居中
    let ns = NSGraphicsContext(cgContext: ctx, flipped: true)
    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = ns
    let para = NSMutableParagraphStyle()
    para.alignment = .center
    let lines: [(String, NSFont, NSColor, CGFloat)] = [
        ("将 LemuniDrive 拖到「应用程序」文件夹完成安装", .systemFont(ofSize: 13, weight: .regular),
         NSColor(srgbRed: 0.27, green: 0.29, blue: 0.32, alpha: 1), 296),
        ("Drag LemuniDrive to Applications to install", .systemFont(ofSize: 12, weight: .regular),
         NSColor(srgbRed: 0.45, green: 0.47, blue: 0.51, alpha: 1), 318),
    ]
    for (text, font, color, top) in lines {
        let attr = NSAttributedString(string: text, attributes: [.font: font, .foregroundColor: color, .paragraphStyle: para])
        attr.draw(in: CGRect(x: 0, y: top, width: width, height: 20))
    }
    NSGraphicsContext.restoreGraphicsState()

    let rep = NSBitmapImageRep(cgImage: ctx.makeImage()!)
    rep.size = NSSize(width: width, height: height) // 72 dpi 对应点尺寸，2x 图因此是 144 dpi
    return rep.representation(using: .png, properties: [:])!
}

do {
    try render(scale: 1).write(to: URL(fileURLWithPath: args[1]))
    try render(scale: 2).write(to: URL(fileURLWithPath: args[2]))
} catch {
    FileHandle.standardError.write("写入失败：\(error)\n".data(using: .utf8)!)
    exit(1)
}
