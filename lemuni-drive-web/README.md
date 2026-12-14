# lemuni-drive-web

LemuniDrive 的 Web 界面（Vue 3 + Vite + TypeScript + vue-router + pinia + vue-i18n，组件基于无样式的 reka-ui 自写样式）。
Web 端开启后由内核在 `/` 提供；桌面客户端也可以内嵌同一套页面。接口约定见 `docs/spec.md` §15。

## 开发

```sh
npm install --registry=https://registry.npmmirror.com   # 锁文件里的地址保持 registry.npmjs.org
npm run dev:mock     # 内置模拟接口，不需要后端：初始化令牌 mock-setup-token，两步验证码任意 6 位数字
npm run dev          # 转发到本机 lemuni-drive Web 端（默认 127.0.0.1:7800，可用 LEMUNI_API 改）
npm test             # vitest：接口客户端、权限表单、动态驱动表单、Markdown 安全渲染、cron 等
npm run build        # vue-tsc 类型检查 + 构建到 dist/
npm run build:embed  # 构建并复制到 ../lemuni-drive-core/internal/web/dist
npm run selftest     # 离屏渲染自测：深浅色 × 中英文的卡片、列表、分屏、骨架、空状态、失败、外观设置、打开分享链接、访问链接、我的分享、手机宽度 PNG
```

`npm run selftest` 需要环境变量 `PLAYWRIGHT_CORE`（playwright-core 目录），可选 `CHROME`（无头 Chromium）、`OUT`（输出目录，默认 `selftest-out/`）；
它用模拟接口（`LEMUNI_MOCK_OWNER=1` 免登录）启动 dev server，只在无头浏览器里渲染，不操控桌面。

## 文件页（docs/design.md）

- 侧栏是存储卡片（没有「全部文件」）：点卡片回到该存储上次打开的目录，⌘ / Ctrl 点击在新标签打开；账号型存储（`*_account`）显示「N 个存储桶」，进入后第一层是桶列表。
- 应用内标签页与左右分屏，状态记在 localStorage（`ld.tabs.v1`，读写失败时照常工作，只是不记住）；地址栏 `/files/<路径>` 跟随有焦点的窗格。
- 卡片视图（卡片宽 96–240 连续可调）与列表视图（点表头排序、拖表头分隔线调列宽、右键表头选列）；每个目录记住视图、排序与卡片大小（`ld.dirview.v1`，没记过的沿用上级目录）。
- 读过的目录先显示内存缓存再后台刷新；没缓存时显示骨架，超过 10 秒显示「仍在读取」与取消。
- 复制粘贴：⌘C / ⌘X / ⌘V 在存储之间复制、移动（/fs/copy、/fs/move，跨存储时内核转传输任务，同名时询问）；粘贴系统剪贴板里的文件、从系统拖入文件即上传；拖条目到另一个窗格或文件夹为复制，按住 Alt / ⌥ 为移动；Chrome / Edge 可把单个文件拖到桌面下载。浏览器拿不到「延迟提供的文件」，不能把存储里的文件放进系统剪贴板。
- 快捷键：⌘1 / ⌘2 卡片 / 列表（浏览器占用时用 Alt+1 / Alt+2），⌘+ / ⌘- 或按住 ⌘ 滚轮调卡片大小，⌘\ 分屏，Alt+T / Alt+W 新建 / 关闭标签（⌘T、⌘W 多数浏览器不让网页拦截），⌘⇧[ / ] 或 Alt+Shift+[ / ] 切换标签，⌥⌘C 复制路径。Windows / Linux 上 ⌘ 换成 Ctrl。
- 设置 → 外观：强调色五种 + 跟随系统（浏览器支持 CSS `AccentColor` 时）、主题、密度、默认视图与卡片大小、隐藏文件、扩展名。

## 访问链接与我的分享（docs/spec.md §8.5）

