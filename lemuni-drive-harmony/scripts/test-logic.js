#!/usr/bin/env node
// 纯逻辑单元测试（不需要设备与模拟器）：用 DevEco 自带的 TypeScript 把 core/ 里不依赖界面的 .ets
// （DriverForm、WebLogin、Format 的路径与类型判断）转成 JS，在 Node 里跑断言。
//   node scripts/test-logic.js        （scripts/test.sh 会用 DevEco 自带的 node 调用）
'use strict';
const fs = require('fs');
const os = require('os');
const path = require('path');
const Module = require('module');
const assert = require('assert/strict');

const ROOT = path.resolve(__dirname, '..');
const ETS = path.join(ROOT, 'entry', 'src', 'main', 'ets');
const DEVECO = process.env.DEVECO_HOME || '/Applications/DevEco-Studio.app/Contents';
const TS_CANDIDATES = [
  process.env.TS_PATH,
  path.join(DEVECO, 'sdk/default/openharmony/ets/build-tools/ets-loader/node_modules/typescript'),
  'typescript',
].filter(Boolean);
let ts = null;
for (const c of TS_CANDIDATES) {
  try {
    ts = require(c);
    break;
  } catch (e) {
    // 试下一个
  }
}
if (!ts) {
  console.error('找不到 TypeScript（设置 TS_PATH 或 DEVECO_HOME）');
  process.exit(2);
}

// ---- 把 .ets 转成 CommonJS 放进临时目录；系统模块换成桩 ----
const OUT = fs.mkdtempSync(path.join(os.tmpdir(), 'lmd-harmony-test-'));
process.on('exit', () => fs.rmSync(OUT, { recursive: true, force: true }));

const STUBS = {
  '@kit.ArkTS': 'exports.url = { URL: { parseURL: (s) => new URL(s) } };',
  '@kit.LocalizationKit': 'exports.i18n = { System: { getSystemLanguage: () => "zh-Hans" } };',
};
fs.mkdirSync(path.join(OUT, 'stubs'));
for (const [name, code] of Object.entries(STUBS)) {
  fs.writeFileSync(path.join(OUT, 'stubs', name + '.js'), code);
}
const resolve = Module._resolveFilename;
Module._resolveFilename = function (req, parent, ...rest) {
  if (STUBS[req] !== undefined) {
    return path.join(OUT, 'stubs', req + '.js');
  }
  return resolve.call(this, req, parent, ...rest);
};
// 状态管理装饰器在测试里不需要
global.ObservedV2 = (c) => c;
global.Trace = () => undefined;

function compile(rel) {
  const src = fs.readFileSync(path.join(ETS, rel), 'utf-8');
  const out = ts.transpileModule(src, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020, experimentalDecorators: true },
    fileName: rel.replace(/\.ets$/, '.ts'),
  });
  const dst = path.join(OUT, rel.replace(/\.ets$/, '.js'));
  fs.mkdirSync(path.dirname(dst), { recursive: true });
  fs.writeFileSync(dst, out.outputText);
}
['core/DriverForm.ets', 'core/WebLogin.ets', 'core/Format.ets', 'core/I18n.ets', 'core/Strings.ets', 'core/Types.ets',
  'core/Browse.ets', 'core/ShareTree.ets', 'core/DeleteChoice.ets', 'core/Play.ets', 'core/PublicLink.ets', 'theme/Icons.ets', 'theme/Theme.ets'].forEach(compile);
const req = (rel) => require(path.join(OUT, rel));
const DF = req('core/DriverForm.js');
const WL = req('core/WebLogin.js');
const FM = req('core/Format.js');
const BR = req('core/Browse.js');
const TH = req('theme/Theme.js');
const ST = req('core/ShareTree.js');
const DC = req('core/DeleteChoice.js');
const I18N = req('core/I18n.js');
const PL = req('core/Play.js');
const PLK = req('core/PublicLink.js');

// ---- 用例 ----
let passed = 0;
const failed = [];
function test(name, fn) {
  try {
    fn();
    passed++;
  } catch (e) {
    failed.push(name + '：' + (e && e.message));
  }
}

const fields = [
  { key: 'login_mode', label: '登录方式', type: 'select', default: 'web_qrcode',
    options: [{ value: 'web_qrcode', label: '扫码' }, { value: 'web_login', label: '官方登录页' }, { value: 'paste_cookie', label: '粘贴' }] },
  { key: 'cookie', label: 'Cookie', type: 'textarea', secret: true, from_auth: true, show_if: { login_mode: ['web_qrcode', 'web_login', 'paste_cookie'] } },
  { key: 'endpoint', label: '端点', type: 'text', required: true, endpoint: true },
  { key: 'secret_key', label: '密钥', type: 'password', secret: true, required: true },
  { key: 'part_mb', label: '分片', type: 'number' },
  { key: 'path_style', label: '路径风格', type: 'bool' },
  { key: 'region', label: '区域', type: 'text', show_if: { path_style: true } },
];

test('默认值：select 取 default，bool 为 false', () => {
  const v = DF.initialValues(fields);
  assert.equal(v.login_mode, 'web_qrcode');
  assert.equal(v.path_style, 'false');
  assert.equal(v.secret_key, '');
});

test('show_if 支持数组与布尔', () => {
  const v = DF.initialValues(fields);
  assert.ok(DF.fieldVisible(fields[1], v, fields));
  assert.ok(!DF.fieldVisible(fields[6], v, fields));
  v.path_style = 'true';
  assert.ok(DF.fieldVisible(fields[6], v, fields));
});

test('编辑时密钥留空且已设置：不提交也不报错', () => {
  const original = { endpoint: 'https://a.example.com', secret_key: { set: true }, login_mode: 'web_qrcode' };
  const v = DF.initialValues(fields, original);
  assert.equal(v.secret_key, '');
  const r = DF.buildConfig(fields, v, 'edit', original, false);
  assert.equal(r.errorCount, 0, JSON.stringify(r.errors));
  assert.equal(r.config.secret_key, undefined);
});

test('改了端点必须重填密钥', () => {
  const original = { endpoint: 'https://a.example.com', secret_key: { set: true } };
  const v = DF.initialValues(fields, original);
  v.endpoint = 'https://b.example.com';
  assert.ok(DF.endpointChanged(fields, v, original));
  const r = DF.buildConfig(fields, v, 'edit', original, false);
  assert.equal(r.errors.secret_key, 'reenter');
});

