#!/usr/bin/env python3
"""生成 LemuniDrive.xcodeproj（project.pbxproj 与共享 scheme）。

工程有三个目标，文件列表按目录扫描得到，所以新增 / 删除源文件后重新运行本脚本即可，不要手改 pbxproj：

    python3 lemuni-drive-ios/scripts/gen-xcodeproj.py

  LemuniDrive              App（App/**/*.swift + Shared/*.swift，资源 App/Assets.xcassets、App/Resources/*.lproj）
  LemuniDriveFileProvider  File Provider 扩展（FileProvider/*.swift + Shared/*.swift，资源 FileProvider/Resources/*.lproj）
  LemuniDriveShare         分享扩展（ShareExtension/*.swift，资源 ShareExtension/Resources/*.lproj）：接收其他 App 分享来的
                           文字链接，经 App Group 转交主 App 打开「打开分享链接」对话框；不链接内核与 Swift 包

App 与 File Provider 扩展都链接内核 XCFramework（../dist/mobile/ios/LemuniDriveCore.xcframework，静态库，不嵌入；先运行
scripts/build-mobile-ios.sh 生成）与本地 Swift 包 Kit/ 的产品。对象 ID 由内容派生，重复生成结果不变。
"""
import hashlib
import os
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
PROJ = os.path.join(ROOT, "LemuniDrive.xcodeproj")

APP_ID = "cn.lemonit.lemunidrive"
EXT_ID = "cn.lemonit.lemunidrive.fileprovider"
SHARE_ID = "cn.lemonit.lemunidrive.share"
XCFRAMEWORK = "../dist/mobile/ios/LemuniDriveCore.xcframework"


def oid(*parts):
    return hashlib.md5("/".join(parts).encode()).hexdigest()[:24].upper()


def q(s):
    """pbxproj 字符串：只含安全字符时不加引号。"""
    if s and all(c.isalnum() or c in "._/$-" for c in s) and not s.startswith("$("):
        return s
    return '"' + s.replace("\\", "\\\\").replace('"', '\\"') + '"'


def scan(rel, exts):
    out = []
    base = os.path.join(ROOT, rel)
    for d, dirs, files in os.walk(base):
        dirs[:] = sorted(x for x in dirs if not x.endswith((".xcassets", ".lproj")))
        for f in sorted(files):
            if os.path.splitext(f)[1] in exts:
                out.append(os.path.relpath(os.path.join(d, f), ROOT))
    return sorted(out)


app_sources = scan("App", {".swift"})
ext_sources = scan("FileProvider", {".swift"})
share_sources = scan("ShareExtension", {".swift"})
shared_sources = scan("Shared", {".swift"})
for f in app_sources + ext_sources + shared_sources + share_sources:
    if " " in f:
        sys.exit("文件名不能含空格：" + f)

objects = {}


def add(i, body):
    objects[i] = body


def file_ref(path, ftype=None, name=None, source_tree="<group>"):
    i = oid("ref", path)
    t = ftype or {
        ".swift": "sourcecode.swift",
        ".plist": "text.plist.xml",
        ".entitlements": "text.plist.entitlements",
        ".strings": "text.plist.strings",
        ".xcassets": "folder.assetcatalog",
        ".xcframework": "wrapper.xcframework",
    }[os.path.splitext(path)[1]]
    body = {"isa": "PBXFileReference", "lastKnownFileType": t, "path": os.path.basename(path) if source_tree == "<group>" else path,
            "sourceTree": q(source_tree)}
    if name:
        body["name"] = name
    add(i, body)
    return i


def variant(base_dir, filename):
    """App/Resources/<lang>.lproj/<filename> → 一个 PBXVariantGroup。"""
    langs = sorted(d[:-6] for d in os.listdir(os.path.join(ROOT, base_dir)) if d.endswith(".lproj")
                   and os.path.exists(os.path.join(ROOT, base_dir, d, filename)))
    kids = []
    for l in langs:
        i = oid("ref", base_dir, l, filename)
        add(i, {"isa": "PBXFileReference", "lastKnownFileType": "text.plist.strings", "name": l,
                "path": l + ".lproj/" + filename, "sourceTree": q("<group>")})
        kids.append(i)
    vi = oid("variant", base_dir, filename)
    add(vi, {"isa": "PBXVariantGroup", "children": kids, "name": filename, "sourceTree": q("<group>")})
    return vi