- 文件菜单按 `GET /drivers` 的 `links` 决定入口：`public_link` → 文件「生成访问链接…」、目录「导出访问链接…」（只在单选时，需要写权限）；`share` → 「分享…」；都没有就不出现。远程服务器下的存储按列表 / stat 条目里的远程驱动 ID 查本机驱动表；整张驱动表都没有 `links` 字段（旧服务器）时保持「分享…」总显示。逻辑在 `lib/linkCaps.ts`。
- 「生成访问链接」（`views/files/PublicLinkDialog.vue`）与「导出访问链接」（`ExportLinksDialog.vue`）共用 `LinkOptions.vue`：域名下拉、带签名 / 不带签名、有效期档位（按 `max_expires_seconds` 过滤，自定义校验上限），有效期选择记在 localStorage（`ld.publicLink.expiry.v1`）。导出用 POST 取回内容后以 blob 直接下载，数量与截断看 `X-Lemuni-Count` / `X-Lemuni-Truncated`。
- 「我的分享」（`/shares`，侧栏「活动」分组末尾）：只有存在声明 `share` 的本机存储时出现；`GET /shares` 返回 `{items, errors}`。

模拟接口在 `mock/plugin.ts`，只在 `vite dev` 且 `LEMUNI_MOCK=1` 时加载（`apply: 'serve'` + 动态导入），不会进入构建产物。
访问链接（`/fs/public-link*`）与「我的分享」（`GET /shares`、`DELETE /shares/{id}`）的固定数据在 `mock/publicLinks.ts`（oss-prod 公共读、腾讯云的桶权限未知、home-server/s3-backup 私有读且签名最长 7 天，百度网盘登录失效进 `errors`）。
「打开分享链接」（`/shares/parse`、`/shares/inspect`、`/shares/save`）的固定数据在 `mock/shares.ts`：百度（嵌套目录与分页，`https://pan.baidu.com/s/1LmDemoCourse2026?pwd=lm8k`）、夸克（提取码 q7Zx，`https://pan.quark.cn/s/9f3c2a1b7e8d`）、阿里云盘（已失效）、123 云盘（需要人工验证）、115（没有已登录存储）、迅雷（暂不支持），地址见文件头注释。

## 嵌入内核

- 产物目录：`lemuni-drive-web/dist/`（`index.html` + `assets/`，文件名带内容哈希，可长期缓存；`index.html` 不缓存）。
- 内核嵌入目录：`lemuni-drive-core/internal/web/dist/`，由 `npm run build:embed`（或 CI）复制，`internal/web` 用 `//go:embed all:dist` 读取。
- 单页应用：除 `/api`、`/mcp`、`/oauth`、`/.well-known`、`/healthz` 与 `/assets/` 下的真实文件外，其余 GET 路径一律返回 `index.html`（前端路由：`/files/...`、`/settings/storages`、`/settings/me` 等；旧地址 `/storages`、`/me` 等自动跳到设置页）。

## 安全约定（前端侧）

- 非 GET 请求一律带 `X-Lemuni-CSRF`（取自 `/info`、登录等响应体里的 `csrf` 字段或响应头 `X-Lemuni-CSRF`），Cookie 由浏览器自动携带，前端不读写 Cookie。
- 不用 `v-html` 渲染任何来自服务器或文件的内容：Markdown 预览用 markdown-it 解析后转换成虚拟节点（关闭 HTML，链接只允许 http/https/mailto，图片不加载）；文本与代码按纯文本显示；唯一的 `v-html` 是图标组件里写死的 SVG 片段。
- 文件预览只引用 `/api/v1/fs/content?path=…`（服务端以 `Content-Security-Policy: sandbox` + 正确的 Content-Type 返回），下载加 `download=1`。
- 二维码在本地生成矩阵、画成 SVG，不依赖 `data:` 图片、不请求第三方。
- 构建产物没有内联脚本，兼容严格 CSP（`default-src 'self'`、无 `unsafe-eval`、无 `unsafe-inline` 脚本）。
- 地址栏是公网明文 HTTP 时页面顶部常驻红色警告（`lib/insecure.ts`）。
