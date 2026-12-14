import AppKit
import LemuniDriveKit
import WebKit

/// 内嵌官方登录页（AuthStep kind=webview，docs/drivers.md §3.2）：WKWebView 打开网盘官方登录页，用户在页面里用任意方式登录
/// （账号密码、短信、扫码、微信 / QQ / 支付宝 / 微博等第三方），人机验证由用户自己完成。
///
/// 本窗口只做两件事：判定登录是否已经成功（success_cookies / success_js）、读出凭据（cookie_domains 内的 Cookie，含 HttpOnly）。
/// - 不自动填写表单、不点击任何按钮、不处理验证码，除 success_js（只读表达式，主框架）外不向页面注入脚本；
/// - 每次登录用全新的不持久化数据（WKWebsiteDataStore.nonPersistent()），结束（成功、失败、取消、超时）后清掉；
/// - window.open 弹窗（第三方登录）用同一个 configuration 开子窗口，共享会话数据；不限制可访问的域名；
/// - 地址栏显示当前地址与 HTTPS 状态，让用户确认是官方页面；
/// - 取到的 Cookie 只在内存里交给 LoginDialog，经本机控制通道提交给守护进程，不写日志、不落盘。
final class WebLoginWindow: NSWindowController, NSWindowDelegate, WKNavigationDelegate, WKUIDelegate {
    enum Outcome {
        case success(cookies: [WebLogin.Cookie], result: String, url: String)
        case cancelled
        case timedOut
    }

    private enum Phase { case waiting, finishing, done }

    let spec: WebLogin.Spec
    private let store = WKWebsiteDataStore.nonPersistent()
    private let config = WKWebViewConfiguration()
    let webView: WKWebView
    let bar: BrowserBar
    private var phase = Phase.waiting
    private var checking = false
    private var timer: Timer?
    private var deadline = Date.distantFuture
    private var popups: [WebPopupWindow] = []
    /// after_urls 阶段：当前地址是否已加载完成（或失败）。
    private var afterLoaded = false
    var onFinish: ((Outcome) -> Void)?
    /// 自测：只渲染给定的本地页面（baseURL 为 spec.url，不访问网络），不做登录判定。
    var fixtureHTML: String?
    /// 自测：页面加载完成。
    private(set) var loaded = false

