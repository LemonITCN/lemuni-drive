import AppKit
import LemuniDriveKit

/// 自测用的访问链接与分享接口：固定数据，不联网（自测的存储是本机目录，不支持访问链接与原生分享）。
nonisolated struct PublicLinkFixture: PublicLinkService {
    enum Mode: Sendable { case cosPublic, cosPrivate, s3Unknown, hang }
    let mode: Mode

    private var en: Bool { KitText.english }

    func info(path: String) async throws -> JSON {
        let bucket = "media-1250000000"
        switch mode {
        case .hang:
            try await Task.sleep(nanoseconds: 120_000_000_000)
            return .null
        case .cosPublic:
            return [
                "public": true, "public_source": "bucket_acl", "max_expires_seconds": 0,
                "domains": [
                    ["host": JSON("\(bucket).cos.ap-guangzhou.myqcloud.com"), "scheme": "https", "kind": "default", "signable": true, "default": true],
                    ["host": JSON("\(bucket).cos.accelerate.myqcloud.com"), "scheme": "https", "kind": "accelerate", "signable": true],
                    ["host": "img.example.com", "scheme": "https", "kind": "custom_origin", "signable": true],
                    ["host": "cdn.example.com", "scheme": "https", "kind": "cdn", "signable": false,
                     "note": "只能生成公开地址；私有读的存储桶经 CDN 访问需要在 CDN 控制台开启回源鉴权",
                     "note_en": "Only public links. To serve a private bucket through the CDN, enable origin authentication in the CDN console."],
                    ["host": "files.example.org", "scheme": "https", "kind": "manual", "signable": true],
                ],
            ]
        case .cosPrivate:
            return [
                "public": false, "public_source": "object_acl", "max_expires_seconds": 0,
                "domains": [
                    ["host": JSON("\(bucket).cos.ap-guangzhou.myqcloud.com"), "scheme": "https", "kind": "default", "signable": true, "default": true],
                    ["host": "img.example.com", "scheme": "https", "kind": "custom_origin", "signable": true],
                ],
                "warnings": ["密钥没有 CDN 读权限（cdn:DescribeDomains），未列出 CDN 加速域名",
                             "对象 ACL 与存储桶权限不一致：经 CDN 或自定义域名访问时以存储桶权限为准"],
                "warnings_en": ["The key can't read CDN settings (cdn:DescribeDomains); CDN domains are not listed.",
                                "The object ACL differs from the bucket's: access through a CDN or custom domain follows the bucket permission."],
            ]
        case .s3Unknown:
            return [
                "public": .null, "max_expires_seconds": 604_800,
                "domains": [
                    ["host": "backups.s3.us-west-2.amazonaws.com", "scheme": "https", "kind": "default", "signable": true, "default": true],
                    ["host": "dl.example.net", "scheme": "https", "kind": "manual", "signable": false],
                ],
            ]
        }
    }

    func create(_ req: PublicLinkRequest) async throws -> JSON {
        let info = try await info(path: req.path)
        let host = req.domain.isEmpty ? (info["domains"].array.first { $0["default"].bool }?["host"].str ?? "") : req.domain
        let key = req.path.split(separator: "/").dropFirst(2).joined(separator: "/")
        var url = "https://\(host)/\(key.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? key)"
        var r: JSON = ["domain": JSON(host), "signed": JSON(req.signed), "public": info["public"]]
        if req.signed {
            let exp = Date().addingTimeInterval(TimeInterval(req.expiresSeconds))
            url += "?q-sign-algorithm=sha1&q-ak=AKIDselftestEXAMPLE&q-sign-time=1797000000;\(Int(exp.timeIntervalSince1970))"
                + "&q-key-time=1797000000;\(Int(exp.timeIntervalSince1970))&q-header-list=&q-url-param-list=&q-signature=3f1c0d9e8b7a6f5e4d3c2b1a0f9e8d7c6b5a4f3e"
            if req.download { url += "&response-content-disposition=attachment" }
            r["expires"] = JSON(JSONDate.format(exp))
        }
        r["url"] = JSON(url)
        return r
    }

    func export(_ req: PublicLinkRequest, format: LinkExportFormat, recursive: Bool, to file: URL) async throws -> LinkExportResult {
        try Data("https://example.com/a\n".utf8).write(to: file)
        return LinkExportResult(count: 1, truncated: false)
    }

    func shares() async throws -> JSON {
        [
            "items": [
                ["id": "s1", "url": "https://pan.baidu.com/s/1LmDemoShare", "password": "x7k2", "paths": [JSON(en ? "/Courses/Lecture 01.pdf" : "/课程资料/第 01 讲.pdf")],
                 "expires": "2026-12-21T08:00:00Z", "created": "2026-12-14T08:00:00Z", "storage": JSON(en ? "Baidu" : "百度网盘")],
                ["id": "s2", "url": "https://pan.baidu.com/s/1AnotherShare", "password": "m3p9",
                 "paths": [JSON(en ? "/Photos/2026" : "/照片/2026"), JSON(en ? "/Photos/2025" : "/照片/2025"), JSON(en ? "/Photos/Raw" : "/照片/原片")],
                 "expires": "0001-01-01T00:00:00Z", "created": "2026-12-02T10:30:00Z", "storage": JSON(en ? "Baidu" : "百度网盘")],
                ["id": "s3", "url": "https://www.alipan.com/s/AbCdEfGh123", "paths": [JSON(en ? "/Project/Design.sketch" : "/项目/设计稿.sketch")],
                 "expires": "2026-11-30T00:00:00Z", "created": "2026-11-23T09:00:00Z", "storage": JSON(en ? "Aliyun Drive" : "阿里云盘")],
            ],
            "errors": [["storage": JSON(en ? "Quark" : "夸克网盘"), "code": "auth_expired", "message": JSON(en ? "Sign-in expired. Sign in again." : "登录已失效，请重新登录")]],
        ]
    }

    func cancelShare(id: String, storage: String) async throws {}
}

