import Foundation
import XCTest
@testable import LemuniDriveKit

/// 分享链接：本地提取码识别、勾选目录树、对话框状态机（假的 /shares/* 接口）。
final class ShareTests: XCTestCase {
    // MARK: 文本

    func testPasswordDetection() {
        XCTAssertEqual(ShareText.password(in: "链接: https://pan.baidu.com/s/1AbC 提取码: 7k2q 复制这段内容"), "7k2q")
        XCTAssertEqual(ShareText.password(in: "https://pan.baidu.com/s/1AbC?pwd=ab12 提取码: zzzz"), "ab12")
        XCTAssertEqual(ShareText.password(in: "pan.quark.cn/s/3f9a0c 访问码：Xy9Z"), "Xy9Z")
        XCTAssertEqual(ShareText.password(in: "https://www.alipan.com/s/AbCdE  code=q1w2e3"), "q1w2e3")
        XCTAssertEqual(ShareText.password(in: "https://www.123pan.com/s/abc-def"), "")
        // 超出地址后 60 个字符的不算
        XCTAssertEqual(ShareText.password(in: "https://pan.baidu.com/s/1AbC " + String(repeating: "啊", count: 70) + " 提取码 7k2q"), "")
        // 只有提取码一行
        XCTAssertEqual(ShareText.password(in: "提取码：8fj2"), "8fj2")
        XCTAssertTrue(ShareText.mayContainLink("看看这个 pan.baidu.com/s/1AbC"))
        XCTAssertTrue(ShareText.mayContainLink("https://x.y"))
        XCTAssertFalse(ShareText.mayContainLink("只是一段文字"))
        XCTAssertEqual(ShareText.clean("a\u{202E}b\nc"), "abc")
    }

    // MARK: 勾选树

    private func n(_ p: String, dir: Bool = false, size: Int64 = 10) -> ShareNode { ShareNode(path: p, name: Paths.base(p), isDir: dir, size: size) }

    private func sampleTree() -> ShareTree {
        var t = ShareTree(root: "/")
        t.receive(dir: "/", entries: [n("/a", dir: true), n("/b.txt", size: 100), n("/c.txt", size: 5)], next: "", append: false)
        t.receive(dir: "/a", entries: [n("/a/x.txt", size: 1), n("/a/y.txt", size: 2)], next: "", append: false)
        return t
    }

    func testToggleCollapseAndSplit() {
        var t = sampleTree()
        t.toggle("/a/x.txt")
        XCTAssertEqual(t.state("/a"), .mixed)
        XCTAssertEqual(t.state("/"), .mixed)
        t.toggle("/a/y.txt")
        // 子项全选合并成目录本身
        XCTAssertEqual(t.selection, ["/a"])
        XCTAssertEqual(t.state("/a/x.txt"), .on)
        t.toggle("/b.txt")
        t.toggle("/c.txt")
        XCTAssertTrue(t.allSelected)
        XCTAssertEqual(t.saveSelection.all, true)
        // 取消一个孙项：根拆成兄弟 + 目录拆成剩下的子项
        XCTAssertNil(t.toggle("/a/x.txt"))
        XCTAssertEqual(t.selection, ["/a/y.txt", "/b.txt", "/c.txt"])
        XCTAssertEqual(t.saveSelection.paths, ["/a/y.txt", "/b.txt", "/c.txt"])
        let s = t.summary()
        XCTAssertEqual(s.items, 3)
        XCTAssertEqual(s.bytes, 107)
        XCTAssertTrue(s.exact)
    }

    func testSplitNeedsFullListing() {
        var t = ShareTree(root: "/")
        t.receive(dir: "/", entries: [n("/a", dir: true), n("/b.txt")], next: "", append: false)
        t.receive(dir: "/a", entries: [n("/a/1"), n("/a/2")], next: "c2", append: false)
        t.toggle("/a")
        XCTAssertEqual(t.selection, ["/a"])
        // /a 还有下一页：取消其中一项前要先读完
        XCTAssertEqual(t.toggle("/a/1"), "/a")
        XCTAssertEqual(t.selection, ["/a"])
        t.receive(dir: "/a", entries: [n("/a/3")], next: "", append: true)
        XCTAssertNil(t.toggle("/a/1"))
        XCTAssertEqual(t.selection, ["/a/2", "/a/3"])
        XCTAssertEqual(t.children["/a"]?.count, 3)
    }

