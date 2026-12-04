import Foundation
import LemuniDriveCore
import LemuniDriveKit

// 绑定层（dist/mobile/ios/LemuniDriveCore.xcframework，gomobile 生成，前缀 LMD）→ KernelEngine。
// App 与 File Provider 扩展共用这一个文件，是工程里唯一 import LemuniDriveCore 的地方。
//
// gomobile 的 Objective-C 方法带 NSError** 时，Swift 把它们导入成 throws；返回值为 nil 而没有错误时
// Swift 会抛一个通用错误（Foundation._GenericObjCError.nilError），读流时这表示「读完了」，这里按空数据处理。

final class LMDEngine: KernelEngine, @unchecked Sendable {
    static let shared = LMDEngine()

    var isRunning: Bool { LMDMobileIsRunning() }
    var version: String { LMDMobileVersion() }

    func start(dataDir: String, optionsJSON: String) throws {
        var err: NSError?
        if !LMDMobileStart(dataDir, optionsJSON, &err) {
            throw err ?? ChannelError.notRunning("start")
        }
    }

    func stop() throws {
        var err: NSError?
        if !LMDMobileStop(&err), let err { throw err }
    }

    func call(method: String, target: String, headersJSON: String, body: Data?) throws -> EngineResponse {
        var err: NSError?
        guard let r = LMDMobileCall(method, target, headersJSON, body, &err) else {
            throw err ?? ChannelError.badResponse("call")
        }
        return EngineResponse(status: r.status, headersJSON: r.headersJSON, body: r.body ?? Data())
    }

    func openStream(method: String, target: String, headersJSON: String) throws -> EngineStream {
        var err: NSError?
        guard let s = LMDMobileOpenStream(method, target, headersJSON, &err) else {
            throw err ?? ChannelError.badResponse("stream")
        }
        return Stream(s)
    }

    func openUpload(method: String, target: String, headersJSON: String, contentLength: Int64) throws -> EngineUpload {
        var err: NSError?
        guard let u = LMDMobileOpenUpload(method, target, headersJSON, contentLength, &err) else {
            throw err ?? ChannelError.badResponse("upload")
        }
        return Upload(u)
    }

    func subscribe(query: String) throws -> EngineEvents {
        var err: NSError?
        guard let e = LMDMobileSubscribeEvents(query, &err) else {
            throw err ?? ChannelError.badResponse("events")
        }
        return Events(e)
    }

    static func isNilResult(_ error: Error) -> Bool {
        (error as NSError).domain.contains("GenericObjCError")
    }

    final class Stream: EngineStream {
        let s: LMDMobileStream
        init(_ s: LMDMobileStream) { self.s = s }
        var status: Int { s.status }
        var headersJSON: String { s.headersJSON }
        func read(max: Int) throws -> Data {
            do {
                return try s.read(max)
            } catch {
                if LMDEngine.isNilResult(error) { return Data() }
                throw error
            }
        }
        func close() { try? s.close() }
    }

    final class Upload: EngineUpload {
        let u: LMDMobileUpload
        init(_ u: LMDMobileUpload) { self.u = u }
        func write(_ chunk: Data) throws { try u.write(chunk) }
        func finish() throws -> EngineResponse {
            let r = try u.finish()
            return EngineResponse(status: r.status, headersJSON: r.headersJSON, body: r.body ?? Data())
        }
        func abort() { u.abort() }
    }

    final class Events: EngineEvents {
        let e: LMDMobileEvents
        init(_ e: LMDMobileEvents) { self.e = e }
        /// next: 的返回值是非空 NSString，Swift 不会把它导入成 throws，错误经指针取回。
        func next() throws -> String {
            var err: NSError?
            let s = e.next(&err)
            if let err { throw err }
            return s
        }
        func close() { try? e.close() }
    }
}
