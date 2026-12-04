import Foundation
import LemuniDriveFPKit
import LemuniDriveKit

// 把 LemuniDriveKit 的 KernelChannel（进程内 / socket，由 KernelCoordinator 选择）接到 File Provider 客户端
// （LemuniDriveFPKit.FPClient）要的传输层接口上。两个模块都有 HTTPBody 等同名类型，这里一律写全模块名。

public final class ChannelFPTransport: LemuniDriveFPKit.FPTransport, @unchecked Sendable {
    public let channel: LemuniDriveKit.KernelChannel

    public init(channel: LemuniDriveKit.KernelChannel) {
        self.channel = channel
    }

    public func perform(_ request: LemuniDriveFPKit.HTTPRequest, hooks: LemuniDriveFPKit.TransferHooks) throws -> LemuniDriveFPKit.HTTPResponse {
        let body: LemuniDriveKit.HTTPBody
        switch request.body {
        case .none: body = .none
        case .data(let d): body = .data(d)
        case .file(let url): body = .file(url, offset: 0, length: -1)
        }
        let req = LemuniDriveKit.KernelRequest(method: request.method, target: request.target, headers: request.headers,
                                               body: body, timeout: request.timeout)
        let token = LemuniDriveKit.CancelToken()
        // 系统取消（Progress 被取消）时由 isCancelled 轮询发现，这里每块检查一次
        let cancelled = hooks.isCancelled
        var memory = Data()
        var file: FileHandle?
        var ok = false
        var total: Int64?
        var received: Int64 = 0
        defer { try? file?.close() }
        do {
            let head = try channel.perform(req, token: token, sent: { n in
                hooks.onSent?(n)
                if cancelled?() == true { token.cancel() }
            }, onHead: { h in
                ok = (200..<300).contains(h.status)
                total = h.header("content-length").flatMap { Int64($0) }
                if ok, let dst = hooks.downloadTo, request.method != "HEAD" {
                    guard FileManager.default.createFile(atPath: dst.path, contents: nil) else {
                        throw LemuniDriveFPKit.TransportError.localFile("无法创建 \(dst.path)")
                    }
                    file = try FileHandle(forWritingTo: dst)
                }
            }, sink: { chunk in
                if cancelled?() == true {
                    token.cancel()
                    throw LemuniDriveFPKit.TransportError.cancelled
                }
                if let fh = file {
                    do { try fh.write(contentsOf: chunk) } catch {
                        throw LemuniDriveFPKit.TransportError.localFile(error.localizedDescription)
                    }
                } else {
                    memory.append(chunk)
                    if memory.count > 64 << 20 { throw LemuniDriveFPKit.TransportError.protocolError("响应过大") }
                }
                received += Int64(chunk.count)
                if ok { hooks.onReceived?(received, total) }
                return true
            })
            if let fh = file { try? fh.synchronize() }
            return LemuniDriveFPKit.HTTPResponse(status: head.status, headers: head.headers, body: file == nil ? memory : Data())
        } catch let e as LemuniDriveFPKit.TransportError {
            throw e
        } catch let e as LemuniDriveKit.ChannelError {
            throw Self.map(e)
        }
    }

    /// 通道错误 → File Provider 传输层错误（决定系统是否稍后重试，见 ErrorClass.classify）。
    static func map(_ e: LemuniDriveKit.ChannelError) -> LemuniDriveFPKit.TransportError {
        switch e {
        case .notRunning(let p): return .unreachable(path: p, errno: ECONNREFUSED)
        case .pathTooLong(let p): return .unreachable(path: p, errno: ENAMETOOLONG)
        case .timeout: return .timedOut
        case .cancelled: return .cancelled
        case .io(let m), .badResponse(let m): return .protocolError(m)
        }
    }
}