# ---- 文件引用与分组 ----

def tree(prefix, files, extra=None):
    """按目录建分组（分组 ID 由完整目录路径派生）；返回 (顶层分组 ID, {文件: 引用 ID})。"""
    refs = {}
    direct = {}
    for f in files:
        refs[f] = file_ref(f)
        direct.setdefault(os.path.dirname(f), []).append(refs[f])
    all_dirs = set()
    for d in direct:
        while d and d != prefix:
            all_dirs.add(d)
            d = os.path.dirname(d)
    for d in sorted(all_dirs):
        sub = [oid("dir", x) for x in sorted(all_dirs) if os.path.dirname(x) == d]
        add(oid("dir", d), {"isa": "PBXGroup", "children": sub + direct.get(d, []), "path": os.path.basename(d),
                            "sourceTree": q("<group>")})
    top_sub = [oid("dir", x) for x in sorted(all_dirs) if os.path.dirname(x) == prefix]
    top = oid("dir", prefix)
    add(top, {"isa": "PBXGroup", "children": top_sub + direct.get(prefix, []) + list(extra or []), "path": prefix,
              "sourceTree": q("<group>")})
    return top, refs


app_plist = file_ref("App/Info.plist")
app_ent = file_ref("App/LemuniDrive.entitlements")
assets = file_ref("App/Assets.xcassets")
app_strings = variant("App/Resources", "InfoPlist.strings")
res_group = oid("dir", "App/Resources")
add(res_group, {"isa": "PBXGroup", "children": [app_strings], "path": "Resources", "sourceTree": q("<group>")})
app_group, app_refs = tree("App", app_sources, [assets, res_group, app_plist, app_ent])

ext_plist = file_ref("FileProvider/Info.plist")
ext_ent = file_ref("FileProvider/LemuniDriveFileProvider.entitlements")
ext_strings = variant("FileProvider/Resources", "InfoPlist.strings")
ext_local = variant("FileProvider/Resources", "Localizable.strings")
ext_res_group = oid("dir", "FileProvider/Resources")
add(ext_res_group, {"isa": "PBXGroup", "children": [ext_strings, ext_local], "path": "Resources", "sourceTree": q("<group>")})
ext_group, ext_refs = tree("FileProvider", ext_sources, [ext_res_group, ext_plist, ext_ent])

shared_group, shared_refs = tree("Shared", shared_sources)

share_plist = file_ref("ShareExtension/Info.plist")
share_ent = file_ref("ShareExtension/LemuniDriveShare.entitlements")
share_strings = variant("ShareExtension/Resources", "InfoPlist.strings")
share_res_group = oid("dir", "ShareExtension/Resources")
add(share_res_group, {"isa": "PBXGroup", "children": [share_strings], "path": "Resources", "sourceTree": q("<group>")})
share_group, share_refs = tree("ShareExtension", share_sources, [share_res_group, share_plist, share_ent])

xcf = oid("ref", "xcframework")
add(xcf, {"isa": "PBXFileReference", "lastKnownFileType": "wrapper.xcframework", "name": "LemuniDriveCore.xcframework",
          "path": XCFRAMEWORK, "sourceTree": q("<group>")})
frameworks_group = oid("group", "Frameworks")
add(frameworks_group, {"isa": "PBXGroup", "children": [xcf], "name": "Frameworks", "sourceTree": q("<group>")})

app_product = oid("product", "app")
add(app_product, {"isa": "PBXFileReference", "explicitFileType": "wrapper.application", "includeInIndex": "0",
                  "path": "LemuniDrive.app", "sourceTree": "BUILT_PRODUCTS_DIR"})
