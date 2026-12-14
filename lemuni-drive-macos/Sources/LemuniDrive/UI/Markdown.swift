import AppKit

/// 把版本说明这类简单 Markdown 排成富文本：标题、段落、无序 / 有序列表、引用、分隔线、围栏代码块，
/// 行内的粗体、斜体、行内代码、链接交给系统的行内解析（AttributedString(markdown:)）。
/// 用 TextKit 1 的 NSTextView 显示（代码块的底色是 NSTextBlock，TextKit 2 不画）。
enum Markdown {
    static func render(_ source: String, size: CGFloat = 12.5) -> NSAttributedString {
        let out = NSMutableAttributedString()
        let lines = source.replacingOccurrences(of: "\r\n", with: "\n").components(separatedBy: "\n")
        var para: [String] = []
        var i = 0

        func flushPara() {
            guard !para.isEmpty else { return }
            append(out, inline(joinLines(para), size: size), style: paragraphStyle(spacingAfter: 8))
            para = []
        }

        while i < lines.count {
            let raw = lines[i]
            let line = raw.trimmingCharacters(in: .whitespaces)
            // 围栏代码块
            if line.hasPrefix("```") || line.hasPrefix("~~~") {
                flushPara()
                let fence = String(line.prefix(3))
                var code: [String] = []
                i += 1
                while i < lines.count, !lines[i].trimmingCharacters(in: .whitespaces).hasPrefix(fence) {
                    code.append(lines[i])
                    i += 1
                }
                i += 1
                appendCode(out, code.joined(separator: "\n"), size: size)
                continue
            }
            if line.isEmpty { flushPara(); i += 1; continue }
            // 标题
            if let level = headingLevel(line) {
                flushPara()
                let text = String(line.dropFirst(level)).trimmingCharacters(in: .whitespaces)
                let fs: CGFloat = level == 1 ? size + 6 : level == 2 ? size + 3.5 : size + 1.5
                let s = inline(text, size: fs, weight: .semibold)
                append(out, s, style: paragraphStyle(spacingBefore: out.length > 0 ? 6 : 0, spacingAfter: 6))
                i += 1
                continue
            }
            // 分隔线
            if line.count >= 3, Set(line.replacingOccurrences(of: " ", with: "")).count == 1, let c = line.first, "-*_".contains(c) {
                flushPara()
                let rule = NSAttributedString(string: "\u{00A0}", attributes: [.font: NSFont.systemFont(ofSize: 4)])
                let ps = paragraphStyle(spacingAfter: 8)
                let r = NSMutableAttributedString(attributedString: rule)
                let block = NSTextBlock()
                block.setValue(100, type: .percentageValueType, for: .width)
                block.setBorderColor(.separatorColor, for: .maxY)
                block.setWidth(1, type: .absoluteValueType, for: .border, edge: .maxY)
                ps.textBlocks = [block]
                append(out, r, style: ps)
                i += 1
                continue
            }
            // 列表
            if let (marker, rest) = listItem(raw) {
                flushPara()
                var text = rest
                i += 1
                // 列表项的续行（缩进或非空且不是新块）
                while i < lines.count {
                    let next = lines[i]
                    let t = next.trimmingCharacters(in: .whitespaces)
                    if t.isEmpty || listItem(next) != nil || headingLevel(t) != nil || t.hasPrefix("```") || t.hasPrefix(">") { break }
                    text = joinLines([text, t])
                    i += 1
                }
                let indent = size * 1.6
                let ps = paragraphStyle(spacingAfter: 3)
                ps.headIndent = indent
                ps.tabStops = [NSTextTab(textAlignment: .left, location: indent)]
                ps.firstLineHeadIndent = 0
                let item = NSMutableAttributedString(string: "\(marker)\t", attributes: [.font: NSFont.systemFont(ofSize: size), .foregroundColor: NSColor.secondaryLabelColor])
                item.append(inline(text, size: size))
                append(out, item, style: ps)
                // 列表结束后补一点段距
                if i >= lines.count || listItem(lines[i]) == nil { addSpacingAfterLast(out, 6) }
                continue
            }
            // 引用
            if line.hasPrefix(">") {
                flushPara()
                var q: [String] = []
                while i < lines.count {
                    let t = lines[i].trimmingCharacters(in: .whitespaces)
                    guard t.hasPrefix(">") else { break }
                    q.append(String(t.dropFirst()).trimmingCharacters(in: .whitespaces))
                    i += 1
                }
                let ps = paragraphStyle(spacingAfter: 8)
                ps.headIndent = 12
                ps.firstLineHeadIndent = 12
                let block = NSTextBlock()
                block.setValue(100, type: .percentageValueType, for: .width)
                block.setBorderColor(.tertiaryLabelColor, for: .minX)
                block.setWidth(3, type: .absoluteValueType, for: .border, edge: .minX)
                block.setWidth(8, type: .absoluteValueType, for: .padding, edge: .minX)
                ps.textBlocks = [block]
                let s = NSMutableAttributedString(attributedString: inline(joinLines(q), size: size))
                s.addAttribute(.foregroundColor, value: NSColor.secondaryLabelColor, range: NSRange(location: 0, length: s.length))
                append(out, s, style: ps)
                continue
            }
            para.append(line)
            i += 1
        }
        flushPara()
        // 去掉最后一段多余的换行
        while out.length > 0, out.string.hasSuffix("\n") { out.deleteCharacters(in: NSRange(location: out.length - 1, length: 1)) }
        return out
    }

