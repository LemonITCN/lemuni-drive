// 离屏渲染自测（npm run selftest）：用模拟接口启动 dev server，在无头 Chromium 里按深浅色 × 中英文
// 渲染各个关键界面并保存 PNG，供人工逐张查看。不操控桌面、不截屏幕，只渲染离屏页面。
//
// 依赖不进 package.json（避免给所有人装浏览器）：
//   PLAYWRIGHT_CORE=/path/to/node_modules/playwright-core   playwright-core 所在目录
//   CHROME=/path/to/chrome-headless-shell                   可选，无头 Chromium 可执行文件
//   OUT=/path/to/output                                     可选，默认 ./selftest-out
import { spawn } from 'node:child_process'
import { mkdirSync } from 'node:fs'
import { createRequire } from 'node:module'
import { resolve } from 'node:path'

const require = createRequire(import.meta.url)
const pwPath = process.env.PLAYWRIGHT_CORE
if (!pwPath) {
  console.error('请用 PLAYWRIGHT_CORE 指定 playwright-core 目录')
  process.exit(2)
}
const { chromium } = require(pwPath)
const OUT = resolve(process.env.OUT || 'selftest-out')
mkdirSync(OUT, { recursive: true })
const PORT = 5391
const BASE = `http://127.0.0.1:${PORT}`

const server = spawn('npx', ['vite', '--port', String(PORT), '--strictPort', '--host', '127.0.0.1'], {
  env: { ...process.env, LEMUNI_MOCK: '1', LEMUNI_MOCK_OWNER: '1' },
  stdio: ['ignore', 'pipe', 'pipe'],
})
await new Promise((ok, fail) => {
  const t = setTimeout(() => fail(new Error('dev server 启动超时')), 30000)
  server.stdout.on('data', (d) => {
    if (String(d).includes('Local')) {
      clearTimeout(t)
      ok()
    }
  })
  server.on('exit', (c) => fail(new Error('dev server 退出 ' + c)))
})

const browser = await chromium.launch({ executablePath: process.env.CHROME || undefined, headless: true })
const shots = []
const wait = (ms) => new Promise((r) => setTimeout(r, ms))

