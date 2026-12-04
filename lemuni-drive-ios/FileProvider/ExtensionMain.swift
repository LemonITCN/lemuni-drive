import FileProvider
import Foundation
import LemuniDriveFPBridge
import LemuniDriveFPExtension
import LemuniDriveFPKit
import LemuniDriveKit

// File Provider 扩展入口（「文件」App 里的 LemuniDrive 位置，spec §14.3）。
//
// 扩展经 KernelCoordinator 调用内核：App 在前台持有内核时经 App Group 里的 socket 调用 App；
// App 不在时扩展自己在进程里启动内核（同一个数据目录），空闲 20 秒后让出，App 回到前台时会请扩展让出。
// 主类逻辑在 LemuniDriveFPExtension（与 Mac 端同一份，单元测试在 Kit 包里跑）。

/// 进程内唯一的协调器（同一扩展进程里可能有多个域实例）。
enum ExtensionKernel {
    static let coordinator: KernelCoordinator = {
        let c = KernelEnvironment.makeCoordinator(label: "extension", prefersHost: false)
        c.idleRelease = 20
        return c
    }()

    static let client = FPClient(transport: ChannelFPTransport(channel: coordinator))
}

@objc(LemuniDriveFileProviderExtension)
final class LemuniDriveFileProviderExtension: FileProviderExtension, @unchecked Sendable {
    required init(domain: NSFileProviderDomain) {
        FileProviderExtension.makeBackend = { domain in
            DomainBackend(domainID: domain.identifier.rawValue, client: ExtensionKernel.client,
                          pins: PinStore(url: KernelEnvironment.container.appendingPathComponent("Library/fp-pins.json")))
        }
        super.init(domain: domain)
    }

    override func invalidate() {
        super.invalidate()
        // 系统让扩展失效时尽快释放内核（关闭数据库与文件锁）
        if ExtensionKernel.coordinator.currentRole == .host && !ExtensionKernel.coordinator.busy {
            ExtensionKernel.coordinator.release()
        }
    }
}