    /// 代码底色：浅色模式淡灰，深色模式淡白（同一个 alpha 在深色底上几乎看不见）。
    static let codeBackground = NSColor(name: nil) { a in
        a.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua ? NSColor(white: 1, alpha: 0.11) : NSColor(white: 0, alpha: 0.055)
    }

    // MARK: - 块

    private static func headingLevel(_ line: String) -> Int? {
        var n = 0
        for c in line { if c == "#" { n += 1 } else { break } }
        guard (1...6).contains(n), line.count > n, line[line.index(line.startIndex, offsetBy: n)] == " " else { return nil }
        return n
    }

    /// 无序（- * +）或有序（1. 1)）列表项：返回显示用的标记与正文。
    private static func listItem(_ raw: String) -> (String, String)? {
        let t = raw.trimmingCharacters(in: .whitespaces)
        if t.count >= 2, let c = t.first, "-*+".contains(c), t.dropFirst().first == " " {
            return ("•", String(t.dropFirst(2)))
        }
        let digits = t.prefix { $0.isASCII && $0.isNumber }
        if !digits.isEmpty, digits.count <= 3 {
            let after = t.dropFirst(digits.count)
            if let p = after.first, p == "." || p == ")", after.dropFirst().first == " " {
                return ("\(digits).", String(after.dropFirst(2)))
            }
        }
        return nil
    }

    /// 段落里的软换行：两边有中日韩字符时直接相连，否则补一个空格（Markdown 软换行的语义）。
    private static func joinLines(_ lines: [String]) -> String {
        var s = ""
        for l in lines {
            let t = l.trimmingCharacters(in: .whitespaces)
            if s.isEmpty { s = t; continue }
            if let a = s.last, let b = t.first, isCJK(a) || isCJK(b) { s += t } else { s += " " + t }
        }
        return s
    }

    private static func isCJK(_ c: Character) -> Bool {
        guard let u = c.unicodeScalars.first?.value else { return false }
        return (0x2E80...0x9FFF).contains(u) || (0xAC00...0xD7AF).contains(u) || (0xF900...0xFAFF).contains(u) || (0xFF00...0xFFEF).contains(u)
    }

    private static func paragraphStyle(spacingBefore: CGFloat = 0, spacingAfter: CGFloat) -> NSMutableParagraphStyle {
        let ps = NSMutableParagraphStyle()
        ps.paragraphSpacingBefore = spacingBefore
        ps.paragraphSpacing = spacingAfter
        ps.lineSpacing = 2
        return ps
    }

    private static func append(_ out: NSMutableAttributedString, _ s: NSAttributedString, style: NSParagraphStyle) {
        let m = NSMutableAttributedString(attributedString: s)
        m.append(NSAttributedString(string: "\n"))
        m.addAttribute(.paragraphStyle, value: style, range: NSRange(location: 0, length: m.length))
        out.append(m)
    }

    private static func addSpacingAfterLast(_ out: NSMutableAttributedString, _ v: CGFloat) {
        guard out.length > 0 else { return }
        let r = (out.string as NSString).paragraphRange(for: NSRange(location: out.length - 1, length: 0))
        guard let ps = (out.attribute(.paragraphStyle, at: r.location, effectiveRange: nil) as? NSParagraphStyle)?.mutableCopy() as? NSMutableParagraphStyle else { return }
        ps.paragraphSpacing = max(ps.paragraphSpacing, v)
        out.addAttribute(.paragraphStyle, value: ps, range: r)
    }