    init(spec: WebLogin.Spec) {
        self.spec = spec
        config.websiteDataStore = store
        config.preferences.javaScriptCanOpenWindowsAutomatically = true
        config.defaultWebpagePreferences.allowsContentJavaScript = true
        webView = WKWebView(frame: NSRect(x: 0, y: 0, width: 980, height: 660), configuration: config)
        if !spec.userAgent.isEmpty { webView.customUserAgent = spec.userAgent }
        webView.allowsBackForwardNavigationGestures = true
        bar = BrowserBar(popup: false)
        let w = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 980, height: 720), styleMask: [.titled, .closable, .miniaturizable, .resizable],
                         backing: .buffered, defer: true)
        w.isReleasedWhenClosed = false
        w.minSize = NSSize(width: 480, height: 420)
        w.title = tr("weblogin.window_title", ["host": WebLogin.displayHost(spec.url)])
        w.tabbingMode = .disallowed
        super.init(window: w)
        w.delegate = self
        webView.navigationDelegate = self
        webView.uiDelegate = self
        bar.onBack = { [weak self] in self?.webView.goBack() }
        bar.onReload = { [weak self] in self?.webView.reload() }
        bar.onCancel = { [weak self] in self?.finish(.cancelled) }
        let content = NSView()
        bar.translatesAutoresizingMaskIntoConstraints = false
        webView.translatesAutoresizingMaskIntoConstraints = false
        content.addSubview(bar)
        content.addSubview(webView)
        NSLayoutConstraint.activate([
            bar.leadingAnchor.constraint(equalTo: content.leadingAnchor),
            bar.trailingAnchor.constraint(equalTo: content.trailingAnchor),
            bar.topAnchor.constraint(equalTo: content.topAnchor),
            webView.leadingAnchor.constraint(equalTo: content.leadingAnchor),
            webView.trailingAnchor.constraint(equalTo: content.trailingAnchor),
            webView.topAnchor.constraint(equalTo: bar.bottomAnchor),
            webView.bottomAnchor.constraint(equalTo: content.bottomAnchor),
        ])
        w.contentView = content
        bar.setStatus(tr("weblogin.waiting"), busy: false)
        refreshBar()
    }
    required init?(coder: NSCoder) { fatalError() }

    /// 打开窗口并开始加载登录页；每秒检查一次是否已登录成功（页面每次加载完成时也检查）。
    func start(show: Bool = true) {
        guard let url = spec.url else { return }
        deadline = spec.deadline(from: Date())
        if let html = fixtureHTML {
            webView.loadHTMLString(html, baseURL: url)
        } else {
            webView.load(URLRequest(url: url))
            timer = Timer.scheduledTimer(withTimeInterval: 1, repeats: true) { [weak self] _ in
                MainActor.assumeIsolated { self?.tick() }
            }
        }
        refreshBar()
        if show {
            window?.center()
            showWindow(nil)
            window?.makeKeyAndOrderFront(nil)
        }
    }

    /// 外部取消（登录对话框关闭时）。
    func cancel() { finish(.cancelled) }

    private func tick() {
        refreshBar()
        check()
    }

    // MARK: 判定登录成功

    /// success_cookies 全部出现，或 success_js 返回非空字符串，即判定成功。Cookie 必须在主线程读（WKHTTPCookieStore）。
    private func check() {
        guard phase == .waiting, !checking, fixtureHTML == nil else { return }
        if Date() >= deadline { finish(.timedOut); return }
        checking = true
        store.httpCookieStore.getAllCookies { [weak self] cookies in
            MainActor.assumeIsolated {
                guard let self, self.phase == .waiting else { self?.checking = false; return }
                let byCookie = WebLogin.cookiesSatisfied(self.spec.successCookies, cookies.map(WebLogin.Cookie.init))
                if self.spec.successJS.isEmpty {
                    self.checking = false
                    if byCookie { self.succeed(result: "") }
                    return
                }
                // 只读表达式，在主框架里执行；页面加载中执行失败时等下一次
                self.webView.evaluateJavaScript(self.spec.successJS) { [weak self] value, _ in
                    MainActor.assumeIsolated {
                        guard let self else { return }
                        self.checking = false
                        guard self.phase == .waiting else { return }
                        let r = WebLogin.scriptResult(value)
                        if byCookie || r != nil { self.succeed(result: r ?? "") }
                    }
                }
            }
        }
    }

    /// 判定成功后：依次打开 after_urls（等加载完成、重定向结束）拿补充 Cookie，再收集 cookie_domains 内的 Cookie。
    private func succeed(result: String) {
        guard phase == .waiting else { return }
        phase = .finishing
        timer?.invalidate()
        timer = nil
        bar.setStatus(tr("weblogin.finishing"), busy: true)
        Task { @MainActor in
            for u in spec.afterURLs {
                guard phase == .finishing else { return }
                await open(u)
            }
            guard phase == .finishing else { return }
            let all = await allCookies()
            let cookies = WebLogin.collect(all, domains: spec.cookieDomains)
            finish(.success(cookies: cookies, result: result, url: webView.url?.absoluteString ?? ""))
        }
    }

    private func open(_ u: URL) async {
        afterLoaded = false
        webView.load(URLRequest(url: u))
        let end = Date().addingTimeInterval(20)
        while Date() < end, phase == .finishing {
            try? await Task.sleep(nanoseconds: 200_000_000)
            if afterLoaded && !webView.isLoading {
                // 页面脚本可能再跳转一次：稍等后仍不在加载才算结束
                try? await Task.sleep(nanoseconds: 600_000_000)
                if !webView.isLoading { return }
            }
        }
    }

    private func allCookies() async -> [WebLogin.Cookie] {
        await withCheckedContinuation { (c: CheckedContinuation<[WebLogin.Cookie], Never>) in
            store.httpCookieStore.getAllCookies { cookies in c.resume(returning: cookies.map(WebLogin.Cookie.init)) }
        }
    }

    /// 结束：关闭弹窗与窗口、清掉本次登录的全部浏览数据，然后回报结果（只回报一次）。
    private func finish(_ outcome: Outcome) {
        guard phase != .done else { return }
        phase = .done
        timer?.invalidate()
        timer = nil
        for p in popups { p.closeQuietly() }
        popups.removeAll()
        webView.stopLoading()
        webView.navigationDelegate = nil
        webView.uiDelegate = nil
        store.removeData(ofTypes: WKWebsiteDataStore.allWebsiteDataTypes(), modifiedSince: .distantPast) {}
        window?.delegate = nil
        window?.close()
        onFinish?(outcome)
        onFinish = nil
    }

    func windowWillClose(_ notification: Notification) { finish(.cancelled) }

    // MARK: 地址栏

    private func refreshBar() {
        bar.update(url: webView.url ?? (loaded ? nil : spec.url), secure: isSecure(webView), canGoBack: webView.canGoBack,
                   loading: webView.isLoading)
    }

    private func isSecure(_ v: WKWebView) -> Bool {
        guard let u = v.url ?? spec.url, u.scheme?.lowercased() == "https" else { return false }
        // 自测的本地页面没有真实的 TLS 连接：按地址判断
        return fixtureHTML != nil || v.hasOnlySecureContent
    }

    // MARK: WKNavigationDelegate

    func webView(_ webView: WKWebView, decidePolicyFor navigationAction: WKNavigationAction,
                 decisionHandler: @escaping @MainActor (WKNavigationActionPolicy) -> Void) {
        decisionHandler(WebNavigation.policy(for: navigationAction))
    }

    func webView(_ webView: WKWebView, didStartProvisionalNavigation navigation: WKNavigation!) { refreshBar() }
    func webView(_ webView: WKWebView, didReceiveServerRedirectForProvisionalNavigation navigation: WKNavigation!) { refreshBar() }
    func webView(_ webView: WKWebView, didCommit navigation: WKNavigation!) { refreshBar() }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        loaded = true
        afterLoaded = true
        refreshBar()
        check()
    }

    func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
        afterLoaded = true
        refreshBar()
    }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        afterLoaded = true
        refreshBar()
    }

    // MARK: WKUIDelegate

    /// window.open（第三方登录）：用系统给的 configuration（同一个数据存储）开子窗口。
    func webView(_ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration, for navigationAction: WKNavigationAction,
                 windowFeatures: WKWindowFeatures) -> WKWebView? {
        popup(configuration)
    }

    /// 开子窗口；弹窗里的页面再开弹窗时也由主窗口统一管理（结束时一起关闭）。
    func popup(_ configuration: WKWebViewConfiguration) -> WKWebView? {
        guard phase != .done else { return nil }
        let p = WebPopupWindow(configuration: configuration, owner: self)
        popups.append(p)
        p.onClosed = { [weak self, weak p] in self?.popups.removeAll { $0 === p } }
        p.present(relativeTo: window)
        return p.webView
    }

    func webView(_ webView: WKWebView, runJavaScriptAlertPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo,
                 completionHandler: @escaping @MainActor () -> Void) {
        WebNavigation.alert(message, confirm: false, in: window) { _ in completionHandler() }
    }

    func webView(_ webView: WKWebView, runJavaScriptConfirmPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo,
                 completionHandler: @escaping @MainActor (Bool) -> Void) {
        WebNavigation.alert(message, confirm: true, in: window, completionHandler)
    }
}

