# LemuniDrive 鸿蒙端（HarmonyOS NEXT，手机、折叠屏、平板）

ArkTS + ArkUI 原生应用（状态管理 V2），Bundle 名 `cn.lemonit.lemunidrive`，API 12（HarmonyOS 5.0.0）起。
内核是同一份 Go 内核，编成 c-shared 的 `libLemuniDriveCore.so`，经 NAPI 适配层 `liblemunidrive_napi.so` 在 App 进程里运行
（绑定层见 `lemuni-drive-core/mobile/README.md`，契约见 `docs/spec.md` §14.3）。界面调用的就是 `/api/v1` 接口，身份是本机所有者，
不监听端口；打开「对外服务」后才监听网络。

## 功能

与安卓端、桌面端同一份功能清单（`docs/desktop.md` §6.2，去掉手机上没有的挂载、账号、审计、定时任务）：

- **文件**（界面按 `docs/design.md`：现代卡片式，七端同一套令牌与组件）：
  - 两种视图：**卡片**（网格自适应列数；缩略图区 4:3，文件夹是强调色文件夹图形，其他文件是按类型着色的扩展名标签，驱动给了 https 缩略图地址时显示缩略图；
    名称 + 「大小 · 修改时间」；鼠标悬停右上角出现下载 / 更多）与**列表（详细）**（表头列名称、修改日期、大小、种类，可选存储类别、哈希，
    搜索结果多一列路径；点表头排序，拖动列右边缘调宽，右键或长按表头选择显示的列；行高随密度，斑马纹；手机竖屏换成两行紧凑行）。
    卡片宽度 96–240 连续可调：顶栏滑块（窄窗格在「更多 → 卡片大小」里出滑块条）、双指捏合、外接键盘 Ctrl + = / −。
  - 每个目录记住自己的视图、排序、卡片大小（按统一路径即「存储 + 目录」保存；没记过的目录跟最近的上级，再没有用「外观」里的默认值）。
  - 加载：缓存过的目录先立即显示上次内容，顶栏细进度条后台刷新；没缓存过的显示骨架卡片 / 骨架行与「正在读取 …」，超过 10 秒提示「网盘响应较慢」并可取消；
    失败在内容区显示原因与重试（已有内容时是顶部提示条）；空目录是插图式空状态与上传 / 粘贴。
  - 根目录（手机「文件」首页）是存储大卡片：品牌色方块、名称、容量条或「N 个存储桶」、需要重新登录的标记；没有「全部文件」。
    账号型存储（`cos_account` / `oss_account` / `s3_account`）第一层是存储桶：卡片显示桶名、地域、存储类别，列表显示桶名、地域、存储类别、创建时间。
  - 标签页与分屏（宽度 ≥ 600vp：折叠屏展开、平板）：每个标签有自己的位置、前进后退、选择、滚动位置；标题「存储名 · 当前目录名」；
    新建（复制当前位置）、关闭、拖动排序；左右分屏，有焦点的窗格顶部一条强调色线，分屏时把条目拖到另一个窗格 = 复制（按住 Alt 移动）。
    点侧栏的存储回到该存储**上次打开的目录**，Ctrl+点击在新标签打开；切到传输、设置再回来位置不变，退出后重开恢复全部标签。手机不做标签与分屏。
  - 复制 / 剪切 / 粘贴：应用内剪贴板（存储之间，粘贴调 `/fs/copy`、`/fs/move`，跨存储与大文件由内核转为传输任务）；复制时同时把统一路径
    （每行一个）放进系统剪贴板，别的应用或设备复制的统一路径可以经系统「粘贴」控件（PasteButton，读系统剪贴板必须用户点它）粘贴进来；
    同名时询问「替换 / 保留两者 / 跳过」，可勾选「对其余项同样处理」。与其他应用之间的文件经系统分享面板互通：选中的文件「分享到应用」，
    别的应用分享给 LemuniDrive 的文件进入要保存的文件夹后「上传到这里」；也可用系统文件选择器 / 图库上传、「另存为」保存到本机。
  - 其余：面包屑（最后一段加粗带底色）、当前目录搜索（`/fs/find`）、下拉刷新、分页加载、长按多选；新建文件夹、改名、复制到 / 移动到、
    删除进回收站、属性（服务端哈希、直链 / 预签名地址）、网盘原生分享链接；预览：图片、视频、音频在应用内，文本 / Markdown / 代码读前 1 MiB
    等宽显示（HTML、SVG 一律按文本），PDF 与 Office 文档交给系统预览。
  - 外接键盘：Ctrl+1 / 2 卡片 / 列表，Ctrl+T / W 新建 / 关闭标签，Ctrl+Shift+[ / ] 切换标签，Ctrl+\ 分屏，Ctrl+C / X / V 复制 / 剪切 / 粘贴，
    Ctrl+Alt+C 复制路径，Ctrl+A 全选（输入框有焦点时不拦截）。
