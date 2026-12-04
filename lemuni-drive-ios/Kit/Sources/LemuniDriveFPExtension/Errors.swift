import FileProvider
#if LEMUNI_FP_MODULAR
import LemuniDriveFPKit
#endif

// 接口 / 传输错误 → 系统认识的错误。系统按错误类型决定是否稍后重试（serverUnreachable）、是否丢掉本地记录重新枚举
// （syncAnchorExpired）、是否提示用户。

public enum FPErrors {
    public static let domain = "cn.lemonit.lemunidrive.fileprovider"

    public static func ns(_ error: Error) -> NSError {
        if let e = error as NSError?, e.domain == NSFileProviderErrorDomain || e.domain == NSCocoaErrorDomain {
            return e
        }
        switch ErrorClass.classify(error) {
        case .serverUnreachable: return NSFileProviderError(.serverUnreachable) as NSError
        case .notAuthenticated: return NSFileProviderError(.notAuthenticated) as NSError
        case .noSuchItem: return NSFileProviderError(.noSuchItem) as NSError
        case .filenameCollision: return NSFileProviderError(.filenameCollision) as NSError
        case .syncAnchorExpired: return NSFileProviderError(.syncAnchorExpired) as NSError
        case .insufficientQuota: return NSFileProviderError(.insufficientQuota) as NSError
        case .noPermission: return CocoaError(.fileWriteNoPermission) as NSError
        case .cancelled: return CocoaError(.userCancelled) as NSError
        case let .other(message):
            return NSError(domain: domain, code: 1, userInfo: [NSLocalizedDescriptionKey: message])
        }
    }
}