ext_product = oid("product", "appex")
add(ext_product, {"isa": "PBXFileReference", "explicitFileType": q("wrapper.app-extension"), "includeInIndex": "0",
                  "path": "LemuniDriveFileProvider.appex", "sourceTree": "BUILT_PRODUCTS_DIR"})
products_group = oid("group", "Products")
share_product = oid("product", "share-appex")
add(share_product, {"isa": "PBXFileReference", "explicitFileType": q("wrapper.app-extension"), "includeInIndex": "0",
                    "path": "LemuniDriveShare.appex", "sourceTree": "BUILT_PRODUCTS_DIR"})
add(products_group, {"isa": "PBXGroup", "children": [app_product, ext_product, share_product], "name": "Products", "sourceTree": q("<group>")})

pkg_ref = oid("package", "Kit")
add(pkg_ref, {"isa": "XCLocalSwiftPackageReference", "relativePath": "Kit"})
kit_ref = oid("ref", "Kit")
add(kit_ref, {"isa": "PBXFileReference", "lastKnownFileType": "wrapper", "path": "Kit", "sourceTree": q("<group>")})

main_group = oid("group", "main")
add(main_group, {"isa": "PBXGroup", "children": [kit_ref, app_group, shared_group, ext_group, share_group, frameworks_group, products_group],
                 "sourceTree": q("<group>")})


# ---- 构建阶段 ----

def build_file(target, ref, settings=None, product=None):
    i = oid("bf", target, ref or product)
    body = {"isa": "PBXBuildFile"}
    if ref:
        body["fileRef"] = ref
    if product:
        body["productRef"] = product
    if settings:
        body["settings"] = settings
    add(i, body)
    return i


def product_dep(target, name):
    i = oid("pd", target, name)
    add(i, {"isa": "XCSwiftPackageProductDependency", "package": pkg_ref, "productName": name})
    return i


def phases(target, sources, resources, products, link_core=True):
    src = oid("phase", target, "sources")
    add(src, {"isa": "PBXSourcesBuildPhase", "buildActionMask": "2147483647",
              "files": [build_file(target, r) for r in sources], "runOnlyForDeploymentPostprocessing": "0"})
    deps = [product_dep(target, p) for p in products]
    fw = oid("phase", target, "frameworks")
    add(fw, {"isa": "PBXFrameworksBuildPhase", "buildActionMask": "2147483647",
             "files": ([build_file(target, xcf)] if link_core else []) + [build_file(target, None, product=d) for d in deps],
             "runOnlyForDeploymentPostprocessing": "0"})
    res = oid("phase", target, "resources")
    add(res, {"isa": "PBXResourcesBuildPhase", "buildActionMask": "2147483647",
              "files": [build_file(target, r) for r in resources], "runOnlyForDeploymentPostprocessing": "0"})
    return [src, fw, res], deps


def config_list(owner, common, debug_extra=None, release_extra=None):
    cfgs = []
    for name, extra in (("Debug", debug_extra or {}), ("Release", release_extra or {})):
        i = oid("cfg", owner, name)
        s = dict(common)
        s.update(extra)
        add(i, {"isa": "XCBuildConfiguration", "buildSettings": s, "name": name})
        cfgs.append(i)
    li = oid("cfglist", owner)
    add(li, {"isa": "XCConfigurationList", "buildConfigurations": cfgs, "defaultConfigurationIsVisible": "0",
             "defaultConfigurationName": "Release"})
    return li