/// 第三方登录等 window.open 打开的子窗口：同一个 configuration（同一份不持久化数据），同样显示地址与 HTTPS 状态。
final class WebPopupWindow: NSWindowController, NSWindowDelegate, WKNavigationDelegate, WKUIDelegate {
    let webView: WKWebView
    private let bar = BrowserBar(popup: true)
    private weak var login: WebLoginWindow?
    var onClosed: (() -> Void)?

    init(configuration: WKWebViewConfiguration, owner: WebLoginWindow) {
        self.login = owner
        webView = WKWebView(frame: NSRect(x: 0, y: 0, width: 620, height: 600), configuration: configuration)
        if let ua = owner.webView.customUserAgent, !ua.isEmpty { webView.customUserAgent = ua }
        let w = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 620, height: 660), styleMask: [.titled, .closable, .resizable],
                         backing: .buffered, defer: true)
        w.isReleasedWhenClosed = false
        w.title = tr("weblogin.popup_title")
        w.tabbingMode = .disallowed
        super.init(window: w)
        w.delegate = self
        webView.navigationDelegate = self
        webView.uiDelegate = self
        bar.onBack = { [weak self] in self?.webView.goBack() }
        bar.onReload = { [weak self] in self?.webView.reload() }
        bar.onCancel = { [weak self] in self?.window?.close() }
        let content = NSView()
        bar.translatesAutoresizingMaskIntoConstraints = false
        webView.translatesAutoresizingMaskIntoConstraints = false
        content.addSubview(bar)
        content.addSubview(webView)
        NSLayoutConstraint.activate([
            bar.leadingAnchor.constraint(equalTo: content.leadingAnchor),
            bar.trailingAnchor.constraint(equalTo: content.trailingAnchor),
            bar.topAnchor.constraint(equalTo: content.topAnchor),
            webView.leadingAnchor.constraint(equalTo: content.leadingAnchor),
            webView.trailingAnchor.constraint(equalTo: content.trailingAnchor),
            webView.topAnchor.constraint(equalTo: bar.bottomAnchor),
            webView.bottomAnchor.constraint(equalTo: content.bottomAnchor),
        ])
        w.contentView = content
    }
    required init?(coder: NSCoder) { fatalError() }

    func present(relativeTo parent: NSWindow?) {
        if let p = parent?.frame, let w = window {
            w.setFrameTopLeftPoint(NSPoint(x: p.minX + 40, y: p.maxY - 40))
        } else { window?.center() }
        showWindow(nil)
    }

    func closeQuietly() {
        webView.stopLoading()
        webView.navigationDelegate = nil
        webView.uiDelegate = nil
        window?.delegate = nil
        window?.close()
    }

    func windowWillClose(_ notification: Notification) {
        webView.stopLoading()
        onClosed?()
    }

    private func refreshBar() {
        let secure = webView.url?.scheme?.lowercased() == "https" && webView.hasOnlySecureContent
        bar.update(url: webView.url, secure: secure, canGoBack: webView.canGoBack, loading: webView.isLoading)
        if let t = webView.title, !t.isEmpty { window?.title = t }
    }

    func webView(_ webView: WKWebView, decidePolicyFor navigationAction: WKNavigationAction,
                 decisionHandler: @escaping @MainActor (WKNavigationActionPolicy) -> Void) {
        decisionHandler(WebNavigation.policy(for: navigationAction))
    }
    func webView(_ webView: WKWebView, didStartProvisionalNavigation navigation: WKNavigation!) { refreshBar() }
    func webView(_ webView: WKWebView, didCommit navigation: WKNavigation!) { refreshBar() }
    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) { refreshBar() }
    func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) { refreshBar() }

    func webView(_ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration, for navigationAction: WKNavigationAction,
                 windowFeatures: WKWindowFeatures) -> WKWebView? {
        login?.popup(configuration)
    }

    /// 第三方登录完成后页面调用 window.close()。
    func webViewDidClose(_ webView: WKWebView) { window?.close() }

    func webView(_ webView: WKWebView, runJavaScriptAlertPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo,
                 completionHandler: @escaping @MainActor () -> Void) {
        WebNavigation.alert(message, confirm: false, in: window) { _ in completionHandler() }
    }

    func webView(_ webView: WKWebView, runJavaScriptConfirmPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo,
                 completionHandler: @escaping @MainActor (Bool) -> Void) {
        WebNavigation.alert(message, confirm: true, in: window, completionHandler)
    }
}

