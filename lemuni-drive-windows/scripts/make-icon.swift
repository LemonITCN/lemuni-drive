// 由 Web 的 favicon.svg 生成 Windows 图标 LemuniDrive/Resources/LemuniDrive.ico（多尺寸，PNG 压缩条目，Windows Vista 起支持）。
// 在 macOS 上运行：swift lemuni-drive-windows/scripts/make-icon.swift lemuni-drive-web/public/favicon.svg lemuni-drive-windows/LemuniDrive/Resources/LemuniDrive.ico
// 生成的 .ico 随仓库提交；改了图标再运行一次。
import AppKit
import Foundation

let args = CommandLine.arguments
guard args.count == 3, let svg = NSImage(contentsOfFile: args[1]) else {
    FileHandle.standardError.write("用法：make-icon.swift <favicon.svg> <输出.ico>\n".data(using: .utf8)!)
    exit(2)
}
let sizes = [16, 20, 24, 32, 40, 48, 64, 128, 256]
var pngs: [(Int, Data)] = []
for s in sizes {
    guard let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: s, pixelsHigh: s, bitsPerSample: 8, samplesPerPixel: 4,
                                     hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0) else { exit(1) }
    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
    NSGraphicsContext.current?.imageInterpolation = .high
    svg.draw(in: NSRect(x: 0, y: 0, width: s, height: s), from: .zero, operation: .copy, fraction: 1)
    NSGraphicsContext.restoreGraphicsState()
    guard let png = rep.representation(using: .png, properties: [:]) else { exit(1) }
    pngs.append((s, png))
}
var out = Data()
func u16(_ v: Int) { var x = UInt16(v).littleEndian; withUnsafeBytes(of: &x) { out.append(contentsOf: $0) } }
func u32(_ v: Int) { var x = UInt32(v).littleEndian; withUnsafeBytes(of: &x) { out.append(contentsOf: $0) } }
u16(0); u16(1); u16(pngs.count)
var offset = 6 + 16 * pngs.count
for (s, png) in pngs {
    out.append(UInt8(s >= 256 ? 0 : s)); out.append(UInt8(s >= 256 ? 0 : s)); out.append(0); out.append(0)
    u16(1); u16(32); u32(png.count); u32(offset)
    offset += png.count
}
for (_, png) in pngs { out.append(png) }
try out.write(to: URL(fileURLWithPath: args[2]))
print("已生成 \(args[2])（\(out.count) 字节）")