async function run(theme, locale) {
  const tag = `${theme}-${locale}`
  const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1, colorScheme: theme, locale })
  await ctx.addInitScript(([loc]) => {
    if (!sessionStorage.getItem('ld.selftest')) {
      localStorage.clear()
      localStorage.setItem('ld.locale', loc)
      sessionStorage.setItem('ld.selftest', '1')
    }
  }, [locale])
  const page = await ctx.newPage()
  page.on('pageerror', (e) => console.error(`[${tag}] 页面错误：`, e.message))
  const snap = async (name) => {
    const file = `${OUT}/${tag}-${name}.png`
    await page.screenshot({ path: file })
    shots.push(file)
  }

  // 1. 卡片视图
  await page.goto(`${BASE}/files/nas-webdav/${encodeURIComponent('文档')}`)
  await page.waitForSelector('.cgrid .card')
  await wait(300)
  await snap('1-cards')
  // 1b. 文件夹卡片（存储根目录）
  await page.goto(`${BASE}/files/nas-webdav`)
  await page.waitForSelector('.cgrid .card')
  await wait(300)
  await snap('1b-folders')
  await page.goto(`${BASE}/files/nas-webdav/${encodeURIComponent('文档')}`)
  await page.waitForSelector('.cgrid .card')
  // 2. 卡片调大
  for (let i = 0; i < 4; i++) await page.keyboard.press('Control+Equal')
  await wait(150)
  await snap('2-cards-large')
  // 3. 列表视图
  await page.click('[data-view="list"]')
  await page.waitForSelector('.ltable .tr')
  await page.click('.ltable .tr:nth-child(3)')
  await wait(150)
  await snap('3-list')
  // 4. 分屏 + 右侧打开账号型存储的桶列表
  await page.click('[data-split]')
  await wait(200)
  await page.click('[data-storage="腾讯云"]')
  await page.waitForSelector('.pane.focused .card, .pane.focused .ltable')
  await wait(300)
  await snap('4-split-buckets')
  await page.click('[data-split]')
  // 5. 加载骨架（照片目录模拟慢 1.5 秒）
  await page.goto(`${BASE}/files/nas-webdav/${encodeURIComponent('照片')}`)
  await page.waitForSelector('.sk-card, .sk-row')
  await snap('5-skeleton')
  // 6. 空目录
  await page.goto(`${BASE}/files/nas-webdav/${encodeURIComponent('空文件夹')}`)
  await page.waitForSelector('.state.empty')
  await snap('6-empty')
  // 7. 失败（登录失效）
  await page.goto(`${BASE}/files/${encodeURIComponent('百度网盘')}`)
  await page.waitForSelector('.state .state-ico.danger')
  await snap('7-error')
  // 8. 外观设置
  await page.goto(`${BASE}/settings/appearance`)
  await page.waitForSelector('[data-preview]')
  await page.click('[data-accent="indigo"]')
  await wait(200)
  await snap('8-appearance')
  await page.click('[data-accent="lemon"]')
  // 10. 打开分享链接（docs/spec.md §8.4）：在文件窗格粘贴分享链接 → 加载 → 目录树 → 勾选 → 跨网盘 → 各种错误
  await page.goto(`${BASE}/files/nas-webdav/${encodeURIComponent('文档')}`)
  await page.waitForSelector('.cgrid .card, .ltable .tr')
  await page.evaluate((text) => {
    const dt = new DataTransfer()
    dt.setData('text/plain', text)
    window.dispatchEvent(new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true }))
  }, '【2026 产品设计课程】链接：https://pan.baidu.com/s/1LmDemoCourse2026?pwd=lm8k 复制这段内容打开百度网盘')
  await page.waitForSelector('[data-share-dialog] .skel')
  await wait(150)
  await snap('10a-share-loading')
  await page.waitForSelector('[data-share-path]')
  await wait(200)
  await snap('10b-share-tree')
  const row = (p) => `[data-share-path="${p}"]`
  await page.click(`${row('/01 课程视频')} .chev`)
  await page.waitForSelector(row('/01 课程视频/第一章 设计基础'))
  await page.click(`${row('/01 课程视频/第三章 视觉规范')} .chev`)
  await page.waitForSelector(row('/01 课程视频/第三章 视觉规范/08 色彩系统.mp4'))
  await page.click(`${row('/01 课程视频/第一章 设计基础')} input[type=checkbox]`)
  await page.click(`${row('/01 课程视频/第三章 视觉规范/07 栅格与排版.mp4')} input[type=checkbox]`)
  await page.click(`${row('/README.txt')} input[type=checkbox]`)
  await page.click(`${row('/03 素材库')} .chev`)
  await page.waitForSelector('[data-share-more]')
  await page.$eval('[data-share-more]', (el) => el.scrollIntoView({ block: 'center' }))
  await wait(200)
  await snap('10c-share-selected')
  // 目标换到别的网盘：跨网盘中转提示
  await page.click('[data-share-target]')
  await page.waitForSelector('.list .row')
  await page.locator('[role=dialog] .path .seg').first().click()
  await page.waitForSelector('.list .row >> text=oss-prod')
  await page.locator('.list .row', { hasText: 'oss-prod' }).click()
  await page.waitForSelector('.list .row >> text=releases')
  await wait(200)
  await page.locator('[role=dialog] .foot button.primary').last().click()
  await page.waitForSelector('[data-share-cross]')
  await wait(200)
  await snap('10d-share-cross')
  // 错误状态：需要提取码 / 已失效 / 需要人工验证 / 没有同网盘存储 / 不支持
  const tryLink = async (text, name) => {
    await page.fill('[data-share-pwd]', '')
    await page.fill('[data-share-text]', text)
    await page.press('[data-share-text]', 'Enter')
    await page.waitForSelector('[data-share-error]', { timeout: 5000 })
    await wait(200)
    await snap(name)
  }
  await tryLink('https://pan.quark.cn/s/9f3c2a1b7e8d', '10e-share-password')
  await tryLink('https://www.alipan.com/s/Xk2mPq9Wn4T', '10f-share-expired')
  await tryLink('https://www.123pan.com/s/abcd-Ef12', '10g-share-verify')
  await tryLink('https://115cdn.com/s/swz8k1a3n7x?password=x9k2', '10h-share-nostorage')
  await tryLink('https://pan.xunlei.com/s/VNdemoXunlei01', '10i-share-unsupported')
  // 夸克带提取码：全选后转存，进右下角传输浮层
  await page.fill('[data-share-text]', '链接：https://pan.quark.cn/s/9f3c2a1b7e8d 提取码：q7Zx')
  await page.press('[data-share-text]', 'Enter')
  await page.waitForSelector('[data-share-path]')
  await page.click('[data-share-all]')
  await wait(150)
  await snap('10j-share-quark-all')
  await page.click('[data-share-save]')
  await page.waitForSelector('[data-transfer-panel]')
  await wait(1200)
  await snap('10k-share-started')

  // 11. 访问链接与我的分享（docs/spec.md §8.5）
  const enc = (p) => p.split('/').map(encodeURIComponent).join('/')
  const openMenu = async (dir, path, item) => {
    await page.goto(`${BASE}/files/${enc(dir)}`)
    await page.waitForSelector(`[data-path="${path}"]`)
    await wait(200)
    await page.click(`[data-path="${path}"]`, { button: 'right' })
    await page.getByRole('menuitem', { name: item }).click()
  }
  const PUB = /生成访问链接|Create access link/
  const EXP = /导出访问链接|Export access links/
  // 11a. 公共读文件：默认不带签名
  await openMenu('oss-prod/releases', '/oss-prod/releases/README.md', PUB)
  await page.waitForSelector('[data-link-acl]')
  await wait(250)
  await snap('11a-publink-public')
  // 11b. 改成带签名 1 小时 + 附件，生成后显示地址、过期时间与二维码
  await page.click('[data-link-type] button[role=radio]:first-child')
  await page.click('[data-link-generate]')
  await page.waitForSelector('[data-link-result]')
  await wait(200)
  await snap('11b-publink-result')
  // 11c. 对象私有读（与桶不一致的 warning）+ 不带签名 → 警告
  await openMenu('oss-prod', '/oss-prod/config.json', PUB)
  await page.waitForSelector('[data-link-acl]')
  await page.click('[data-link-type] button[role=radio]:last-child')
  await page.click('[data-link-generate]')
  await page.waitForSelector('[data-link-result] [role=alert]')
  await wait(200)
  await snap('11c-publink-private-unsigned')
  // 11d. 远程服务器上的 S3：最长 7 天，自定义 8 天报错
  await openMenu('home-server/s3-backup', '/home-server/s3-backup/db-2026-12-03.sql.gz', PUB)
  await page.waitForSelector('[data-link-acl]')
  await page.selectOption('[data-link-expiry]', '0')
  await page.fill('[data-link-custom]', '8')
  await page.selectOption('[data-link-unit]', 'd')
  await wait(200)
  await snap('11d-publink-s3-limit')
  await page.selectOption('[data-link-expiry]', '3600')
  // 11e. 账号型 COS 的桶：权限未知 + 静态网站域名不可签名 + 底部 warnings
  await openMenu(`腾讯云/site-static-1250000000`, '/腾讯云/site-static-1250000000/index.html', PUB)
  await page.waitForSelector('[data-link-acl]')
  await page.selectOption('[data-link-domain]', { index: 1 })
  await wait(250)
  await snap('11e-publink-cos-unknown')
  // 11f. 导出访问链接（CSV），浏览器直接下载
  await openMenu('oss-prod', '/oss-prod/releases', EXP)
  await page.waitForSelector('[data-export-format]')
  await page.click('[data-export-format] button[role=radio]:last-child')
  await wait(200)
  await snap('11f-export')
  await page.click('[data-export-run]')
  await page.waitForSelector('[data-export-done]')
  await wait(200)
  await snap('11g-export-done')
  // 审计页：新动作 link.public / link.public_export 显示文案
  await page.goto(`${BASE}/settings/audit`)
  await page.waitForSelector('.ld-table tbody tr')
  await wait(250)
  await snap('11j-audit')
  // 11h. 我的分享：列表 + 顶部的失败存储提示；取消分享的确认框
  await page.goto(`${BASE}/shares`)
  await page.waitForSelector('[data-shares-list]')
  await wait(250)
  await snap('11h-shares')
  await page.locator('[data-shares-list] tbody tr').first().locator('button').last().click()
  await page.waitForSelector('[role=alertdialog], [role=dialog]')
  await wait(250)
  await snap('11i-shares-cancel')
  await page.keyboard.press('Escape')
  // 9. 手机宽度
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto(`${BASE}/files/nas-webdav/${encodeURIComponent('文档')}`)
  await page.waitForSelector('.cgrid .card, .ltable')
  await wait(300)
  await snap('9-phone-list')
  await page.click('[data-view="card"]')
  await wait(300)
  await snap('9-phone-cards')
  await page.evaluate((text) => {
    const dt = new DataTransfer()
    dt.setData('text/plain', text)
    window.dispatchEvent(new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true }))
  }, 'https://pan.baidu.com/s/1LmDemoCourse2026?pwd=lm8k')
  await page.waitForSelector('[data-share-path]')
  await page.click('[data-share-path="/课程目录.pdf"] input[type=checkbox]')
  await wait(300)
  await snap('9-phone-share')
  await page.goto(`${BASE}/shares`)
  await page.waitForSelector('[data-shares-list]')
  await wait(250)
  await snap('9-phone-shares')
  await openMenu('oss-prod/releases', '/oss-prod/releases/README.md', PUB)
  await page.waitForSelector('[data-link-acl]')
  await page.click('[data-link-generate]')
  await page.waitForSelector('[data-link-result]')
  await wait(250)
  await snap('9-phone-publink')
  await ctx.close()
}

try {
  for (const theme of ['light', 'dark']) for (const locale of ['zh-CN', 'en']) await run(theme, locale)
  console.log(shots.join('\n'))
} finally {
  await browser.close()
  server.kill()
}
