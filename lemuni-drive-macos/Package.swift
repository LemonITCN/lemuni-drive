// swift-tools-version:6.2
// LemuniDrive macOS 客户端（Swift 6 + AppKit，纯代码界面，不用 SwiftUI；WebView 只用于存储的「内嵌官方登录页」，docs/drivers.md §3.2）。
// 界面只经本机控制通道（<数据目录>/daemon.sock 上的 HTTP/1.1）调用常驻守护进程 lemuni-drive-core（docs/desktop.md §3、§4）。
//
// 开发：swift build；打包成通用二进制 LemuniDrive.app：仓库根目录 scripts/build-macos.sh。
//
// 目标：
//   LemuniDriveKit            通道客户端、JSON、SSE、驱动表单逻辑、MCP 片段等（只依赖 Foundation，界面与 File Provider 扩展共用）
//   LemuniDrive               界面程序（AppKit）
//   LemuniDriveFileProvider   File Provider 扩展：源码在 FileProvider/Sources（另一个工作流负责），目录存在时才加入构建
import Foundation
import PackageDescription

let here = URL(fileURLWithPath: #filePath).deletingLastPathComponent()
let hasFileProvider = FileManager.default.fileExists(atPath: here.appendingPathComponent("FileProvider/Sources").path)

let size: [SwiftSetting] = [.unsafeFlags(["-Osize"], .when(configuration: .release))]

var targets: [Target] = [
    .target(
        name: "LemuniDriveKit",
        path: "Sources/LemuniDriveKit",
        swiftSettings: size
    ),
    .executableTarget(
        name: "LemuniDrive",
        dependencies: ["LemuniDriveKit"],
        path: "Sources/LemuniDrive",
        swiftSettings: size + [
            // 界面代码几乎都在主线程：默认隔离到 MainActor，后台工作在 LemuniDriveKit 里
            .defaultIsolation(MainActor.self),
        ],
        linkerSettings: [
            .linkedFramework("AppKit"),
            .linkedFramework("Quartz"),
            .linkedFramework("CoreImage"),
            .linkedFramework("FileProvider"),
            .linkedFramework("ServiceManagement"),
            .linkedFramework("UniformTypeIdentifiers"),
            .linkedFramework("WebKit"),
        ]
    ),
    .testTarget(
        name: "LemuniDriveKitTests",
        dependencies: ["LemuniDriveKit"],
        path: "Tests/LemuniDriveKitTests"
    ),
]
var products: [Product] = [
    .executable(name: "LemuniDrive", targets: ["LemuniDrive"]),
    .library(name: "LemuniDriveKit", targets: ["LemuniDriveKit"]),
]

// File Provider 扩展（docs/desktop.md §9.2）：这里把 FileProvider/Sources 当成单模块可执行目标，只用于开发时在本包里一起编译检查。
// 打包不走这里：scripts/build-macos.sh 调用 FileProvider/build.sh（扩展自己的 SwiftPM 包）编译、组装并签名 appex，
// 再放进 Contents/PlugIns/LemuniDriveFileProvider.appex。
if hasFileProvider {
    targets.append(.executableTarget(
        name: "LemuniDriveFileProvider",
        dependencies: ["LemuniDriveKit"],
        path: "FileProvider/Sources",
        swiftSettings: size,
        linkerSettings: [
            .linkedFramework("FileProvider"),
            .linkedFramework("UniformTypeIdentifiers"),
            .unsafeFlags(["-Xlinker", "-e", "-Xlinker", "_NSExtensionMain", "-Xlinker", "-application_extension"]),
        ]
    ))
    products.append(.executable(name: "LemuniDriveFileProvider", targets: ["LemuniDriveFileProvider"]))
}

let package = Package(
    name: "LemuniDrive",
    platforms: [.macOS(.v13)],
    products: products,
    targets: targets
)
