import AppKit
import LemuniDriveKit

/// 启动与握手（docs/desktop.md §3、§4.3）：连得上就握手；连不上就用安装包里的内核 `daemon --detach` 拉起，
/// 拉起后重新连接并握手（界面自己只重试一次）；握手结果决定进入主界面、横条提示还是整窗说明。
enum BootResult {
    case ready
    /// 整窗说明（不进入主界面）：标题、原因、可用的处理办法。
    case blocked(kind: String, message: String, detail: String)
}

enum Boot {
    static func connect(allowStart: Bool = true) async -> BootResult {
        let st = AppState.shared
        do {
            let h = try await Hello.perform(st.local, version: App.version, corePath: st.corePath)
            return await accept(h, allowRestart: allowStart)
        } catch let e as ChannelError {
            if case .pathTooLong = e { return .blocked(kind: "failed", message: errText(e), detail: "") }
            if DaemonControl.lockHeld(dataDir: st.dataDir) {
                // daemon.lock 被占而通道连不上：守护进程卡死
                return .blocked(kind: "unresponsive", message: tr("boot.unresponsive"), detail: errText(e))
            }
            guard allowStart else { return .blocked(kind: "stopped", message: tr("boot.stopped"), detail: "") }
            return await startAndConnect()
        } catch {
            return .blocked(kind: "failed", message: tr("boot.failed"), detail: errText(error))
        }
    }

    static func startAndConnect() async -> BootResult {
        let st = AppState.shared
        guard let core = st.corePath else {
            return .blocked(kind: "nocore", message: tr("boot.nocore"), detail: st.dataDir)
        }
        do {
            try await DaemonControl.start(core: core, dataDir: st.dataDir, extraSockets: st.extraSockets)
        } catch {
            return .blocked(kind: "failed", message: tr("boot.start_failed"), detail: errText(error))
        }
        return await connect(allowStart: false)
    }

    static func accept(_ h: Hello, allowRestart: Bool) async -> BootResult {
        let st = AppState.shared
        st.hello = h
        switch h.action {
        case "upgrade_client":
            return .blocked(kind: "upgrade_client", message: tr("boot.upgrade_client"), detail: h.message)
        case "upgrade_daemon":
            return .blocked(kind: "upgrade_daemon", message: tr("boot.upgrade_daemon", ["version": h.version]), detail: h.message)
        case "restart_daemon":
            if !h.compatible {
                // 本安装包的旧内核且协议不兼容：直接重启，不进主界面
                guard allowRestart else { return .blocked(kind: "failed", message: tr("boot.restart_failed"), detail: h.message) }
                return await restartDaemon()
            }
            st.needsRestart = true
        default:
            st.needsRestart = false
        }
        st.info = (try? await st.local.get("/info")) ?? .null
        return .ready
    }

    /// 重新启动后台服务：/daemon/stop → 等 socket 消失 → 拉起 → 握手。
    static func restartDaemon() async -> BootResult {
        let st = AppState.shared
        st.stopEvents()
        _ = try? await st.local.post("/daemon/stop")
        _ = await DaemonControl.waitGone(socket: st.socketPath)
        return await startAndConnect()
    }

    /// 强制重新启动：结束占着 daemon.lock 的进程后重新拉起（守护进程卡死时）。
    static func forceRestart() async -> BootResult {
        let st = AppState.shared
        for pid in await DaemonControl.lockHolders(dataDir: st.dataDir) { kill(pid, SIGTERM) }
        try? await Task.sleep(nanoseconds: 1_500_000_000)
        for pid in await DaemonControl.lockHolders(dataDir: st.dataDir) { kill(pid, SIGKILL) }
        try? await Task.sleep(nanoseconds: 300_000_000)
        try? FileManager.default.removeItem(atPath: st.socketPath)
        return await startAndConnect()
    }
}
