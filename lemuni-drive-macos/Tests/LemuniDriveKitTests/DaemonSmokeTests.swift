import CryptoKit
import XCTest
@testable import LemuniDriveKit

/// 界面侧的接口冒烟测试：在临时数据目录（短路径 /tmp/lmdmac.XXXXXX，Unix socket 上限 103 字节）里拉起真实的守护进程，
/// 经本机控制通道把界面用到的接口都走一遍。需要环境变量 LEMUNI_CORE 指向内核程序，没有时跳过。不显示任何窗口。
final class DaemonSmokeTests: XCTestCase {
    var dataDir = ""
    var client: LemuniClient!

    override func setUp() async throws {
        guard let core = ProcessInfo.processInfo.environment["LEMUNI_CORE"], FileManager.default.isExecutableFile(atPath: core) else {
            throw XCTSkip("设置 LEMUNI_CORE 指向 lemuni-drive 内核后运行")
        }
        var tmpl = Array("/tmp/lmdmac.XXXXXX".utf8CString)
        guard let p = mkdtemp(&tmpl) else { throw XCTSkip("mkdtemp") }
        dataDir = String(cString: p)
        try await DaemonControl.start(core: core, dataDir: dataDir)
        client = LemuniClient(socketPath: DaemonPaths.socketPath(dataDir: dataDir), userAgent: "LemuniDrive-macOS/test")
    }

    override func tearDown() async throws {
        if let c = client {
            _ = try? await c.post("/daemon/stop")
            _ = await DaemonControl.waitGone(socket: c.socketPath, timeout: 15)
        }
        // socket 关闭后守护进程还会落最后一次快照（snapshots/），删一次可能被它重新建出目录：多删几轮直到目录不再出现
        if !dataDir.isEmpty {
            for _ in 0..<10 {
                try? FileManager.default.removeItem(atPath: dataDir)
                try? await Task.sleep(nanoseconds: 300_000_000)
                if !FileManager.default.fileExists(atPath: dataDir) { break }
            }
        }
    }

    /// 内嵌官方登录页：客户端声明了 webview 能力（LemuniClient 每个请求都带 X-Lemuni-Client-Caps），/login/start 下发 webview 步骤；
    /// 没有 webview_* 键的 poll 原样返回当前步骤（不推进）。不访问网盘。
    func testWebViewLoginStart() async throws {
        let api = client!
        let drivers = try await api.get("/drivers").items
        guard let bd = drivers.first(where: { $0["id"].str == "baidu" }), bd["auth"]["webview_modes"].stringArray.contains("web_login") else {
            throw XCTSkip("内核没有百度网盘的内嵌登录方式")
        }
        let r = try await api.post("/storages/login/start", ["driver": "baidu", "config": ["login_mode": "web_login"]], timeout: 30)
        XCTAssertEqual(r["step"]["kind"].str, "webview")
        let spec = WebLogin.Spec(step: r["step"])
        XCTAssertTrue(spec.isValid)
        XCTAssertEqual(spec.url?.scheme, "https")
        XCTAssertFalse(spec.cookieDomains.isEmpty)
        let p = try await api.post("/storages/login/poll", ["session": r["session"], "inputs": [:]], timeout: 30)
        XCTAssertEqual((p["step"].isNull ? p : p["step"])["kind"].str, "webview")
    }

    /// 访问链接与我的分享（spec §8.5）：驱动表带链接能力；GET /shares 返回 {items, errors}；不支持访问链接的存储报 not_supported。
    func testPublicLinkEndpoints() async throws {
        let api = client!
        let drivers = try await api.get("/drivers").items
        XCTAssertTrue(LinkCap.declared(in: drivers))
        XCTAssertEqual(LinkCap.caps(driver: "cos", drivers: drivers)?.contains(LinkCap.publicLink), true)
        XCTAssertEqual(LinkCap.caps(driver: "baidu", drivers: drivers)?.contains(LinkCap.share), true)
        XCTAssertEqual(LinkCap.caps(driver: "local", drivers: drivers), [])
        let svc = LivePublicLinkService(client: api)
        let shares = try await svc.shares()
        XCTAssertTrue(shares["items"].isArray)
        XCTAssertTrue(shares["errors"].isArray)
        let root = dataDir + "/plink"
        try FileManager.default.createDirectory(atPath: root, withIntermediateDirectories: true)
        try Data("x".utf8).write(to: URL(fileURLWithPath: root + "/a.txt"))
        _ = try await api.patch("/settings", ["local_allowed_roots": JSON([root])])
        _ = try await api.post("/storages", ["name": "Plain", "driver": "local", "config": ["root": JSON(root)]])
        do {
            _ = try await svc.info(path: "/Plain/a.txt")
            XCTFail("local 不支持访问链接")
        } catch let e as APIError {
            XCTAssertEqual(e.code, "not_supported")
        }
        let out = URL(fileURLWithPath: dataDir + "/links.txt")
        do {
            _ = try await svc.export(PublicLinkRequest(path: "/Plain", signed: false), format: .txt, recursive: true, to: out)
            XCTFail("local 不支持导出访问链接")
        } catch let e as APIError {
            XCTAssertEqual(e.code, "not_supported")
            XCTAssertFalse(FileManager.default.fileExists(atPath: out.path), "失败时不留半个文件")
        }
    }

