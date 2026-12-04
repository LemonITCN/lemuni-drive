import LemuniDriveKit
import SwiftUI
import UIKit
import WebKit

/// 内嵌官方登录页（docs/drivers.md §3.2，Kind=webview）。
///
/// - 每次登录用全新的、不持久化的浏览器数据（WKWebsiteDataStore.nonPersistent()），结束后清掉；
/// - 第三方登录的弹窗（window.open）用同一个 configuration 打开，共享会话；拉起其他 App 的自定义 scheme 交给系统；
/// - 只读：只执行驱动给的 success_js（主框架），不注入其他脚本，不自动填写、不点击任何东西；
/// - 顶部显示当前域名与 HTTPS 状态；取到的 Cookie 只交给内核（/login/poll），不写日志、不落盘。
struct WebLoginView: UIViewControllerRepresentable {
    let spec: WebViewSpec
    var onSuccess: (_ cookies: [WebCookie], _ result: String?, _ url: String?) -> Void
    var onFailure: (String) -> Void

    func makeUIViewController(context: Context) -> WebLoginController {
        let c = WebLoginController(spec: spec)
        c.onSuccess = onSuccess
        c.onFailure = onFailure
        return c
    }

    func updateUIViewController(_ vc: WebLoginController, context: Context) {}
}

final class WebLoginController: UIViewController, WKNavigationDelegate, WKUIDelegate, WKHTTPCookieStoreObserver {
    let spec: WebViewSpec
    var onSuccess: (([WebCookie], String?, String?) -> Void)?
    var onFailure: ((String) -> Void)?

    private let store = WKWebsiteDataStore.nonPersistent()
    private var config: WKWebViewConfiguration!
    private var web: WKWebView!
    private var popups: [WKWebView] = []
    private let bar = UIView()
    private let lock = UIImageView()
    private let host = UILabel()
    private let progress = UIProgressView(progressViewStyle: .bar)
    private let finishing = UIActivityIndicatorView(style: .medium)
    private var timer: Timer?
    private var checking = false
    private var finished = false
    private var observations: [NSKeyValueObservation] = []
    private var afterLoad: (() -> Void)?
    private var started = Date()

    init(spec: WebViewSpec) {
        self.spec = spec
        super.init(nibName: nil, bundle: nil)
    }

    required init?(coder: NSCoder) { fatalError() }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .systemBackground
        let cfg = WKWebViewConfiguration()
        cfg.websiteDataStore = store
        cfg.defaultWebpagePreferences.allowsContentJavaScript = true
        cfg.preferences.javaScriptCanOpenWindowsAutomatically = true
        config = cfg
        web = makeWebView(cfg)
        store.httpCookieStore.add(self)

        // 地址栏：锁 + 域名（只读）
        bar.backgroundColor = .secondarySystemBackground
        lock.contentMode = .scaleAspectFit
        lock.tintColor = .secondaryLabel
        host.font = .preferredFont(forTextStyle: .footnote)
        host.textColor = .secondaryLabel
        host.lineBreakMode = .byTruncatingHead
        finishing.hidesWhenStopped = true
        let row = UIStackView(arrangedSubviews: [lock, host, finishing])
        row.spacing = 6
        row.alignment = .center
        for v in [bar, row, progress, web!] as [UIView] { v.translatesAutoresizingMaskIntoConstraints = false }
        view.addSubview(bar)
        bar.addSubview(row)
        view.addSubview(progress)
        view.addSubview(web)
        NSLayoutConstraint.activate([
            bar.topAnchor.constraint(equalTo: view.safeAreaLayoutGuide.topAnchor),
            bar.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            bar.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            bar.heightAnchor.constraint(equalToConstant: 30),
            row.centerXAnchor.constraint(equalTo: bar.centerXAnchor),
            row.centerYAnchor.constraint(equalTo: bar.centerYAnchor),
            row.leadingAnchor.constraint(greaterThanOrEqualTo: bar.leadingAnchor, constant: 12),
            lock.widthAnchor.constraint(equalToConstant: 12),
            progress.topAnchor.constraint(equalTo: bar.bottomAnchor),
            progress.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            progress.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            web.topAnchor.constraint(equalTo: progress.bottomAnchor),
            web.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            web.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            web.bottomAnchor.constraint(equalTo: view.bottomAnchor),
        ])
        observations.append(web.observe(\.estimatedProgress) { [weak self] w, _ in
            self?.progress.setProgress(Float(w.estimatedProgress), animated: true)
            self?.progress.isHidden = w.estimatedProgress >= 1
        })
        observations.append(web.observe(\.url) { [weak self] w, _ in self?.updateAddress(w.url) })
        observations.append(web.observe(\.hasOnlySecureContent) { [weak self] w, _ in self?.updateAddress(w.url) })