- **传输**：本机上传下载与内核传输任务，进行中 / 已完成 / 失败，速度、剩余时间，取消、重试、打开所在位置（事件流推送进度）。
- **回收站**：按存储筛选、还原（重名自动改名）、永久删除、到期时间。
- **存储**（在「设置」里）：状态（需要重新登录的醒目标记）、添加 / 编辑（驱动表单按 `/drivers` 的字段声明通用渲染，密钥只写不读，改了端点必须重填密钥）、
  测试连接、重新登录、删除。登录按钮的文字与图标按内核的 `AuthInfo.mode_actions`（没有该键时按方式名推断，`none` 不显示登录按钮）；
  编辑存储时换了登录方式可以直接登录（`login/start` 带上表单里尚未保存的 `config`），不必先保存。表单规则（`docs/desktop.md` §6.1.1、`docs/drivers.md` §3.3）：登录方式下拉右边同一行是登录按钮
  （扫码登录 / 打开官方登录页 / 粘贴 Cookie / 粘贴令牌 / 设备码授权 / 授权），按钮右边是状态（未登录 / 已登录：<账号> / 需要重新登录，
  窄屏时状态在下一行）；`from_auth` 字段（Cookie、令牌、账号名）不画输入框，粘贴类方式在登录步骤里粘贴；每个字段的说明在标签旁的「i」气泡里
  （英文界面用 `help_en`），没有说明的字段不显示「i」；授权码登录的输入步骤带地址时有「打开授权页」按钮（系统浏览器）。
  交互授权：二维码（ArkUI `QRCode` 画）、设备码、粘贴 Cookie / 令牌、**内嵌官方登录页**（本端支持，`webview_modes` 照常显示）。
- **内嵌官方登录页**（`docs/drivers.md` §3.2）：ArkWeb `Web` 组件开无痕模式，登录前后 `clearAllCookiesSync(true)`；
  不注入脚本、不自动填写或点击，只执行步骤给的只读 `success_js`；每次页面加载完成后与每秒检查一次，按 `cookie_urls`
  （为空时按 `cookie_domains`、`success_cookies` 的域名）用 `fetchCookieSync(url, true)` 读 Cookie；成功后依次打开 `after_urls`，
  只收集 `cookie_domains` 内的 Cookie 经 `/login/poll` 交给内核；顶部显示当前域名与 HTTPS 状态；第三方登录的跳转与 `window.open`
  在同一个视图里打开，允许第三方 Cookie。凭据只在内存里，不写日志、不落盘。
- **远程服务器**（spec §11）：添加（可扫码填地址；明文 http 二次确认）、重新登录、删除、进入「管理服务器」模式（请求经 `/remotes/{id}/proxy` 转发）。
- **MCP 令牌**：按存储路径授权、管理与永久删除开关、有效期；令牌只显示一次，附 Claude Code / Cursor / Codex 接入配置；吊销。
- **对外服务**：开关、监听地址、对外地址、可信反向代理、明文 HTTP 与只允许私有网段；第一次打开前在本机初始化管理员并绑定两步验证（显示恢复码）。
- **设置**：内核设置（时区、回收站天数、传输并发、普通账号能否添加存储）；语言（跟随系统 / 中文 / English）、清除预览缓存。
- **外观**（设置里的一页，design §5）：强调色（柠檬绿、海蓝、靛紫、珊瑚橙、石墨，加「跟随系统」读系统主题的强调色）、外观（跟随系统 / 浅色 / 深色，
  同时设置应用的颜色模式）、密度（舒适 / 紧凑：列表行高、侧栏卡片、卡片内边距）、默认视图与默认卡片大小、是否显示隐藏文件与扩展名；带即时预览。