    func testUIEndpoints() async throws {
        let api = client!
        let core = ProcessInfo.processInfo.environment["LEMUNI_CORE"]!

        // 握手：同一个内核 → bundled_core；版本不同时 restart_daemon、相同时 none
        let info = try await api.get("/info")
        let h = try await Hello.perform(api, version: info["version"].str, corePath: core)
        XCTAssertEqual(h.raw["protocol"].int, Hello.protocolVersion)
        XCTAssertTrue(h.bundledCore)
        XCTAssertEqual(h.action, "none")
        XCTAssertTrue(h.compatible)
        let h2 = try await Hello.perform(api, version: "999.0.0", corePath: core)
        XCTAssertEqual(h2.action, "restart_daemon")
        XCTAssertTrue(info["local_owner"].bool)

        // 事件流
        let events = EventLog()
        let stream = EventStream(client: api, onEvent: { t, d in events.add(t, d) }, onState: { up in events.state(up) })
        stream.start()
        defer { stream.stop() }

        // 驱动与存储
        let drivers = try await api.get("/drivers").items
        XCTAssertTrue(drivers.contains { $0["id"].str == "local" })
        let root = dataDir + "/sample"
        try FileManager.default.createDirectory(atPath: root + "/docs", withIntermediateDirectories: true)
        try Data("hello\n".utf8).write(to: URL(fileURLWithPath: root + "/docs/a.txt"))
        let st = try await api.post("/storages", ["name": "demo", "driver": "local", "config": ["root": JSON(root)]])
        XCTAssertEqual(st["status"].str, "ok")
        _ = try await api.post("/storages/\(st["id"].int)/test")
        let r1 = try await api.get("/fs/list", ["path": "/"])
        XCTAssertEqual(r1.items.first?["kind"].str, "storage")

        // 文件：上传（流式 PUT）、断点续传、下载、改名、复制、查找、哈希
        let local = URL(fileURLWithPath: dataDir + "/up.bin")
        let payload = Data((0..<300_000).map { UInt8($0 % 251) })
        try payload.write(to: local)
        let up = try await api.upload(file: local, to: "/demo/up.bin")
        XCTAssertEqual(up["size"].int, payload.count)
        let big = try await api.resumableUpload(file: local, to: "/demo/resumable.bin", partSize: 64 * 1024)
        XCTAssertEqual(big["size"].int, payload.count, big.text())
        let back = URL(fileURLWithPath: dataDir + "/down.bin")
        try await api.download(path: "/demo/resumable.bin", to: back)
        XCTAssertEqual(try Data(contentsOf: back), payload)
        let prefix = try await api.readPrefix(path: "/demo/docs/a.txt", maxBytes: 3)
        XCTAssertEqual(String(decoding: prefix, as: UTF8.self), "hel")
        _ = try await api.post("/fs/mkdir", ["path": "/demo/新建文件夹"])
        _ = try await api.post("/fs/rename", ["path": "/demo/新建文件夹", "new_name": "资料"])
        let cp = try await api.post("/fs/copy", ["src": "/demo/docs/a.txt", "dst": "/demo/资料/a.txt", "conflict": "error"])
        XCTAssertFalse(cp["entry"].isNull)
        do {
            _ = try await api.post("/fs/copy", ["src": "/demo/docs/a.txt", "dst": "/demo/资料/a.txt", "conflict": "error"])
            XCTFail("同名复制应当冲突")
        } catch let e as APIError {
            XCTAssertEqual(e.status, 409, e.code)
        }
        let r2 = try await api.get("/fs/find", ["path": "/demo", "name": "*.txt"])
        XCTAssertEqual(r2.items.count, 2)
        let r3 = try await api.get("/fs/stat", ["path": "/demo/up.bin"])
        XCTAssertEqual(r3["size"].int, payload.count)
        let r4 = try await api.get("/fs/hash", ["path": "/demo/docs/a.txt", "algo": "md5"])
        XCTAssertEqual(r4["hash"].str, "b1946ac92492d2347c6235b4d2611184")
        _ = try await api.get("/quota", ["path": "/demo"])

        // 回收站：删除 → 列表 → 还原 → 再删 → 永久删除
        _ = try await api.post("/fs/delete", ["path": "/demo/资料/a.txt"])
        var trash = try await api.get("/trash", ["storage": "demo"]).items
        XCTAssertEqual(trash.count, 1)
        _ = try await api.post("/trash/\(LemuniClient.encode(trash[0]["id"].str))/restore", ["conflict": "error"])
        _ = try await api.get("/fs/stat", ["path": "/demo/资料/a.txt"])
        _ = try await api.post("/fs/delete", ["path": "/demo/资料/a.txt"])
        trash = try await api.get("/trash").items
        _ = try await api.delete("/trash/\(LemuniClient.encode(trash[0]["id"].str))")
        let r5 = try await api.get("/trash")
        XCTAssertTrue(r5.items.isEmpty)

        // 传输任务 + 事件（task.progress / task.done）
        let task = try await api.post("/tasks", ["kind": "copy", "src": "/demo/docs", "dst": "/demo/docs2"])
        _ = try await api.get("/tasks/\(task["id"].str)/wait", ["timeout": "20"], timeout: 30)
        let r6 = try await api.get("/tasks/\(task["id"].str)")
        XCTAssertEqual(r6["state"].str, "done")
        // 下载任务：存储 → 本机路径
        let dl = try await api.post("/tasks", ["kind": "download", "src": "/demo/up.bin", "dst": JSON(dataDir + "/dl/up.bin"), "conflict": "rename"])
        _ = try await api.get("/tasks/\(dl["id"].str)/wait", ["timeout": "20"], timeout: 30)
        XCTAssertEqual(try Data(contentsOf: URL(fileURLWithPath: dataDir + "/dl/up.bin")), payload)
        let sawDone = await events.wait("task.done", id: task["id"].str)
        XCTAssertTrue(sawDone, "事件流没有收到 task.done：\(events.types())")
        XCTAssertTrue(events.connected)

        // 定时任务
        let job = try await api.post("/jobs", ["name": "j", "kind": "copy", "src": "/demo/docs", "dst": "/demo/bak", "interval": 3600, "enabled": true])
        _ = try await api.patch("/jobs/\(job["id"].int)", ["enabled": false])
        _ = try await api.post("/jobs/\(job["id"].int)/run")
        _ = try await api.get("/jobs/\(job["id"].int)/runs")
        _ = try await api.delete("/jobs/\(job["id"].int)")

        // 挂载（只读接口，不真正挂载）、系统级占位
        let r7 = try await api.get("/mounts/backends")
        XCTAssertTrue(r7.items.contains { $0["kind"].str == "nfs" })
        let r8 = try await api.get("/mounts")
        XCTAssertTrue(r8.items.isEmpty)
        let fp = try await api.post("/fp/roots", ["path": "/demo"])
        XCTAssertFalse(fp["domain_id"].str.isEmpty)
        let r9 = try await api.get("/fp/roots")
        XCTAssertEqual(r9.items.count, 1)
        let fl = try await api.get("/fp/list", ["root": fp["path"].str])
        XCTAssertFalse(fl["anchor"].str.isEmpty)
        _ = try await api.get("/fp/changes", ["root": fp["path"].str, "anchor": fl["anchor"].str])
        _ = try await api.delete("/fp/roots", ["root": fp["path"].str])

        // 设置、升级信息、远程服务器
        let settings = try await api.patch("/settings", ["trash_retention_days": 7])
        XCTAssertEqual(settings["trash_retention_days"].int, 7)
        _ = try await api.get("/update")
        let r10 = try await api.get("/remotes")
        XCTAssertTrue(r10.items.isEmpty)

        // Web 端初始化（图形版向导走的接口）：/setup → TOTP → /setup/confirm
        let srv = try await api.get("/server")
        XCTAssertTrue(srv["needs_setup"].bool)
        XCTAssertTrue(srv["can_toggle"].bool)
        let setup = try await api.post("/setup", ["username": "admin", "password": "Smoke-Test-Strong-9"])
        let code = TOTP.code(secret: setup["secret"].str, at: Date())
        let confirm = try await api.post("/setup/confirm", ["user_id": setup["user_id"], "code": JSON(code)])
        XCTAssertEqual(confirm["recovery_codes"].array.count, 10)
        let r11 = try await api.get("/server")
        XCTAssertFalse(r11["needs_setup"].bool)

        // 账号与授权
        let u = try await api.post("/admin/users", ["username": "alice", "password": "Smoke-Test-Strong-8"])
        _ = try await api.put("/admin/users/\(u["id"].int)/grants", ["items": [["path": "/demo", "perm": "write"]]])
        let r12 = try await api.get("/admin/users/\(u["id"].int)/grants")
        XCTAssertEqual(GrantPerm.name(r12.items.first?["perm"] ?? .null), "write")
        _ = try await api.patch("/admin/users/\(u["id"].int)", ["disabled": true])
        _ = try await api.delete("/admin/users/\(u["id"].int)")

        // MCP 令牌
        let tok = try await api.post("/me/tokens", ["name": "t", "scope": ["storages": [["path": "/", "perm": "read"]], "host_paths": [], "manage": false, "purge": false]])
        XCTAssertTrue(tok["token"].str.hasPrefix("lmd_"))
        _ = try await api.patch("/me/tokens/\(tok["item"]["id"].int)", ["name": "t2"])
        _ = try await api.delete("/me/tokens/\(tok["item"]["id"].int)")

        // 审计（含 CSV 流式导出）
        let r13 = try await api.get("/admin/audit", ["limit": "50"])
        XCTAssertFalse(r13.items.isEmpty)
        nonisolated(unsafe) var csv = Data()
        let head = try await api.stream("GET", api.target("/admin/audit/export.csv"), headers: [("Accept", "text/csv")]) { csv.append($0); return true }
        XCTAssertEqual(head.status, 200)
        XCTAssertTrue(String(decoding: csv, as: UTF8.self).contains("storage.add") || csv.count > 100)

        // 错误映射：不存在的路径
        do { _ = try await api.get("/fs/stat", ["path": "/demo/nope"]); XCTFail() } catch let e as APIError {
            XCTAssertEqual(e.status, 404)
            XCTAssertFalse(e.message.isEmpty)
        }
    }
}

