// swift-tools-version:5.10
// LemuniDrive iOS / iPadOS 的公共逻辑（只依赖 Foundation / FileProvider，可在 macOS 上 swift test）。
//
//   LemuniDriveKit          接口客户端、进程内通道与 socket 通道、内核主控协调、socket 服务端、驱动表单、内嵌登录页判定等纯逻辑
//   LemuniDriveFPKit        File Provider 的标识 / 锚点 / 冲突映射与 /api/v1/fp/* 客户端（复制自 lemuni-drive-macos/FileProvider/Sources/Kit，改成可注入传输层）
//   LemuniDriveFPBridge     把 LemuniDriveKit 的通道接到 LemuniDriveFPKit 的传输层接口
//   LemuniDriveFPExtension  NSFileProviderReplicatedExtension 的实现（iOS 16 / macOS 13 都能编译，扩展目标继承其中的主类）
//   LemuniDriveUI           界面组件（纯 SwiftUI，按 docs/design.md 的令牌画卡片、列表、侧栏、外观设置等；iOS 与 macOS 都能编译）
//   lemuni-ios-selftest     macOS 上用 ImageRenderer 离屏渲染关键界面为 PNG（swift run lemuni-ios-selftest --selftest <目录>）
//
// App 与 File Provider 扩展由 LemuniDrive.xcodeproj 构建，作为本地包引用这里的产品；内核 XCFramework
// （dist/mobile/ios/LemuniDriveCore.xcframework）只由 Xcode 工程链接，本包不依赖它，测试用假的内核。
import PackageDescription

let modular: [SwiftSetting] = [.define("LEMUNI_FP_MODULAR")]

let package = Package(
    name: "LemuniDriveIOS",
    platforms: [.iOS(.v16), .macOS(.v13)],
    products: [
        .library(name: "LemuniDriveKit", targets: ["LemuniDriveKit"]),
        .library(name: "LemuniDriveFPKit", targets: ["LemuniDriveFPKit"]),
        .library(name: "LemuniDriveFPBridge", targets: ["LemuniDriveFPBridge"]),
        .library(name: "LemuniDriveFPExtension", targets: ["LemuniDriveFPExtension"]),
        .library(name: "LemuniDriveUI", targets: ["LemuniDriveUI"]),
        .executable(name: "lemuni-ios-selftest", targets: ["LemuniDriveSelftest"]),
    ],
    targets: [
        .target(name: "LemuniDriveKit", path: "Sources/LemuniDriveKit"),
        .target(name: "LemuniDriveFPKit", path: "Sources/LemuniDriveFPKit"),
        .target(name: "LemuniDriveUI", dependencies: ["LemuniDriveKit"], path: "Sources/LemuniDriveUI"),
        .executableTarget(name: "LemuniDriveSelftest", dependencies: ["LemuniDriveKit", "LemuniDriveUI"], path: "Sources/LemuniDriveSelftest"),
        .target(
            name: "LemuniDriveFPBridge",
            dependencies: ["LemuniDriveKit", "LemuniDriveFPKit"],
            path: "Sources/LemuniDriveFPBridge"
        ),
        .target(
            name: "LemuniDriveFPExtension",
            dependencies: ["LemuniDriveFPKit"],
            path: "Sources/LemuniDriveFPExtension",
            swiftSettings: modular,
            linkerSettings: [.linkedFramework("FileProvider"), .linkedFramework("UniformTypeIdentifiers")]
        ),
        .testTarget(
            name: "LemuniDriveKitTests",
            dependencies: ["LemuniDriveKit"],
            path: "Tests/LemuniDriveKitTests"
        ),
        .testTarget(
            name: "LemuniDriveFPTests",
            dependencies: ["LemuniDriveKit", "LemuniDriveFPKit", "LemuniDriveFPBridge", "LemuniDriveFPExtension"],
            path: "Tests/LemuniDriveFPTests"
        ),
    ]
)