    private static func appendCode(_ out: NSMutableAttributedString, _ code: String, size: CGFloat) {
        let block = NSTextBlock()
        // 不给宽度时 TextKit 1 把块排成很窄的一列（或干脆忽略）：按容器宽度的 100%
        block.setValue(100, type: .percentageValueType, for: .width)
        block.backgroundColor = codeBackground
        block.setWidth(8, type: .absoluteValueType, for: .padding)
        block.setWidth(10, type: .absoluteValueType, for: .padding, edge: .minX)
        let ps = NSMutableParagraphStyle()
        ps.textBlocks = [block]
        ps.lineSpacing = 1.5
        let last = NSMutableParagraphStyle()
        last.setParagraphStyle(ps)
        last.paragraphSpacing = 10
        let font = NSFont.monospacedSystemFont(ofSize: size - 1, weight: .regular)
        let s = NSMutableAttributedString(string: code + "\n", attributes: [.font: font, .foregroundColor: NSColor.labelColor, .paragraphStyle: ps])
        // 最后一行带段后距（同一个 NSTextBlock 对象让几行画成一个整块）
        let lastRange = (s.string as NSString).paragraphRange(for: NSRange(location: max(0, s.length - 1), length: 0))
        s.addAttribute(.paragraphStyle, value: last, range: lastRange)
        out.append(s)
    }

    // MARK: - 行内

    private static func inline(_ text: String, size: CGFloat, weight: NSFont.Weight = .regular) -> NSAttributedString {
        let base = NSFont.systemFont(ofSize: size, weight: weight)
        let parsed = (try? AttributedString(markdown: text, options: .init(interpretedSyntax: .inlineOnlyPreservingWhitespace,
                                                                           failurePolicy: .returnPartiallyParsedIfPossible)))
            ?? AttributedString(text)
        let out = NSMutableAttributedString()
        for run in parsed.runs {
            let piece = String(parsed[run.range].characters)
            var attrs: [NSAttributedString.Key: Any] = [.font: base, .foregroundColor: NSColor.labelColor]
            let intent = run.inlinePresentationIntent ?? []
            if intent.contains(.code) {
                attrs[.font] = NSFont.monospacedSystemFont(ofSize: size - 1, weight: weight)
                attrs[.backgroundColor] = codeBackground
            } else {
                var traits: NSFontDescriptor.SymbolicTraits = []
                if intent.contains(.stronglyEmphasized) { traits.insert(.bold) }
                if intent.contains(.emphasized) { traits.insert(.italic) }
                if !traits.isEmpty {
                    let d = base.fontDescriptor.withSymbolicTraits(base.fontDescriptor.symbolicTraits.union(traits))
                    attrs[.font] = NSFont(descriptor: d, size: size) ?? base
                }
            }
            if intent.contains(.strikethrough) { attrs[.strikethroughStyle] = NSUnderlineStyle.single.rawValue }
            if let link = run.link { attrs[.link] = link }
            out.append(NSAttributedString(string: piece, attributes: attrs))
        }
        return out
    }
}

/// 只读的富文本视图：放在滚动框里显示 Markdown，超过 maxHeight 时滚动。
@MainActor
enum MarkdownView {
    static func make(_ markdown: String, width: CGFloat, maxHeight: CGFloat, size: CGFloat = 12.5) -> NSScrollView {
        // 手工搭 TextKit 1：容器一开始就是最终宽度（先放内容再改宽度时，文本块会按 0 宽排版）
        let storage = NSTextStorage(attributedString: Markdown.render(markdown, size: size))
        let lm = NSLayoutManager()
        storage.addLayoutManager(lm)
        let inset = NSSize(width: 0, height: 4)
        let container = NSTextContainer(containerSize: NSSize(width: width, height: .greatestFiniteMagnitude))
        container.lineFragmentPadding = 0
        container.widthTracksTextView = false
        lm.addTextContainer(container)
        lm.ensureLayout(for: container)
        let used = ceil(lm.usedRect(for: container).height) + inset.height * 2
        let h = min(maxHeight, used)
        let tv = NSTextView(frame: NSRect(x: 0, y: 0, width: width, height: used), textContainer: container)
        tv.isEditable = false
        tv.isSelectable = true
        tv.drawsBackground = false
        tv.textContainerInset = inset
        tv.isVerticallyResizable = true
        tv.isHorizontallyResizable = false
        tv.minSize = NSSize(width: 0, height: h)
        tv.maxSize = NSSize(width: width, height: .greatestFiniteMagnitude)
        tv.textContainer?.containerSize = NSSize(width: width, height: .greatestFiniteMagnitude)
        tv.linkTextAttributes = [.foregroundColor: NSColor.linkColor, .cursor: NSCursor.pointingHand]

        let sv = NSScrollView()
        sv.documentView = tv
        sv.hasVerticalScroller = true
        sv.autohidesScrollers = true
        sv.drawsBackground = false
        sv.borderType = .noBorder
        sv.translatesAutoresizingMaskIntoConstraints = false
        sv.widthAnchor.constraint(equalToConstant: width).isActive = true
        sv.heightAnchor.constraint(equalToConstant: h).isActive = true
        return sv
    }
}