target_common = {
    "IPHONEOS_DEPLOYMENT_TARGET": "16.0",
    "TARGETED_DEVICE_FAMILY": q("1,2"),
    "SWIFT_VERSION": "5.0",
    "MARKETING_VERSION": "0.0.0",
    "CURRENT_PROJECT_VERSION": "1",
    "CODE_SIGN_STYLE": "Automatic",
    "DEVELOPMENT_TEAM": q(""),
    "SDKROOT": "iphoneos",
    "SUPPORTED_PLATFORMS": q("iphoneos iphonesimulator"),
    "SUPPORTS_MACCATALYST": "NO",
    # gomobile 生成的静态库用到 libresolv（Go 的 net 包）
    "OTHER_LDFLAGS": q("-lresolv"),
    "ENABLE_BITCODE": "NO",
    "GENERATE_INFOPLIST_FILE": "NO",
    "SWIFT_EMIT_LOC_STRINGS": "NO",
}

ext_target = oid("target", "ext")
ext_phases, ext_deps = phases("ext", [ext_refs[f] for f in ext_sources] + [shared_refs[f] for f in shared_sources],
                              [ext_strings, ext_local], ["LemuniDriveKit", "LemuniDriveFPKit", "LemuniDriveFPBridge", "LemuniDriveFPExtension"])
ext_cfg = config_list("ext", dict(target_common, **{
    "PRODUCT_NAME": "LemuniDriveFileProvider",
    "PRODUCT_BUNDLE_IDENTIFIER": EXT_ID,
    "INFOPLIST_FILE": "FileProvider/Info.plist",
    "CODE_SIGN_ENTITLEMENTS": "FileProvider/LemuniDriveFileProvider.entitlements",
    "SKIP_INSTALL": "YES",
    "LD_RUNPATH_SEARCH_PATHS": q("$(inherited) @executable_path/Frameworks @executable_path/../../Frameworks"),
}))
add(ext_target, {"isa": "PBXNativeTarget", "buildConfigurationList": ext_cfg, "buildPhases": ext_phases, "buildRules": [],
                 "dependencies": [], "name": "LemuniDriveFileProvider", "packageProductDependencies": ext_deps,
                 "productName": "LemuniDriveFileProvider", "productReference": ext_product,
                 "productType": q("com.apple.product-type.app-extension")})

share_target = oid("target", "share")
share_phases, share_deps = phases("share", [share_refs[f] for f in share_sources], [share_strings], [], link_core=False)
share_common = {k: v for k, v in target_common.items() if k != "OTHER_LDFLAGS"}
share_cfg = config_list("share", dict(share_common, **{
    "PRODUCT_NAME": "LemuniDriveShare",
    "PRODUCT_BUNDLE_IDENTIFIER": SHARE_ID,
    "INFOPLIST_FILE": "ShareExtension/Info.plist",
    "CODE_SIGN_ENTITLEMENTS": "ShareExtension/LemuniDriveShare.entitlements",
    "APPLICATION_EXTENSION_API_ONLY": "YES",
    "SKIP_INSTALL": "YES",
    "LD_RUNPATH_SEARCH_PATHS": q("$(inherited) @executable_path/Frameworks @executable_path/../../Frameworks"),
}))
add(share_target, {"isa": "PBXNativeTarget", "buildConfigurationList": share_cfg, "buildPhases": share_phases, "buildRules": [],
                   "dependencies": [], "name": "LemuniDriveShare", "packageProductDependencies": share_deps,
                   "productName": "LemuniDriveShare", "productReference": share_product,
                   "productType": q("com.apple.product-type.app-extension")})

app_target = oid("target", "app")
app_phases, app_deps = phases("app", [app_refs[f] for f in app_sources] + [shared_refs[f] for f in shared_sources],
                              [assets, app_strings], ["LemuniDriveKit", "LemuniDriveUI"])
embed = oid("phase", "app", "embed")
add(embed, {"isa": "PBXCopyFilesBuildPhase", "buildActionMask": "2147483647", "dstPath": q(""), "dstSubfolderSpec": "13",
            "files": [build_file("app-embed", ext_product, settings={"ATTRIBUTES": ["RemoveHeadersOnCopy"]}),
                      build_file("app-embed", share_product, settings={"ATTRIBUTES": ["RemoveHeadersOnCopy"]})],
            "name": q("Embed Foundation Extensions"), "runOnlyForDeploymentPostprocessing": "0"})