- **关于**：应用与内核版本、平台、数据目录、源代码与许可证。

布局（`docs/desktop.md` §6.1 与 `docs/design.md` §2，管理功能收进「设置」）：主界面只有文件、传输、回收站；存储、远程服务器、对外服务、MCP 令牌、
通用设置、外观、关于都在「设置」里。窗口宽度 < 600vp（手机竖屏、折叠屏折叠）用底部标签栏（文件、传输、回收站、设置），「设置」页按分组列出各分类；
≥ 600vp（折叠屏展开、平板、分屏）用左侧栏（「存储」分组：每个存储与远程服务器一张小卡片，长按或右键：打开 / 在新标签页打开 / 打开根目录 /
重新登录 / 编辑 / 在设置中管理，末尾「添加存储」虚线按钮；「活动」分组：传输（进行中数量）、回收站；底部身份与齿轮）+ 标签栏 + 一个或两个窗格，
有传输进行时右下角浮出「N 项传输进行中」。点齿轮进入设置，侧栏换成设置分类列表，左上角返回。折叠、旋转、分屏时随窗口尺寸切换。

界面全部是 ArkUI 原生组件，没有任何 WebView（只有内嵌官方登录页那一步用 ArkWeb 打开网盘自己的页面）。

安全：内核主密钥放在系统关键资产存储（Asset Store），以 `master_key` 交给内核，数据目录里不留 `master.key`（关键资产存储不可用时退回内核默认做法并记住）；
存储凭据由内核字段级加密保存；本 App 不把任何凭据写进日志或偏好设置。

## 目录

| 路径 | 内容 |
| --- | --- |
| `entry/src/main/ets/core/` | 内核调用（`Api.ets`，含管理代理与错误归类）、接口类型、文件浏览纯逻辑（`Browse.ets`：排序、视图记忆、列数、文件种类着色、标签保存格式、剪贴板路径）、驱动表单逻辑（`DriverForm.ets`，与 Web 的 `lib/driverForm.ts` 同规则）、内嵌登录页逻辑（`WebLogin.ets`）、格式化、文案（`I18n.ets`、`Strings.ets`）、主密钥（`MasterKey.ets`） |
| `entry/src/main/ets/model/` | 全局状态（内核启停、断点、导航、事件分发、对话框）、文件浏览（`Browser.ets`：标签页、分屏窗格、目录缓存、每个存储上次的目录、剪贴板）、偏好（`Prefs.ets`）、传输（流式上传下载）、系统文件操作（选择器、分享、预览） |
| `entry/src/main/ets/views/` | 各页面；`files/` 下是窗格、卡片视图、列表视图、存储卡片、图形；`storages/` 下是存储编辑、交互授权与 ArkWeb 官方登录页；`SelfTest.ets` 自测 |
| `entry/src/main/ets/components/` | 图标、按钮、表单控件、面板、提示条 / 对话框 / 操作菜单 |
| `entry/src/main/ets/theme/` | 颜色与字号（与 Web 同一套取值）、图标路径（`Icons.ets`，由 Web 的图标生成） |
| `scripts/` | `build.sh` 一键出包、`test.sh` 本机检查、`check-i18n.py` 文案检查、`test-logic.js` 纯逻辑单元测试、`selftest.sh` 真机界面自测出图、`gen-icons.py` 生成图标与应用图标 |

NAPI 类型声明直接引用 `lemuni-drive-core/mobile/harmony-napi/types/liblemunidrive_napi`（`entry/oh-package.json5`），不复制。

## 构建

需要 DevEco Studio（自带 HarmonyOS SDK、hvigor、ohpm、node、hdc，不用加 PATH，见 `scripts/env.sh`）与 Go 1.26（编内核）。

