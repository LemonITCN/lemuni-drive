// swift-tools-version:6.0
// LemuniDrive 的 macOS File Provider 扩展（docs/desktop.md §9.2、spec §9.2）。
//
// 目录约定（两种构建方式都支持）：
//   Sources/Kit        本机控制通道客户端（Unix socket 上的 HTTP/1.1）、/api/v1/fp/* 模型、标识 / 锚点 / 冲突等纯逻辑（只依赖 Foundation）
//   Sources/Extension  NSFileProviderReplicatedExtension 的实现（条目、枚举、下载、上传、冲突、保留 / 释放）
//   Sources/Main       扩展入口 main.swift（交给 NSExtensionMain）
//   Shared             主程序用的域管理（登记 / 移除 / 对账域、收到 fp.changed 时通知系统、保留 / 释放空间）
//   Info.plist、LemuniDriveFileProvider.entitlements、LemuniDrive.host.entitlements、Resources/*.lproj   打包用
//
// 1. 本包（swift build / swift test / FileProvider/build.sh）：Kit、Extension、Main、Shared 各是一个模块，便于单元测试；
//    跨模块的 import 用编译条件 LEMUNI_FP_MODULAR 打开。
// 2. 主程序的 Package.swift 把整个 FileProvider/Sources 当作一个可执行目标（单模块，不定义 LEMUNI_FP_MODULAR），
//    同样能编出扩展；主程序要用 Shared 时依赖本包的 LemuniDriveFPShared 产品。
import PackageDescription

let modular: [SwiftSetting] = [.define("LEMUNI_FP_MODULAR")]

let package = Package(
    name: "LemuniDriveFileProvider",
    platforms: [.macOS(.v13)],
    products: [
        .library(name: "LemuniDriveFPKit", targets: ["LemuniDriveFPKit"]),
        .library(name: "LemuniDriveFPShared", targets: ["LemuniDriveFPShared"]),
        .executable(name: "LemuniDriveFileProvider", targets: ["LemuniDriveFileProvider"]),
    ],
    targets: [
        .target(
            name: "LemuniDriveFPKit",
            path: "Sources/Kit"
        ),
        .target(
            name: "LemuniDriveFPExtension",
            dependencies: ["LemuniDriveFPKit"],
            path: "Sources/Extension",
            swiftSettings: modular,
            linkerSettings: [
                .linkedFramework("FileProvider"),
                .linkedFramework("UniformTypeIdentifiers"),
            ]
        ),
        .executableTarget(
            name: "LemuniDriveFileProvider",
            dependencies: ["LemuniDriveFPExtension"],
            path: "Sources/Main",
            swiftSettings: modular
        ),
        .target(
            name: "LemuniDriveFPShared",
            dependencies: ["LemuniDriveFPKit"],
            path: "Shared",
            linkerSettings: [.linkedFramework("FileProvider")]
        ),
        .testTarget(
            name: "LemuniDriveFPTests",
            dependencies: ["LemuniDriveFPKit", "LemuniDriveFPExtension", "LemuniDriveFPShared"],
            path: "Tests/LemuniDriveFPTests"
        ),
    ]
)
