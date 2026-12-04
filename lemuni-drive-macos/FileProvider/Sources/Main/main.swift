import Foundation
#if LEMUNI_FP_MODULAR
import LemuniDriveFPExtension
#endif

// 扩展的入口：交给系统的 NSExtensionMain，它按 Info.plist 的 NSExtensionPrincipalClass（LemuniDriveFileProviderExtension）
// 建立扩展实例并处理系统请求。引用一次主类，保证它被链接进来、能按名字找到。

@_silgen_name("NSExtensionMain")
func NSExtensionMain(_ argc: Int32, _ argv: UnsafeMutablePointer<UnsafeMutablePointer<CChar>?>) -> Int32

_ = FileProviderExtension.self
exit(NSExtensionMain(CommandLine.argc, CommandLine.unsafeArgv))
