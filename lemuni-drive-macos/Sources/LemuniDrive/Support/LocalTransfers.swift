import AppKit
import LemuniDriveKit

/// 界面进程里进行的传输：从 Finder 拖进来的上传、拖到 Finder / 预览用的流式下载。
/// 守护进程的传输任务（/tasks）另有事件推送；这里的进度只在界面里显示（传输页、菜单栏）。
final class LocalJob {
    enum State: String { case running, done, failed, canceled }
    let id = "local-" + UUID().uuidString
    let kind: String          // upload / download
    let name: String
    let remote: String        // 统一路径（上传的目标目录或下载的源）
    let local: String
    var total: Int64 = 0
    var done: Int64 = 0
    var files = 0
    var filesDone = 0
    var state: State = .running
    var error = ""
    let started = Date()
    var finished: Date?
    var task: Task<Void, Never>?
    private var samples: [(Date, Int64)] = []

    init(kind: String, name: String, remote: String, local: String) {
        self.kind = kind; self.name = name; self.remote = remote; self.local = local
    }

    var speed: Double {
        guard let a = samples.first, let b = samples.last, b.0 > a.0 else { return 0 }
        return Double(b.1 - a.1) / b.0.timeIntervalSince(a.0)
    }

    func sample() {
        let now = Date()
        samples.append((now, done))
        samples.removeAll { now.timeIntervalSince($0.0) > 5 }
    }

    /// 与 /tasks 的条目同形，传输页直接复用同一套列。
    var json: JSON {
        var j: JSON = ["id": JSON(id), "state": JSON(state.rawValue), "bytes_total": JSON(total), "bytes_done": JSON(done),
                       "files_total": JSON(files), "files_done": JSON(filesDone), "speed": JSON(speed), "error": JSON(error),
                       "created": JSON(JSONDate.format(started)), "local": true]
        j["spec"] = ["kind": JSON(kind), "src": JSON(kind == "upload" ? local : remote), "dst": JSON(kind == "upload" ? remote : local)]
        if let f = finished { j["finished"] = JSON(JSONDate.format(f)) }
        return j
    }
}

final class UploadManager {
    private(set) var jobs: [LocalJob] = []
    let changed = Signal<LocalJob>()
    /// 超过这个大小走断点续传（与内核「大于 64 MiB 转任务」同一个门槛）。
    static let resumableThreshold: Int64 = 64 * 1024 * 1024

    var active: [LocalJob] { jobs.filter { $0.state == .running } }

    private func add(_ j: LocalJob) {
        jobs.insert(j, at: 0)
        if jobs.count > 200 { jobs.removeLast(jobs.count - 200) }
        changed.emit(j)
        AppState.shared.changed.emit(())
    }

    private func finish(_ j: LocalJob, _ err: Error?) {
        if let e = err {
            if e is CancellationError || (e as? ChannelError) == .cancelled { j.state = .canceled } else { j.state = .failed; j.error = errText(e) }
        } else { j.state = .done }
        j.finished = Date()
        changed.emit(j)
        AppState.shared.changed.emit(())
    }

    func setJobs(_ list: [LocalJob]) {
        jobs = list
        AppState.shared.changed.emit(())
    }

    func cancel(_ id: String) { jobs.first { $0.id == id }?.task?.cancel() }

    /// 上传本机文件或文件夹到统一路径目录 dir。conflict：error / overwrite / rename / skip。
    func upload(_ urls: [URL], to dir: String, conflict: String, api: LemuniClient, done: (() -> Void)? = nil) {
        for url in urls {
            let j = LocalJob(kind: "upload", name: url.lastPathComponent, remote: dir, local: url.path)
            add(j)
            j.task = Task {
                do {
                    try await uploadItem(url, into: dir, conflict: conflict, api: api, job: j)
                    finish(j, nil)
                } catch {
                    finish(j, error)
                }
                done?()
            }
        }
    }

    private func uploadItem(_ url: URL, into dir: String, conflict: String, api: LemuniClient, job: LocalJob) async throws {
        let fm = FileManager.default
        var isDir: ObjCBool = false
        guard fm.fileExists(atPath: url.path, isDirectory: &isDir) else { return }
        let target = Paths.join(dir, url.lastPathComponent)
        if !isDir.boolValue {
            job.files = 1
            job.total = fileSize(url)
            try await putFile(url, target, conflict: conflict, api: api, job: job, base: 0)
            job.filesDone = 1
            return
        }
        // 文件夹：先统计，再逐个上传（目录已存在时继续往里放）
        let (files, dirs) = Self.scan(url, target: target)
        job.files = files.count
        job.total = files.reduce(0) { $0 + $1.2 }
        for d in dirs {
            try Task.checkCancellation()
            do { _ = try await api.post("/fs/mkdir", ["path": JSON(d)]) } catch let e as APIError where e.status == 409 || e.code == "exists" {}
        }
        var base: Int64 = 0
        for (u, remote, size) in files {
            try Task.checkCancellation()
            try await putFile(u, remote, conflict: conflict == "error" ? "overwrite" : conflict, api: api, job: job, base: base)
            base += size
            job.filesDone += 1
        }
    }