test('新建：必填、数字校验与类型转换', () => {
  const v = DF.initialValues(fields);
  v.part_mb = 'abc';
  let r = DF.buildConfig(fields, v, 'create', undefined, false);
  assert.equal(r.errors.endpoint, 'required');
  assert.equal(r.errors.secret_key, 'required');
  assert.equal(r.errors.part_mb, 'number');
  v.endpoint = ' https://s3.example.com ';
  v.secret_key = 'k';
  v.part_mb = '16';
  r = DF.buildConfig(fields, v, 'create', undefined, false);
  assert.equal(r.errorCount, 0);
  assert.equal(r.config.endpoint, 'https://s3.example.com');
  assert.equal(r.config.part_mb, 16);
  assert.equal(r.config.path_style, false);
  assert.equal(r.config.cookie, undefined, '由登录得到的字段不提交');
});

test('编辑只提交改过的字段', () => {
  const original = { endpoint: 'https://a.example.com', secret_key: { set: true }, part_mb: 8, path_style: false };
  const v = DF.initialValues(fields, original);
  v.part_mb = '32';
  const r = DF.buildConfig(fields, v, 'edit', original, false);
  assert.deepEqual(Object.keys(r.config), ['part_mb']);
});

test('登录方式与是否需要交互授权', () => {
  const auth = { modes: ['web_qrcode', 'web_login', 'paste_cookie'], mode_field: 'login_mode', webview_modes: ['web_login'] };
  const v = DF.initialValues(fields);
  assert.ok(DF.needsInteractiveAuth(auth, fields, v));
  assert.ok(DF.isWebViewMode(auth, 'web_login'));
  assert.ok(!DF.isWebViewMode(auth, 'web_qrcode'));
  assert.ok(!DF.needsInteractiveAuth({ modes: ['open'], mode_field: 'login_mode' }, fields, v));
  const pre = DF.authPrefill(fields, v);
  assert.equal(pre.login_mode, 'web_qrcode');
  assert.equal(pre.cookie, undefined);
});

test('表单不画 from_auth 字段，说明按语言取且可为空', () => {
  const v = DF.initialValues(fields);
  const keys = DF.formFields(fields, v).map((f) => f.key);
  assert.ok(!keys.includes('cookie'), 'Cookie 由登录写入，不画输入框');
  assert.ok(keys.includes('login_mode'));
  assert.equal(DF.helpOf({ key: 'a', label: 'A', type: 'text', help: '中文', help_en: 'English' }, true), 'English');
  assert.equal(DF.helpOf({ key: 'a', label: 'A', type: 'text', help: '中文', help_en: 'English' }, false), '中文');
  assert.equal(DF.helpOf({ key: 'a', label: 'A', type: 'text', help: '中文' }, true), '中文', '缺英文时用中文');
  assert.equal(DF.helpOf({ key: 'a', label: 'A', type: 'text', help: '  ' }, false), '', '空白说明不显示「i」');
});

test('登录按钮文字随登录方式变化', () => {
  const auth = { modes: ['web_qrcode', 'web_login', 'paste_cookie', 'paste_token', 'openapi_device', 'device_code', 'auth_code', 'open_qrcode', 'oauth_web'],
    mode_field: 'login_mode', webview_modes: ['web_login', 'oauth_web'] };
  assert.equal(DF.loginAction(auth, 'web_qrcode'), 'qrcode');
  assert.equal(DF.loginAction(auth, 'open_qrcode'), 'qrcode');
  assert.equal(DF.loginAction(auth, 'web_login'), 'webview');
  assert.equal(DF.loginAction(auth, 'oauth_web'), 'webview');
  assert.equal(DF.loginAction(auth, 'paste_cookie'), 'cookie');
  assert.equal(DF.loginAction(auth, 'paste_token'), 'token');
  assert.equal(DF.loginAction(auth, 'openapi_device'), 'device');
  assert.equal(DF.loginAction(auth, 'device_code'), 'device');
  assert.equal(DF.loginAction(auth, 'auth_code'), 'authorize');
  assert.equal(DF.currentMode({ modes: ['auth_code'] }, [], {}), 'auth_code', '只有一种方式时就是它');
  assert.equal(DF.currentMode(auth, fields, DF.initialValues(fields)), 'web_qrcode');
});

test('webview 方式按本端能力显示或隐藏', () => {
  const auth = { modes: ['web_qrcode', 'web_login'], mode_field: 'login_mode', webview_modes: ['web_login'] };
  const f = { key: 'login_mode', label: '', type: 'select', options: [{ value: 'web_qrcode', label: 'a' }, { value: 'web_login', label: 'b' }] };
  assert.equal(DF.modeOptions(f, auth, true).length, 2);
  assert.deepEqual(DF.modeOptions(f, auth, false).map((o) => o.value), ['web_qrcode']);
  assert.equal(DF.CLIENT_WEBVIEW, true, '鸿蒙端能内嵌官方登录页');
});

test('已保存配置里的账号名', () => {
  const d = { id: 'baidu', name: '', account_field: 'username' };
  assert.equal(DF.savedAccount(d, { username: 'alice' }), 'alice');
  assert.equal(DF.savedAccount(d, { username: { set: true } }), '');
  assert.equal(DF.savedAccount({ id: 'x', name: '' }, { username: 'alice' }), '', '没声明 account_field 时不显示');
  assert.equal(DF.savedAccount(d, undefined), '');
});

test('WebLogin：域名匹配含子域名、不含相似域名', () => {
  assert.ok(WL.domainMatches('.baidu.com', 'baidu.com'));
  assert.ok(WL.domainMatches('pan.baidu.com', 'baidu.com'));
  assert.ok(!WL.domainMatches('evilbaidu.com', 'baidu.com'));
  assert.ok(!WL.domainMatches('', 'baidu.com'));
});

test('WebLogin：解析 Cookie 头并丢弃非法项', () => {
  const c = WL.parseCookieHeader('BDUSS=abc; STOKEN=x y; =bad; PTOKEN=123', 'https://pan.baidu.com/disk/home');
  assert.deepEqual(c.map((x) => x.name), ['BDUSS', 'PTOKEN']);
  assert.equal(c[0].domain, 'pan.baidu.com');
  assert.equal(c[0].secure, true);
});