extension SelfTest {
    /// 访问链接对话框、导出对话框、我的分享、文件菜单里按驱动能力出现的入口（spec §8.5）。
    static func linkTests(w: MainWindowController, frame: NSView) async {
        let st = AppState.shared
        let file: JSON = ["name": "banner.png", "path": "/Tencent COS/media-1250000000/assets/banner.png", "is_dir": false, "size": 182_000, "storage": "Tencent COS"]
        let dir: JSON = ["name": "assets", "path": "/Tencent COS/media-1250000000/assets", "is_dir": true, "storage": "Tencent COS"]
        Prefs.linkExpiry = 0
        Prefs.linkExpiryCustom = false

        await sheet(PublicLinkSheet(entry: file, service: PublicLinkFixture(mode: .hang)), "21-plink-loading", wait: 300)

        // 公共读：默认不带签名
        let pub = PublicLinkSheet(entry: file, service: PublicLinkFixture(mode: .cosPublic))
        _ = pub.view
        _ = await wait(5) { pub.isLoaded }
        if pub.options?.signed != false { fail("21a-plink-public", "公共读默认应不带签名") }
        await sheet(pub, "21a-plink-public")
        await pub.generate()
        await sheet(pub, "21b-plink-public-result", reuse: true)
        // CDN 域名：不能签名
        pub.options?.set(domain: "cdn.example.com")
        await sheet(pub, "21c-plink-cdn-unsignable", reuse: true)
        if pub.options?.signed != false { fail("21c-plink-cdn-unsignable", "CDN 域名应只能不带签名") }

        // 私有读：默认带签名 1 小时；生成后显示过期时间与二维码；底部列出 warnings
        let priv = PublicLinkSheet(entry: file, service: PublicLinkFixture(mode: .cosPrivate))
        _ = priv.view
        _ = await wait(5) { priv.isLoaded }
        if priv.options?.signed != true || priv.options?.expiresSeconds != 3600 { fail("21d-plink-private", "私有读默认应带签名 1 小时") }
        priv.options?.set(expiry: "86400")
        await priv.generate()
        await sheet(priv, "21d-plink-private-signed")
        // 记住上次选择：再开一次默认就是 1 天
        let again = LinkOptions(info: (try? await PublicLinkFixture(mode: .cosPrivate).info(path: file["path"].str)) ?? .null)
        if again.expiresSeconds != 86400 { fail("21d-plink-private-signed", "没有记住上次的有效期") }
        // 不带签名 + 私有读：地址上方警告
        priv.options?.set(signed: false)
        await priv.generate()
        await sheet(priv, "21e-plink-private-unsigned", reuse: true)

        // 权限未知（S3，最长 7 天）：档位只到 7 天；自定义超过上限时提示
        let s3 = PublicLinkSheet(entry: ["name": "db-2026-12-13.tar.zst", "path": "/AWS/backups/db-2026-12-13.tar.zst", "is_dir": false, "size": 3_400_000_000],
                                 service: PublicLinkFixture(mode: .s3Unknown))
        _ = s3.view
        _ = await wait(5) { s3.isLoaded }
        s3.options?.set(expiry: "custom", custom: "10", unit: .days)
        await s3.generate()
        await sheet(s3, "21f-plink-unknown-too-long")
        if s3.options?.problem() == nil { fail("21f-plink-unknown-too-long", "自定义 10 天应超过 7 天上限") }

        // 导出访问链接（目录）
        let ex = ExportLinksSheet(entry: dir, service: PublicLinkFixture(mode: .cosPublic))
        _ = ex.view
        _ = await wait(5) { ex.isLoaded }
        await sheet(ex, "22a-plink-export")
        ex.showDone(LinkExportResult(count: 100_000, truncated: true), file: URL(fileURLWithPath: NSHomeDirectory() + "/Downloads/assets-links.txt"))
        await sheet(ex, "22b-plink-export-truncated", reuse: true)

        // 对象存储的「访问域名」（link_domains，textarea，高级）：由通用表单渲染
        if let cos = st.drivers.first(where: { $0["id"].str == "cos" }) {
            if !cos["fields"].array.contains(where: { $0["key"].str == "link_domains" && $0["type"].str == "textarea" }) {
                fail("24b-storage-cos-advanced", "cos 驱动没有 link_domains 字段")
            }
            let e = StorageEditor(driver: cos, storage: nil)
            _ = e.view
            e.form.expandAdvanced()
            await sheet(e, "24b-storage-cos-advanced")
        } else { fail("24b-storage-cos-advanced", "no cos driver") }

        // 文件菜单：按驱动能力出现入口（不出图，只记结果）
        await menuCheck(w: w)

        // 我的分享：有声明 share 的存储时侧栏出现入口
        let roots = st.rootEntries
        let baidu: JSON = ["name": JSON(L10n.isZh ? "百度网盘" : "Baidu"), "path": JSON(L10n.isZh ? "/百度网盘" : "/Baidu"), "kind": "storage", "driver": "baidu", "status": "ok", "is_dir": true]
        st.rootEntries = roots + [baidu]
        w.sidebar.setInfo(baidu["path"].str, ["total": 2_199_023_255_552, "used": 812_000_000_000])
        w.sidebar.reload(force: true)
        if let p = w.page("shares") as? MySharesPage {
            p.service = PublicLinkFixture(mode: .cosPublic)
            p.loaded = false
            w.show("shares")
            if !(await wait { p.ready }) { fail("23-my-shares", "timeout") } else {
                await settle(350)
                frame.window?.layoutIfNeeded()
                await snapshot(frame, "23-my-shares", window: frame.window)
            }
            p.apply(["items": [], "errors": []])
            await settle(200)
            await snapshot(frame, "23b-my-shares-empty", window: frame.window)
        }
        st.rootEntries = roots
        w.sidebar.reload(force: true)
        if st.hasShareStorage { fail("23-my-shares", "没有声明 share 的存储时不应出现入口") }
        w.show("files")
    }