    /// 统计文件夹：要建的目录（统一路径）与要传的文件（本机、统一路径、大小）。同步遍历，放在 async 之外。
    nonisolated static func scan(_ url: URL, target: String) -> ([(URL, String, Int64)], [String]) {
        var files: [(URL, String, Int64)] = []
        var dirs: [String] = [target]
        guard let en = FileManager.default.enumerator(at: url, includingPropertiesForKeys: [.isDirectoryKey, .fileSizeKey], options: [.skipsHiddenFiles]) else { return (files, dirs) }
        while let u = en.nextObject() as? URL {
            let rel = String(u.path.dropFirst(url.path.count)).split(separator: "/").map(String.init)
            let remote = rel.reduce(target) { $0 == "/" ? "/" + $1 : $0 + "/" + $1 }
            let v = try? u.resourceValues(forKeys: [.isDirectoryKey, .fileSizeKey])
            if v?.isDirectory == true { dirs.append(remote) } else { files.append((u, remote, Int64(v?.fileSize ?? 0))) }
        }
        return (files, dirs)
    }

    private func putFile(_ url: URL, _ remote: String, conflict: String, api: LemuniClient, job: LocalJob, base: Int64) async throws {
        let size = fileSize(url)
        let mod = (try? url.resourceValues(forKeys: [.contentModificationDateKey]).contentModificationDate) ?? nil
        let progress: ProgressHandler = { n, _ in
            DispatchQueue.main.async {
                MainActor.assumeIsolated {
                    job.done = base + n
                    job.sample()
                    self.changed.emit(job)
                }
            }
        }
        if size > Self.resumableThreshold {
            _ = try await api.resumableUpload(file: url, to: remote, conflict: conflict, modTime: mod, progress: progress)
        } else {
            _ = try await api.upload(file: url, to: remote, conflict: conflict, modTime: mod, progress: progress)
        }
        job.done = base + size
    }

    private func fileSize(_ u: URL) -> Int64 {
        (try? FileManager.default.attributesOfItem(atPath: u.path)[.size] as? NSNumber)?.int64Value ?? 0
    }

    /// 下载统一路径（文件或目录）到本机路径 local（文件为目标文件，目录为要建的目录）。
    @discardableResult
    func download(_ entry: JSON, to local: URL, api: LemuniClient, track: Bool = true) async throws -> URL {
        let j = LocalJob(kind: "download", name: entry["name"].str, remote: entry["path"].str, local: local.path)
        if track { add(j) }
        do {
            try await downloadItem(entry, to: local, api: api, job: j)
            if track { finish(j, nil) }
            return local
        } catch {
            if track { finish(j, error) }
            throw error
        }
    }

    private func downloadItem(_ entry: JSON, to local: URL, api: LemuniClient, job: LocalJob) async throws {
        let fm = FileManager.default
        if !entry["is_dir"].bool {
            job.files += 1
            job.total += entry["size"].int64
            let base = job.done
            try await api.download(path: entry["path"].str, to: local) { n, _ in
                DispatchQueue.main.async { MainActor.assumeIsolated { job.done = base + n; job.sample(); self.changed.emit(job) } }
            }
            job.done = base + entry["size"].int64
            job.filesDone += 1
            return
        }
        try fm.createDirectory(at: local, withIntermediateDirectories: true)
        var cursor: String?
        repeat {
            try Task.checkCancellation()
            let page = try await api.get("/fs/list", ["path": entry["path"].str, "cursor": cursor, "limit": "1000"], timeout: 60)
            for child in page.items {
                try await downloadItem(child, to: local.appendingPathComponent(child["name"].str), api: api, job: job)
            }
            cursor = page["next_cursor"].string.flatMap { $0.isEmpty ? nil : $0 }
        } while cursor != nil
    }
}

/// 统一路径的小工具（spec §7）。
enum Paths {
    static func join(_ dir: String, _ name: String) -> String { dir == "/" ? "/" + name : dir + "/" + name }
    static func parent(_ p: String) -> String {
        guard let i = p.lastIndex(of: "/"), p != "/" else { return "/" }
        let s = String(p[..<i])
        return s.isEmpty ? "/" : s
    }
    static func base(_ p: String) -> String { p == "/" ? "/" : String(p.split(separator: "/").last ?? "") }
    static func components(_ p: String) -> [String] { p.split(separator: "/").map(String.init) }
}