```bash
scripts/build.sh debug          # 内核 .so（没有时自动编）→ 依赖 → HAP，产物在 out/
scripts/build.sh release --core # 重新编内核 .so 再出包
scripts/test.sh --build         # 文案检查 + 纯逻辑单元测试 + 编译
```

内核 .so 由仓库根的 `scripts/build-mobile-harmony.sh` 生成到 `dist/mobile/harmony/arm64-v8a/`，`build.sh` 复制到 `entry/libs/arm64-v8a/`（不入库）。
重型步骤（Go 编译、hvigor）经仓库根的 `scripts/heavy.sh` 串行执行。只支持 arm64-v8a 真机（没有 x86_64 模拟器版内核）。

### 签名（装真机必须）

用 DevEco Studio 打开本目录，File > Project Structure > Project > Signing Configs 勾选「Automatically generate signature」（华为账号）。
它会把签名写进 `build-profile.json5`：把其中 `signingConfigs[0]` 的 `type` 与 `material` 挪到本目录的 `signing.local.json`（不入库）：

```json
{ "type": "HarmonyOS", "material": { "certpath": "...", "keyAlias": "debugKey", "keyPassword": "...", "profile": "...", "signAlg": "SHA256withECDSA", "storeFile": "...", "storePassword": "..." } }
```

再把 `build-profile.json5` 的 `signingConfigs` 恢复成 `[]`。构建时 `hvigorfile.ts` 读这个文件注入签名（也可以用环境变量
`LEMUNIDRIVE_OHOS_SIGNING` 指向同格式文件）。没有签名时 `build.sh` 输出未签名的 HAP（`out/*-unsigned.hap`，只用于检查编译）。

装到 hdc 连着的设备并打开：

```bash
scripts/build.sh debug --install
```

日志：`hdc shell hilog -x | grep LemuniDrive`。内核数据目录在应用沙箱 `files/lemuni-drive`。

### 界面自测（出图）

```bash
scripts/selftest.sh [输出目录]   # 默认 out/selftest
```

以 `aa start ... --ps selftest 1` 启动自测模式：不启动内核，用固定示例数据依次离屏渲染（`createFromBuilder`）各场景——平板的卡片、列表、分屏、
骨架卡片与「较慢」、骨架行与后台刷新、存储桶、空目录与失败、外观设置、靛紫 + 紧凑 + 大卡片、同名冲突对话框，手机的存储总览、卡片、列表、骨架、
多选、外观——每个场景出浅色 / 深色 × 中文 / 英文四张 PNG，并写 `report.json`，脚本取回到本机并检查有没有失败的场景。
需要签名与一台解锁的真机（不用模拟器）；ArkUI 没有桌面端的离屏渲染，DevEco 的预览器只能由 IDE 驱动，所以没有设备时只能编译与跑纯逻辑测试。

## 已知限制与待真机确认

- **内核 .so 能否加载**：Go c-shared 在 linux/arm64 上有 initial-exec TLS 重定位，标准 musl 的 dlopen 会拒绝；鸿蒙的 musl 是否放宽要真机确认
  （绑定层 README「HarmonyOS 已知风险」）。加载失败时 App 显示「内核没有启动」与原因，不会闪退。
- `fetchCookieSync` 是否包含 HttpOnly Cookie 需要真机确认（预期包含，读的是内核 Cookie 库）；百度 BDUSS、阿里云盘令牌都依赖它。
- 界面自测（`scripts/selftest.sh`）与新界面（卡片 / 列表 / 分屏 / 拖放 / 系统粘贴控件 / 分享进来）还没有在真机上跑过，取图需要连上设备。
- 外接键盘快捷键绑在不可见的小节点上（`keyboardShortcut`），是否在所有设备上都触发要真机确认。
- 编辑存储时带 `config` 登录依赖内核的新契约；内核还不支持时会按已保存的登录方式登录（界面无法区分），换了方式后请保存再登录。
- 对外服务只在 App 运行时可用：手机上没有常驻后台服务，传输任务在 App 被系统冻结时会暂停，回到前台继续。
- 系统「文件管理」接入（FileAccessExtension）属于后续阶段。