test('WebLogin：成功判定、收集与读取地址', () => {
  const spec = {
    url: 'https://passport.baidu.com/v2/?login',
    success_cookies: [{ domain: 'baidu.com', name: 'BDUSS' }],
    cookie_domains: ['baidu.com'],
  };
  assert.ok(WL.specValid(spec));
  assert.ok(!WL.specValid({ url: 'javascript:alert(1)', success_js: 'x' }));
  const urls = WL.cookieURLs(spec);
  assert.deepEqual(urls, ['https://baidu.com/']);
  const cookies = WL.parseCookieHeader('BDUSS=abc; other=1', 'https://baidu.com/').concat(
    WL.parseCookieHeader('BDUSS=new', 'https://baidu.com/'),
    WL.parseCookieHeader('foreign=1', 'https://example.com/'));
  assert.ok(WL.cookiesSatisfied(spec.success_cookies, cookies));
  assert.ok(!WL.cookiesSatisfied(spec.success_cookies, WL.parseCookieHeader('BDUSS=', 'https://baidu.com/')));
  const got = WL.collect(cookies, spec.cookie_domains);
  assert.deepEqual(got.map((x) => x.name + '=' + x.value), ['BDUSS=new', 'other=1']);
  assert.deepEqual(WL.collect(cookies, []), []);
});

test('WebLogin：超时取 timeout_sec 与 expires_at 较早者', () => {
  const start = Date.parse('2026-12-04T00:00:00Z');
  assert.equal(WL.deadline({ timeout_sec: 60 }, '', start), start + 60000);
  assert.equal(WL.deadline({ timeout_sec: 600 }, '2026-12-04T00:01:00Z', start), start + 60000);
  assert.equal(WL.deadline({}, '', start), start + 15 * 60000);
  assert.equal(WL.scriptResult('  ok '), 'ok');
  assert.equal(WL.scriptResult('null'), '');
});

test('Format：路径与名称', () => {
  assert.equal(FM.joinPath('/', 'a'), '/a');
  assert.equal(FM.joinPath('/a/', 'b'), '/a/b');
  assert.equal(FM.parentPath('/a/b'), '/a');
  assert.equal(FM.parentPath('/a'), '/');
  assert.equal(FM.baseName('/a/b.txt'), 'b.txt');
  assert.deepEqual(FM.crumbs('/oss/x').map((c) => c.path), ['/', '/oss', '/oss/x']);
  assert.ok(FM.validStorageName('百度网盘_1'));
  assert.ok(!FM.validStorageName('a/b'));
  assert.ok(!FM.validStorageName('..'));
  assert.ok(FM.validFileName('报告 (1).pdf'));
  assert.ok(!FM.validFileName('a/b'));
});

test('Format：大小、轮询间隔、预览方式', () => {
  assert.equal(FM.formatSize(1536), '1.50 KB');
  assert.equal(FM.formatSize(-1), '—');
  assert.equal(FM.pollDelayMs(2e9), 2000);
  assert.equal(FM.pollDelayMs(3), 3000);
  assert.equal(FM.pollDelayMs(50000), 10000);
  assert.equal(FM.previewKind({ name: 'a.PNG', path: '/a.PNG', is_dir: false }), 'image');
  assert.equal(FM.previewKind({ name: 'a.svg', path: '/a.svg', is_dir: false }), 'text', 'SVG 按文本显示');
  assert.equal(FM.previewKind({ name: 'a.html', path: '/a.html', is_dir: false }), 'text', 'HTML 按文本显示');
  assert.equal(FM.previewKind({ name: 'a.docx', path: '/a.docx', is_dir: false }), 'system');
  assert.equal(FM.previewKind({ name: 'd', path: '/d', is_dir: true }), 'none');
});

test('登录按钮：内核给了 mode_actions 时以它为准，没有该键时按方式名推断', () => {
  const auth = { modes: ['a', 'b', 'c', 'd', 'e', 'web_qrcode'], mode_field: 'login_mode', webview_modes: ['b'],
    mode_actions: { a: 'qrcode', b: 'webview', c: 'paste_cookie', d: 'paste_token', e: 'none', f: 'device', g: 'authorize' } };
  assert.equal(DF.loginAction(auth, 'a'), 'qrcode');
  assert.equal(DF.loginAction(auth, 'b'), 'webview');
  assert.equal(DF.loginAction(auth, 'c'), 'cookie');
  assert.equal(DF.loginAction(auth, 'd'), 'token');
  assert.equal(DF.loginAction(auth, 'e'), 'none');
  assert.equal(DF.loginAction(auth, 'f'), 'device');
  assert.equal(DF.loginAction(auth, 'g'), 'authorize');
  assert.equal(DF.loginAction(auth, 'web_qrcode'), 'qrcode', '没有该键时按名称推断');
  assert.equal(DF.loginAction({ modes: ['x'], mode_actions: { x: 'something_new' } }, 'x_cookie'), 'cookie', '不认识的动作按名称推断');
});

test('Browse：卡片大小范围与列数', () => {
  assert.equal(BR.clampCardSize(10), 96);
  assert.equal(BR.clampCardSize(999), 240);
  assert.equal(BR.clampCardSize(NaN), BR.CARD_DEFAULT);
  assert.equal(BR.gridColumnCount(1000, 140, 12), 6);
  assert.equal(BR.gridColumnCount(100, 240, 12), 1, '至少一列');
  assert.equal(BR.gridColumnCount(352, 96, 12), 3);
});

test('Browse：排序目录在前、自然顺序、种类与地域', () => {
  const list = [
    { name: 'b10.txt', path: '/s/b10.txt', is_dir: false, size: 5, mod_time: '2026-01-02T00:00:00Z' },
    { name: 'b2.txt', path: '/s/b2.txt', is_dir: false, size: 50, mod_time: '2026-01-01T00:00:00Z' },
    { name: 'Z', path: '/s/Z', is_dir: true },
    { name: 'a.pdf', path: '/s/a.pdf', is_dir: false, size: 1 },
  ];
  assert.deepEqual(BR.sortEntries(list, 'name', false).map((e) => e.name), ['Z', 'a.pdf', 'b2.txt', 'b10.txt']);
  assert.deepEqual(BR.sortEntries(list, 'size', true).map((e) => e.name), ['Z', 'b2.txt', 'b10.txt', 'a.pdf']);
  assert.deepEqual(BR.sortEntries(list, 'kind', false).map((e) => e.name), ['Z', 'a.pdf', 'b2.txt', 'b10.txt']);
  const buckets = [
    { name: 'x', path: '/c/x', is_dir: true, extra: { region: 'ap-shanghai' } },
    { name: 'y', path: '/c/y', is_dir: true, extra: { region: 'ap-beijing' } },
  ];
  assert.deepEqual(BR.sortEntries(buckets, 'region', false).map((e) => e.name), ['y', 'x']);
  assert.equal(BR.extraText(buckets[0], 'region'), 'ap-shanghai');
  assert.equal(BR.extraText(buckets[0], 'storage_class'), '');
});