    func testSummaryWithUnloadedDirAndInfo() {
        var t = sampleTree()
        t.receive(dir: "/", entries: [n("/d", dir: true)], next: "", append: true)
        t.toggle("/d")
        t.toggle("/b.txt")
        let s = t.summary()
        XCTAssertEqual(s.items, 2)
        XCTAssertEqual(s.bytes, 100)
        XCTAssertFalse(s.exact)
        t.selectAll(true)
        let info = ShareInfo(fileCount: 9, totalSize: 999)
        XCTAssertEqual(t.summary(info: info).bytes, 999)
        XCTAssertEqual(t.summary(info: info).items, 9)
    }

    func testRows() {
        var t = sampleTree()
        XCTAssertEqual(t.rows.count, 3)
        t.expanded = ["/a"]
        XCTAssertEqual(t.rows.map(\.id), ["/a", "/a/x.txt", "/a/y.txt", "/b.txt", "/c.txt"])
        t.receive(dir: "/", entries: [], next: "more", append: true)
        XCTAssertEqual(t.rows.last?.id, "more:/")
        t.loading.insert("/")
        XCTAssertEqual(t.rows.last?.id, "loading:/")
    }

    // MARK: 对话框

    final class FakeService: ShareService, @unchecked Sendable {
        var links: [ShareLink] = [ShareLink(provider: "baidu", providerName: "百度网盘", supported: true, url: "https://pan.baidu.com/s/1x", hasPassword: true)]
        var inspectError: APIError?
        var inspects: [ShareInspectRequest] = []
        var saves: [ShareSaveRequest] = []
        var canSaveTo = ["百度网盘"]

        func parse(_ text: String) async throws -> [ShareLink] { text.contains("http") ? links : [] }

        func inspect(_ req: ShareInspectRequest) async throws -> ShareInspectResult {
            inspects.append(req)
            if let e = inspectError { throw e }
            let entries: [ShareNode] = req.path == "/"
                ? [ShareNode(path: "/课程", name: "课程", isDir: true), ShareNode(path: "/a.pdf", name: "a.pdf", isDir: false, size: 1000)]
                : [ShareNode(path: req.path + "/v.mp4", name: "v.mp4", isDir: false, size: 5000)]
            return ShareInspectResult(provider: "baidu", providerName: "百度网盘", link: "https://pan.baidu.com/s/1x",
                                      info: ShareInfo(title: "资料", fileCount: 2, totalSize: 6000), path: req.path, entries: entries,
                                      openedVia: "百度网盘", canSaveTo: canSaveTo)
        }

        func save(_ req: ShareSaveRequest) async throws -> JSON {
            saves.append(req)
            return ["id": "t1", "kind": "share_save", "state": "queued"]
        }
    }