proxy = oid("proxy", "ext")
project = oid("project")
add(proxy, {"isa": "PBXContainerItemProxy", "containerPortal": project, "proxyType": "1", "remoteGlobalIDString": ext_target,
            "remoteInfo": "LemuniDriveFileProvider"})
dep = oid("dep", "ext")
add(dep, {"isa": "PBXTargetDependency", "target": ext_target, "targetProxy": proxy})
share_proxy = oid("proxy", "share")
add(share_proxy, {"isa": "PBXContainerItemProxy", "containerPortal": project, "proxyType": "1", "remoteGlobalIDString": share_target,
                  "remoteInfo": "LemuniDriveShare"})
share_dep = oid("dep", "share")
add(share_dep, {"isa": "PBXTargetDependency", "target": share_target, "targetProxy": share_proxy})
app_cfg = config_list("app", dict(target_common, **{
    "PRODUCT_NAME": "LemuniDrive",
    "PRODUCT_BUNDLE_IDENTIFIER": APP_ID,
    "INFOPLIST_FILE": "App/Info.plist",
    "CODE_SIGN_ENTITLEMENTS": "App/LemuniDrive.entitlements",
    "ASSETCATALOG_COMPILER_APPICON_NAME": "AppIcon",
    "LD_RUNPATH_SEARCH_PATHS": q("$(inherited) @executable_path/Frameworks"),
}))
add(app_target, {"isa": "PBXNativeTarget", "buildConfigurationList": app_cfg, "buildPhases": app_phases + [embed],
                 "buildRules": [], "dependencies": [dep, share_dep], "name": "LemuniDrive", "packageProductDependencies": app_deps,
                 "productName": "LemuniDrive", "productReference": app_product,
                 "productType": q("com.apple.product-type.application")})

project_common = {
    "ALWAYS_SEARCH_USER_PATHS": "NO",
    "CLANG_ENABLE_MODULES": "YES",
    "CLANG_ENABLE_OBJC_ARC": "YES",
    "ENABLE_STRICT_OBJC_MSGSEND": "YES",
    "GCC_NO_COMMON_BLOCKS": "YES",
    "IPHONEOS_DEPLOYMENT_TARGET": "16.0",
    "SDKROOT": "iphoneos",
    "SWIFT_VERSION": "5.0",
    "DEAD_CODE_STRIPPING": "YES",
}
proj_cfg = config_list("project", project_common,
                       {"DEBUG_INFORMATION_FORMAT": "dwarf", "ENABLE_TESTABILITY": "YES", "ONLY_ACTIVE_ARCH": "YES",
                        "SWIFT_OPTIMIZATION_LEVEL": q("-Onone"), "SWIFT_ACTIVE_COMPILATION_CONDITIONS": "DEBUG",
                        "GCC_OPTIMIZATION_LEVEL": "0"},
                       {"DEBUG_INFORMATION_FORMAT": q("dwarf-with-dsym"), "SWIFT_COMPILATION_MODE": "wholemodule",
                        "SWIFT_OPTIMIZATION_LEVEL": q("-O"), "VALIDATE_PRODUCT": "YES"})
add(project, {"isa": "PBXProject", "attributes": {"BuildIndependentTargetsInParallel": "1", "LastSwiftUpdateCheck": "1600",
                                                  "LastUpgradeCheck": "1600"},
              "buildConfigurationList": proj_cfg, "compatibilityVersion": q("Xcode 14.0"), "developmentRegion": "en",
              "hasScannedForEncodings": "0", "knownRegions": ["en", q("zh-Hans"), "Base"], "mainGroup": main_group,
              "packageReferences": [pkg_ref], "productRefGroup": products_group, "projectDirPath": q(""),
              "projectRoot": q(""), "targets": [app_target, ext_target, share_target]})


# ---- 输出 ----

