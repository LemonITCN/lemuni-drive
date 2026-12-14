import AppKit
import LemuniDriveKit

/// 自测用的升级接口：固定数据，不联网（docs/desktop.md §10）。
nonisolated struct UpdateFixture: UpdateService {
    enum Mode: Sendable { case checking, available, downloading, ready, upToDate, manual }
    let mode: Mode

    static let notes = """
    ## LemuniDrive 0.1.4

    无头版（命令行 + 交互式菜单 + 守护进程 + Web 端 + MCP），单个静态程序，解压即用：

    ```sh
    tar -xzf lemuni-drive-0.1.4-linux-amd64.tar.gz
    sudo install lemuni-drive-0.1.4-linux-amd64/lemuni-drive /usr/local/bin/
    lemuni-drive            # 交互式菜单
    ```

    macOS 客户端：`LemuniDrive-0.1.4-macos-universal.dmg`（macOS 13 起，Apple 芯片与 Intel 通用）。
    安装包用项目自己的证书签名（未经苹果公证），第一次打开时在「应用程序」里右键 LemuniDrive 选「打开」，
    或在「系统设置 → 隐私与安全性」里点「仍要打开」。

    ### 新功能

    - **访问链接**：腾讯云 COS、阿里云 OSS、S3 生成带签名或公开的访问链接，自动发现 CDN 与自定义域名
    - 文件夹批量导出访问链接（文本 / CSV）
    - 「我的分享」：查看、复制、取消各网盘的分享

    校验：`sha256sum -c SHA256SUMS`；SHA256SUMS.sig 是 Ed25519 签名，详见 [发布页](https://github.com/LemonITCN/lemuni-drive/releases)。
    """

    private func base() -> JSON {
        ["available": true, "latest": "0.1.4", "current": "0.1.3", "checked_at": "2026-12-14T09:30:00Z", "can_install": true,
         "notes": JSON(Self.notes), "url": "https://github.com/LemonITCN/lemuni-drive/releases/tag/v0.1.4", "download": ["state": "idle"]]
    }

    func status() async throws -> JSON {
        var j = base()
        switch mode {
        case .checking, .available: break
        case .downloading: j["download"] = ["state": "downloading", "version": "0.1.4", "total": 48_200_000, "done": 19_600_000]
        case .ready: j["download"] = ["state": "ready", "version": "0.1.4"]
        case .upToDate: j = ["available": false, "latest": "0.1.4", "current": "0.1.4", "checked_at": "2026-12-14T09:30:00Z", "download": ["state": "idle"]]
        case .manual:
            j["can_install"] = false
            j["reason"] = JSON(KitText.english ? "This copy is not in Applications, so it can't update itself. Download the new version from the release page."
                                               : "当前程序不在「应用程序」里，不能自动替换。请到下载页下载新版本。")
        }
        return j
    }

    func check() async throws -> JSON {
        if mode == .checking { try await Task.sleep(nanoseconds: 120_000_000_000) }
        return try await status()
    }

    func download() async throws -> JSON { try await status() }
    func cancelDownload() async throws -> JSON { try await status() }
}

extension SelfTest {
    /// 「软件更新」对话框的各个状态（检查中、有新版本并排版版本说明、下载中、已下载、已是最新、只能去下载页）。
    static func updateDialogs() async {
        await sheet(UpdateSheet(service: UpdateFixture(mode: .checking), check: true), "25a-update-checking", wait: 300)
        for (m, name) in [(UpdateFixture.Mode.available, "25b-update-available"), (.downloading, "25c-update-downloading"),
                          (.ready, "25d-update-ready"), (.upToDate, "25e-update-latest"), (.manual, "25f-update-manual")] {
            let s = UpdateSheet(service: UpdateFixture(mode: m), check: m == .upToDate)
            await sheet(s, name, wait: 500)
        }
    }
}
