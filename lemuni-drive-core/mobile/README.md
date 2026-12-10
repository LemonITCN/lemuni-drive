# 手机端绑定层（lemuni-drive-core/mobile）

把 LemuniDrive 内核编译成库嵌进手机 App（docs/spec.md §14.3）。App 进程里只有一个内核实例；界面调用的就是
docs/spec.md §15 的 `/api/v1` 接口，身份为本机所有者，进程内直接调用，不监听端口、不建 socket。
Web 端（§10）仍可经 `PATCH /api/v1/server` 在 App 里打开，打开后才监听网络。

手机端关闭的功能：挂载（`/mounts` 写操作返回 501）、开机自启、自升级（`/update` 返回 501）、本机文件桥
（`/host/*`、MCP 的 host_* 工具、本机路径的传输与定时任务一律 403）。

本目录是独立的 Go 模块（`go.mod` 用 `replace` 指向上级内核模块），这样 gomobile 依赖不进内核的 go.mod。

## 接口

| Go（package mobile） | 说明 |
|---|---|
| `Start(dataDir, optionsJSON string) error` | 启动内核。`dataDir` 为 App 私有目录下的绝对路径；`optionsJSON` 可为空，字段见 `mobile.go` 的 `Options`（`log_level`、`timezone`、`master_key`、`temp_dir`、`server_enabled`、`listen` …）。同一时间只能有一个内核，`Stop` 之后可再次 `Start`（可换目录）。 |
| `Stop() error` | 先结束进行中的请求与流，再停止传输、定时任务、Web 端并关闭元数据库。 |
| `IsRunning() bool`、`Version() string` | |
| `Call(method, path, headersJSON string, body []byte) (*Response, error)` | 一次完整请求。`Response{Status, HeadersJSON, Body}`；接口层的 4xx/5xx 照常放在 `Status` 与 `Body` 里，只有内核没运行、参数不正确、响应超过 64 MiB 才返回 error。 |
| `OpenStream(method, path, headersJSON) (*Stream, error)` | 流式响应（大文件下载，支持 `Range`）。返回时 `Status` / `HeadersJSON` 已就绪；`Read(max)` 分块读，返回空切片表示读完；用完 `Close()`。 |
| `OpenUpload(method, path, headersJSON, contentLength) (*Upload, error)` | 流式上传（`PUT /api/v1/fs/content`、断点续传 `PUT /api/v1/uploads/{id}?offset=`）。`Write(chunk)` 分块写，`Finish()` 取响应，`Abort()` 放弃。`contentLength` 未知传 -1。 |
| `SubscribeEvents(query) (*Events, error)` | 事件流（`GET /api/v1/events`）。`Next()` 阻塞到下一条事件，返回 `{"event":"task.progress","data":{…}}`；返回空字符串表示已结束（`Close()` 或内核停止）。 |

`headersJSON` 是 JSON 对象，值为字符串或字符串数组，例如 `{"Content-Type":"application/json","Range":"bytes=0-1023"}`。
所有函数都可以并发调用，但都会阻塞，请放到后台线程。

## 构建（产物在 dist/mobile/，不进 git）

```bash
scripts/build-mobile-android.sh   # dist/mobile/android/LemuniDriveCore.aar
scripts/build-mobile-ios.sh       # dist/mobile/ios/LemuniDriveCore.xcframework
scripts/build-mobile-harmony.sh   # dist/mobile/harmony/{arm64-v8a,include,types}
```

三个脚本都会核对导出符号（缺一个就失败）。gomobile / gobind 按本模块 go.mod 里固定的 `golang.org/x/mobile`
版本现编译，不依赖本机装的版本。重型构建经 `scripts/heavy.sh` 串行执行。

单元测试：`cd lemuni-drive-core/mobile && go test -race ./...`。

## 三个手机工程怎么引用

### Android（lemuni-drive-android）

1. 把 `dist/mobile/android/LemuniDriveCore.aar` 复制到 `app/libs/`（或由工程的 Gradle 任务调用
   `scripts/build-mobile-android.sh` 后复制）；
