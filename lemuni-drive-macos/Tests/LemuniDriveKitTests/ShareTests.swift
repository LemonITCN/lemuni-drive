import XCTest
@testable import LemuniDriveKit

/// 分享链接（spec §8.4）：请求体、提取码预填、错误归类、勾选树。
final class ShareTests: XCTestCase {
    func testInspectBodyOmitsEmpty() {
        let b = ShareInspectRequest(text: "t").body
        XCTAssertEqual(b, ["text": "t"])
        let full = ShareInspectRequest(text: "t", password: "ab12", index: 1, path: "/a", cursor: "c", depth: 1, maxEntries: 200, via: "Baidu").body
        XCTAssertEqual(full["password"].str, "ab12")
        XCTAssertEqual(full["index"].int, 1)
        XCTAssertEqual(full["path"].str, "/a")
        XCTAssertEqual(full["cursor"].str, "c")
        XCTAssertEqual(full["depth"].int, 1)
        XCTAssertEqual(full["max_entries"].int, 200)
        XCTAssertEqual(full["via_storage"].str, "Baidu")
    }

    func testSaveBodyAllVersusPaths() {
        let a = ShareSaveRequest(text: "t", all: true, target: "/Baidu/x").body
        XCTAssertTrue(a["all"].bool)
        XCTAssertTrue(a["paths"].isNull)
        XCTAssertEqual(a["conflict"].str, "rename")
        let p = ShareSaveRequest(text: "t", password: "", paths: ["/a", "/b"], target: "/Ali/y", conflict: "skip", via: "Baidu").body
        XCTAssertEqual(p["paths"].stringArray, ["/a", "/b"])
        XCTAssertTrue(p["all"].isNull)
        XCTAssertTrue(p["password"].isNull)
        XCTAssertEqual(p["via_storage"].str, "Baidu")
        XCTAssertEqual(p["conflict"].str, "skip")
    }

    func testPasswordFromText() {
        XCTAssertEqual(ShareText.password(in: "链接: https://pan.baidu.com/s/1AbC-dEf 提取码: x7k2 复制这段内容后打开百度网盘"), "x7k2")
        XCTAssertEqual(ShareText.password(in: "https://pan.baidu.com/s/1AbC?pwd=q9w8"), "q9w8")
        XCTAssertEqual(ShareText.password(in: "pan.quark.cn/s/abcdef 密码：ZXCV"), "ZXCV")
        XCTAssertEqual(ShareText.password(in: "「分享」https://www.alipan.com/s/Gy8aBc 提取码：9k1m 点击链接保存"), "9k1m")
        XCTAssertNil(ShareText.password(in: "https://www.alipan.com/s/Gy8aBc"))
        // 超出地址后 60 个字符的不算
        XCTAssertNil(ShareText.password(in: "https://pan.baidu.com/s/1x " + String(repeating: "字", count: 70) + " 提取码 abcd"))
        XCTAssertNil(ShareText.password(in: "没有链接 提取码 abcd"))
    }

    func testMayContainLink() {
        XCTAssertTrue(ShareText.mayContainLink("看看 pan.baidu.com/s/1abc"))
        XCTAssertTrue(ShareText.mayContainLink("https://www.123pan.com/s/abc-def"))
        XCTAssertFalse(ShareText.mayContainLink("hello world"))
        XCTAssertFalse(ShareText.mayContainLink(""))
        XCTAssertFalse(ShareText.mayContainLink(String(repeating: "a", count: 9000) + " pan.baidu.com/s/1"))
    }

    func testProblemClassify() {
        let pw = APIError(status: 403, code: "share_password_required", message: "")
        XCTAssertEqual(ShareProblem.classify(pw, passwordSent: false), .passwordRequired)
        XCTAssertEqual(ShareProblem.classify(pw, passwordSent: true), .passwordWrong)
        XCTAssertEqual(ShareProblem.classify(APIError(status: 410, code: "share_unavailable", message: "过期"), passwordSent: false), .unavailable("过期"))
        XCTAssertEqual(ShareProblem.classify(APIError(status: 403, code: "verification_required", message: "m"), passwordSent: false), .verification("m"))
        XCTAssertEqual(ShareProblem.classify(APIError(status: 501, code: "not_supported", message: "n"), passwordSent: false), .noStorage("n"))
        XCTAssertEqual(ShareProblem.classify(APIError(status: 429, code: "rate_limited", message: "r"), passwordSent: false), .rateLimited("r"))
    }

    private func entry(_ path: String, dir: Bool = false, size: Int64 = 0) -> JSON {
        ["path": JSON(path), "name": JSON(String(path.split(separator: "/").last ?? "")), "is_dir": JSON(dir), "size": JSON(dir ? -1 : size)]
    }

    func testTreeCheckAndSplit() {
        let t = ShareTree()
        let top = t.append([entry("/A", dir: true), entry("/b.txt", size: 10), entry("/c.mp4", size: 100)], to: t.root, next: nil)
        let a = top[0]
        let inner = t.append([entry("/A/1.txt", size: 1), entry("/A/2.txt", size: 2), entry("/A/3.txt", size: 3)], to: a, next: nil)

        t.set(a, on: true)
        XCTAssertEqual(t.selectedPaths(), ["/A"])
        XCTAssertEqual(t.state(inner[1]), .on)
        XCTAssertEqual(t.summary(), ShareTree.Summary(items: 1, dirs: 1, size: 6, exact: true))

        // 在已勾选的目录里取消一项：目录拆成其余已加载的项
        t.set(inner[1], on: false)
        XCTAssertEqual(t.selectedPaths(), ["/A/1.txt", "/A/3.txt"])
        XCTAssertEqual(t.state(a), .mixed)

        // 再勾回来：全部子项都勾上，合并回目录
        t.set(inner[1], on: true)
        XCTAssertEqual(t.selectedPaths(), ["/A"])

        // 全部顶层都勾上 → 根整体勾选 = 全选
        t.set(top[1], on: true)
        t.set(top[2], on: true)
        XCTAssertTrue(t.allSelected)
        XCTAssertEqual(t.summary().size, 116)

        // 全选后取消一个顶层项
        t.set(top[2], on: false)
        XCTAssertFalse(t.allSelected)
        XCTAssertEqual(t.selectedPaths(), ["/A", "/b.txt"])
        XCTAssertEqual(t.state(t.root), .mixed)
    }

    func testTreeNoMergeWithMorePages() {
        let t = ShareTree()
        let top = t.append([entry("/x", size: 5), entry("/y", size: 7)], to: t.root, next: "page2")
        t.set(top[0], on: true)
        t.set(top[1], on: true)
        // 还有下一页：不能当成全选
        XCTAssertFalse(t.allSelected)
        XCTAssertEqual(t.selectedPaths(), ["/x", "/y"])
        t.setAll(true)
        XCTAssertTrue(t.allSelected)
        XCTAssertFalse(t.summary().exact)
        t.setAll(false)
        XCTAssertEqual(t.selectedPaths(), [])
        XCTAssertEqual(t.summary().items, 0)
    }

    func testUnloadedDirSizeIsNotExact() {
        let t = ShareTree()
        let top = t.append([entry("/D", dir: true), entry("/f", size: 3)], to: t.root, next: nil)
        t.set(top[0], on: true)
        let s = t.summary()
        XCTAssertEqual(s.items, 1)
        XCTAssertEqual(s.dirs, 1)
        XCTAssertFalse(s.exact)
        XCTAssertEqual(storageName(of: "/Baidu/来自分享"), "Baidu")
        XCTAssertEqual(storageName(of: "/"), "")
    }
}