test('Browse：隐藏文件与扩展名', () => {
  const list = [{ name: '.env', path: '/a/.env', is_dir: false }, { name: 'a.txt', path: '/a/a.txt', is_dir: false }];
  assert.equal(BR.visibleEntries(list, false).length, 1);
  assert.equal(BR.visibleEntries(list, true).length, 2);
  assert.equal(BR.displayName('报告.final.pdf', false, false), '报告.final');
  assert.equal(BR.displayName('报告.pdf', false, true), '报告.pdf');
  assert.equal(BR.displayName('dir.v2', true, false), 'dir.v2', '目录不去扩展名');
  assert.equal(BR.displayName('.env', false, false), '.env', '点开头的不去');
});

test('Browse：每个目录的视图记忆（自己 → 上级 → 默认），条数上限', () => {
  const def = BR.newViewState('grid', 'name', false, 140);
  let saved = {};
  saved = BR.rememberView(saved, '/网盘/a', BR.newViewState('list', 'time', true, 200), 3);
  assert.equal(BR.viewStateFor('/网盘/a', saved, def).view, 'list');
  assert.equal(BR.viewStateFor('/网盘/a/b/c', saved, def).sortKey, 'time', '没记过的子目录跟最近的上级');
  assert.equal(BR.viewStateFor('/网盘/b', saved, def).view, 'grid', '其他目录用默认');
  assert.equal(BR.viewStateFor('/网盘/a', saved, def).cardSize, 200);
  saved = BR.rememberView(saved, '/1', def, 3);
  saved = BR.rememberView(saved, '/2', def, 3);
  saved = BR.rememberView(saved, '/3', def, 3);
  assert.deepEqual(Object.keys(saved), ['/1', '/2', '/3'], '超出上限去掉最早的');
});

