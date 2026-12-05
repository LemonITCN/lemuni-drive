import AppKit
import LemuniDriveKit

/// 自测用的分享接口：固定数据，不联网（内核 /shares/* 由另一工作流实现；接口形状见 spec §8.4「接口」）。
nonisolated struct ShareFixture: ShareService {
    enum Mode: Sendable { case ok, hang, password, unavailable, verification, noStorage, anonymous }
    let mode: Mode

    private var en: Bool { KitText.english }

    func parse(text: String) async throws -> JSON {
        if text.contains("xunlei") {
            return ["links": [["provider": "xunlei", "provider_name": JSON(en ? "Xunlei Drive" : "迅雷云盘"), "supported": false,
                               "url": "https://pan.xunlei.com/s/VNdemo", "id": "VNdemo", "has_password": false, "sub_path": ""]]]
        }
        return ["links": [["provider": "baidu", "provider_name": JSON(en ? "Baidu Netdisk" : "百度网盘"), "supported": true,
                           "url": "https://pan.baidu.com/s/1LmDemoShare", "id": "1LmDemoShare", "has_password": JSON(text.contains("提取码")),
                           "sub_path": ""]]]
    }

    func inspect(_ req: ShareInspectRequest) async throws -> JSON {
        switch mode {
        case .hang:
            try await Task.sleep(nanoseconds: 120_000_000_000)
        case .password:
            throw APIError(status: 403, code: "share_password_required", message: "")
        case .unavailable:
            throw APIError(status: 410, code: "share_unavailable", message: "")
        case .verification:
            throw APIError(status: 403, code: "verification_required", message: "")
        case .noStorage:
            throw APIError(status: 501, code: "not_supported", message: "")
        case .ok, .anonymous:
            break
        }
        let path = req.path ?? "/"
        var r: JSON = [
            "provider": "baidu", "provider_name": JSON(en ? "Baidu Netdisk" : "百度网盘"),
            "link": "https://pan.baidu.com/s/1LmDemoShare",
            "info": ["title": JSON(en ? "2026 Course Materials" : "2026 课程资料合集"), "owner": "lemon***", "created": "2026-11-28T09:30:00Z",
                     "expires": "2026-12-12T09:30:00Z", "file_count": 128, "total_size": 3_418_000_000],
            "path": JSON(path), "truncated": false,
            "opened_via": JSON(mode == .anonymous ? "anonymous" : "Baidu"),
            "can_save_to": mode == .anonymous ? [] : ["Baidu"],
        ]
        let t = "2026-11-20T08:00:00Z"
        func f(_ name: String, _ size: Int64) -> JSON {
            ["path": JSON((path == "/" ? "" : path) + "/" + name), "name": JSON(name), "is_dir": false, "size": JSON(size), "mod_time": JSON(t), "id": JSON(name)]
        }
        func d(_ name: String) -> JSON {
            ["path": JSON((path == "/" ? "" : path) + "/" + name), "name": JSON(name), "is_dir": true, "size": -1, "mod_time": JSON(t), "id": JSON(name)]
        }
        var entries: [JSON] = []
        var next = ""
        if path == "/" {
            entries = [d(en ? "Lectures" : "课程讲义"), d(en ? "Source Code" : "项目源码"), f(en ? "2026 Annual Report.pdf" : "2026 年度报告.pdf", 18_400_000),
                       f(en ? "Demo Video.mp4" : "演示视频.mp4", 1_240_000_000), f(en ? "Photos.zip" : "照片合集.zip", 862_000_000)]
        } else if req.cursor == nil {
            entries = (1...6).map { f(String(format: en ? "Lecture %02d.pdf" : "第 %02d 讲.pdf", $0), Int64(2_100_000 + $0 * 310_000)) }
            next = "p2"
        } else {
            entries = (7...8).map { f(String(format: en ? "Lecture %02d.pdf" : "第 %02d 讲.pdf", $0), Int64(2_100_000 + $0 * 310_000)) }
        }
        r["entries"] = JSON.array(entries)
        r["next_cursor"] = JSON(next)
        r["stats"] = ["files": JSON(entries.filter { !$0["is_dir"].bool }.count), "dirs": JSON(entries.filter { $0["is_dir"].bool }.count), "size": 0]
        return r
    }

    func save(_ req: ShareSaveRequest) async throws -> JSON {
        ["task": ["id": "selftest-share", "state": "queued", "spec": ["kind": "share_save", "dst": JSON(req.target)]]]
    }
}

extension SelfTest {
    /// 打开分享链接对话框的各状态（spec §8.4「界面」）。
    static func shareDialogs() async {
        let text = "链接: https://pan.baidu.com/s/1LmDemoShare 提取码: x7k2 复制这段内容后打开百度网盘"
        func make(_ mode: ShareFixture.Mode, _ t: String = text) -> ShareOpenSheet {
            ShareOpenSheet(text: t, suggestedTarget: nil, service: ShareFixture(mode: mode))
        }
        await sheet(ShareOpenSheet(text: "", service: ShareFixture(mode: .ok)), "20-share-empty")
        await sheet(make(.hang), "20a-share-loading", wait: 400)

        let vc = make(.ok)
        _ = vc.view
        _ = await wait(5) { vc.isLoaded }
        await vc.expand(L10n.isZh ? "/课程讲义" : "/Lectures")
        await sheet(vc, "20b-share-tree", wait: 400)
        let lecture = L10n.isZh ? "/课程讲义/第 02 讲.pdf" : "/Lectures/Lecture 02.pdf"
        let video = L10n.isZh ? "/演示视频.mp4" : "/Demo Video.mp4"
        let code = L10n.isZh ? "/项目源码" : "/Source Code"
        vc.check([lecture, video, code])
        await sheet(vc, "20c-share-selected", reuse: true)
        vc.setTarget("/Workspace/Inbox")
        await sheet(vc, "20d-share-cross", reuse: true)

        await sheet(make(.password, "https://pan.baidu.com/s/1LmDemoShare"), "20e-share-password", wait: 400)
        await sheet(make(.unavailable), "20f-share-unavailable", wait: 400)
        await sheet(make(.ok, "迅雷云盘分享 https://pan.xunlei.com/s/VNdemo"), "20g-share-unsupported", wait: 400)
        await sheet(make(.verification), "20h-share-verification", wait: 400)
        await sheet(make(.noStorage), "20i-share-no-storage", wait: 400)
        await sheet(make(.anonymous), "20j-share-anonymous", wait: 500)
    }
}