    @MainActor
    func testDialogOpenBrowseSave() async throws {
        let svc = FakeService()
        let mem = ShareTargetMemory(defaults: nil)
        mem.remember("/百度网盘/转存/上次")
        let m = ShareDialogModel(service: svc, memory: mem)
        m.storages = [ShareStorage(name: "百度网盘", driver: "baidu"), ShareStorage(name: "阿里", driver: "aliyundrive")]
        m.start(text: "链接 https://pan.baidu.com/s/1x 提取码 ab12")
        try await waitUntil { m.phase == .ready }
        XCTAssertEqual(m.password, "ab12")
        XCTAssertEqual(svc.inspects.first?.password, "ab12")
        XCTAssertEqual(m.target, "/百度网盘/转存/上次")
        XCTAssertFalse(m.crossDrive)
        XCTAssertFalse(m.canSave)  // 还没选
        m.toggleExpand("/课程")
        try await waitUntil { m.tree.isLoaded("/课程") }
        XCTAssertEqual(svc.inspects.last?.path, "/课程")
        XCTAssertEqual(svc.inspects.last?.viaStorage, "百度网盘")
        m.toggle("/a.pdf")
        XCTAssertTrue(m.canSave)
        let task = await m.save()
        XCTAssertEqual(task?["kind"].str, "share_save")
        XCTAssertEqual(svc.saves.last?.paths, ["/a.pdf"])
        XCTAssertEqual(svc.saves.last?.target, "/百度网盘/转存/上次")
        XCTAssertEqual(svc.saves.last?.viaStorage, "")
        XCTAssertEqual(svc.saves.last?.body["conflict"].str, "rename")
        XCTAssertEqual(svc.saves.last?.body["password"].str, "ab12")

        // 跨网盘：目标是阿里云盘，经中转
        m.setTarget("/阿里/学习")
        XCTAssertTrue(m.crossDrive)
        XCTAssertEqual(m.relay, "百度网盘")
        m.selectAll(true)
        _ = await m.save()
        XCTAssertEqual(svc.saves.last?.all, true)
        XCTAssertEqual(svc.saves.last?.viaStorage, "百度网盘")
        XCTAssertEqual(mem.last(storage: "阿里"), "/阿里/学习")
    }

    @MainActor
    func testDialogErrors() async throws {
        let svc = FakeService()
        let m = ShareDialogModel(service: svc, memory: ShareTargetMemory(defaults: nil))
        svc.inspectError = APIError(status: 403, code: "share_password_required", message: "需要提取码")
        m.start(text: "https://pan.baidu.com/s/1x")
        try await waitUntil { if case .needsPassword(false, _) = m.phase { return true }; return false }
        m.password = "zzzz"
        svc.inspectError = APIError(status: 403, code: "share_password_required", message: "提取码错误")
        m.reopen()
        try await waitUntil { if case .needsPassword(true, _) = m.phase { return true }; return false }

        svc.inspectError = APIError(status: 410, code: "share_unavailable", message: "已失效")
        m.reopen()
        try await waitUntil { m.phase == .unavailable(message: "已失效") }

        svc.inspectError = APIError(status: 403, code: "verification_required", message: "请验证")
        m.reopen()
        try await waitUntil { m.phase == .verification(message: "请验证", url: "https://pan.baidu.com/s/1x") }

        svc.inspectError = APIError(status: 501, code: "not_supported", message: "请先添加一个已登录的百度网盘存储")
        m.reopen()
        try await waitUntil { if case .noStorage("baidu", _, _) = m.phase { return true }; return false }

        // 不支持的网盘
        svc.links = [ShareLink(provider: "lanzou", providerName: "蓝奏云", supported: false, url: "https://lanzoui.com/x")]
        m.start(text: "https://lanzoui.com/x")
        try await waitUntil { m.phase == .unsupported(name: "蓝奏云") }

        // 不是链接
        m.start(text: "只是文字")
        try await waitUntil { m.phase == .notLink }

        // 匿名打开、没有可转存的存储：只能看
        svc.links = [ShareLink(provider: "baidu", providerName: "百度网盘", supported: true, url: "https://pan.baidu.com/s/1x")]
        svc.inspectError = nil
        svc.canSaveTo = []
        m.start(text: "https://pan.baidu.com/s/1x")
        try await waitUntil { m.phase == .ready }
        XCTAssertTrue(m.readOnlyBrowse)
        m.selectAll(true)
        XCTAssertFalse(m.canSave)
    }

    @MainActor
    private func waitUntil(_ cond: @escaping () -> Bool, file: StaticString = #filePath, line: UInt = #line) async throws {
        for _ in 0..<200 {
            if cond() { return }
            try await Task.sleep(nanoseconds: 10_000_000)
        }
        XCTFail("等待超时", file: file, line: line)
    }
}
