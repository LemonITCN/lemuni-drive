import Foundation

/// 动态 JSON 值。接口字段多且随内核演进，界面按名取值，缺字段时给零值（与 Web 的宽松读取一致）。
public enum JSON: Sendable, Equatable, CustomStringConvertible {
    case null
    case bool(Bool)
    case number(Double)
    case string(String)
    case array([JSON])
    case object([String: JSON])

    // MARK: 解析与序列化

    public static func parse(_ data: Data) throws -> JSON {
        if data.isEmpty { return .null }
        let any = try JSONSerialization.jsonObject(with: data, options: [.fragmentsAllowed])
        return JSON(any: any)
    }

    public static func parse(_ text: String) -> JSON {
        (try? parse(Data(text.utf8))) ?? .null
    }

    public init(any: Any?) {
        switch any {
        case nil, is NSNull: self = .null
        case let n as NSNumber:
            // NSNumber 同时可能是布尔：用 CFBoolean 的类型判断
            if CFGetTypeID(n) == CFBooleanGetTypeID() { self = .bool(n.boolValue) } else { self = .number(n.doubleValue) }
        case let s as String: self = .string(s)
        case let a as [Any]: self = .array(a.map { JSON(any: $0) })
        case let d as [String: Any]: self = .object(d.mapValues { JSON(any: $0) })
        case let j as JSON: self = j
        default: self = .string(String(describing: any!))
        }
    }

    public var anyValue: Any {
        switch self {
        case .null: return NSNull()
        case .bool(let b): return b
        case .number(let n):
            if n.rounded() == n, abs(n) < 9.0e15 { return Int64(n) }
            return n
        case .string(let s): return s
        case .array(let a): return a.map { $0.anyValue }
        case .object(let o): return o.mapValues { $0.anyValue }
        }
    }

    public func data(pretty: Bool = false) -> Data {
        var opts: JSONSerialization.WritingOptions = [.fragmentsAllowed, .withoutEscapingSlashes]
        if pretty { opts.insert(.prettyPrinted); opts.insert(.sortedKeys) }
        return (try? JSONSerialization.data(withJSONObject: anyValue, options: opts)) ?? Data("null".utf8)
    }

    public func text(pretty: Bool = false) -> String { String(decoding: data(pretty: pretty), as: UTF8.self) }

    public var description: String { text() }

    // MARK: 取值

    public subscript(key: String) -> JSON {
        get { if case .object(let o) = self { return o[key] ?? .null }; return .null }
        set {
            var o: [String: JSON]
            if case .object(let x) = self { o = x } else { o = [:] }
            o[key] = newValue
            self = .object(o)
        }
    }

    public subscript(index: Int) -> JSON {
        if case .array(let a) = self, index >= 0, index < a.count { return a[index] }
        return .null
    }

    public var isNull: Bool { if case .null = self { return true }; return false }
    public var isObject: Bool { if case .object = self { return true }; return false }
    public var isArray: Bool { if case .array = self { return true }; return false }
    public var isString: Bool { if case .string = self { return true }; return false }

    public var string: String? {
        switch self {
        case .string(let s): return s
        case .number(let n): return n.rounded() == n ? String(Int64(n)) : String(n)
        case .bool(let b): return b ? "true" : "false"
        default: return nil
        }
    }
    /// 字符串值；缺失为空串。
    public var str: String { string ?? "" }

    public var double: Double {
        switch self {
        case .number(let n): return n
        case .string(let s): return Double(s) ?? 0
        case .bool(let b): return b ? 1 : 0
        default: return 0
        }
    }
    public var int: Int { Int(clamping: Int64(double.isFinite ? double : 0)) }
    public var int64: Int64 { let d = double; return d.isFinite ? Int64(d) : 0 }
    public var bool: Bool {
        switch self {
        case .bool(let b): return b
        case .number(let n): return n != 0
        case .string(let s): return s == "true" || s == "1"
        default: return false
        }
    }
    public var array: [JSON] { if case .array(let a) = self { return a }; return [] }
    public var object: [String: JSON] { if case .object(let o) = self { return o }; return [:] }
    public var stringArray: [String] { array.compactMap { $0.string } }

    /// 列表接口的 items（分页约定 {items, next_cursor}；也接受直接返回数组）。
    public var items: [JSON] { isArray ? array : self["items"].array }

    /// RFC 3339 时间；零值时间（0001-01-01）与缺失为 nil。
    public var date: Date? { JSONDate.parse(str) }
}

extension JSON: ExpressibleByStringLiteral, ExpressibleByIntegerLiteral, ExpressibleByBooleanLiteral,
    ExpressibleByArrayLiteral, ExpressibleByDictionaryLiteral, ExpressibleByNilLiteral, ExpressibleByFloatLiteral {
    public init(stringLiteral value: String) { self = .string(value) }
    public init(integerLiteral value: Int) { self = .number(Double(value)) }
    public init(floatLiteral value: Double) { self = .number(value) }
    public init(booleanLiteral value: Bool) { self = .bool(value) }
    public init(arrayLiteral elements: JSON...) { self = .array(elements) }
    public init(dictionaryLiteral elements: (String, JSON)...) {
        var o: [String: JSON] = [:]
        for (k, v) in elements { o[k] = v }
        self = .object(o)
    }
    public init(nilLiteral: ()) { self = .null }
}

public extension JSON {
    init(_ s: String) { self = .string(s) }
    init(_ n: Int) { self = .number(Double(n)) }
    init(_ n: Int64) { self = .number(Double(n)) }
    init(_ n: Double) { self = .number(n) }
    init(_ b: Bool) { self = .bool(b) }
    init(_ a: [String]) { self = .array(a.map { .string($0) }) }
}

/// RFC 3339 时间解析（带或不带小数秒，内核两种都会给）。
public enum JSONDate {
    nonisolated(unsafe) private static let withFraction: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f
    }()
    nonisolated(unsafe) private static let plain: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime]
        return f
    }()
    private static let lock = NSLock()

    public static func parse(_ s: String) -> Date? {
        if s.isEmpty || s.hasPrefix("0001-") { return nil }
        lock.lock(); defer { lock.unlock() }
        if let d = withFraction.date(from: s) ?? plain.date(from: s) { return d }
        // 纳秒级小数（Go 的 RFC3339Nano 最多 9 位）：截到毫秒再解析
        if let dot = s.firstIndex(of: "."), let end = s[dot...].firstIndex(where: { $0 == "Z" || $0 == "+" || $0 == "-" }) {
            let frac = s[s.index(after: dot)..<end]
            let trimmed = s[..<dot] + "." + frac.prefix(3) + s[end...]
            return withFraction.date(from: String(trimmed))
        }
        return nil
    }

    public static func format(_ d: Date) -> String {
        lock.lock(); defer { lock.unlock() }
        return plain.string(from: d)
    }
}