        guard spec.isSecure, let url = URL(string: spec.url) else {
            fail(L("登录页地址不是 https，已拒绝打开", "The sign-in page is not HTTPS and was not opened"))
            return
        }
        web.load(URLRequest(url: url))
        started = Date()
        timer = Timer.scheduledTimer(withTimeInterval: 1, repeats: true) { [weak self] _ in self?.tick() }
    }

    override func viewDidDisappear(_ animated: Bool) {
        super.viewDidDisappear(animated)
        if isBeingDismissed || isMovingFromParent || parent == nil { cleanup() }
    }

    deinit {
        timer?.invalidate()
    }

    private func makeWebView(_ cfg: WKWebViewConfiguration) -> WKWebView {
        let w = WKWebView(frame: .zero, configuration: cfg)
        w.navigationDelegate = self
        w.uiDelegate = self
        w.allowsBackForwardNavigationGestures = true
        if !spec.userAgent.isEmpty { w.customUserAgent = spec.userAgent }
        return w
    }

    private func updateAddress(_ url: URL?) {
        let (h, secure) = WebLogin.displayHost(url)
        host.text = h
        lock.image = UIImage(systemName: secure ? "lock.fill" : "exclamationmark.triangle.fill")
        lock.tintColor = secure ? .secondaryLabel : .systemOrange
    }

    // MARK: 判定

    private func tick() {
        if spec.timeoutSec > 0, Date().timeIntervalSince(started) > Double(spec.timeoutSec) {
            fail(L("登录超时，请重新开始", "Sign-in timed out. Start again."))
            return
        }
        check()
    }

    private func check() {
        guard !finished, !checking else { return }
        checking = true
        store.httpCookieStore.getAllCookies { [weak self] cookies in
            guard let self, !self.finished else { return }
            let list = cookies.map(Self.convert)
            if WebLogin.cookiesSatisfied(self.spec, list) {
                self.succeed(result: nil)
                return
            }
            guard !self.spec.successJS.isEmpty else {
                self.checking = false
                return
            }
            self.web.evaluateJavaScript(self.spec.successJS) { value, _ in
                self.checking = false
                if let r = WebLogin.scriptSatisfied(value) { self.succeed(result: r) }
            }
        }
    }

    static func convert(_ c: HTTPCookie) -> WebCookie {
        WebCookie(name: c.name, value: c.value, domain: c.domain, path: c.path,
                  expires: c.expiresDate.map { Int64($0.timeIntervalSince1970) } ?? 0, httpOnly: c.isHTTPOnly, secure: c.isSecure)
    }

    /// 判定成功：依次打开 after_urls（拿补充 Cookie），再收集并提交。
    private func succeed(result: String?) {
        guard !finished else { return }
        finished = true
        timer?.invalidate()
        finishing.startAnimating()
        web.isUserInteractionEnabled = false
        var queue = spec.afterURLs.compactMap { URL(string: $0) }.filter { $0.scheme?.lowercased() == "https" }
        func next() {
            guard !queue.isEmpty else { collect(result: result); return }
            let u = queue.removeFirst()
            var done = false
            let finish = { [weak self] in
                guard !done else { return }
                done = true
                self?.afterLoad = nil
                next()
            }
            afterLoad = finish
            web.load(URLRequest(url: u))
            // 页面一直加载不完也不卡住：15 秒后继续
            DispatchQueue.main.asyncAfter(deadline: .now() + 15) { finish() }
        }
        next()
    }

    private func collect(result: String?) {
        store.httpCookieStore.getAllCookies { [weak self] cookies in
            guard let self else { return }
            let picked = WebLogin.collect(self.spec, cookies.map(Self.convert))
            let url = self.web.url?.absoluteString
            self.cleanup()
            self.onSuccess?(picked, result, url)
        }
    }

    private func fail(_ message: String) {
        guard !finished else { return }
        finished = true
        timer?.invalidate()
        cleanup()
        onFailure?(message)
    }

    /// 结束后清掉这次登录的全部浏览器数据。
    private func cleanup() {
        timer?.invalidate()
        timer = nil
        store.httpCookieStore.remove(self)
        web?.stopLoading()
        store.removeData(ofTypes: WKWebsiteDataStore.allWebsiteDataTypes(), modifiedSince: .distantPast) {}
    }

    // MARK: WKHTTPCookieStoreObserver

    func cookiesDidChange(in cookieStore: WKHTTPCookieStore) {
        DispatchQueue.main.async { [weak self] in self?.check() }
    }

    // MARK: WKNavigationDelegate

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        if webView === web, let f = afterLoad {
            f()
            return
        }
        check()
    }

    func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
        if webView === web, let f = afterLoad { f() }
    }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        if webView === web, let f = afterLoad { f() }
    }

    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction, decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        guard let url = action.request.url, let scheme = url.scheme?.lowercased() else {
            decisionHandler(.allow)
            return
        }
        if ["http", "https", "about", "data", "blob", "javascript"].contains(scheme) {
            decisionHandler(.allow)
            return
        }
        // 第三方登录拉起对应 App（weixin:// 等）：交给系统，回来后页面继续
        decisionHandler(.cancel)
        UIApplication.shared.open(url)
    }

    // MARK: WKUIDelegate（弹窗）

    func webView(_ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration, for navigationAction: WKNavigationAction,
                 windowFeatures: WKWindowFeatures) -> WKWebView? {
        // 必须用系统给的 configuration（与打开者共享会话）
        let popup = makeWebView(configuration)
        popup.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(popup)
        NSLayoutConstraint.activate([
            popup.topAnchor.constraint(equalTo: progress.bottomAnchor),
            popup.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            popup.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            popup.bottomAnchor.constraint(equalTo: view.bottomAnchor),
        ])
        popups.append(popup)
        observations.append(popup.observe(\.url) { [weak self] w, _ in self?.updateAddress(w.url) })
        return popup
    }

    func webViewDidClose(_ webView: WKWebView) {
        guard let i = popups.firstIndex(where: { $0 === webView }) else { return }
        popups.remove(at: i)
        webView.removeFromSuperview()
        updateAddress((popups.last ?? web).url)
        check()
    }

    func webView(_ webView: WKWebView, runJavaScriptAlertPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo,
                 completionHandler: @escaping () -> Void) {
        let a = UIAlertController(title: frame.request.url?.host, message: message, preferredStyle: .alert)
        a.addAction(UIAlertAction(title: L("好", "OK"), style: .default) { _ in completionHandler() })
        present(a, animated: true)
    }

    func webView(_ webView: WKWebView, runJavaScriptConfirmPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo,
                 completionHandler: @escaping (Bool) -> Void) {
        let a = UIAlertController(title: frame.request.url?.host, message: message, preferredStyle: .alert)
        a.addAction(UIAlertAction(title: L("取消", "Cancel"), style: .cancel) { _ in completionHandler(false) })
        a.addAction(UIAlertAction(title: L("好", "OK"), style: .default) { _ in completionHandler(true) })
        present(a, animated: true)
    }
}
