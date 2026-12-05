import SwiftUI
import UIKit

/// 让窗格接收系统「编辑」菜单的拷贝 / 剪切 / 粘贴 / 全选（iPad 外接键盘 ⌘C ⌘X ⌘V ⌘A）。
/// 走 UIKit 响应链：窗格有焦点时这个不可见的视图成为第一响应者；搜索框获得焦点时它自然让位，文字照常拷贝粘贴。
struct KeyResponder: UIViewRepresentable {
    var active: Bool
    var onCopy: () -> Void
    var onCut: () -> Void
    var onPaste: () -> Void
    var onSelectAll: () -> Void
    var canCopy: () -> Bool

    func makeUIView(context: Context) -> ResponderView {
        let v = ResponderView()
        v.isUserInteractionEnabled = false
        return v
    }

    func updateUIView(_ v: ResponderView, context: Context) {
        v.onCopy = onCopy
        v.onCut = onCut
        v.onPaste = onPaste
        v.onSelectAll = onSelectAll
        v.canCopy = canCopy
        v.wanted = active
        if active {
            DispatchQueue.main.async {
                // 别从输入框手里抢焦点
                if v.window != nil, !(Self.currentFirstResponder(in: v.window) is UITextInput) { v.becomeFirstResponder() }
            }
        } else if v.isFirstResponder {
            v.resignFirstResponder()
        }
    }

    static func currentFirstResponder(in window: UIWindow?) -> UIResponder? {
        func find(_ view: UIView) -> UIResponder? {
            if view.isFirstResponder { return view }
            for s in view.subviews { if let r = find(s) { return r } }
            return nil
        }
        return window.flatMap(find)
    }

    final class ResponderView: UIView {
        var onCopy: () -> Void = {}
        var onCut: () -> Void = {}
        var onPaste: () -> Void = {}
        var onSelectAll: () -> Void = {}
        var canCopy: () -> Bool = { false }
        var wanted = false

        override var canBecomeFirstResponder: Bool { wanted }

        override func canPerformAction(_ action: Selector, withSender sender: Any?) -> Bool {
            switch action {
            case #selector(copy(_:)), #selector(cut(_:)): return canCopy()
            case #selector(paste(_:)): return UIPasteboard.general.hasStrings || UIPasteboard.general.numberOfItems > 0
            case #selector(selectAll(_:)): return true
            default: return false
            }
        }

        override func copy(_ sender: Any?) { onCopy() }
        override func cut(_ sender: Any?) { onCut() }
        override func paste(_ sender: Any?) { onPaste() }
        override func selectAll(_ sender: Any?) { onSelectAll() }
    }
}