enum GrantPerm {
    static func name(_ j: JSON) -> String {
        if case .number(let n) = j { return ["none", "read", "write", "delete", "manage"][max(0, min(4, Int(n)))] }
        return j.str
    }
}

/// 事件记录（后台线程写入）。
final class EventLog: @unchecked Sendable {
    private let lock = NSLock()
    private var list: [(String, JSON)] = []
    private(set) var connected = false
    func add(_ t: String, _ d: JSON) { lock.lock(); list.append((t, d)); lock.unlock() }
    func state(_ up: Bool) { lock.lock(); if up { connected = true }; lock.unlock() }
    func types() -> [String] { lock.lock(); defer { lock.unlock() }; return list.map(\.0) }
    func has(_ type: String, _ id: String) -> Bool {
        lock.withLock { list.contains { $0.0 == type && $0.1["id"].str == id } }
    }
    func wait(_ type: String, id: String, timeout: Double = 10) async -> Bool {
        let end = Date().addingTimeInterval(timeout)
        while Date() < end {
            if has(type, id) { return true }
            try? await Task.sleep(nanoseconds: 100_000_000)
        }
        return false
    }
}

/// RFC 6238 TOTP（SHA-1、6 位、30 秒），测试初始化流程用。
enum TOTP {
    static func code(secret: String, at date: Date) -> String {
        let key = base32(secret)
        var counter = UInt64(date.timeIntervalSince1970 / 30).bigEndian
        let msg = Data(bytes: &counter, count: 8)
        let mac = Array(HMAC<Insecure.SHA1>.authenticationCode(for: msg, using: SymmetricKey(data: key)))
        let o = Int(mac[19] & 0x0f)
        let v = (UInt32(mac[o] & 0x7f) << 24) | (UInt32(mac[o + 1]) << 16) | (UInt32(mac[o + 2]) << 8) | UInt32(mac[o + 3])
        return String(format: "%06u", v % 1_000_000)
    }

    static func base32(_ s: String) -> Data {
        let alphabet = Array("ABCDEFGHIJKLMNOPQRSTUVWXYZ234567")
        var bits = 0, value = 0
        var out = Data()
        for c in s.uppercased() where c != "=" {
            guard let i = alphabet.firstIndex(of: c) else { continue }
            value = (value << 5) | i
            bits += 5
            if bits >= 8 { out.append(UInt8((value >> (bits - 8)) & 0xff)); bits -= 8 }
        }
        return out
    }
}
