# lemuni-drive-web

LemuniDrive 的 Web 界面（Vue 3 + Vite + TypeScript + vue-router + pinia + vue-i18n，组件基于无样式的 reka-ui 自写样式）。
对外服务开启后由内核在 `/` 提供；桌面客户端也可以内嵌同一套页面。接口约定见 `docs/spec.md` §15。

## 开发

```sh
npm install --registry=https://registry.npmmirror.com   # 锁文件里的地址保持 registry.npmjs.org
npm run dev:mock     # 内置模拟接口，不需要后端：初始化令牌 mock-setup-token，两步验证码任意 6 位数字
npm run dev          # 转发到本机 lemuni-drive 对外服务（默认 127.0.0.1:7800，可用 LEMUNI_API 改）
npm test             # vitest：接口客户端、权限表单、动态驱动表单、Markdown 安全渲染、cron 等
npm run build        # vue-tsc 类型检查 + 构建到 dist/
npm run build:embed  # 构建并复制到 ../lemuni-drive-core/internal/web/dist
```

模拟接口在 `mock/plugin.ts`，只在 `vite dev` 且 `LEMUNI_MOCK=1` 时加载（`apply: 'serve'` + 动态导入），不会进入构建产物。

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
