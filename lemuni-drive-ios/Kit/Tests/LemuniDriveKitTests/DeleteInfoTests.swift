import Foundation
import XCTest
@testable import LemuniDriveKit

/// 删除确认：/fs/delete-info 解析、确认框按钮与说明、逐个删除。
final class DeleteInfoTests: XCTestCase {
    override func setUp() { KitText.english = false }
    override func tearDown() { KitText.english = false }

    private func info(_ mode: String, days: Int = 30, purge: Bool = true, items: [(String, String)]) -> DeleteInfo {
        let j: JSON = ["mode": JSON(mode), "days": JSON(days), "can_purge": JSON(purge),
                       "items": .array(items.map { ["path": JSON($0.0), "mode": JSON($0.1), "days": JSON(days), "can_purge": JSON(purge)] })]
        return DeleteInfo(json: j)
    }

    func testParse() {
        let i = info("mixed", days: 7, items: [("/baidu/a.txt", "native"), ("/oss/b.txt", "emulated")])
        XCTAssertEqual(i.mode, .mixed)
        XCTAssertEqual(i.days, 7)
        XCTAssertTrue(i.canPurge)
        XCTAssertEqual(i.items.map(\.mode), [.native, .emulated])
        XCTAssertEqual(i.items[1].path, "/oss/b.txt")
    }

    func testNative() {
        let p = DeletePlan(names: ["报告.pdf"], info: info("native", items: [("/baidu/报告.pdf", "native")]))
        XCTAssertTrue(p.showsTrash)
        XCTAssertTrue(p.showsPurge)
        XCTAssertFalse(p.showsInfo)
        XCTAssertEqual(p.infoText, "")
        XCTAssertEqual(p.title, "删除“报告.pdf”？")
        XCTAssertEqual(p.trashNote, "可在回收站恢复，保留 30 天")
        XCTAssertEqual(p.notice, "")
    }

    func testEmulated() {
        let p = DeletePlan(names: ["a", "b"], info: info("emulated", days: 14, items: [("/oss/a", "emulated"), ("/oss/b", "emulated")]))
        XCTAssertEqual(p.title, "删除 2 项？")
        XCTAssertTrue(p.showsInfo)
        XCTAssertEqual(p.emulatedStorages, ["oss"])
        XCTAssertTrue(p.infoText.hasPrefix("这个存储没有可用的自带回收站"))
        XCTAssertTrue(p.infoText.contains(".lemuni-trash"))
        XCTAssertTrue(p.infoText.contains("保留 14 天"))
    }

    func testMixedListsAtMostThreeStorages() {
        let p = DeletePlan(names: ["1", "2", "3", "4", "5", "6"], info: info("mixed", items: [
            ("/baidu/1", "native"), ("/oss/2", "emulated"), ("/s3/3", "emulated"), ("/oss/4", "emulated"), ("/cos/5", "emulated"), ("/r2/6", "emulated"),
        ]))
        XCTAssertTrue(p.showsInfo)
        XCTAssertEqual(p.emulatedStorages, ["oss", "s3", "cos", "r2"])
        XCTAssertTrue(p.infoText.hasPrefix("oss、s3、cos 等没有可用的自带回收站"))
        XCTAssertFalse(p.infoText.contains("r2"))
        KitText.english = true
        XCTAssertTrue(p.infoText.hasPrefix("oss, s3, cos and others have no usable built-in trash"))
    }

    func testMixedWithOffItems() {
        let p = DeletePlan(names: ["1", "2"], info: info("mixed", items: [("/baidu/1", "native"), ("/local/2", "off")]))
        XCTAssertTrue(p.showsTrash)
        XCTAssertFalse(p.showsInfo)
        XCTAssertTrue(p.trashNote.contains("1 项所在存储的回收站已关闭"))
    }

    func testOff() {
        let p = DeletePlan(names: ["x"], info: info("off", days: 0, items: [("/oss/x", "off")]))
        XCTAssertFalse(p.showsTrash)
        XCTAssertTrue(p.showsPurge)
        XCTAssertFalse(p.showsInfo)
        XCTAssertEqual(p.notice, "回收站已关闭，删除后无法恢复。")
        let q = DeletePlan(names: ["x"], info: info("off", days: 0, purge: false, items: [("/oss/x", "off")]))
        XCTAssertTrue(q.nothingAllowed)
        XCTAssertTrue(q.notice.contains("没有彻底删除的权限"))
    }

    func testNoPurgePermission() {
        let p = DeletePlan(names: ["x"], info: info("emulated", purge: false, items: [("/oss/x", "emulated")]))
        XCTAssertTrue(p.showsTrash)
        XCTAssertFalse(p.showsPurge)
        XCTAssertTrue(p.showsInfo)
    }

    func testInfoUnavailableStillOffersBoth() {
        let p = DeletePlan(names: ["x"], info: nil)
        XCTAssertTrue(p.showsTrash)
        XCTAssertTrue(p.showsPurge)
        XCTAssertFalse(p.showsInfo)
        XCTAssertEqual(p.trashNote, "可在回收站恢复")
        XCTAssertEqual(p.notice, "")
    }

    func testRunnerContinuesAfterFailure() async {
        struct Boom: Error {}
        var calls: [(String, Bool)] = []
        var seen: [Int] = []
        let out = await DeleteRunner.run(paths: ["/a/1", "/a/2", "/a/3"], permanent: true, delete: { p, perm in
            calls.append((p, perm))
            if p == "/a/2" { throw Boom() }
        }, message: { _ in "坏了" }, progress: { seen.append($0) })
        XCTAssertEqual(calls.map(\.0), ["/a/1", "/a/2", "/a/3"])
        XCTAssertTrue(calls.allSatisfy(\.1))
        XCTAssertEqual(seen, [1, 2, 3])
        XCTAssertEqual(out.done, ["/a/1", "/a/3"])
        XCTAssertEqual(out.failed, [.init(path: "/a/2", message: "坏了")])
        let s = out.summary(permanent: true)
        XCTAssertTrue(s.error)
        XCTAssertEqual(s.text, "已删除 2 项，“2”删除失败：坏了")
    }

    func testRunnerStopsOnCancel() async {
        var n = 0
        let out = await DeleteRunner.run(paths: ["/a", "/b", "/c"], permanent: false, delete: { _, _ in
            n += 1
            if n == 2 { throw CancellationError() }
        }, message: { _ in "" })
        XCTAssertTrue(out.cancelled)
        XCTAssertEqual(out.done, ["/a"])
        XCTAssertEqual(out.summary(permanent: false).text, "已取消，删除了 1 项")
    }

    func testSummaryText() {
        var o = DeleteOutcome()
        o.done = ["/a"]
        XCTAssertEqual(o.summary(permanent: false).text, "已移到回收站")
        o.done = ["/a", "/b"]
        XCTAssertEqual(o.summary(permanent: true).text, "已彻底删除 2 项")
        KitText.english = true
        XCTAssertEqual(o.summary(permanent: false).text, "2 items moved to Trash")
    }
}
