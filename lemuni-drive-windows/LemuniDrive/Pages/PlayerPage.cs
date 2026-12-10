namespace LemuniDrive;

/// <summary>
/// 播放窗口里 WebView2 加载的页面：一个 video 元素加自绘控制条（图标是内联 SVG）。
/// 与窗口的消息（chrome.webview.postMessage / PostWebMessageAsJson，JSON 对象，字段 t 为类型）：
///   页面 → 窗口：ready {hls}（能否播 HLS：WebView2 原生，或内置 hls.js 经 MediaSource）、meta {w, h}、mode {v}（请求切换 normal / full / pip）、drag（画中画小窗按下鼠标，开始拖动窗口）、download
///   窗口 → 页面：start {id, msg}（开始播放哪一个源；id 为 null 时显示 msg）、mode {v}（窗口已切换到的模式）
/// 配置（文件名、播放源、文案、强调色）在生成页面时替换 __CONFIG__ 写入。
/// </summary>
internal static class PlayerPage
{
    public static string Build(string configJson) => Html.Replace("__CONFIG__", configJson.Replace("</", "<\\/"));

    private const string Html = """
<!doctype html>
<html><head><meta charset="utf-8">
<style>
:root{--accent:#0a84ff}
*{box-sizing:border-box;margin:0;padding:0}
html,body{width:100%;height:100%;background:#000;overflow:hidden;color:#fff;user-select:none;
  font:13px "Segoe UI Variable Text","Segoe UI","Microsoft YaHei UI","Microsoft YaHei",sans-serif}
video{position:absolute;inset:0;width:100%;height:100%;object-fit:contain;background:#000;outline:none}
#audio{position:absolute;inset:0;display:none;flex-direction:column;align-items:center;justify-content:center;gap:16px;padding:0 24px 72px;background:#141416}
#audio svg{width:64px;height:64px;fill:var(--accent)}
#audio .n{max-width:100%;font-size:15px;opacity:.9;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.audio #audio{display:flex}
#ui{position:absolute;left:0;right:0;bottom:0;padding:32px 12px 8px;background:linear-gradient(rgba(0,0,0,0),rgba(0,0,0,.75));transition:opacity .2s}
.idle #ui{opacity:0}
.idle,.idle video{cursor:none}
#bar{position:relative;height:18px;cursor:pointer;display:flex;align-items:center;margin:0 4px}
#bar .track{position:absolute;left:0;right:0;height:4px;border-radius:2px;background:rgba(255,255,255,.22);overflow:hidden;transition:height .12s}
#bar:hover .track,#bar.drag .track{height:6px}
#buf{position:absolute;left:0;top:0;bottom:0;background:rgba(255,255,255,.3)}
#fill{position:absolute;left:0;top:0;bottom:0;background:var(--accent)}
#knob{position:absolute;width:13px;height:13px;border-radius:50%;background:#fff;margin-left:-6.5px;transform:scale(0);transition:transform .12s}
#bar:hover #knob,#bar.drag #knob{transform:scale(1)}
#tip{position:absolute;bottom:20px;padding:2px 7px;border-radius:4px;background:rgba(20,20,22,.92);font-size:12px;display:none;transform:translateX(-50%);font-variant-numeric:tabular-nums;pointer-events:none}
#row{display:flex;align-items:center;gap:2px;margin-top:2px;position:relative}
button{background:none;border:0;color:#fff;height:32px;min-width:32px;border-radius:6px;display:inline-flex;align-items:center;justify-content:center;cursor:pointer;font:inherit;padding:0 6px;outline:none}
button:hover{background:rgba(255,255,255,.14)}
button svg{width:20px;height:20px;fill:currentColor}
#time{font-variant-numeric:tabular-nums;opacity:.9;margin:0 8px;white-space:nowrap;font-size:12.5px}
.grow{flex:1}
.txt{font-size:12.5px;font-weight:600;padding:0 9px}
#vol{-webkit-appearance:none;appearance:none;width:80px;height:4px;border-radius:2px;margin:0 8px 0 2px;cursor:pointer;
  background:linear-gradient(to right,#fff var(--v,100%),rgba(255,255,255,.25) var(--v,100%))}
#vol::-webkit-slider-thumb{-webkit-appearance:none;width:12px;height:12px;border-radius:50%;background:#fff}
.menu{position:absolute;bottom:40px;min-width:128px;background:rgba(30,30,32,.97);border:1px solid rgba(255,255,255,.12);border-radius:8px;padding:4px;display:none;box-shadow:0 8px 28px rgba(0,0,0,.55);z-index:5}
.menu.open{display:block}
.menu div{padding:7px 14px 7px 32px;border-radius:5px;cursor:pointer;position:relative;white-space:nowrap}
.menu div:hover{background:rgba(255,255,255,.12)}
.menu div.on::before{content:"";position:absolute;left:12px;top:50%;width:9px;height:5px;border-left:2px solid var(--accent);border-bottom:2px solid var(--accent);transform:translateY(-75%) rotate(-45deg)}
#msg{position:absolute;inset:0;display:none;flex-direction:column;align-items:center;justify-content:center;gap:12px;padding:24px 24px 80px;text-align:center;background:rgba(0,0,0,.66)}
#msg.show{display:flex}
#msg svg{width:34px;height:34px;fill:rgba(255,255,255,.7)}
#msg .t{font-size:15px;font-weight:600}
#msg .d{font-size:12.5px;opacity:.72;max-width:520px;word-break:break-word;white-space:pre-line}
#msg .b{display:flex;gap:8px;flex-wrap:wrap;justify-content:center;margin-top:4px}
#msg .b button{border:1px solid rgba(255,255,255,.3);padding:0 16px;height:30px}
#msg .b button.p{background:var(--accent);border-color:var(--accent)}
#spin{position:absolute;left:50%;top:50%;width:38px;height:38px;margin:-19px 0 0 -19px;border:3px solid rgba(255,255,255,.18);border-top-color:#fff;border-radius:50%;animation:r .9s linear infinite;display:none;pointer-events:none}
@keyframes r{to{transform:rotate(360deg)}}
.pip .np{display:none!important}
.pip #ui{padding:20px 6px 4px}
.audio .vo{display:none!important}
.solo #qbtn{display:none}
</style></head>
<body>
<video id="v" preload="auto" playsinline></video>
<div id="audio"><svg viewBox="0 0 24 24"><path d="M12 3v10.55A4 4 0 1 0 14 17V7h4V3h-6z"/></svg><div class="n" id="aname"></div></div>
<div id="spin"></div>
<div id="msg"><svg viewBox="0 0 24 24"><path d="M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20zm1 15h-2v-2h2v2zm0-4h-2V7h2v6z"/></svg><div class="t" id="mt"></div><div class="d" id="md"></div><div class="b" id="mb"></div></div>
<div id="ui">
  <div id="bar"><div class="track"><div id="buf"></div><div id="fill"></div></div><div id="knob"></div><div id="tip"></div></div>
  <div id="row">
    <button id="pbtn"></button>
    <span id="time" class="np">0:00 / 0:00</span>
    <span class="grow"></span>
    <button id="sbtn" class="txt np"></button>
    <button id="qbtn" class="txt np"></button>
    <button id="mbtn" class="np"></button><input id="vol" class="np" type="range" min="0" max="1" step="0.01" value="1">
    <button id="pipbtn" class="vo"></button>
    <button id="fbtn" class="np vo"></button>
    <div class="menu" id="smenu"></div>
    <div class="menu" id="qmenu"></div>
  </div>
</div>
<script>
const C = __CONFIG__;
const S = C.s;
const I = {
  play:'<svg viewBox="0 0 24 24"><path d="M8 5.14v13.72a1 1 0 0 0 1.5.86l11-6.86a1 1 0 0 0 0-1.72l-11-6.86A1 1 0 0 0 8 5.14z"/></svg>',
  pause:'<svg viewBox="0 0 24 24"><path d="M7 5h3.5v14H7zM13.5 5H17v14h-3.5z"/></svg>',
  vol:'<svg viewBox="0 0 24 24"><path d="M3 9v6h4l5 5V4L7 9H3zm13.5 3A4.5 4.5 0 0 0 14 7.97v8.05A4.47 4.47 0 0 0 16.5 12zM14 3.23v2.06a7 7 0 0 1 0 13.42v2.06A9 9 0 0 0 14 3.23z"/></svg>',
  mute:'<svg viewBox="0 0 24 24"><path d="M3 9v6h4l5 5V4L7 9H3zm13.59 3L19 9.59 20.41 11 18 13.41 20.41 15.8 19 17.22l-2.41-2.41-2.42 2.41-1.41-1.41L15.17 13.4l-2.41-2.4 1.41-1.42z"/></svg>',
  full:'<svg viewBox="0 0 24 24"><path d="M7 14H5v5h5v-2H7v-3zm-2-4h2V7h3V5H5v5zm12 7h-3v2h5v-5h-2v3zM14 5v2h3v3h2V5h-5z"/></svg>',
  unfull:'<svg viewBox="0 0 24 24"><path d="M5 16h3v3h2v-5H5v2zm3-8H5v2h5V5H8v3zm6 11h2v-3h3v-2h-5v5zm2-11V5h-2v5h5V8h-3z"/></svg>',
  pip:'<svg viewBox="0 0 24 24"><path d="M19 11h-8v6h8v-6zm2-8H3a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h18a2 2 0 0 0 2-2V5a2 2 0 0 0-2-2zm0 16H3V5h18v14z"/></svg>',
  unpip:'<svg viewBox="0 0 24 24"><path d="M21 3H3a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h18a2 2 0 0 0 2-2V5a2 2 0 0 0-2-2zm0 16H3V5h18v14zM6 7h7v2H9.41l4.3 4.29-1.42 1.42L8 10.41V14H6V7z"/></svg>'
};
const $ = id => document.getElementById(id);
const v = $('v'), bar = $('bar'), tip = $('tip');
const post = m => window.chrome.webview.postMessage(m);
// HLS：运行库原生能播时直接设 src；否则用内置的 hls.js（经 MediaSource，页面同目录的 hls.light.min.js，只在需要时加载）
const native = !!(v.canPlayType('application/vnd.apple.mpegurl') || v.canPlayType('application/x-mpegurl'));
let hls = native, H = null;
let cur = null, mode = 'normal', rate = 1, seekTo = 0, autoPlay = true, dragging = false, idleTimer = 0, failed = false, recovered = false;
function loadHlsJs() {
  return new Promise(res => {
    if (!window.MediaSource) { res(false); return; }
    const sc = document.createElement('script');
    sc.src = 'hls.light.min.js';
    sc.onload = () => res(!!(window.Hls && window.Hls.isSupported()));
    sc.onerror = () => res(false);
    document.head.appendChild(sc);
  });
}
function dropHls() { if (H) { try { H.destroy(); } catch (e) {} H = null; } }

document.documentElement.style.setProperty('--accent', C.accent);
if (C.audio) document.body.classList.add('audio');
if (C.sources.length < 2) document.body.classList.add('solo');
$('aname').textContent = C.name;

function fmt(t) {
  if (!isFinite(t) || t < 0) t = 0;
  t = Math.floor(t);
  const h = Math.floor(t / 3600), m = Math.floor(t % 3600 / 60), s = t % 60;
  return (h ? h + ':' + String(m).padStart(2, '0') : m) + ':' + String(s).padStart(2, '0');
}
function labelOf(s) { return s.id === 'original' ? S.original : s.label; }
function setBtn(b, icon, tipText) { b.innerHTML = I[icon]; b.title = tipText; }
function spin(on) { $('spin').style.display = on ? 'block' : 'none'; }

function show(title, detail, withAlt) {
  spin(false);
  $('mt').textContent = title;
  $('md').textContent = detail || '';
  const mb = $('mb'); mb.innerHTML = '';
  if (withAlt) {
    const alt = cur && cur.id !== 'original'
      ? C.sources.find(s => s.id === 'original')
      : (hls ? C.sources.find(s => s.id === C.def) : null);
    if (alt && (!cur || alt.id !== cur.id)) {
      const b = document.createElement('button');
      b.className = 'p'; b.textContent = S.use.replace('{label}', labelOf(alt));
      b.onclick = () => load(alt.id, v.currentTime || seekTo, true);
      mb.appendChild(b);
    }
  }
  const d = document.createElement('button');
  d.textContent = S.download; d.onclick = () => post({t: 'download'});
  if (!mb.firstChild) d.className = 'p';
  mb.appendChild(d);
  $('msg').classList.add('show');
  wake();
}
function hideMsg() { $('msg').classList.remove('show'); }

function load(id, t, play) {
  const s = C.sources.find(x => x.id === id);
  if (!s) return;
  cur = s; failed = false; seekTo = t || 0; autoPlay = play;
  hideMsg(); spin(true);
  v.defaultPlaybackRate = rate;
  recovered = false;
  dropHls();
  if (s.id !== 'original' && !native && window.Hls) {
    H = new Hls({enableWorker: true});
    H.on(Hls.Events.ERROR, (ev, d) => {
      if (!d.fatal || H === null) return;
      // 媒体错误先自动恢复一次，再失败才提示
      if (d.type === Hls.ErrorTypes.MEDIA_ERROR && !recovered) { recovered = true; H.recoverMediaError(); return; }
      fail(d.type === Hls.ErrorTypes.NETWORK_ERROR);
    });
    H.attachMedia(v);
    H.loadSource(s.url);
  } else {
    v.src = s.url;
    v.load();
  }
  renderMenus();
}

async function fail(network) {
  if (failed || !cur) return;
  failed = true;
  const t = v.currentTime; if (t > 0) seekTo = t;
  v.pause();
  dropHls();
  // 再取一次地址，拿到内核 / 网盘返回的错误说明（需要会员、正在转码、地址失效等）
  let detail = network ? S.network : S.decode;
  try {
    const r = await fetch(cur.url, cur.id === 'original' ? {headers: {Range: 'bytes=0-0'}} : {});
    if (!r.ok) {
      let txt = (await r.text()).trim();
      try { const j = JSON.parse(txt); if (j && j.error && j.error.message) txt = j.error.message; } catch (e) {}
      if (txt) detail = txt.slice(0, 400);
    }
  } catch (e) { detail = S.network; }
  show(S.failed, detail, true);
}

v.addEventListener('loadedmetadata', () => {
  if (!C.audio && v.videoWidth === 0) { fail(false); return; }
  if (seekTo > 0 && isFinite(v.duration)) v.currentTime = Math.min(seekTo, Math.max(0, v.duration - 1));
  v.playbackRate = rate;
  if (!C.audio) post({t: 'meta', w: v.videoWidth, h: v.videoHeight});
  if (autoPlay) v.play().catch(() => {});
  tick();
});
v.addEventListener('error', () => {
  if (!v.error || !cur || H) return; // hls.js 自己处理（见 load）
  // 解码错误先在当前位置重新加载一次
  if (v.error.code === 3 && !recovered) {
    recovered = true;
    const t = v.currentTime, play = !v.paused || autoPlay;
    v.src = cur.url; seekTo = t; autoPlay = play; v.load();
    return;
  }
  fail(v.error.code === 2);
});
v.addEventListener('waiting', () => spin(true));
v.addEventListener('playing', () => { spin(false); wake(); });
v.addEventListener('canplay', () => spin(false));
v.addEventListener('play', () => { setBtn($('pbtn'), 'pause', S.pause); wake(); });
v.addEventListener('pause', () => { setBtn($('pbtn'), 'play', S.play); wake(); });
v.addEventListener('timeupdate', tick);
v.addEventListener('progress', tick);
v.addEventListener('durationchange', tick);
v.addEventListener('volumechange', renderVol);

function tick() {
  const d = v.duration;
  if (!dragging) $('fill').style.width = (isFinite(d) && d > 0 ? v.currentTime / d * 100 : 0) + '%';
  if (!dragging) $('knob').style.left = $('fill').style.width;
  let b = 0;
  for (let i = 0; i < v.buffered.length; i++) if (v.buffered.start(i) <= v.currentTime + 0.5) b = Math.max(b, v.buffered.end(i));
  $('buf').style.width = (isFinite(d) && d > 0 ? b / d * 100 : 0) + '%';
  $('time').textContent = fmt(v.currentTime) + ' / ' + fmt(d);
}
function toggle() {
  if (!cur || $('msg').classList.contains('show')) return;
  if (v.paused) v.play().catch(() => {}); else v.pause();
}

// 进度条：按下拖动，松开时跳转
function frac(e) { const r = bar.getBoundingClientRect(); return Math.min(1, Math.max(0, (e.clientX - r.left) / r.width)); }
function showTip(e) {
  if (!isFinite(v.duration)) { tip.style.display = 'none'; return; }
  const f = frac(e);
  tip.textContent = fmt(f * v.duration);
  tip.style.left = (f * 100) + '%';
  tip.style.display = 'block';
}
bar.addEventListener('pointerdown', e => {
  if (!isFinite(v.duration)) return;
  dragging = true; bar.classList.add('drag'); bar.setPointerCapture(e.pointerId);
  const f = frac(e); $('fill').style.width = $('knob').style.left = f * 100 + '%'; showTip(e);
});
bar.addEventListener('pointermove', e => {
  showTip(e);
  if (dragging) { const f = frac(e); $('fill').style.width = $('knob').style.left = f * 100 + '%'; }
});
bar.addEventListener('pointerup', e => {
  if (!dragging) return;
  dragging = false; bar.classList.remove('drag');
  if (isFinite(v.duration)) v.currentTime = frac(e) * v.duration;
  tick();
});
bar.addEventListener('pointerleave', () => { if (!dragging) tip.style.display = 'none'; });

// 音量
const vol = $('vol');
vol.addEventListener('input', () => { v.volume = Number(vol.value); v.muted = v.volume === 0; });
$('mbtn').onclick = () => { v.muted = !v.muted; if (!v.muted && v.volume === 0) v.volume = 0.5; };
function renderVol() {
  const lv = v.muted ? 0 : v.volume;
  vol.value = lv; vol.style.setProperty('--v', lv * 100 + '%');
  setBtn($('mbtn'), lv === 0 ? 'mute' : 'vol', lv === 0 ? S.unmute : S.mute);
}

// 倍速与清晰度菜单
const speeds = [0.5, 0.75, 1, 1.25, 1.5, 2];
function item(menu, text, on, act) {
  const d = document.createElement('div');
  d.textContent = text; if (on) d.className = 'on';
  d.onclick = e => { e.stopPropagation(); closeMenus(); act(); };
  menu.appendChild(d);
}
function renderMenus() {
  const sm = $('smenu'); sm.innerHTML = '';
  speeds.forEach(x => item(sm, x + 'x', x === rate, () => { rate = x; v.defaultPlaybackRate = x; v.playbackRate = x; renderMenus(); }));
  $('sbtn').textContent = rate === 1 ? S.speed : rate + 'x';
  $('sbtn').title = S.speed;
  const qm = $('qmenu'); qm.innerHTML = '';
  C.sources.forEach(s => item(qm, labelOf(s), cur && s.id === cur.id, () => {
    if (cur && s.id === cur.id && !failed) return;
    load(s.id, failed ? seekTo : v.currentTime, failed ? true : !v.paused);
  }));
  $('qbtn').textContent = cur ? labelOf(cur) : S.quality;
  $('qbtn').title = S.quality;
}
function closeMenus() { document.querySelectorAll('.menu').forEach(m => m.classList.remove('open')); }
function openMenu(id, btn) {
  const m = $(id), was = m.classList.contains('open');
  closeMenus();
  if (was) return;
  m.classList.add('open');
  const rr = $('row').getBoundingClientRect(), br = btn.getBoundingClientRect();
  m.style.left = Math.max(0, Math.min(br.left - rr.left, rr.width - m.offsetWidth)) + 'px';
}
$('sbtn').onclick = e => { e.stopPropagation(); openMenu('smenu', $('sbtn')); };
$('qbtn').onclick = e => { e.stopPropagation(); openMenu('qmenu', $('qbtn')); };
document.addEventListener('click', closeMenus);

// 播放、全屏、画中画（由窗口切换，切换后窗口发回 mode）
$('pbtn').onclick = toggle;
$('fbtn').onclick = () => post({t: 'mode', v: mode === 'full' ? 'normal' : 'full'});
$('pipbtn').onclick = () => post({t: 'mode', v: mode === 'pip' ? 'normal' : 'pip'});
function setMode(m) {
  mode = m;
  document.body.classList.toggle('pip', m === 'pip');
  setBtn($('fbtn'), m === 'full' ? 'unfull' : 'full', m === 'full' ? S.exitFull : S.full);
  setBtn($('pipbtn'), m === 'pip' ? 'unpip' : 'pip', m === 'pip' ? S.exitPip : S.pip);
  closeMenus(); wake();
}
v.addEventListener('click', toggle);
v.addEventListener('dblclick', () => { if (!C.audio && mode !== 'pip') post({t: 'mode', v: mode === 'full' ? 'normal' : 'full'}); });
v.addEventListener('mousedown', e => { if (mode === 'pip' && e.button === 0) post({t: 'drag'}); });
document.addEventListener('keydown', e => {
  if (e.key === ' ' && e.target !== vol) { e.preventDefault(); toggle(); }
  else if (e.key === 'Escape' && mode !== 'normal') post({t: 'mode', v: 'normal'});
});

// 播放中鼠标不动 2.5 秒后隐藏控制条（音频与暂停时一直显示）
function wake() {
  document.body.classList.remove('idle');
  clearTimeout(idleTimer);
  idleTimer = setTimeout(() => {
    if (!v.paused && !C.audio && !dragging && !document.querySelector('.menu.open') && !$('msg').classList.contains('show')) document.body.classList.add('idle');
  }, 2500);
}
document.addEventListener('mousemove', wake);

window.chrome.webview.addEventListener('message', e => {
  const m = e.data || {};
  if (m.t === 'start') {
    if (m.id) load(m.id, 0, true);
    else { spin(false); show(m.msg, m.detail || '', false); }
  } else if (m.t === 'mode') setMode(m.v);
});

setBtn($('pbtn'), 'play', S.play);
setMode('normal');
renderVol();
renderMenus();
spin(true);
(async () => {
  if (!native && C.sources.some(x => x.id !== 'original')) hls = await loadHlsJs();
  post({t: 'ready', hls: hls});
})();
</script>
</body></html>
""";
}
