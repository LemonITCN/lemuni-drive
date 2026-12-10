import Foundation
import XCTest
@testable import LemuniDriveKit

/// 在线播放选流（docs/spec.md §15.6）。
final class PlaybackTests: XCTestCase {
    private func info(name: String, streams: Bool, url: String = "http://127.0.0.1:5000/play/t/a") -> PlayInfo {
        var j: JSON = [
            "name": JSON(name), "size": 10, "mime": "",
            "original": ["url": JSON(url), "path": "/play/t/a"],
            "streams": [], "transcoding": false,
        ]
        if streams {
            j["streams"] = [
                ["id": "1080", "label": "1080P", "url": "http://127.0.0.1:5000/play/a/index.m3u8", "path": "/play/a/index.m3u8"],
                ["id": "480", "label": "480P", "url": "http://127.0.0.1:5000/play/b/index.m3u8", "path": "/play/b/index.m3u8"],
            ]
            j["default"] = "480"
        }
        return PlayInfo(j)
    }

    func testOriginalPreferredWhenNative() {
        let i = info(name: "a.mp4", streams: true)
        XCTAssertEqual(i.initialSource?.id, PlaySource.originalID)
        XCTAssertEqual(i.sources.map(\.id), ["original", "1080", "480"])
    }

    func testDefaultStreamWhenNotNative() {
        XCTAssertEqual(info(name: "a.mkv", streams: true).initialSource?.id, "480")
        var i = info(name: "a.mkv", streams: true)
        i.defaultStream = "missing"
        XCTAssertEqual(i.initialSource?.id, "1080")
    }

    func testNothingPlayable() {
        XCTAssertNil(info(name: "a.mkv", streams: false).initialSource)
        XCTAssertNotNil(info(name: "a.flac", streams: false).initialSource)
    }

    func testResolved() {
        let s = PlaySource(id: "original", label: "", url: "", path: "/play/t/a.mp4")
        XCTAssertNil(s.resolved())
        XCTAssertEqual(s.resolved(base: "https://pan.example.com/")?.absoluteString, "https://pan.example.com/play/t/a.mp4")
        let u = PlaySource(id: "x", label: "", url: "http://127.0.0.1:1/play/t/x", path: "/play/t/x")
        XCTAssertEqual(u.resolved(base: "https://pan.example.com")?.absoluteString, "http://127.0.0.1:1/play/t/x")
    }

    func testNativeByMime() {
        XCTAssertTrue(PlayInfo.nativelyPlayable(name: "noext", mime: "video/mp4"))
        XCTAssertFalse(PlayInfo.nativelyPlayable(name: "a.webm", mime: "video/mp4"))
        XCTAssertTrue(PlayInfo.nativelyPlayable(name: "A.MOV", mime: ""))
    }
}
