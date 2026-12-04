// LemuniDrive macOS 客户端入口。
//   LemuniDrive                     正常启动（确保守护进程在运行 → 握手 → 主窗口与菜单栏）
//   LemuniDrive --selftest <目录>   离屏自测：临时数据目录 + 真实守护进程，每页中英文与深浅色各出一张 PNG 与 report.json
//   LemuniDrive --version           打印版本
import AppKit
import LemuniDriveKit

signal(SIGPIPE, SIG_IGN)

let args = CommandLine.arguments
if args.contains("--version") {
    print("LemuniDrive \(App.version) (\(App.build))")
    exit(0)
}

let app = NSApplication.shared
if let i = args.firstIndex(of: "--selftest") {
    let out = i + 1 < args.count ? args[i + 1] : "selftest-out"
    App.selftest = true
    // 自测：窗口绝不上屏（激活策略 .prohibited，窗口不 orderFront，desktop.md §11）
    app.setActivationPolicy(.prohibited)
    let d = SelfTestDelegate(outDir: out)
    app.delegate = d
    withExtendedLifetime(d) { app.run() }
} else {
    // 单实例：同一用户已有界面在运行时激活它后退出（desktop.md §3）
    let me = ProcessInfo.processInfo.processIdentifier
    if let other = NSRunningApplication.runningApplications(withBundleIdentifier: App.bundleID).first(where: { $0.processIdentifier != me }) {
        other.activate()
        exit(0)
    }
    app.setActivationPolicy(.regular)
    let d = AppDelegate()
    app.delegate = d
    withExtendedLifetime(d) { app.run() }
}