test('Browse：路径、标签标题、缩写、品牌色、账号型存储', () => {
  assert.equal(BR.topOf('/网盘/a/b'), '网盘');
  assert.equal(BR.topOf('/'), '');
  assert.equal(BR.depthOf('/网盘/a'), 2);
  assert.equal(BR.tabTitle('/', '存储'), '存储');
  assert.equal(BR.tabTitle('/网盘', '存储'), '网盘');
  assert.equal(BR.tabTitle('/网盘/项目/设计', '存储'), '网盘 · 设计');
  assert.equal(BR.abbreviation('百度网盘'), '百');
  assert.equal(BR.abbreviation('my backup'), 'MB');
  assert.equal(BR.abbreviation('nas'), 'Na');
  assert.equal(BR.brandColor('baidu', 'x'), '#2F6BE0');
  assert.match(BR.brandColor('unknown', 'x'), /^#[0-9A-F]{6}$/);
  assert.equal(BR.isAccountDriver('cos_account'), true);
  assert.equal(BR.isAccountDriver('cos'), false);
  assert.equal(BR.fileKind({ name: 'a.PDF', path: '/a.PDF', is_dir: false }), 'pdf');
  assert.equal(BR.fileKind({ name: 'a.xlsx', path: '/a.xlsx', is_dir: false }), 'sheet');
  assert.equal(BR.kindLabel({ name: 'a.docx', path: '/a.docx', is_dir: false }), 'DOCX');
  assert.equal(BR.kindLabel({ name: 'Makefile', path: '/Makefile', is_dir: false }), '');
});

test('Browse：剪贴板路径解析与保留两者的改名', () => {
  assert.deepEqual(BR.parsePathList('/a/b\n  /c/d/  \nhello\n//x\n/a/b'), ['/a/b', '/c/d']);
  assert.deepEqual(BR.parsePathList(''), []);
  assert.equal(BR.uniqueName('a.txt', ['b.txt']), 'a.txt');
  assert.equal(BR.uniqueName('a.txt', ['a.txt', 'a (2).txt']), 'a (3).txt');
  assert.equal(BR.uniqueName('dir', ['dir']), 'dir (2)');
});

test('Browse：标签页保存格式容错与拖动排序', () => {
  const ok = BR.parseTabs(JSON.stringify({ tabs: [{ paths: ['/a', '/b'], focus: 1 }, { paths: ['/c'], focus: 3 }], active: 1 }));
  assert.equal(ok.tabs.length, 2);
  assert.equal(ok.tabs[0].focus, 1);
  assert.equal(ok.tabs[1].focus, 0, '单窗格的焦点只能是 0');
  assert.equal(ok.active, 1);
  const bad = BR.parseTabs('{oops');
  assert.equal(bad.tabs.length, 1);
  assert.equal(bad.tabs[0].paths[0], '/');
  const trimmed = BR.parseTabs(JSON.stringify({ tabs: [{ paths: ['/a', '/b', '/c', 'x'] }], active: 9 }));
  assert.deepEqual(trimmed.tabs[0].paths, ['/a', '/b'], '最多两个窗格');
  assert.equal(trimmed.active, 0);
  assert.deepEqual(BR.moveIndex(3, 0, 0, 2), [1, 2, 0, 2]);
});

test('Theme：五种强调色与跟随系统在深浅色下都可读', () => {
  for (const dark of [false, true]) {
    for (const a of TH.ACCENTS) {
      const c = TH.buildColors(dark, a.key, '');
      assert.ok(TH.contrast(c.accentInk, c.accentSoft) >= 4.5, a.key + (dark ? ' 深色' : ' 浅色') + ' 选中文字对比度不足');
      assert.ok(TH.contrast(c.accent, c.surface) >= 2.4, a.key + (dark ? ' 深色' : ' 浅色') + ' 强调色与底色对比度不足');
      assert.ok(TH.contrast(c.onAccent, c.accent) >= 3, a.key + (dark ? ' 深色' : ' 浅色') + ' 按钮文字对比度不足');
    }
    for (const sys of ['#007DFF', '#F7CE00', '#111111']) {
      const c = TH.buildColors(dark, 'system', sys);
      assert.ok(TH.contrast(c.accentInk, c.accentSoft) >= 4.5, '系统强调色 ' + sys + (dark ? ' 深色' : ' 浅色'));
    }
  }
  const def = TH.buildColors(false, 'lemon', '');
  assert.equal(def.accent, '#2F9E57', '默认柠檬绿（design §1）');
  assert.equal(def.background, '#EEF1EE');
  assert.equal(TH.buildColors(true, 'lemon', '').surface, '#1C221E');
  assert.equal(TH.buildColors(false, 'system', '').accent, '#2F9E57', '读不到系统强调色时退回柠檬绿');
});

// ---- 打开分享链接（spec §8.4）----
test('提取码识别：地址参数优先，其次「提取码」后 4–8 位', () => {
  assert.equal(ST.extractSharePassword('链接: https://pan.baidu.com/s/1AbC?pwd=x7k2 提取码: zzzz'), 'x7k2');
  assert.equal(ST.extractSharePassword('通过网盘分享的文件：资料\n链接: https://pan.baidu.com/s/1AbCdEf 提取码: 9a8b'), '9a8b');
  assert.equal(ST.extractSharePassword('https://www.aliyundrive.com/s/abcdEFG 提取码：ab12'), 'ab12');
  assert.equal(ST.extractSharePassword('https://cloud.189.cn/t/AbCd（访问码：k3m9）'), 'k3m9');
  assert.equal(ST.extractSharePassword('https://pan.quark.cn/s/0123456789ab'), '');
  assert.equal(ST.extractSharePassword('密码 123'), '', '少于 4 位不算');
  assert.equal(ST.extractSharePassword('提取码: abcdefghij'), '', '超过 8 位不算');
});

test('粘贴时本地粗判是否有网址', () => {
  assert.ok(ST.mayContainLink('看这个 https://pan.baidu.com/s/1x'));
  assert.ok(ST.mayContainLink('pan.baidu.com/s/1x 提取码 abcd'));
  assert.ok(!ST.mayContainLink('/百度网盘/项目资料'));
  assert.ok(!ST.mayContainLink('普通文字'));
});

test('第一个可支持的链接', () => {
  assert.equal(ST.firstSupported([{ provider: 'thunder', supported: false, url: 'a' }, { provider: 'baidu', supported: true, url: 'b' }]), 1);
  assert.equal(ST.firstSupported([{ provider: 'thunder', supported: false, url: 'a' }]), -1);
});

function item(p, dir, size) {
  return { path: p, name: p.substring(p.lastIndexOf('/') + 1), is_dir: dir, size: dir ? -1 : size };
}

function sampleTree() {
  const tr = new ST.ShareTree('/');
  tr.setPage('/', [item('/资料', true), item('/a.pdf', false, 100), item('/b.zip', false, 300)], '', false);
  tr.setPage('/资料', [item('/资料/c.txt', false, 10), item('/资料/d.txt', false, 20), item('/资料/子目录', true)], '', false);
  return tr;
}

test('勾选：目录整体、子项继承、三态', () => {
  const tr = sampleTree();
  tr.toggle('/资料');
  assert.deepEqual(tr.selectedPaths(), ['/资料']);
  assert.equal(tr.check('/资料/c.txt'), ST.Check.ON);
  assert.equal(tr.check('/a.pdf'), ST.Check.OFF);
  tr.toggle('/资料/c.txt');
  assert.deepEqual(tr.selectedPaths(), ['/资料/d.txt', '/资料/子目录']);
  assert.equal(tr.check('/资料'), ST.Check.PARTIAL);
  tr.toggle('/资料/c.txt');
  assert.deepEqual(tr.selectedPaths(), ['/资料'], '子项全选后合并为整个目录');
});

test('勾选：全部子项勾上后合并到根即全选', () => {
  const tr = sampleTree();
  tr.toggle('/资料');
  tr.toggle('/a.pdf');
  assert.ok(!tr.allSelected);
  tr.toggle('/b.zip');
  assert.ok(tr.allSelected);
  assert.deepEqual(tr.selectedPaths(), ['/']);
  tr.toggle('/a.pdf');
  assert.deepEqual(tr.selectedPaths(), ['/b.zip', '/资料']);
});

test('勾选：上级没读完时不能单独取消子项', () => {
  const tr = new ST.ShareTree('/');
  tr.setPage('/', [item('/x', true), item('/y', false, 5)], '', false);
  tr.setPage('/x', [item('/x/1', false, 1), item('/x/2', false, 2)], 'cursor2', false);
  tr.toggle('/x');
  assert.ok(!tr.canToggle('/x/1'));
  assert.equal(tr.toggle('/x/1'), false);
  assert.deepEqual(tr.selectedPaths(), ['/x']);
  tr.setPage('/x', [item('/x/3', false, 3)], '', true);
  assert.ok(tr.canToggle('/x/1'));
  assert.ok(tr.toggle('/x/1'));
  assert.deepEqual(tr.selectedPaths(), ['/x/2', '/x/3']);
});

test('已选汇总：文件数、大小、目录没读完时不精确', () => {
  const tr = sampleTree();
  tr.toggle('/a.pdf');
  let s = tr.summary();
  assert.equal(s.items, 1);
  assert.equal(s.files, 1);
  assert.equal(s.bytes, 100);
  assert.ok(s.exact);
  tr.toggle('/资料');
  s = tr.summary();
  assert.equal(s.items, 2);
  assert.equal(s.bytes, 130);
  assert.ok(!s.exact, '子目录还没读');
  tr.totalFiles = 9;
  tr.totalSize = 5000;
  tr.selectAll();
  s = tr.summary();
  assert.ok(s.exact);
  assert.equal(s.files, 9);
  assert.equal(s.bytes, 5000);
  assert.equal(s.items, 3);
});

test('可见行：展开、加载更多、读取中、空目录', () => {
  const tr = sampleTree();
  let rows = tr.rows();
  assert.deepEqual(rows.map((r) => r.path), ['/资料', '/a.pdf', '/b.zip']);
  tr.node('/资料').expanded = true;
  tr.node('/资料').next = 'n2';
  rows = tr.rows();
  assert.deepEqual(rows.map((r) => r.kind + ':' + r.path + ':' + r.depth),
    ['item:/资料:0', 'item:/资料/c.txt:1', 'item:/资料/d.txt:1', 'item:/资料/子目录:1', 'more:/资料:1', 'item:/a.pdf:0', 'item:/b.zip:0']);
  tr.node('/资料/子目录').expanded = true;
  tr.node('/资料/子目录').loading = true;
  rows = tr.rows();
  assert.ok(rows.some((r) => r.kind === 'loading' && r.path === '/资料/子目录' && r.depth === 2));
  tr.setPage('/资料/子目录', [], '', false);
  rows = tr.rows();
  assert.ok(rows.some((r) => r.kind === 'empty' && r.path === '/资料/子目录'));
  const keys = rows.map((r) => r.key);
  assert.equal(new Set(keys).size, keys.length, '行的键不重复');
});

test('转存请求体：全选用 all，提取码与中转存储为空不发', () => {
  const a = new ST.SaveBody('t', '', 0, true, ['/'], '/百度网盘/转存', 'rename', '');
  assert.equal(a.all, true);
  assert.equal(a.paths, undefined);
  assert.equal(a.password, undefined);
  assert.equal(a.conflict, undefined);
  assert.equal(a.via_storage, undefined);
  const b = new ST.SaveBody('t', 'ab12', 1, false, ['/a.pdf'], '/NAS/x', 'skip', '百度网盘');
  assert.deepEqual(b.paths, ['/a.pdf']);
  assert.equal(b.password, 'ab12');
  assert.equal(b.conflict, 'skip');
  assert.equal(b.via_storage, '百度网盘');
  const i = new ST.InspectBody('t', '', -1, '/', '', 'anonymous');
  assert.equal(i.path, undefined);
  assert.equal(i.index, undefined);
  assert.equal(i.via_storage, undefined);
  assert.equal(i.depth, 1);
});

// ---- 删除确认（spec §8.3）：按钮与「i」的显示判断 ----
function delInfo(mode, days, canPurge, items) {
  return { mode, days, can_purge: canPurge, items };
}

test('删除确认：delete-info 失败时两个按钮都有、不显示 i、不写天数', () => {
  const p = DC.deletePlan(null);
  assert.equal(p.showTrash, true);
  assert.equal(p.showPurge, true);
  assert.equal(p.showTip, false);
  assert.equal(p.trashOff, false);
  assert.equal(p.days, 0);
  I18N.i18nState.lang = 'zh';
  assert.equal(DC.trashNote(p), '可在回收站恢复。');
});

test('删除确认：native 两个按钮，不显示 i', () => {
  const p = DC.deletePlan(delInfo('native', 30, true, [{ path: '/百度网盘/a.txt', mode: 'native', days: 30, can_purge: true }]));
  assert.equal(p.showTrash, true);
  assert.equal(p.showPurge, true);
  assert.equal(p.showTip, false);
  assert.equal(p.days, 30);
  I18N.i18nState.lang = 'zh';
  assert.equal(DC.trashNote(p), '可在回收站恢复，保留 30 天。');
  assert.equal(DC.purgeNote(p), '彻底删除后无法恢复。');
});

test('删除确认：emulated 显示 i，说明里带保留天数、不列存储名', () => {
  const p = DC.deletePlan(delInfo('emulated', 14, true, [{ path: '/COS/x/a.bin', mode: 'emulated', days: 14, can_purge: true }]));
  assert.equal(p.showTrash, true);
  assert.equal(p.showPurge, true);
  assert.equal(p.showTip, true);
  assert.equal(p.tipDays, 14);
  assert.deepEqual(p.tipStorages, []);
  I18N.i18nState.lang = 'zh';
  const tip = DC.emulatedTip(p);
  assert.ok(tip.startsWith('这个存储没有可用的自带回收站'));
  assert.ok(tip.includes('.lemuni-trash') && tip.includes('保留 14 天'));
  I18N.i18nState.lang = 'en';
  assert.ok(DC.emulatedTip(p).includes('after 14 days'));
  I18N.i18nState.lang = 'zh';
});

test('删除确认：off 只有彻底删除，没有 purge 权限时什么都不能删', () => {
  const p = DC.deletePlan(delInfo('off', 0, true, [{ path: '/NAS/a', mode: 'off', days: 0, can_purge: true }]));
  assert.equal(p.showTrash, false);
  assert.equal(p.showPurge, true);
  assert.equal(p.trashOff, true);
  assert.equal(p.showTip, false);
  I18N.i18nState.lang = 'zh';
  assert.equal(DC.purgeNote(p), '回收站已关闭，删除后无法恢复。');
  const q = DC.deletePlan(delInfo('off', 0, false, [{ path: '/NAS/a', mode: 'off', days: 0, can_purge: false }]));
  assert.equal(q.showTrash, false);
  assert.equal(q.showPurge, false);
  assert.ok(DC.purgeNote(q).includes('没有彻底删除的权限'));
});

test('删除确认：can_purge 为 false 时不显示彻底删除', () => {
  const p = DC.deletePlan(delInfo('native', 30, false, [{ path: '/百度网盘/a', mode: 'native', days: 30, can_purge: false }]));
  assert.equal(p.showTrash, true);
  assert.equal(p.showPurge, false);
});

test('删除确认：mixed 有 emulated 时显示 i 并列出存储名（去重、最多 3 个、超出加「等」）', () => {
  const items = [
    { path: '/百度网盘/a', mode: 'native', days: 30, can_purge: true },
    { path: '/COS/a', mode: 'emulated', days: 30, can_purge: true },
    { path: '/COS/b', mode: 'emulated', days: 30, can_purge: true },
    { path: '/OSS/a', mode: 'emulated', days: 7, can_purge: true },
  ];
  const p = DC.deletePlan(delInfo('mixed', 7, true, items));
  assert.equal(p.showTrash, true);
  assert.equal(p.showTip, true);
  assert.equal(p.tipDays, 7);
  assert.deepEqual(p.tipStorages, ['COS', 'OSS']);
  I18N.i18nState.lang = 'zh';
  assert.ok(DC.emulatedTip(p).startsWith('COS、OSS 没有可用的自带回收站'));
  const many = DC.deletePlan(delInfo('mixed', 30, true, ['A', 'B', 'C', 'D'].map((n) => (
    { path: '/' + n + '/x', mode: 'emulated', days: 30, can_purge: true })).concat([
    { path: '/百度网盘/a', mode: 'native', days: 30, can_purge: true }])));
  assert.deepEqual(many.tipStorages, ['A', 'B', 'C']);
  assert.equal(many.tipStorageCount, 4);
  assert.ok(DC.emulatedTip(many).startsWith('A、B、C 等存储 没有可用的自带回收站'));
  I18N.i18nState.lang = 'en';
  assert.ok(DC.emulatedTip(many).startsWith('No usable trash of their own: A, B, C and others.'));
  I18N.i18nState.lang = 'zh';
});

test('删除确认：mixed 只有 native 与 off 时不显示 i', () => {
  const p = DC.deletePlan(delInfo('mixed', 30, true, [
    { path: '/百度网盘/a', mode: 'native', days: 30, can_purge: true },
    { path: '/NAS/a', mode: 'off', days: 0, can_purge: true },
  ]));
  assert.equal(p.showTrash, true);
  assert.equal(p.showTip, false);
});

test('删除确认：标题', () => {
  I18N.i18nState.lang = 'zh';
  assert.equal(DC.deleteTitle(['报告.pdf']), '删除“报告.pdf”？');
  assert.equal(DC.deleteTitle(['a', 'b', 'c']), '删除 3 项？');
  I18N.i18nState.lang = 'en';
  assert.equal(DC.deleteTitle(['a.pdf']), 'Delete "a.pdf"?');
  assert.equal(DC.deleteTitle(['a', 'b']), 'Delete 2 items?');
  I18N.i18nState.lang = 'zh';
});

// ---- 在线播放（spec §15.6）----
const playInfo = (name, extra) => Object.assign({
  name, mime: '', original: { url: 'http://127.0.0.1:53211/play/tok/' + name, path: '/play/tok/' + name },
  streams: [
    { id: '1080', label: '1080P', url: 'http://127.0.0.1:53211/play/t1/index.m3u8', path: '/play/t1/index.m3u8' },
    { id: '480', label: '480P', url: 'http://127.0.0.1:53211/play/t2/index.m3u8', path: '/play/t2/index.m3u8' },
  ],
  default: '480', transcoding: false,
}, extra || {});

test('在线播放：本端能直接播的格式默认用原画', () => {
  const info = playInfo('a.mp4');
  const list = PL.qualities(info, '', '原画');
  assert.deepEqual(list.map((q) => q.id), [PL.ORIGINAL_ID, '1080', '480']);
  assert.equal(list[0].label, '原画');
  assert.equal(PL.defaultQuality(info, list), PL.ORIGINAL_ID);
  assert.ok(PL.playableNatively('song.FLAC'));
  assert.ok(PL.playableNatively('noext', 'video/mp4'));
  assert.ok(!PL.playableNatively('noext', 'video/x-msvideo'));
});

test('在线播放：不能直接播的格式用网盘默认档，没有 default 用第一档', () => {
  const info = playInfo('a.rmvb');
  const list = PL.qualities(info, '', '原画');
  assert.equal(PL.defaultQuality(info, list), '480');
  const noDefault = playInfo('a.avi', { default: undefined });
  assert.equal(PL.defaultQuality(noDefault, PL.qualities(noDefault, '', '原画')), '1080');
});

test('在线播放：两者都没有时返回空', () => {
  const info = playInfo('a.wmv', { streams: [] });
  const list = PL.qualities(info, '', '原画');
  assert.equal(list.length, 1);
  assert.equal(PL.defaultQuality(info, list), '');
});

test('在线播放：管理远程服务器时用 path 拼服务器地址；没有播放端口时 url 为空', () => {
  const info = playInfo('a.mkv');
  const list = PL.qualities(info, 'https://drive.example.com/', 'Original');
  assert.equal(list[0].url, 'https://drive.example.com/play/tok/a.mkv');
  assert.equal(list[1].url, 'https://drive.example.com/play/t1/index.m3u8');
  const noPort = playInfo('a.mp4', { original: { path: '/play/tok/a.mp4' }, streams: [] });
  assert.equal(PL.qualities(noPort, '', '原画').length, 0);
});

test('在线播放：时间与倍速文字', () => {
  assert.equal(PL.formatClock(0), '0:00');
  assert.equal(PL.formatClock(65500), '1:05');
  assert.equal(PL.formatClock(3725000), '1:02:05');
  assert.equal(PL.speedLabel(1), '1.0x');
  assert.equal(PL.speedLabel(0.75), '0.75x');
  assert.deepEqual(PL.SPEEDS, [0.5, 0.75, 1, 1.25, 1.5, 1.75, 2]);
});

// ---- 访问链接与我的分享（spec §8.5） ----

const drv = (id, links) => (links === undefined ? { id, name: id } : { id, name: id, links });

test('访问链接：菜单入口按驱动的 links 决定，旧服务器保持「分享…」总显示', () => {
  const ds = [drv('cos', ['public_link']), drv('baidu', ['share']), drv('webdav')];
  assert.deepEqual({ ...PLK.linkMenu(ds, 'cos', true) }, { share: false, publicLink: true });
  assert.deepEqual({ ...PLK.linkMenu(ds, 'cos', false) }, { share: false, publicLink: false });
  assert.deepEqual({ ...PLK.linkMenu(ds, 'baidu', true) }, { share: true, publicLink: false });
  assert.deepEqual({ ...PLK.linkMenu(ds, 'webdav', true) }, { share: false, publicLink: false });
  assert.deepEqual({ ...PLK.linkMenu(ds, '', true) }, { share: false, publicLink: false });
  const old = [drv('cos'), drv('baidu')];
  assert.deepEqual({ ...PLK.linkMenu(old, 'cos', true) }, { share: true, publicLink: false });
  assert.deepEqual({ ...PLK.linkMenu([], 'cos', true) }, { share: true, publicLink: false });
});

test('访问链接：存储根路径（本机 / 远程服务器）与驱动', () => {
  assert.equal(PLK.storageRootOf('/桶/a/b.txt', ['公司']), '/桶');
  assert.equal(PLK.storageRootOf('/公司/腾讯云/a.txt', ['公司']), '/公司/腾讯云');
  assert.equal(PLK.storageRootOf('/公司', ['公司']), '');
  assert.equal(PLK.storageRootOf('/', []), '');
  const sts = [{ id: 1, name: '桶', driver: 'cos' }, { id: 2, name: '腾讯云', driver: 'lemuni', remote_id: 3 }];
  assert.equal(PLK.localDriverOf('/桶', sts), 'cos');
  assert.equal(PLK.localDriverOf('/腾讯云', sts), '');
  const ds = [drv('cos', ['public_link']), drv('baidu', ['share'])];
  assert.equal(PLK.hasShareStorages(ds, sts), false);
  assert.equal(PLK.hasShareStorages(ds, sts.concat([{ id: 4, name: '百度', driver: 'baidu' }])), true);
  assert.equal(PLK.hasShareStorages(ds, [{ id: 4, name: '百度', driver: 'baidu', disabled: true }]), false);
  assert.equal(PLK.hasShareStorages([drv('baidu')], [{ id: 4, name: '百度', driver: 'baidu' }]), false);
});

test('访问链接：有效期档位按上限过滤、默认 1 小时、文字', () => {
  I18N.i18nState.apply('zh');
  assert.equal(PLK.expiryPresets(0).length, 9);
  assert.deepEqual(PLK.expiryPresets(7 * 86400), [600, 1800, 3600, 7200, 43200, 86400, 604800]);
  assert.equal(PLK.durationLabel(600), '10 分钟');
  assert.equal(PLK.durationLabel(3600), '1 小时');
  assert.equal(PLK.durationLabel(604800), '7 天');
  assert.equal(PLK.durationLabel(365 * 86400), '1 年');
  I18N.i18nState.apply('en');
  assert.equal(PLK.durationLabel(3600), '1 hour');
  assert.equal(PLK.durationLabel(7200), '2 hours');
  I18N.i18nState.apply('zh');
  const c = PLK.decodeExpiry('', 0);
  assert.equal(c.preset, '3600');
});

test('访问链接：自定义有效期校验与上次选择的保存格式', () => {
  I18N.i18nState.apply('zh');
  const c = new PLK.ExpiryChoice();
  c.preset = 'custom';
  c.amount = '40';
  c.unit = 'm';
  assert.equal(PLK.expirySeconds(c), 2400);
  assert.equal(PLK.expiryError(c, 0), '');
  c.amount = '8';
  c.unit = 'd';
  assert.equal(PLK.expiryError(c, 7 * 86400), '最长 7 天');
  c.amount = '0';
  assert.equal(PLK.expiryError(c, 0), '请输入有效期（正整数）');
  c.amount = '1.5';
  assert.equal(PLK.expirySeconds(c), 0);
  c.amount = '90';
  c.unit = 'm';
  assert.equal(PLK.encodeExpiry(c), 'c:90:m');
  const back = PLK.decodeExpiry('c:90:m', 0);
  assert.equal(back.preset, 'custom');
  assert.equal(back.amount, '90');
  assert.equal(back.unit, 'm');
  // 上次选了 30 天，这个存储最长 7 天：回到默认
  assert.equal(PLK.decodeExpiry('2592000', 7 * 86400).preset, '3600');
  assert.equal(PLK.decodeExpiry('2592000', 0).preset, '2592000');
  assert.equal(PLK.decodeExpiry('坏数据', 0).preset, '3600');
  assert.equal(PLK.decodeExpiry('c:x:m', 0).preset, '3600');
});

test('访问链接：默认域名与链接类型、不可签名域名、私有读警告', () => {
  I18N.i18nState.apply('zh');
  const info = {
    public: true,
    domains: [{ host: 'a.cos.ap-guangzhou.myqcloud.com', kind: 'default', signable: true, default: true },
      { host: 'cdn.example.com', kind: 'cdn', signable: false }],
  };
  assert.equal(PLK.defaultDomain(info), 'a.cos.ap-guangzhou.myqcloud.com');
  assert.equal(PLK.defaultSigned(info, 'a.cos.ap-guangzhou.myqcloud.com'), false);
  assert.equal(PLK.defaultSigned({ ...info, public: false }, 'a.cos.ap-guangzhou.myqcloud.com'), true);
  assert.equal(PLK.defaultSigned({ ...info, public: null }, 'a.cos.ap-guangzhou.myqcloud.com'), true);
  assert.equal(PLK.defaultSigned({ ...info, public: false }, 'cdn.example.com'), false);
  assert.equal(PLK.domainSignable(info, 'cdn.example.com'), false);
  assert.equal(PLK.domainLabel(info.domains[1]), 'CDN 加速域名 · cdn.example.com');
  assert.equal(PLK.defaultDomain({ domains: [{ host: 'x' }, { host: 'y' }] }), 'x');
  assert.equal(PLK.accessState(true), 'public');
  assert.equal(PLK.accessState(false), 'private');
  assert.equal(PLK.accessState(null), 'unknown');
  assert.equal(PLK.unsignedPrivate(false, false), true);
  assert.equal(PLK.unsignedPrivate(false, null), false);
  assert.equal(PLK.unsignedPrivate(true, false), false);
});

test('访问链接：导出文件名取 Content-Disposition，不安全字符替换', () => {
  assert.equal(PLK.dispositionName("attachment; filename=\"a-links.txt\"; filename*=UTF-8''%E7%85%A7%E7%89%87-links.csv", 'x'), '照片-links.csv');
  assert.equal(PLK.dispositionName('attachment; filename="a-links.txt"', 'x'), 'a-links.txt');
  assert.equal(PLK.dispositionName('attachment; filename="../b.txt"', 'x'), '.._b.txt');
  assert.equal(PLK.dispositionName('', 'x.txt'), 'x.txt');
  assert.equal(PLK.exportFileName('/桶/照片', 'csv'), '照片-links.csv');
  assert.equal(PLK.exportFileName('/', 'txt'), 'links-links.txt');
});

test('我的分享：名称、复制文案、永久有效', () => {
  I18N.i18nState.apply('zh');
  assert.equal(PLK.shareTitle({ paths: ['/百度/a/报告.pdf'] }), '报告.pdf');
  assert.equal(PLK.shareTitle({ paths: ['/百度/a/报告.pdf', '/百度/a/b'] }), '报告.pdf 等 2 项');
  assert.equal(PLK.shareCopyText({ url: 'https://pan.baidu.com/s/1x', password: 'ab12' }), '链接：https://pan.baidu.com/s/1x 提取码：ab12');
  assert.equal(PLK.shareCopyText({ url: 'https://pan.baidu.com/s/1x' }), 'https://pan.baidu.com/s/1x');
  assert.equal(PLK.shareForever(undefined), true);
  assert.equal(PLK.shareForever('0001-01-01T00:00:00Z'), true);
  assert.equal(PLK.shareForever('2026-12-21T08:00:00Z'), false);
});

if (failed.length > 0) {
  console.error(failed.join('\n'));
  console.error('失败 ' + failed.length + ' 个，通过 ' + passed + ' 个');
  process.exit(1);
}
console.log('纯逻辑测试通过：' + passed + ' 个');