    /// 文件菜单里的「生成访问链接…」「导出访问链接…」「分享…」按驱动声明出现。
    static func menuCheck(w: MainWindowController) async {
        let name = "24-link-menus"
        let st = AppState.shared
        guard let pane = (w.page("files") as? FilesPage)?.pane else { fail(name, "no pane"); return }
        let roots = st.rootEntries
        let drivers = st.drivers
        defer { st.rootEntries = roots; st.drivers = drivers }
        st.rootEntries = roots + [
            ["name": "Tencent COS", "path": "/Tencent COS", "kind": "storage", "driver": "cos", "status": "ok", "is_dir": true],
            ["name": "Baidu", "path": "/Baidu", "kind": "storage", "driver": "baidu", "status": "ok", "is_dir": true],
            ["name": "nas", "path": "/nas", "kind": "remote", "driver": "lemuni", "status": "ok", "is_dir": true],
        ]
        st.noteStorages([["name": "Photos", "path": "/nas/Photos", "kind": "storage", "storage": "nas/Photos", "driver": "oss", "is_dir": true]])
        func titles(_ sel: [JSON]) -> Set<String> { Set(pane.contextMenu(sel).items.map(\.title)) }
        let create = tr("plink.menu_create"), export = tr("plink.menu_export"), share = tr("files.share")
        let f = { (p: String, s: String, dir: Bool) -> JSON in ["name": JSON(Paths.base(p)), "path": JSON(p), "is_dir": JSON(dir), "storage": JSON(s)] }
        var errs: [String] = []
        func expect(_ label: String, _ sel: [JSON], has: [String], not: [String]) {
            let t = titles(sel)
            for h in has where !t.contains(h) { errs.append("\(label) 缺少「\(h)」") }
            for n in not where t.contains(n) { errs.append("\(label) 不应有「\(n)」") }
        }
        expect("cos 文件", [f("/Tencent COS/b/a.png", "Tencent COS", false)], has: [create], not: [export, share])
        expect("cos 目录", [f("/Tencent COS/b/dir", "Tencent COS", true)], has: [export], not: [create, share])
        expect("cos 多选", [f("/Tencent COS/b/a.png", "Tencent COS", false), f("/Tencent COS/b/c.png", "Tencent COS", false)], has: [], not: [create, export, share])
        expect("百度文件", [f("/Baidu/a.mp4", "Baidu", false)], has: [share], not: [create, export])
        expect("本机目录文件", [f("/Workspace/README.md", "Workspace", false)], has: [], not: [create, export, share])
        expect("远程服务器下的 oss", [f("/nas/Photos/x.jpg", "nas/Photos", false)], has: [create], not: [share])
        // 旧版内核：驱动表没有 links，保持「分享…」总显示
        st.drivers = drivers.map { d in var x = d; x["links"] = .null; return x }
        expect("旧版内核", [f("/Workspace/README.md", "Workspace", false)], has: [share], not: [create, export])
        shots.append(Shot(name: name, file: "", ok: errs.isEmpty, error: errs.joined(separator: "；"), ms: 0))
    }
}
