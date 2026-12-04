import Foundation
import XCTest
@testable import LemuniDriveFPKit

// UnixSocketTransport：起一个只回一次固定响应的 Unix socket 服务，核对请求格式与响应解析
// （Content-Length、分块、写文件、上传进度、连不上）。

final class OneShotServer: @unchecked Sendable {
    let path: String
    private let fd: Int32
    private(set) var received = Data()
    private let done = DispatchSemaphore(value: 0)

    init(dir: URL, response: Data) throws {
        path = dir.appendingPathComponent("s.sock").path
        // 用局部常量：新版编译器不允许闭包捕获后面才声明的同名局部变量（CI 的 Xcode 26.6 报错）
        let sfd = socket(AF_UNIX, SOCK_STREAM, 0)
        fd = sfd
        var addr = sockaddr_un()
        addr.sun_family = sa_family_t(AF_UNIX)
        let bytes = Array(path.utf8)
        withUnsafeMutableBytes(of: &addr.sun_path) { raw in
            raw.copyBytes(from: bytes)
            raw[bytes.count] = 0
        }
        let rc = withUnsafePointer(to: &addr) { $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { bind(sfd, $0, socklen_t(MemoryLayout<sockaddr_un>.size)) } }
        guard rc == 0 else { throw TransportError.unreachable(path: path, errno: errno) }
        listen(sfd, 1)
        Thread.detachNewThread { [self] in
            let c = accept(sfd, nil, nil)
            guard c >= 0 else { return }
            // 读到请求头结束，再按 Content-Length 读完请求体
            var buf = [UInt8](repeating: 0, count: 65536)
            var data = Data()
            var need: Int?
            while true {
                if let need, data.count >= need { break }
                let n = read(c, &buf, buf.count)
                if n <= 0 { break }
                data.append(contentsOf: buf[0..<n])
                if need == nil, let r = data.firstRange(of: Data("\r\n\r\n".utf8)) {
                    let head = String(decoding: data[..<r.lowerBound], as: UTF8.self).lowercased()
                    let len = head.components(separatedBy: "\r\n").first { $0.hasPrefix("content-length:") }
                        .flatMap { Int($0.dropFirst("content-length:".count).trimmingCharacters(in: .whitespaces)) } ?? 0
                    need = r.upperBound + len
                }
            }
            self.received = data
            response.withUnsafeBytes { _ = write(c, $0.baseAddress, response.count) }
            close(c)
            self.done.signal()
        }
    }

    func wait() { _ = done.wait(timeout: .now() + 5) }

    deinit { close(fd) }
}

final class TransportTests: XCTestCase {
    var dir: URL!

    override func setUp() {
        // sun_path 只有 104 字节：用短路径
        dir = URL(fileURLWithPath: "/tmp/ldfp-\(UInt32.random(in: 0...UInt32.max))")
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    }

    override func tearDown() {
        try? FileManager.default.removeItem(at: dir)
    }

    func testContentLengthAndRequestFormat() throws {
        let body = #"{"items":[{"domain_id":"ld-1","path":"/s"}]}"#
        let srv = try OneShotServer(dir: dir, response: Data("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: \(body.utf8.count)\r\n\r\n\(body)".utf8))
        let client = FPClient(transport: UnixSocketTransport(socketPath: srv.path))
        let roots = try client.roots()
        srv.wait()
        XCTAssertEqual(roots, [FPRoot(domainID: "ld-1", path: "/s")])
        let req = String(decoding: srv.received, as: UTF8.self)
        XCTAssertTrue(req.hasPrefix("GET /api/v1/fp/roots HTTP/1.1\r\n"), req)
        XCTAssertTrue(req.contains("Host: lemuni-drive\r\n"))
        XCTAssertTrue(req.contains("Connection: close\r\n"))
    }

    func testChunkedJSONAndErrors() throws {
        let json = #"{"error":{"code":"conflict","message":"云端版本已变化","detail":{"deleted":true}}}"#
        let bytes = Array(json.utf8)
        let a = Data(bytes[0..<10]), b = Data(bytes[10...])
        var resp = Data("HTTP/1.1 409 Conflict\r\nTransfer-Encoding: chunked\r\n\r\n".utf8)
        resp += Data(String(a.count, radix: 16).utf8) + Data("\r\n".utf8) + a + Data("\r\n".utf8)
        resp += Data(String(b.count, radix: 16).utf8) + Data(";ext=1\r\n".utf8) + b + Data("\r\n".utf8)
        resp += Data("0\r\n\r\n".utf8)
        let srv = try OneShotServer(dir: dir, response: resp)
        let src = dir.appendingPathComponent("up.bin")
        try Data(repeating: 7, count: 300_000).write(to: src)
        let client = FPClient(transport: UnixSocketTransport(socketPath: srv.path))
        var sent: Int64 = 0
        XCTAssertThrowsError(try client.write(root: "/s", path: "/s/a b.bin", from: src, condition: .ifVersion("c1"), modTime: nil,
                                              hooks: TransferHooks(onSent: { sent = $0 }))) { e in
            let api = e as? APIError
            XCTAssertEqual(api?.status, 409)
            XCTAssertEqual(api?.conflict?.deleted, true)
            XCTAssertEqual(api?.message, "云端版本已变化")
        }
        srv.wait()
        XCTAssertEqual(sent, 300_000)
        let req = srv.received
        let head = String(decoding: req.prefix(400), as: UTF8.self)
        XCTAssertTrue(head.hasPrefix("PUT /api/v1/fp/content?root=%2Fs&path=%2Fs%2Fa%20b.bin&size=300000&if_version=c1 HTTP/1.1"), head)
        XCTAssertTrue(head.contains("Content-Length: 300000\r\n"))
        XCTAssertEqual(req.count - (req.firstRange(of: Data("\r\n\r\n".utf8))!.upperBound), 300_000)
    }

    func testDownloadToFile() throws {
        let content = Data((0..<200_000).map { UInt8($0 % 251) })
        let srv = try OneShotServer(dir: dir, response: Data("HTTP/1.1 200 OK\r\nContent-Length: \(content.count)\r\n\r\n".utf8) + content)
        let client = FPClient(transport: UnixSocketTransport(socketPath: srv.path))
        let dst = dir.appendingPathComponent("down.bin")
        var last: (Int64, Int64?) = (0, nil)
        let n = try client.download(path: "/s/x", to: dst, hooks: TransferHooks(onReceived: { last = ($0, $1) }))
        srv.wait()
        XCTAssertEqual(n, Int64(content.count))
        XCTAssertEqual(try Data(contentsOf: dst), content)
        XCTAssertEqual(last.0, Int64(content.count))
        XCTAssertEqual(last.1, Int64(content.count))
    }

    func testUnreachable() {
        let client = FPClient(transport: UnixSocketTransport(socketPath: dir.appendingPathComponent("none.sock").path))
        XCTAssertThrowsError(try client.roots()) { e in
            guard case let .unreachable(_, code)? = e as? TransportError else { return XCTFail("\(e)") }
            XCTAssertEqual(code, ENOENT)
            XCTAssertEqual(ErrorClass.classify(e), .serverUnreachable)
        }
    }

    func testTruncatedResponse() throws {
        let srv = try OneShotServer(dir: dir, response: Data("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nshort".utf8))
        let client = FPClient(transport: UnixSocketTransport(socketPath: srv.path))
        XCTAssertThrowsError(try client.roots()) { e in
            guard case .protocolError? = e as? TransportError else { return XCTFail("\(e)") }
        }
        srv.wait()
    }
}