def render(v, indent):
    pad = "\t" * indent
    if isinstance(v, dict):
        keys = sorted(v.keys(), key=lambda k: (k != "isa", k))
        inner = "".join(f"{pad}\t{k} = {render(v[k], indent + 1)};\n" for k in keys)
        return "{\n" + inner + pad + "}"
    if isinstance(v, list):
        inner = "".join(f"{pad}\t{render(x, indent + 1)},\n" for x in v)
        return "(\n" + inner + pad + ")"
    return str(v)


isa_order = {}
for i, o in objects.items():
    isa_order.setdefault(o["isa"], []).append(i)
lines = ["// !$*UTF8*$!", "{", "\tarchiveVersion = 1;", "\tclasses = {", "\t};", "\tobjectVersion = 60;", "\tobjects = {"]
for isa in sorted(isa_order):
    lines.append("")
    lines.append(f"/* Begin {isa} section */")
    for i in sorted(isa_order[isa]):
        lines.append(f"\t\t{i} = {render(objects[i], 2)};")
    lines.append(f"/* End {isa} section */")
lines += ["\t};", f"\trootObject = {project};", "}", ""]

os.makedirs(PROJ, exist_ok=True)
with open(os.path.join(PROJ, "project.pbxproj"), "w") as f:
    f.write("\n".join(lines))

scheme_dir = os.path.join(PROJ, "xcshareddata", "xcschemes")
os.makedirs(scheme_dir, exist_ok=True)
ref = f'''<BuildableReference BuildableIdentifier = "primary" BlueprintIdentifier = "{app_target}" BuildableName = "LemuniDrive.app" BlueprintName = "LemuniDrive" ReferencedContainer = "container:LemuniDrive.xcodeproj">
         </BuildableReference>'''
scheme = f'''<?xml version="1.0" encoding="UTF-8"?>
<Scheme LastUpgradeVersion = "1600" version = "1.7">
   <BuildAction parallelizeBuildables = "YES" buildImplicitDependencies = "YES">
      <BuildActionEntries>
         <BuildActionEntry buildForTesting = "YES" buildForRunning = "YES" buildForProfiling = "YES" buildForArchiving = "YES" buildForAnalyzing = "YES">
         {ref}
         </BuildActionEntry>
      </BuildActionEntries>
   </BuildAction>
   <TestAction buildConfiguration = "Debug" selectedDebuggerIdentifier = "Xcode.DebuggerFoundation.Debugger.LLDB" selectedLauncherIdentifier = "Xcode.DebuggerFoundation.Launcher.LLDB" shouldUseLaunchSchemeArgsEnv = "YES">
   </TestAction>
   <LaunchAction buildConfiguration = "Debug" selectedDebuggerIdentifier = "Xcode.DebuggerFoundation.Debugger.LLDB" selectedLauncherIdentifier = "Xcode.DebuggerFoundation.Launcher.LLDB" launchStyle = "0" useCustomWorkingDirectory = "NO" ignoresPersistentStateOnLaunch = "NO" debugDocumentVersioning = "YES" debugServiceExtension = "internal" allowLocationSimulation = "YES">
      <BuildableProductRunnable runnableDebuggingMode = "0">
         {ref}
      </BuildableProductRunnable>
   </LaunchAction>
   <ProfileAction buildConfiguration = "Release" shouldUseLaunchSchemeArgsEnv = "YES" savedToolIdentifier = "" useCustomWorkingDirectory = "NO" debugDocumentVersioning = "YES">
   </ProfileAction>
   <AnalyzeAction buildConfiguration = "Debug">
   </AnalyzeAction>
   <ArchiveAction buildConfiguration = "Release" revealArchiveInOrganizer = "YES">
   </ArchiveAction>
</Scheme>
'''
with open(os.path.join(scheme_dir, "LemuniDrive.xcscheme"), "w") as f:
    f.write(scheme)
print(f"已生成 {os.path.relpath(PROJ, os.getcwd())}：App {len(app_sources)} 个、扩展 {len(ext_sources)} 个、分享扩展 {len(share_sources)} 个、"
      f"共用 {len(shared_sources)} 个源文件")
