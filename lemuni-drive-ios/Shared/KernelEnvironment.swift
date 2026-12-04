import Foundation
import LemuniDriveKit
import Security

// App 与 File Provider 扩展共同的运行环境：App Group 容器、数据目录、socket、主密钥（钥匙串）、内核启动参数。
//
//   数据目录   <App Group 容器>/LemuniDrive        App 与扩展共用（同一时间只有一个进程持有内核，见 KernelCoordinator）
//   socket     <App Group 容器>/k.sock             持有内核的一方在这里监听（路径过长时改用 /tmp，见 SocketPath）
//   主密钥     钥匙串（kSecAttrAccessibleAfterFirstUnlock，App 与扩展共用钥匙串访问组），数据目录里不留 master.key
//
// 没有 App Group（未签名的模拟器构建）时退回 App 自己的 Application Support，扩展此时无法接入（「文件」App 里不可用）。

enum KernelEnvironment {
    static let defaultAppGroup = "group.cn.lemonit.lemunidrive"

    static var appGroup: String {
        (Bundle.main.object(forInfoDictionaryKey: "LemuniDriveAppGroup") as? String).flatMap { $0.isEmpty ? nil : $0 } ?? defaultAppGroup
    }

    /// App Group 容器；拿不到时为 nil。
    static let groupContainer: URL? = FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: appGroup)

    /// 是否与扩展共享数据（App Group 可用）。
    static var shared: Bool { groupContainer != nil }

    static var container: URL {
        if let g = groupContainer { return g }
        let base = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
        try? FileManager.default.createDirectory(at: base, withIntermediateDirectories: true)
        return base
    }

    static var dataDir: URL { container.appendingPathComponent("LemuniDrive", isDirectory: true) }

    static var socketPath: String { SocketPath.make(container: container) }

    /// 内核启动参数（spec §14.3 Options）。
    static func optionsJSON() -> String {
        var o: [String: Any] = ["log_level": "info", "timezone": TimeZone.current.identifier]
        if let key = MasterKey.load(dataDir: dataDir) { o["master_key"] = key }
        let d = (try? JSONSerialization.data(withJSONObject: o)) ?? Data("{}".utf8)
        return String(decoding: d, as: UTF8.self)
    }

    static func makeCoordinator(label: String, prefersHost: Bool) -> KernelCoordinator {
        KernelCoordinator(dataDir: dataDir.path, socketPath: socketPath, engine: LMDEngine.shared, label: label,
                          prefersHost: prefersHost, options: { optionsJSON() })
    }
}

/// 主密钥（spec §4.1 master.key 的钥匙串版本）。
///
/// - 钥匙串里已有：直接用；
/// - 钥匙串里没有、数据目录里也还没有数据：生成 32 字节随机数存进钥匙串；
/// - 数据目录里已经有 master.key 或元数据库（例如钥匙串不可用时建的库）：不用钥匙串，沿用文件，避免换钥匙导致凭据解不开。
enum MasterKey {
    static let service = "cn.lemonit.lemunidrive.master-key"
    static let account = "default"

    static func load(dataDir: URL) -> String? {
        if let k = read() { return k }
        let fm = FileManager.default
        if fm.fileExists(atPath: dataDir.appendingPathComponent("master.key").path)
            || fm.fileExists(atPath: dataDir.appendingPathComponent("lemuni-drive.db").path) {
            return nil
        }
        var bytes = [UInt8](repeating: 0, count: 32)
        guard SecRandomCopyBytes(kSecRandomDefault, bytes.count, &bytes) == errSecSuccess else { return nil }
        let key = Data(bytes).base64EncodedString()
        return write(key) ? key : nil
    }

    static func read() -> String? {
        let q: [String: Any] = [kSecClass as String: kSecClassGenericPassword, kSecAttrService as String: service,
                                kSecAttrAccount as String: account, kSecReturnData as String: true,
                                kSecMatchLimit as String: kSecMatchLimitOne]
        var out: CFTypeRef?
        guard SecItemCopyMatching(q as CFDictionary, &out) == errSecSuccess, let d = out as? Data else { return nil }
        return String(data: d, encoding: .utf8)
    }

    static func write(_ key: String) -> Bool {
        let q: [String: Any] = [kSecClass as String: kSecClassGenericPassword, kSecAttrService as String: service,
                                kSecAttrAccount as String: account, kSecValueData as String: Data(key.utf8),
                                kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlock]
        let st = SecItemAdd(q as CFDictionary, nil)
        return st == errSecSuccess
    }
}
