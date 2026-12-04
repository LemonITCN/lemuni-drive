import Foundation
import XCTest
@testable import LemuniDriveKit

/// App 与扩展两个进程共用一个数据目录：用两个 KernelCoordinator + 共享锁的假内核模拟。
final class CoordinatorTests: XCTestCase {
    var dir = ""
    var sock = ""
    let store = MemoryStore()

    override func setUp() {
        dir = "/tmp/fake-coord-\(UUID().uuidString)"
        sock = tempSocketPath()
    }

    func make(_ name: String, prefersHost: Bool) -> (KernelCoordinator, FakeEngine) {
        let e = FakeEngine(name: name) { [store] m, t, h, b in store.handle(m, t, h, b) }
        let c = KernelCoordinator(dataDir: dir, socketPath: sock, engine: e, label: name, prefersHost: prefersHost)
        return (c, e)
    }

    func info(_ c: KernelCoordinator) throws -> Int {
        try c.exchange(KernelRequest(method: "GET", target: "/api/v1/info", timeout: 5)).0.status
    }

    func testFirstBecomesHostSecondClient() throws {
        let (ext, extEngine) = make("extension", prefersHost: false)
        let (app, appEngine) = make("app", prefersHost: false)
        defer { ext.release(); app.release() }
        XCTAssertEqual(try info(ext), 200)
        XCTAssertEqual(ext.currentRole, .host)
        XCTAssertTrue(extEngine.isRunning)
        XCTAssertEqual(try info(app), 200)
        XCTAssertEqual(app.currentRole, .client)
        XCTAssertFalse(appEngine.isRunning)
        // 客户端的请求在主控的内核里执行
        XCTAssertEqual(extEngine.calls.filter { $0 == "GET /api/v1/info" }.count, 2)
    }

    func testFailoverWhenHostReleases() throws {
        let (a, ae) = make("a", prefersHost: false)
        let (b, be) = make("b", prefersHost: false)
        defer { a.release(); b.release() }
        XCTAssertEqual(try info(a), 200)
        XCTAssertEqual(try info(b), 200)
        XCTAssertEqual(b.currentRole, .client)
        a.release()
        XCTAssertFalse(ae.isRunning)
        XCTAssertEqual(a.currentRole, .none)
        // b 的下一次请求发现 socket 不在，重新选择并自己持有内核
        XCTAssertEqual(try info(b), 200)
        XCTAssertEqual(b.currentRole, .host)
        XCTAssertTrue(be.isRunning)
        // a 再用时成为客户端
        XCTAssertEqual(try info(a), 200)
        XCTAssertEqual(a.currentRole, .client)
    }

    func testAppTakesOverFromExtension() throws {
        let (ext, ee) = make("extension", prefersHost: false)
        let (app, ae) = make("app", prefersHost: true)
        defer { ext.release(); app.release() }
        XCTAssertEqual(try info(ext), 200)
        XCTAssertEqual(ext.currentRole, .host)
        // App 偏好做主控：请扩展让出后接手
        XCTAssertEqual(try info(app), 200)
        XCTAssertEqual(app.currentRole, .host)
        XCTAssertTrue(ae.isRunning)
        XCTAssertFalse(ee.isRunning)
        // 扩展此后作为客户端继续工作
        XCTAssertEqual(try info(ext), 200)
        XCTAssertEqual(ext.currentRole, .client)
    }

    func testSuspendBlocksRestart() throws {
        let (app, ae) = make("app", prefersHost: true)
        XCTAssertEqual(try info(app), 200)
        app.suspend()
        XCTAssertFalse(ae.isRunning)
        XCTAssertThrowsError(try info(app))
        XCTAssertFalse(ae.isRunning)
        app.resume()
        XCTAssertEqual(app.currentRole, .host)
        XCTAssertEqual(try info(app), 200)
        app.release()
    }

    func testIdleRelease() throws {
        let (ext, ee) = make("extension", prefersHost: false)
        ext.idleRelease = 0.5
        XCTAssertEqual(try info(ext), 200)
        XCTAssertTrue(ee.isRunning)
        // 空闲检查每 5 秒一次
        let deadline = Date().addingTimeInterval(12)
        while ee.isRunning && Date() < deadline { Thread.sleep(forTimeInterval: 0.2) }
        XCTAssertFalse(ee.isRunning)
        XCTAssertEqual(ext.currentRole, .none)
    }

    func testClientWithoutEngine() throws {
        let c = KernelCoordinator(dataDir: dir, socketPath: sock, engine: nil, label: "x", prefersHost: false)
        XCTAssertThrowsError(try c.ensure(timeout: 0.5))
    }
}