/// 登录页的导航规则：http / https / about / data / blob 在页面里打开（不限制域名）；
/// 其他 scheme（第三方 App 的拉起链接）只在用户点击时交给系统处理，页面自动跳转的不处理。
enum WebNavigation {
    static func policy(for action: WKNavigationAction) -> WKNavigationActionPolicy {
        guard let u = action.request.url, let scheme = u.scheme?.lowercased() else { return .allow }
        if ["http", "https", "about", "data", "blob", "javascript"].contains(scheme) { return .allow }
        if action.navigationType == .linkActivated { NSWorkspace.shared.open(u) }
        return .cancel
    }

    /// 页面的 alert / confirm：以 sheet 显示在登录窗口上。
    static func alert(_ message: String, confirm: Bool, in window: NSWindow?, _ done: @escaping (Bool) -> Void) {
        let a = NSAlert()
        a.messageText = message
        a.addButton(withTitle: tr("common.ok"))
        if confirm { a.addButton(withTitle: tr("common.cancel")) }
        if let w = window, w.isVisible {
            a.beginSheetModal(for: w) { r in done(r == .alertFirstButtonReturn) }
        } else {
            done(!confirm)
        }
    }
}

/// 登录窗口顶部的栏：后退、重新载入、锁图标 + 当前地址（主机名突出显示）、状态、取消。
final class BrowserBar: NSView {
    var onBack: (() -> Void)?
    var onReload: (() -> Void)?
    var onCancel: (() -> Void)?
    private let back = NSButton()
    private let reload = NSButton()
    private let lock = NSImageView()
    private let address = NSTextField(labelWithString: "")
    private let status = UI.label("", size: 12, color: .secondaryLabelColor)
    private let spinner = NSProgressIndicator()
    private let cancel: NSButton