2. `app/build.gradle.kts`：`implementation(files("libs/LemuniDriveCore.aar"))`，`minSdk = 26`，
   `ndk { abiFilters += listOf("arm64-v8a", "armeabi-v7a", "x86_64") }`；
3. 调用（Kotlin，放在 `Dispatchers.IO`）：

```kotlin
import cn.lemonit.lemunidrive.mobile.Mobile

Mobile.start(File(context.filesDir, "lemuni-drive").absolutePath, """{"log_level":"info"}""")
val r = Mobile.call("GET", "/api/v1/info", "", null)   // r.status, r.headersJSON, r.body
val events = Mobile.subscribeEvents("")
while (true) { val e = events.next(); if (e.isEmpty()) break; /* 解析 JSON */ }
```

gomobile 生成的 Java 方法名首字母小写；Go 的 error 变成 `Exception`。

### iOS / iPadOS（lemuni-drive-ios）

1. 把 `dist/mobile/ios/LemuniDriveCore.xcframework` 拖进 Xcode 工程（Embed: Do Not Embed，静态库），
   部署目标 iOS 16；
2. Swift：

```swift
import LemuniDriveCore

let dir = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
    .appendingPathComponent("LemuniDrive").path
var err: NSError?
guard LMDMobileStart(dir, #"{"log_level":"info"}"#, &err) else { throw err! }
guard let r = LMDMobileCall("GET", "/api/v1/info", "", nil, &err) else { throw err! }
// r.status, r.headersJSON, r.body；流对象的方法（read / write / next …）是 Objective-C 方法，在 Swift 里是 throws
```

主密钥可以放钥匙串：首次启动生成 32 字节随机数存进钥匙串，以 `{"master_key":"<base64>"}` 传入，数据目录里就不会有
`master.key`。iOS 后台受限，传输任务用系统后台传输或前台继续（spec §3）。

### HarmonyOS NEXT（lemuni-drive-harmony）

1. 把 `dist/mobile/harmony/arm64-v8a/` 下的 `libLemuniDriveCore.so` 与 `liblemunidrive_napi.so` 复制到
   `entry/libs/arm64-v8a/`；
2. 把 `dist/mobile/harmony/types/liblemunidrive_napi/` 复制到 `entry/src/main/cpp/types/liblemunidrive_napi/`，
   在 `entry/oh-package.json5` 加依赖 `"liblemunidrive_napi.so": "file:./src/main/cpp/types/liblemunidrive_napi"`；
3. ArkTS：

```ts
import core from 'liblemunidrive_napi.so';

await core.start(getContext(this).filesDir + '/lemuni-drive', '{"log_level":"info"}');
const r = await core.call('GET', '/api/v1/info');           // { status, headersJSON, body: ArrayBuffer }
const h = await core.eventsOpen();
for (let e = await core.eventsNext(h); e !== ''; e = await core.eventsNext(h)) { /* JSON.parse(e) */ }
```

也可以不用预编译的 NAPI 模块，在工程的 CMake 里直接编译 `harmony-napi/src/lemunidrive_napi.c`
（`harmony-napi/CMakeLists.txt`，用 `LMD_CORE_DIR` 指向 `libLemuniDriveCore.so` 所在目录）。

NAPI 层每个异步调用起一个独立线程执行，完成后经线程安全函数回到 ArkTS 线程兑现 Promise，事件流长时间阻塞也不会占用系统工作线程池。

#### HarmonyOS 已知风险（必须真机确认）

Go 的 `-buildmode=c-shared` 在 linux/arm64 上用 initial-exec 模型访问线程局部存储（`R_AARCH64_TLS_TPREL64`，
构建脚本会打印数量）。标准 musl 的动态链接器在 `dlopen` 时会拒绝这种库（报 “initial-exec TLS resolves to dynamic
definition”）；HarmonyOS 的 musl 是否放宽本机无法验证。首次接入时在真机上 `import` 一次并调用 `core.version()`：

- 成功：无需处理；
- 加载失败并出现上述报错：需要换成为 OHOS 打过补丁、改用动态 TLS 的 Go 工具链编译 `libLemuniDriveCore.so`，
  C 接口与 NAPI 层不用改。