    init(popup: Bool) {
        cancel = NSButton(title: popup ? tr("common.close") : tr("common.cancel"), target: nil, action: nil)
        super.init(frame: .zero)
        for (b, s, tip) in [(back, "chevron.backward", tr("weblogin.back")), (reload, "arrow.clockwise", tr("weblogin.reload"))] {
            b.image = sym(s, size: 13)
            b.bezelStyle = .texturedRounded
            b.toolTip = tip
            b.setAccessibilityLabel(tip)
        }
        back.onAction { [weak self] _ in self?.onBack?() }
        reload.onAction { [weak self] _ in self?.onReload?() }
        cancel.bezelStyle = .rounded
        cancel.onAction { [weak self] _ in self?.onCancel?() }
        address.lineBreakMode = .byTruncatingTail
        address.cell?.usesSingleLineMode = true
        address.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        address.isSelectable = true
        let field = NSBox()
        field.boxType = .custom
        field.cornerRadius = 6
        field.borderWidth = 0
        field.fillColor = .quaternaryLabelColor.withAlphaComponent(0.06)
        field.titlePosition = .noTitle
        field.contentViewMargins = NSSize(width: 8, height: 4)
        let inner = UI.hstack([lock, address], spacing: 6)
        UI.pin(inner, in: field.contentView!)
        field.setContentHuggingPriority(.defaultLow, for: .horizontal)
        spinner.style = .spinning
        spinner.controlSize = .small
        spinner.isDisplayedWhenStopped = false
        status.setContentCompressionResistancePriority(.required, for: .horizontal)
        let row = UI.hstack([back, reload, field, spinner, status, cancel], spacing: 8)
        UI.pin(row, in: self, insets: NSEdgeInsets(top: 8, left: 10, bottom: 8, right: 12))
        let line = UI.separator()
        line.translatesAutoresizingMaskIntoConstraints = false
        addSubview(line)
        NSLayoutConstraint.activate([
            line.leadingAnchor.constraint(equalTo: leadingAnchor),
            line.trailingAnchor.constraint(equalTo: trailingAnchor),
            line.bottomAnchor.constraint(equalTo: bottomAnchor),
            field.heightAnchor.constraint(equalToConstant: 26),
        ])
    }
    required init?(coder: NSCoder) { fatalError() }

    override func draw(_ dirtyRect: NSRect) {
        NSColor.windowBackgroundColor.setFill()
        dirtyRect.intersection(bounds).fill()
    }

    func update(url: URL?, secure: Bool, canGoBack: Bool, loading: Bool) {
        back.isEnabled = canGoBack
        lock.image = sym(secure ? "lock.fill" : "exclamationmark.triangle.fill", size: 11)
        lock.contentTintColor = secure ? .secondaryLabelColor : .systemOrange
        lock.toolTip = secure ? tr("weblogin.secure") : tr("weblogin.insecure")
        lock.setAccessibilityLabel(lock.toolTip)
        let s = NSMutableAttributedString()
        if let u = url {
            let host = WebLogin.displayHost(u)
            var rest = u.absoluteString
            if let r = rest.range(of: host) { rest = String(rest[r.upperBound...]) }
            let scheme = (u.scheme ?? "") + "://"
            s.append(NSAttributedString(string: scheme, attributes: [.foregroundColor: NSColor.tertiaryLabelColor, .font: NSFont.systemFont(ofSize: 12.5)]))
            s.append(NSAttributedString(string: host, attributes: [.foregroundColor: NSColor.labelColor, .font: NSFont.systemFont(ofSize: 12.5, weight: .medium)]))
            s.append(NSAttributedString(string: rest, attributes: [.foregroundColor: NSColor.secondaryLabelColor, .font: NSFont.systemFont(ofSize: 12.5)]))
        }
        address.attributedStringValue = s
        address.toolTip = url?.absoluteString
        reload.isEnabled = url != nil
        _ = loading
    }

    func setStatus(_ text: String, busy: Bool) {
        status.stringValue = text
        busy ? spinner.startAnimation(nil) : spinner.stopAnimation(nil)
    }
}
