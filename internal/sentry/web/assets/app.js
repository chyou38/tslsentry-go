const ALL_CAT = '__all__';   // 哨兵总览: 把三类事件合成一条时间线, 默认页
const DATA_CATS = ['SentryClips', 'SavedClips', 'RecentClips'];
let data = {}, cur = null, syncTimer = null, currentCat = ALL_CAT, lastSig = '', reasonFilter = 'all', dateFilter = 'all';
let eventsLoading = null, eventsCacheKey = 'tsf_events_v1';
let curClips = [], curClipIx = 0, TEL = null;
let autoNext = false, autoNexting = false;   // 行车记录固定按连续行程聚合, 不再按分钟散开
try { localStorage.removeItem('tsfTripView'); } catch (e) {}   // 清掉历史遗留的"按分钟查看"状态

/* ---------- 多语言 ----------
   字典以中文原文为 key; 静态文案由 applyLang() 遍历 DOM 替换, 动态文案在生成时用 t() 包一层。
   切回中文时从节点上保存的原文还原, 不会叠加翻译。 */
const I18N = window.__I18N || {};
const LANGS = window.__LANGS || [['zh', '中文']];
let LANG = (localStorage.getItem('tsf_lang') || '').trim();
if (!LANGS.some(l => l[0] === LANG)) {
  LANG = 'zh';
}
function t(s) {
  if (!s || LANG === 'zh') return s;
  const m = I18N[LANG] || {};
  return m[s] || (I18N.en || {})[s] || s;
}
function langName(code) {
  const l = LANGS.find(x => x[0] === code);
  return l ? l[1] : code;
}
const ZH_TXT = '__zh', ZH_TV = '__tv', ZH_ATTR = '__zha';
function applyLang() {
  document.documentElement.lang = (LANG === 'zh') ? 'zh-CN' : LANG;
  const w = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT, null);
  const nodes = [];
  while (w.nextNode()) nodes.push(w.currentNode);
  for (const n of nodes) {
    const p = n.parentNode;
    if (!p) continue;
    const tag = p.nodeName;
    if (tag === 'SCRIPT' || tag === 'STYLE') continue;
    if (p.id === 'bname' || p.id === 'brand-prevname') continue;   // 品牌名由 applyBrand 单独管, 不参与翻译
    const cur = n.nodeValue;
    if (n[ZH_TXT] !== undefined && cur !== n[ZH_TV] && cur !== n[ZH_TXT]) n[ZH_TXT] = cur;
    if (n[ZH_TXT] === undefined) n[ZH_TXT] = cur;
    const raw = n[ZH_TXT], key = (raw || '').trim();
    if (!key) continue;
    const val = t(key);
    n.nodeValue = (val === key) ? raw : raw.replace(key, val);
    n[ZH_TV] = n.nodeValue;
  }
  document.querySelectorAll('[placeholder],[title]').forEach(el => {
    ['placeholder', 'title'].forEach(a => {
      if (!el.hasAttribute(a)) return;
      el[ZH_ATTR] = el[ZH_ATTR] || {};
      if (el[ZH_ATTR][a] === undefined) el[ZH_ATTR][a] = el.getAttribute(a);
      const raw = el[ZH_ATTR][a], key = (raw || '').trim();
      if (!key) return;
      const val = t(key);
      el.setAttribute(a, val === key ? raw : raw.replace(key, val));
    });
  });
  renderLangGrid();
  applyBrand();
}
function renderLangGrid() {
  const s = document.getElementById('lang-sel');
  if (!s) return;
  s.innerHTML = LANGS.map(([c, n]) =>
    '<option value="' + c + '"' + (c === LANG ? ' selected' : '') + '>' +
    n + ' (' + c.toUpperCase() + ')</option>').join('');
  s.value = LANG;
}
function setLang(code) {
  if (!LANGS.some(l => l[0] === code)) return;
  LANG = code;
  localStorage.setItem('tsf_lang', code);
  applyLang();
  const th = localStorage.getItem('tsf_theme') || 'auto';
  const b = document.getElementById('theme');
  if (b) b.title = t('主题') + ': ' + t(th === 'auto' ? '自动' : th === 'light' ? '浅色' : '深色');
  if (typeof data !== 'undefined' && data && document.getElementById('tabs')) { try { load(); } catch (e) {} }
}

/* ---------- 主题: 自动(跟系统) / 浅色 / 深色, 手动循环切换并记住 ---------- */
const THEME_ICONS = { auto: 'i-theme', light: 'i-sun', dark: 'i-moon' };
const THEME_NEXT = { auto: 'light', light: 'dark', dark: 'auto' };
function applyTheme(mode) {
  let eff = mode;
  if (mode === 'auto') {
    eff = window.matchMedia && matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
  }
  document.documentElement.dataset.theme = eff;
  const b = document.getElementById('theme');
  if (b) { b.innerHTML = '<svg class="ic"><use href="#' + (THEME_ICONS[mode] || 'i-theme') + '"/></svg>';
    b.title = t('主题') + ': ' + t(mode === 'auto' ? '自动' : mode === 'light' ? '浅色' : '深色'); }
}
function cycleTheme() {
  const cur = localStorage.getItem('tsf_theme') || 'auto';
  const nxt = THEME_NEXT[cur] || 'auto';
  localStorage.setItem('tsf_theme', nxt);
  applyTheme(nxt);
}
applyTheme(localStorage.getItem('tsf_theme') || 'auto');
/* ---------- 可选界面风格: 默认 / Apple / Claude / 像素 ----------
   只切换 html[data-style], 配色与圆角交给 CSS; 选择存本地并同步到服务端,
   换手机/浏览器也能保持一致。和深/浅色主题互不影响 */
const STYLE_KEY = 'tsf_style';
const STYLE_LIST = ['default', 'apple', 'claude', 'pixel'];
function savedStyle() {
  /* 本机选过就优先; 没选过沿用服务端写在 <html> 上的风格, 避免先闪默认再切 */
  try { const s = localStorage.getItem(STYLE_KEY); if (s) return s; } catch (e) {}
  return document.documentElement.dataset.style || 'default';
}
function applyStyle(s) {
  if (STYLE_LIST.indexOf(s) < 0) s = 'default';
  if (s === 'default') delete document.documentElement.dataset.style;
  else document.documentElement.dataset.style = s;
  const box = document.getElementById('style-pick');
  if (box) box.querySelectorAll('button').forEach(b => b.classList.toggle('on', b.dataset.style === s));
}
function setStyle(s) {
  if (STYLE_LIST.indexOf(s) < 0) return;
  applyStyle(s);
  try { localStorage.setItem(STYLE_KEY, s); } catch (e) {}
  try {
    fetch('/api/ui/style', { method: 'POST', headers: {'Content-Type': 'application/json'},
      body: JSON.stringify({ style: s }) }).catch(() => {});
  } catch (e) {}
}
applyStyle(savedStyle());
/* 本地没选过时跟随服务端保存的风格 (在别的设备上设过) */
(function () {
  try { if (localStorage.getItem(STYLE_KEY)) return; } catch (e) { return; }
  fetch('/api/settings', { cache: 'no-store' }).then(r => r.json()).then(j => {
    if (j && j.ui_style) applyStyle(j.ui_style);
  }).catch(() => {});
})();
/* ---------- 打开视频偏好: 默认视角 + 自动播放 (个性化→界面与播放, 服务端存 settings.json) ---------- */
let OPEN_VIEW = 'all', OPEN_AUTOPLAY = true;
/* 老车模式: 只有前视/后视/左B柱/右B柱四路的老车型, 隐藏六路全景与前翼视角 */
let OLD_CAR = false;
const OLD_CAR_HIDE = ['all', 'left_pillar', 'right_pillar'];
function applyOldCar() {
  const bAll = document.getElementById('ovall');
  if (bAll) bAll.style.display = OLD_CAR ? 'none' : '';
  const sv = document.getElementById('open-view');
  if (sv) {
    Array.from(sv.options).forEach(o => { o.hidden = OLD_CAR && OLD_CAR_HIDE.indexOf(o.value) >= 0; });
    if (OLD_CAR && OLD_CAR_HIDE.indexOf(sv.value) >= 0) sv.value = 'quad';
  }
  const pm = document.getElementById('play-mode');
  if (pm) {
    const oA = pm.querySelector('option[value="auto"]'), oN = pm.querySelector('option[value="native"]');
    if (oA) oA.textContent = OLD_CAR ? '自动 (局域网四路原生 / 远程服务端合成)' : '自动 (局域网六路原生 / 远程服务端合成)';
    if (oN) oN.textContent = OLD_CAR ? '四路原生' : '六路原生';
  }
  if (OLD_CAR) {
    if (OLD_CAR_HIDE.indexOf(ovCamSel) >= 0) ovCamSel = 'quad';
    if (liveCam === '__all' || liveCam === 'left_pillar' || liveCam === 'right_pillar') liveCam = '__quad';
  }
}
function setOldCar(b) {
  OLD_CAR = !!b;
  try { fetch('/api/settings', { method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ old_car: OLD_CAR }) }).catch(() => {}); } catch (e) {}
  if (OLD_CAR && OLD_CAR_HIDE.indexOf(OPEN_VIEW) >= 0) { setOpenView('quad'); }
  applyOldCar();
  if (ovEv) { ovBuildGrid(ovEv, ovClipIx); ovRenderCams(ovEv); }
  if (liveEv) renderLive(liveEv);
  try { toast(OLD_CAR ? '老车模式已开启: 只显示四路' : '老车模式已关闭'); } catch (e) {}
}
function loadOpenPrefs() {
  fetch('/api/settings', { cache: 'no-store' }).then(r => r.json()).then(j => {
    if (j && j.open_view) OPEN_VIEW = j.open_view;
    if (j && typeof j.open_autoplay === 'boolean') OPEN_AUTOPLAY = j.open_autoplay;
    if (j && typeof j.old_car === 'boolean') OLD_CAR = j.old_car;
    const sv = document.getElementById('open-view'); if (sv) sv.value = OPEN_VIEW;
    const ca = document.getElementById('open-autoplay'); if (ca) ca.checked = OPEN_AUTOPLAY;
    const oc = document.getElementById('old-car'); if (oc) oc.checked = OLD_CAR;
    applyOldCar();
  }).catch(() => {});
}
function setOpenView(v) {
  OPEN_VIEW = v;
  try { fetch('/api/open/prefs', { method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ view: v }) }).catch(() => {}); } catch (e) {}
}
function setOpenAutoplay(b) {
  OPEN_AUTOPLAY = !!b;
  try { fetch('/api/open/prefs', { method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ autoplay: !!b }) }).catch(() => {}); } catch (e) {}
}
loadOpenPrefs();
/* ---------- 高德 Key: 设置页里填, 服务端存 settings.json, 用于坐标反查街道 ---------- */
function loadAmapKey() {
  fetch('/api/settings', {cache: 'no-store'}).then(r => r.json()).then(j => {
    const el = document.getElementById('amap-key');
    if (el && document.activeElement !== el) el.value = j.amap_key || '';
    const tag = document.getElementById('amap-key-tag');
    if (tag) tag.textContent = j.amap_key_custom ? '已配置' : '内置';
  }).catch(() => {});
}
function saveAmapKey() {
  const v = (document.getElementById('amap-key').value || '').trim();
  fetch('/api/amap/key', {method: 'POST', headers: {'Content-Type': 'application/json'},
    body: JSON.stringify({key: v})})
    .then(r => r.json()).then(d => {
      toast(d.ok ? '高德 Key 已保存' : ('保存失败: ' + (d.msg || '未知错误')));
      loadAmapKey();
    })
    .catch(e => toast('保存失败: ' + e));
}
function resetAmapKey() { document.getElementById('amap-key').value = ''; saveAmapKey(); }
loadAmapKey();
/* ---------- 存储卡展开/收起 ----------
   默认只显示「虚拟U盘」一行; 点卡片右下角小箭头才展开「缓存区 / 总占用」
   展开/收起状态记在 localStorage: 打开着刷新还是打开, 收起后刷新保持收起 */
const STOR_OPEN_KEY = 'tsf_stor_open';
function applyStorState(open) {
  const c = document.getElementById('storcard');
  if (!c) return;
  c.classList.add('open');   /* 移进设置后常驻展开, 不再折叠 (虚拟U盘/缓存/总占用/系统状态全显示) */
}
function toggleStor() {
  const c = document.getElementById('storcard');
  if (!c) return;
  const open = !c.classList.contains('open');
  try { localStorage.setItem(STOR_OPEN_KEY, open ? '1' : '0'); } catch (e) {}
  applyStorState(open);
}
/* 启动时套用上次状态, 不再每次刷新都自己弹开 */
applyStorState(localStorage.getItem(STOR_OPEN_KEY) === '1');
if (window.matchMedia) matchMedia('(prefers-color-scheme: dark)').addEventListener('change', () => {
  if ((localStorage.getItem('tsf_theme') || 'auto') === 'auto') applyTheme('auto');
});
/* ---------- 清晰度选择: 本地原片直解 / 远程低码率转码 ----------
   局域网首次打开默认原画, 浏览器直接解码, 不触发设备端转码;
   非局域网首次打开默认 360p, 由设备生成低码率缓存后传输。
   两种网络分别记住手动选择, VPN/域名访问不可靠时不强行改档, 仍可由用户切换。 */
const Q_LIST = [['orig', '原画'], ['1080p', '1080p'], ['720p', '720p'], ['480p', '480p'], ['360p', '360p']];
const _host = location.hostname;
/* 局域网直连(192.168/10.x/172.16-31/本机) 默认原画; Tailscale(100.64-127) 等远程一律默认 360p */
const isLanNet = _host === 'localhost' || /^127\./.test(_host) || /^192\.168\./.test(_host)
  || /^10\./.test(_host) || /^172\.(1[6-9]|2\d|3[01])\./.test(_host);
const Q_NET_MODE = isLanNet ? 'lan' : 'wan';
const Q_STORE_KEY = 'tsfq4-' + Q_NET_MODE;
/* 默认画质策略: auto=按网络(局域网原画/公网360p), 也可以固定某一档 */
const Q_MODE_KEY = 'tsfq_mode';
let qMode = localStorage.getItem(Q_MODE_KEY) || 'auto';
/* 播放模式: auto=局域网六路原生/远程服务端合成; native=始终六路; composite=始终合成。 */
const PLAY_MODE_KEY = 'tsf_play_mode';
let playMode = localStorage.getItem(PLAY_MODE_KEY) || 'auto';
if (['auto', 'native', 'composite'].indexOf(playMode) < 0) playMode = 'auto';
let compositeFallback = false;   // 本次播放合成失败, 退到六路原生
let compositeGen = 0;            // 合成首帧超时计时器的代号, 换片段/换模式即作废
function playModeLabel() {
  if (playMode === 'native') return '始终六路原生';
  if (playMode === 'composite') return '始终服务端合成';
  return '自动 · ' + (netKindSrv === 'lan' ? '局域网六路原生' : (netKindSrv ? '远程服务端合成' : '检测中…'));
}
const OV_MODE_KEY = 'tsf_ov_mode';
function ovLoadMode() {
  try {
    const m = String(localStorage.getItem(OV_MODE_KEY) || '');
    return (m === 'native' || m === 'comp') ? m : null;
  } catch (e) { return null; }
}
function ovSaveMode(m) {
  ovModeOv = (m === 'native' || m === 'comp') ? m : null;
  try {
    if (ovModeOv) localStorage.setItem(OV_MODE_KEY, ovModeOv);
    else localStorage.removeItem(OV_MODE_KEY);
  } catch (e) {}
}
let ovModeOv = ovLoadMode();   /* 用户手动切的模式: null=跟随自动, 'native'=强制原生, 'comp'=强制合成 */
function wantComposite(n) {
  if (n < 2 || compositeFallback) return false;
  if (ovModeOv === 'native') return false;
  if (ovModeOv === 'comp') return true;
  if (playMode === 'composite') return true;
  if (playMode === 'native') return false;
  return !(isLanNet || netKindSrv === 'lan');
}
function compositeQ(n) {
  /* 服务端合成画布固定 1440x620, 720p/1080p/原画不会多一个像素, 只保留 360p/480p */
  let q = effQ(n);
  return q === '480p' ? '480p' : '360p';
}
function compositeBase(vids) {
  return '/api/composite/stream?' + vids.map(v => 'p=' + encodeURIComponent(v.url)).join('&');
}
function compositeUrl(vids, n) {
  const q = compositeQ(n);
  return compositeBase(vids) + '&q=' + encodeURIComponent(q);
}
const Q_MODE_DEFAULT = {auto: (isLanNet ? 'orig' : '360p')};
let curQ = localStorage.getItem(Q_STORE_KEY) || (qMode === 'auto' ? Q_MODE_DEFAULT.auto : qMode);
/* 旧版本可能把已下线的 240p 存进浏览器, 这里兜底纠正回可用档位, 避免请求不存在的档 */
if (!Q_LIST.some(x => x[0] === curQ)) { curQ = isLanNet ? 'orig' : '360p'; localStorage.setItem(Q_STORE_KEY, curQ); }
/* 档位严格按用户选择走; 卡住只提示, 不自动降档 */
let multiMode = false;
/* 用户拍板: 不再硬限多路档位。有派生就用派生, 没有派生服务端回原画;
   六路原画能不能播由客户端解码能力和链路决定, 不再由前端一棍子压到 360p。 */
function effQ(n) {
  return curQ || (isLanNet ? 'orig' : '360p');
}
/* 当前访问走的是哪条链路: 本机 / 局域网 / 远程(Tailscale) / 远程 */
function netKind() {
  const h = location.hostname;
  if (h === 'localhost' || h === '127.0.0.1') return '本机';
  if (/^192\.168\./.test(h) || /^10\./.test(h) || /^172\.(1[6-9]|2\d|3[01])\./.test(h)) return '局域网';
  const m = h.match(/^100\.(\d+)\./);
  if (m) { const n = +m[1]; if (n >= 64 && n <= 127) return '远程 Tailscale'; }
  return '远程';
}
/* 调试开关: 每个视频格左上角叠加播放详细信息, 存在本机浏览器 */
const DBG_KEY = 'tsf_dbg_play';
let dbgPlay = localStorage.getItem(DBG_KEY) === '1';
function dbgLoad() {
  const cb = document.getElementById('dbg-play');
  if (cb) cb.checked = dbgPlay;
  const q = document.getElementById('dbg-q');
  if (q) q.textContent = qName(curQ);
  const qm = document.getElementById('qmode');
  if (qm) qm.value = qMode;
  const qs = document.getElementById('qmode-state');
  if (qs) qs.textContent = qModeLabel();
  const pm = document.getElementById('play-mode');
  if (pm) pm.value = playMode;
  const pms = document.getElementById('play-mode-state');
  if (pms) pms.textContent = playModeLabel();
  const k = document.getElementById('dbg-net-kind');
  if (k) {
    const kn = netKindSrv === 'lan' ? '局域网' : (netKindSrv === 'tailscale' ? '远程 Tailscale' : (netKindSrv ? '公网' : '检测中'));
    k.textContent = kn;
  }
  const n = document.getElementById('dbg-net');
  if (n) {
    const c = navigator.connection || {};
    n.textContent = '访问地址 ' + location.hostname + ' · 类型 ' + (c.effectiveType || '—')
      + ' · 实测下行 ' + (netSpeed ? netSpeed.toFixed(1) + 'Mbps' : '测速中…') + (c.rtt ? ' · RTT ' + c.rtt + 'ms' : '');
  }
}
/* 播放详细信息叠加层: 播放页 vcell 与总览 ovcell 共用; 开关在 设置→视频播放详细信息 */
function attachDbg(cell, vid) {
  if (!cell || !vid) return null;
  let dbg = cell.querySelector('.vdbg');
  if (!dbg) {
    dbg = document.createElement('div');
    dbg.className = 'vdbg';
    cell.appendChild(dbg);
  }
  dbg.style.display = dbgPlay ? '' : 'none';
  if (dbg._timer) return dbg;
  let fc = 0, fps = 0, lastF = performance.now();
  const onVFrame = () => {
    fc++; const n = performance.now();
    if (n - lastF >= 1000) { fps = Math.round(fc * 1000 / (n - lastF)); fc = 0; lastF = n; }
    if (vid.requestVideoFrameCallback && vid.isConnected) vid.requestVideoFrameCallback(onVFrame);
  };
  if (vid.requestVideoFrameCallback) vid.requestVideoFrameCallback(onVFrame);
  const tick = () => {
    if (!dbgPlay) return;
    if (!vid.isConnected) { if (dbg._timer) clearInterval(dbg._timer); dbg._timer = null; return; }
    let buf = 0;
    try { if (vid.buffered.length) buf = Math.max(0, vid.buffered.end(vid.buffered.length - 1) - vid.currentTime); } catch (e) {}
    let drop = '—';
    try { if (vid.getVideoPlaybackQuality) drop = vid.getVideoPlaybackQuality().droppedVideoFrames; } catch (e) {}
    const w = vid.videoWidth || 0, h = vid.videoHeight || 0;
    /* 总览格按 ovQ 显示所选档; 播放页按 effQ。实际档按服务端真实宽度判定:
       360p=640宽, 480p=854宽, 720p=1280宽, 1080p=1920宽; 合成画布固定 1440 宽 */
    const qsel = cell.classList.contains('ovcell') ? ovQ : effQ();
    let actual;
    if (vid._composite || cell._composite) actual = '合成';
    else if (!w) actual = '—';
    else if (Math.abs(w - 640) <= 12) actual = '360p';
    else if (Math.abs(w - 854) <= 14) actual = '480p';
    else if (Math.abs(w - 1280) <= 16) actual = '720p';
    else if (Math.abs(w - 1920) <= 18) actual = '1080p';
    else actual = '原画';
    const dur = isFinite(vid.duration) && vid.duration ? Math.round(vid.duration) : '—';
    const net = netSpeed ? ('实测' + netSpeed.toFixed(1) + 'Mbps') : '测速中…';
    dbg.textContent = '选' + qName(qsel) + ' · 实际' + actual + ' ' + (w ? w + '×' + h : '—') + ' · ' + fps + 'fps · 缓冲' + buf.toFixed(1) + 's';
    dbg.appendChild(document.createElement('br'));
    dbg.appendChild(document.createTextNode('丢帧' + drop + ' · ' + Math.round(vid.currentTime) + '/' + dur + 's · ' + netKind() + ' · ' + net));
  };
  dbg._timer = setInterval(tick, 1000);
  setTimeout(() => { if (dbgPlay) tick(); }, 600);
  vid.addEventListener('emptied', () => { if (dbg._timer) clearInterval(dbg._timer); dbg._timer = null; });
  return dbg;
}
function setDbgPlay(on) {
  dbgPlay = !!on;
  localStorage.setItem(DBG_KEY, on ? '1' : '0');
  document.querySelectorAll('.vcell,.ovcell').forEach(c => {
    const v = c.querySelector('video');
    if (v) attachDbg(c, v);
  });
  document.querySelectorAll('.vdbg').forEach(d => { d.style.display = on ? '' : 'none'; });
  if (on) measureSpeed();
  toast(on ? '已开启视频播放详细信息' : '已关闭视频播放详细信息');
}
/* 真实下行测速: 从盒子拉 512KB 实测, 不用浏览器那个不准的估算值 */
let netSpeed = 0, netSpeedBusy = false;
async function measureSpeed() {
  if (netSpeedBusy) return;
  netSpeedBusy = true;
  try {
    const t0 = performance.now();
    const r = await fetch('/api/speedtest?bytes=524288&t=' + Date.now(), {cache: 'no-store'});
    const b = await r.arrayBuffer();
    const dt = (performance.now() - t0) / 1000;
    if (dt > 0.01) netSpeed = (b.byteLength * 8 / 1e6) / dt;
  } catch (e) {}
  netSpeedBusy = false;
  dbgLoad();
}
setInterval(() => { if (dbgPlay) measureSpeed(); }, 60000);
/* 持续测速: 在 sec 秒内不停拉数据, 用总字节/总耗时算平均 Mbps */
async function measureSpeedTimed(sec, onTick) {
  const t0 = performance.now();
  let bytes = 0;
  while (performance.now() - t0 < sec * 1000) {
    try {
      const r = await fetch('/api/speedtest?bytes=524288&t=' + Date.now(), {cache: 'no-store'});
      const b = await r.arrayBuffer();
      bytes += b.byteLength;
    } catch (e) { break; }
    if (bytes > 300 * 1024 * 1024) break;
    if (onTick) onTick((performance.now() - t0) / 1000);
  }
  const dt = (performance.now() - t0) / 1000;
  return (dt > 0.05 && bytes) ? (bytes * 8 / 1e6) / dt : 0;
}
/* 上行测速: 在 sec 秒内不停往盒子发小块, 按总字节/总耗时算上行 Mbps */
async function measureUpTimed(sec, onTick) {
  const n = 262144;
  const buf = new Uint8Array(n);
  for (let i = 0; i < n; i += 8) buf[i] = (i * 2654435761) & 255;
  const t0 = performance.now();
  let bytes = 0;
  while (performance.now() - t0 < sec * 1000) {
    try {
      const r = await fetch('/api/uptest?t=' + Date.now(), {
        method: 'POST', cache: 'no-store',
        headers: {'Content-Type': 'application/octet-stream'}, body: buf
      });
      if (!r.ok) break;
      await r.text();
      bytes += n;
    } catch (e) { break; }
    if (onTick) onTick((performance.now() - t0) / 1000);
  }
  const dt = (performance.now() - t0) / 1000;
  return (dt > 0.05 && bytes) ? (bytes * 8 / 1e6) / dt : 0;
}
/* 一键测速: 下行 5 秒 + 上行 5 秒, 共 10 秒后出最终结果 */
async function speedTestBoth() {
  const btn = document.getElementById('speedbtn');
  const out = document.getElementById('speed-result');
  if (btn) { btn.disabled = true; btn.textContent = '测速中…'; }
  netSpeedBusy = true;   // 期间不让 60 秒定时器抢带宽
  const tick = (label) => (s) => {
    if (out) out.textContent = label + ' ' + s.toFixed(1) + 's / 5s';
  };
  if (out) out.textContent = '下行测速中 0.0s / 5s';
  let down = 0, up = 0;
  try { down = await measureSpeedTimed(5, tick('下行测速中')); } catch (e) {}
  if (down) netSpeed = down;
  if (out) out.textContent = '上行测速中 0.0s / 5s';
  try { up = await measureUpTimed(5, tick('上行测速中')); } catch (e) {}
  if (out) out.textContent = '下行 ' + (down ? down.toFixed(1) : '—') + ' Mbps · 上行 '
    + (up ? up.toFixed(1) : '—') + ' Mbps（各测 5 秒）';
  if (btn) { btn.disabled = false; btn.textContent = '测试上下行'; }
  netSpeedBusy = false;
  dbgLoad();
}
/* 已提前提交过后台转码的 (分类+画质+事件列表) 组合, 避免 10 秒轮询重复 POST */
let prekicked = new Set();
/* 苹果设备: 合成改走设备端 (Safari 的 MediaRecorder 只能出 webm, 微信不认) */
const IS_IOS = /iPad|iPhone|iPod/.test(navigator.userAgent) ||
               (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
if (!Q_LIST.some(x => x[0] === curQ)) curQ = (qMode === 'auto' ? (isLanNet ? 'orig' : '360p') : qMode);
if (!Q_LIST.some(x => x[0] === curQ)) curQ = 'orig';
/* 服务端按来源 IP 判断局域网/公网, 自动模式据此选默认档 */
let netKindSrv = '';
function applyNetDefault(kind) {
  netKindSrv = kind || '';
  if (qMode !== 'auto') return;
  const want = kind === 'lan' ? 'orig' : '360p';
  if (want !== curQ) {
    curQ = want;
    try { localStorage.setItem(Q_STORE_KEY, want); } catch (e) {}
    renderQSel();
    if (cur) renderClip();
  }
}
async function probeNetKind() {
  try {
    const j = await (await fetch('/api/net_kind', {cache: 'no-store'})).json();
    applyNetDefault(j.kind);
    dbgLoad();
  } catch (e) {}
}
/* 设置页里手动选择默认画质策略 */
function setQMode(mode) {
  qMode = mode;
  try { localStorage.setItem(Q_MODE_KEY, mode); } catch (e) {}
  if (mode === 'auto') probeNetKind();
  else if (Q_LIST.some(x => x[0] === mode)) setQuality(mode);
  toast('✅ 默认画质: ' + (mode === 'auto' ? '按网络自动选择' : qName(mode)));
  dbgLoad();
}
function setPlayMode(mode) {
  if (['auto', 'native', 'composite'].indexOf(mode) < 0) mode = 'auto';
  playMode = mode; compositeFallback = false;
  try { localStorage.setItem(PLAY_MODE_KEY, mode); } catch (e) {}
  /* 设置页选了模式, 总览胶囊也要跟着记住, 刷新后不能又跳回自动 */
  if (mode === 'native') ovSaveMode('native');
  else if (mode === 'composite') ovSaveMode('comp');
  else ovSaveMode(null);
  dbgLoad();
  toast('✅ 播放模式: ' + playModeLabel());
  if (cur) renderClip();
  /* 真正在用的总览播放器也要立刻换模式, 不能等下次点开事件 */
  if (ovEv && typeof ovBuildGrid === 'function') ovBuildGrid(ovEv, ovClipIx);
}
function qModeLabel() {
  if (qMode !== 'auto') return '固定 ' + qName(qMode);
  return '按网络自动 · ' + (netKindSrv === 'lan' ? '局域网 → 原画' : (netKindSrv ? '公网 → 360p' : '检测中…'));
}
function qName(q) { return q === 'orig' ? '原画' : q; }
function qUrl(u, n) {
  const q = effQ(n);
  if (q === 'orig') return u;
  let x = u + '?q=' + q;
  if (playbackSid) x += '&sid=' + encodeURIComponent(playbackSid);
  return x;
}
/* 播放器会话: 打开才完整转码, 退出/关页立即通知服务端停止。 */
let playbackSid = null, playbackTimer = null;
function playbackPaths() {
  return [...document.querySelectorAll('#vgrid video')].map(v => v._baseUrl || v.src.split('?')[0])
    .filter(p => p && p.indexOf('/media/') === 0);
}
function sendPlaybackBeat() {
  if (!playbackSid) return;
  try {
    fetch('/api/playback/beat', {method: 'POST', headers: {'Content-Type': 'application/json'},
      body: JSON.stringify({sid: playbackSid, q: effQ(), paths: playbackPaths()}), keepalive: true}).catch(() => {});
  } catch (e) {}
}
function startPlaybackSession() {
  stopPlaybackSession();
  playbackSid = (window.crypto && crypto.randomUUID) ? crypto.randomUUID()
    : String(Date.now()) + Math.random().toString(16).slice(2);
  sendPlaybackBeat();
  playbackTimer = setInterval(sendPlaybackBeat, 5000);
}
function stopPlaybackSession() {
  if (playbackTimer) { clearInterval(playbackTimer); playbackTimer = null; }
  if (!playbackSid) return;
  const sid = playbackSid; playbackSid = null;
  const payload = JSON.stringify({sid});
  try {
    if (navigator.sendBeacon) {
      navigator.sendBeacon('/api/playback/leave', new Blob([payload], {type: 'application/json'}));
    } else {
      fetch('/api/playback/leave', {method: 'POST', headers: {'Content-Type': 'application/json'},
        body: payload, keepalive: true}).catch(() => {});
    }
  } catch (e) {}
}
window.addEventListener('pagehide', stopPlaybackSession);
function renderQSel() {
  const curLabel = (Q_LIST.find(x => x[0] === curQ) || Q_LIST[0])[1];
  document.getElementById('qsel').innerHTML =
    `<button class="qbtn ${curQ !== 'orig' ? 'on' : ''}" title="${curQ === 'orig' ? '原画由浏览器直接解码' : '非原画由盒子转码后传输'} · ${isLanNet ? '本地网络' : '远程网络'}" onclick="toggleQ(event)">${curLabel} ⌃</button>` +
    '<div class="qmenu">' + Q_LIST.map(([k, label]) =>
      `<button class="${k === curQ ? 'on' : ''}" onclick="setQuality('${k}')">${label}</button>`).join('') + '</div>';
}
function toggleQ(e) {
  if (e) e.stopPropagation();
  document.getElementById('qsel').classList.toggle('open');
}
function closeQ() {
  ['qsel', 'expq'].forEach(id => { const el = document.getElementById(id); if (el) el.classList.remove('open'); });
}
document.addEventListener('click', closeQ);
function setQuality(q) {
  closeQ();
  /* 手动选档就是固定档: 刷新后仍然用这一档, 不再被「按网络自动」覆盖成 360p */
  qMode = q;
  try { localStorage.setItem(Q_MODE_KEY, q); } catch (e) {}
  if (q === curQ) return;
  curQ = q; localStorage.setItem(Q_STORE_KEY, q);
  renderQSel();
  if (!cur) return;
  // 记住各路播放进度与播放状态, 换源后续播
  const v0el = document.querySelector('#vgrid video');
  const wasPlaying = v0el ? !v0el.paused : false;
  const times = [...document.querySelectorAll('#vgrid video')].map(v => v.currentTime || 0);
  const hint = document.getElementById('qhint');
  /* 未命中目标档时服务端先用已缓存的低档顶上(秒开), 目标档转好后播放器自动热切;
     这里只说明"正在准备", 不要让人以为要一直看低清 */
  clearTimeout(setQuality._ht); clearTimeout(setQuality._show);
  hint.style.display = 'none';
  if (q !== 'orig') {
    hint.textContent = '正在准备 ' + q + ' 画质: 先用现有档位秒开, 转好后自动切到 ' + q;
    hint.style.display = 'block';
    setQuality._ht = setTimeout(() => { hint.style.display = 'none'; }, 6000);
  }
  { prekicked.clear(); prekickList(); }
  renderClip();
  const vids = [...document.querySelectorAll('#vgrid video')];
  vids.forEach((v, i) => {
    const seek = () => { try { if (times[i]) v.currentTime = times[i]; } catch (e) {} };
    if (v.readyState >= 1) seek();
    else v.addEventListener('loadedmetadata', seek, { once: true });
  });
  /* tryPlay 需要传 video 参数: 以前这里 tryPlay() 无参调用会抛 TypeError,
     表现为切清晰度后视频停在暂停态、还得再手动点一下播放 */
  if (wasPlaying) playAll();
  // 第一路能播就撤提示
  const v0 = vids[0];
  if (v0) v0.addEventListener('canplay', () => { hint.style.display = 'none'; }, { once: true });
}
const CATS_NAME = __CAT_NAMES__;
/* event.json 里的 reason → 中文名 (reason 是自由文本, 新值靠前缀匹配兜底) */
const REASON_LABEL = {
  sentry_aware_object_detection: '哨兵警觉',
  sentry_aware_door: '车门拉动',
  sentry_aware_handle: '车门拉动',
  sentry_aware_accel: '遭遇袭击',
  sentry_panic: '遭遇袭击',
  sentry_trigger: '哨兵模式触发',
  user_interaction_dashcam_saved: '手动保存',
  user_interaction_dashcam_icon_tapped: '点击行车记录仪图标保存',
  user_interaction_dashcam_menu: '行车记录仪菜单保存',
  user_interaction_dashcam_launcher_action_tapped: '点击行车记录仪图标',
  user_interaction_honk: '按喇叭保存'
};
function reasonLabel(r) {
  if (!r) return '';
  if (REASON_LABEL[r]) return t(REASON_LABEL[r]);
  for (const k in REASON_LABEL) if (r.indexOf(k) === 0) return t(REASON_LABEL[k]);
  /* 兜底: 特斯拉新加的手动保存类 reason 不再原样漏英文 */
  if (r.indexOf('user_interaction') === 0) return t('手动保存');
  if (r.indexOf('sentry_') === 0) return t('哨兵模式触发');
  return r;
}
const EMPTY_HTML = document.getElementById('empty').innerHTML;
/* Model 3/Y (HW3) 只有 4 路: front / back / left_repeater / right_repeater
   Model S/X 与 HW4 车型才有 6 路 (含 left_pillar / right_pillar)
   页面按每个事件实际的文件数自适应, 不写死路数 */
const CAM_NAME = { front:'前视', back:'后视', left_repeater:'左前翼', right_repeater:'右前翼',
                   left_pillar:'左B柱', right_pillar:'右B柱' };
/* 排列顺序按「位置成对」：
   4 路(3/Y)      第1排 前视 后视 / 第2排 左前翼 右前翼
   6 路(S/X,HW4)  第1排 左前翼 前视 右前翼 / 第2排 左B柱 后视 右B柱
   这样左右对称, 前后同一排, 一眼能看出方位 */
const CAM_ORDER_4 = ['front','back','left_repeater','right_repeater','left_pillar','right_pillar'];
const CAM_ORDER_6 = ['left_repeater','front','right_repeater','left_pillar','back','right_pillar'];
function camLabel(c) { return t(CAM_NAME[c] || c || '画面'); }
function fmtFull(n) {
  const m = (n || '').match(/^(\d{4})-(\d{2})-(\d{2})_(\d{2})-(\d{2})/);
  return m ? `${m[1]}/${m[2]}/${m[3]} ${m[4]}:${m[5]}:00` : n;
}
/* 事件展示时间: 有 event.json 就用触发时刻, 否则退回目录名
   (目录名是录制收尾时间, 常在触发之后几十秒, 直接显示会让人以为定位错了) */
function evTime(ev) {
  const m = String((ev && ev.meta && ev.meta.timestamp) || '')
    .match(/^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})/);
  if (m) return `${m[1]}/${m[2]}/${m[3]} ${m[4]}:${m[5]}:${m[6]}`;
  return fmtFull(ev && ev.name);
}
function camShort(c) {
  const m = {front:'前',back:'后',left_repeater:'左',right_repeater:'右',left_pillar:'左',right_pillar:'右'};
  return m[c] || (camLabel(c) || '画').slice(0, 1);
}
function toggleDetail() {
  const r = document.getElementById('ic-rows'), b = document.getElementById('ic-fold');
  const open = r.classList.toggle('open');
  b.textContent = open ? '收起详细数据 ⌃' : '展开详细数据 ⌄';
  layoutPlayer();
}
function fmtName(n) {
  const m = (n || '').match(/^(\d{4})-(\d{2})-(\d{2})_(\d{2})-(\d{2})/);
  return m ? m[2] + '-' + m[3] + ' ' + m[4] + ':' + m[5] : n;
}
function camSort(vs) {
  const order = vs.length > 4 ? CAM_ORDER_6 : CAM_ORDER_4;
  return vs.slice().sort((a, b) => {
    const ia = order.indexOf(a.cam), ib = order.indexOf(b.cam);
    return (ia < 0 ? 99 : ia) - (ib < 0 ? 99 : ib);
  });
}
/* 事件目录里通常有多组片段 (每分钟一组, 每组 4~6 路), 按组切开 */
function clipKeyOf(v) {
  const f = v.f || v.url.split('/').pop();
  return f.replace(/\.mp4$/i, '').replace(/-[^-]+$/, '');
}
function groupVideos(vids) {
  const m = new Map();
  for (const v of camSort(vids || [])) {
    const k = clipKeyOf(v);
    if (!m.has(k)) m.set(k, []);
    m.get(k).push(v);
  }
  return [...m.keys()].sort().map(k => ({ key: k, vids: m.get(k) }));
}

/* ---------- 行车记录：把连续的 1 分钟片段归并成一次“行程” ----------
   底层文件一行不动，只在列表和播放时做逻辑聚合。相邻片段开始时间差超过
   TRIP_GAP_MS 就认为中间断开（停车/熄火），另起一段行程。 */
const TRIP_GAP_MS = 180000;   // 3 分钟（片段时间戳是毫秒）
function localStamp(ms) {
  const d = new Date(ms);
  const p = n => String(n).padStart(2, '0');
  return d.getFullYear() + '-' + p(d.getMonth() + 1) + '-' + p(d.getDate()) +
    'T' + p(d.getHours()) + ':' + p(d.getMinutes()) + ':' + p(d.getSeconds());
}
function localClock(ms) {
  const d = new Date(ms);
  const p = n => String(n).padStart(2, '0');
  return p(d.getHours()) + ':' + p(d.getMinutes());
}
function clipStartOf(ev) {
  const v = (ev && ev.videos || [])[0];
  const key = v ? clipKeyOf(v) : ((ev && ev.name) || '').split('__')[0];
  return clipEpoch(key) || 0;
}
function tripRangeText(trip) {
  return localClock(trip.start) + '–' + localClock(trip.end);
}
/* 行程卡标题: 起始时刻 HH:MM:SS */
function tripHMS(trip) {
  const d = new Date(trip.start);
  const p = n => String(n).padStart(2, '0');
  return p(d.getHours()) + ':' + p(d.getMinutes()) + ':' + p(d.getSeconds());
}
function tripMinutes(trip) {
  return Math.max(1, Math.round((trip.end - trip.start) / 60000));
}
function tripToEvent(trip) {
  const first = trip.evs[0], last = trip.evs[trip.evs.length - 1];
  const firstVid = (first.videos || [])[0];
  const firstKey = firstVid ? (clipKeyOf(firstVid) || first.name) : first.name;
  return {
    name: firstKey + '__trip',
    videos: trip.evs.flatMap(e => e.videos || []),
    size: trip.evs.reduce((a, e) => a + (e.size || 0), 0),
    meta: { timestamp: localStamp(trip.start) },
    _trip: { start: trip.start, end: trip.end, count: trip.evs.length, lastStart: trip.lastStart }
  };
}
function groupTrips(evs) {
  const arr = (evs || []).slice().sort((a, b) => clipStartOf(a) - clipStartOf(b));
  const groups = [];
  for (const ev of arr) {
    const start = clipStartOf(ev);
    const last = groups[groups.length - 1];
    if (last && start > 0 && start - last.lastStart <= TRIP_GAP_MS) {
      last.evs.push(ev);
      last.lastStart = start;
    } else {
      groups.push({ evs: [ev], start: start, lastStart: start });
    }
  }
  return groups.map(g => {
    /* 最后一段通常按 60 秒估算；末段可能更短，只影响显示时长，不影响播放 */
    g.end = g.lastStart + 60;
    return tripToEvent(g);
  }).sort((a, b) => b._trip.start - a._trip.start);
}
/* 事件排序键: 行程卡用起点(秒), 普通事件用目录名里的时刻(秒) */
function evSortKey(ev) {
  if (ev && ev._trip && ev._trip.start) return ev._trip.start;
  return clipEpoch(ev && ev.name) / 1000;
}
function displayEvents(cat) {
  /* 哨兵总览: 三类事件合成一条时间线, 按事件时刻倒序; 每条记住自己属于哪个分类 */
  if (cat === ALL_CAT) {
    let all = [];
    for (const c of DATA_CATS) displayEvents(c).forEach(ev => { ev._cat = c; all.push(ev); });
    return all.sort((a, b) => evSortKey(b) - evSortKey(a));
  }
  const raw = data[cat] || [];
  return cat === 'RecentClips' ? groupTrips(raw) : raw;
}
function displayCount(cat) {
  return displayEvents(cat).length;
}
function totalDisplayCount() {
  return Object.keys(data).reduce((a, c) => a + displayCount(c), 0);
}
function updateHeaderCounts() {
  const tabs = document.getElementById('tabs');
  if (tabs) {
    [...tabs.children].forEach(b => {
      const c = b.dataset && b.dataset.cat;
      if (!c) return;
      b.innerHTML = `<span class="tl">${t(CATS_NAME[c] || c)}</span><span class="tn">${displayCount(c)}</span>`;
    });
  }
  const stat = document.getElementById('stat');
  if (stat) stat.textContent = `${t('缓存')} ${totalDisplayCount()} ${t('条')}`;
}
function curVids() { return (curClips[curClipIx] || { vids: [] }).vids; }
function switchClip(i) {
  if (!curClips[i]) return;
  curClipIx = i;
  pendSeek = 0;          // 手动切段就从头播, 不要沿用触发点定位
  renderClip();
}
/* 连续行程: 当前一分钟的六路都播完后, 自动切下一分钟。
   预解码档(10/20秒)先播完时不算结束, 先等完整档接上; 避免整段被 20 秒预览截断。 */
function tripMaybeNext() {
  /* 行车记录的“行程”和哨兵/手动保存事件都走这里:
     当前一分钟各画面播完后，自动接该事件/行程的下一分钟。 */
  if (!autoNext || autoNexting || !cur) return;
  const vs = [...document.querySelectorAll('#vgrid video')];
  if (!vs.length) return;
  const ended = v => v.ended || (isFinite(v.duration) && v.duration > 0 && v.currentTime >= v.duration - 0.05);
  if (!vs.every(ended)) return;
  if (vs.some(v => v.loop)) return;   // 还在循环预缓冲等完整档, 不是真的播完
  /* 长片段的 10/20 秒预览播完: 先切完整档, 不跳到下一分钟 */
  if (vs.some(v => (v._preview || v._wantPreview) && isFinite(v.duration) && v.duration > PREV_SEC + 1.5)) {
    switchPreviewVideos(PREV_SEC);
    return;
  }
  if (curClipIx + 1 < curClips.length) {
    autoNexting = true;
    switchClip(curClipIx + 1);
    setTimeout(() => { autoNexting = false; }, 800);
  } else {
    autoNext = false;
    toast(cur._trip ? '本段行程已播完' : '本条记录已播完');
  }
}
function gridDims(n) {
  if (n <= 1) return [1, 1];
  if (n === 2) return [2, 1];
  if (n <= 4) return [2, 2];
  if (n <= 6) return window.innerWidth <= 700 ? [2, 3] : [3, 2];
  const c = window.innerWidth <= 700 ? 2 : 3;
  return [c, Math.ceil(n / c)];
}

/* 页面一打开就把「最可能点开的几路」按当前画质提交后台转码, 只对哨兵/手动保存。
   行车记录不预热: 片段每分钟新增、很快滚动删除, 预转的缓存立刻作废, 还会让
   SoC 长期满载高温。真点开时由 /media 按需后台转码, 先发首帧不阻塞。 */
function prekickList() {
  /* 列表页不再提交完整转码; 缓存视频的 10 秒预缓冲由服务端空闲循环统一处理。 */
}

/* 页签渲染: 第一个固定是「哨兵总览」(默认页), 之后是三个分类 + 实时浏览 */
function renderTabs() {
  const tabs = document.getElementById('tabs');
  const liveOpen = document.getElementById('livep').classList.contains('open');
  tabs.innerHTML = '';
  const mk = (c, label) => {
    const b = document.createElement('button');
    b.className = 'tab' + (!liveOpen && c === currentCat ? ' active' : '');
    b.dataset.cat = c;
    b.innerHTML = `<span class="tl">${t(label)}</span><span class="tn">${displayCount(c)}</span>`;
    b.onclick = () => {
      closeOvFull();   // 播放二级页开着时切分类: 先退回列表, 不要继续播上一条
      document.querySelectorAll('.tab').forEach(x => x.classList.remove('active'));
      b.classList.add('active');
      currentCat = c; reasonFilter = 'all'; dateFilter = 'all'; closeLive();
      try { localStorage.setItem('tsf_cat', c); } catch (e) {}
      render(c); prekickList();
    };
    tabs.appendChild(b);
  };
  /* 页签文案沿用以前的叫法(手动保存/行车记录/实时预览), 分类名本身仍是 CATS_NAME */
  const TAB_LABEL = { __all__: '哨兵总览', SentryClips: '哨兵告警', SavedClips: '手动保存', RecentClips: '行车记录' };
  mk(ALL_CAT, TAB_LABEL[ALL_CAT] || ALL_CAT);
  for (const c of Object.keys(data)) mk(c, TAB_LABEL[c] || CATS_NAME[c] || c);
  /* 最后一个页签: 实时预览 (与分类页签同级) */
  const lv = document.createElement('button');
  lv.className = 'tab' + (liveOpen ? ' active' : '');
  lv.id = 'tab-live';
  lv.innerHTML = `<span class="tl">${t('实时预览')}</span>`;   // 与其它页签同结构 (单行分段控件里才不会错位)
  lv.onclick = () => { document.querySelectorAll('.tab').forEach(x => x.classList.remove('active')); lv.classList.add('active'); openLive(); };
  tabs.appendChild(lv);
}
async function load() {
  /* 先拿本机缓存秒出列表, 再向服务端核对签名; 不再每次下拉刷新都重下整份事件 JSON */
  const cached = readEventsCache();
  let fromCache = false;
  if (cached) {
    data = cached.data; lastSig = cached.sig; fromCache = true;
  } else {
    data = await fetchEventsShared();
    lastSig = sigOf(data);
    saveEventsCache();
  }
  /* 恢复上次停留的页签, 刷新不再一律跳回「哨兵总览」 */
  let want = '';
  try { want = localStorage.getItem('tsf_cat') || ''; } catch (e) {}
  if (want === '__live__') currentCat = ALL_CAT;
  else if (want === ALL_CAT || (want && data[want])) currentCat = want;
  else currentCat = ALL_CAT;
  renderTabs();
  const statEl = document.getElementById('stat');
  if (statEl) statEl.textContent = `${t('缓存')} ${totalDisplayCount()} ${t('条')}`;
  lastSig = sigOf(data);
  renderQSel();
  render(currentCat);
  ovBind();
  if (want === '__live__') {
    /* 上次停在实时预览: 进页时直接回到实时预览并高亮该页签 */
    openLive();
    const lv = document.getElementById('tab-live');
    if (lv) {
      document.querySelectorAll('.tab').forEach(x => x.classList.remove('active'));
      lv.classList.add('active');
    }
  } else {
    autoOpenOverview();
  }
  openDeepLink();
  prekickList();
  if (fromCache) syncEvents();   // 缓存先出, 有新事件再后台补齐
}
/* 打开网站直接落在「哨兵总览」: 默认把最新的那条事件加载到上方播放区。
   深链 (?ev= / ?cat= / ?lib=1) 有自己的目标, 不抢。 */
function autoOpenOverview() {
  const q = new URLSearchParams(location.search);
  if (q.get('ev') || q.get('cat') || q.get('lib') === '1') return;
  if (currentCat !== ALL_CAT || cur) return;
  if (document.getElementById('player').classList.contains('open')) return;
  const first = displayEvents(ALL_CAT)[0];
  if (first) ovOpen(first);
}
/* ---------- 哨兵总览: 顶部内嵌「六路合成」播放控件 ---------- */
let ovEv = null, ovJob = null, ovPoll = null, ovTimer = null, ovRateN = 1,
    ovCamSel = 'all', ovClipIx = 0, ovBrightOn = false, ovRateVal = 1, ovQ = '360p';
const OV_Q_ORDER = ['360p', '480p', '720p', '1080p', 'orig'];
let ovNoProgAt = 0;             // 主路 currentTime 连续不动的起始时刻
let ovLastProgT = 0;            // 上一次观察到的主路进度
let ovLastDowngradeAt = 0;      // 上次自动降档时间, 防短时间连环降档
let ovNoProgReloads = 0;        // 360p 仍无进度时的重载次数
let ovQFail = [];               // 本片段加载失败过的档位, 自动降档不再回头试
let ovNoFrameAt = 0;            // 主路一直没有画面的起始时刻(选高档转不出来时自动降档)
let ovNoFrameHinted = false;    // 最低档也没画面时只提示一次, 避免每 10 秒刷屏
let ovAutoLock = false;    // 播完一段自动接下一段, 防抖
let ovTL = { n: 0, dur: 0 };   // 事件总时间轴: 段数 + 单段时长 (播放条显示整条总长)
let ovLADone = -1;             // 已触发"提前预转码下一段"的段序号, 每段只触发一次
let ovPendingSeek = null;      // 跨段拖动后要落到段内的时间点
let ovSeekTimer = null;        // 拖动切段防抖
let ovWantPlay = false;        // "要一直播"的意图: 自动播放或用户点过播放; 只有用户点暂停才清掉
let ovStallAt = 0;             // 主路意外停住的起始时刻, 用于自愈重试
let ovSwapping = false;        // 正在换完整档(会主动暂停再续播), 这期间自愈不插手
/* 来回点视频时进度会退回开头, 根因是上一条记录留下的异步回调还在跑:
   六个 video 节点是常驻复用的, 所以"等六路就绪再统一开播"的 8s 兜底、换完整档的
   2.5s 重试链, 都可能在新记录已经播起来之后才触发, 把 currentTime 拽回落点(0)。
   这里加播放代号 + 统一定时器句柄: 换事件/停播就整批作废。 */
let ovGen = 0;                 // 播放代号: 换事件/停播 +1, 旧回调按代号自行作废
let ovSwapRetry = null;        // 换完整档的重试定时器
let ovSwapGuard = null;        // 换完整档的 8s 兜底定时器
function ovCancelPending() {
  ovGen++;
  if (ovSeekTimer) { clearTimeout(ovSeekTimer); ovSeekTimer = null; }
  if (ovSwapRetry) { clearTimeout(ovSwapRetry); ovSwapRetry = null; }
  if (ovSwapGuard) { clearTimeout(ovSwapGuard); ovSwapGuard = null; }
  if (ovPlayPending) { try { ovPlayPending(); } catch (e) {} ovPlayPending = null; }
  ovPendingSeek = null; ovSwapping = false; ovStallAt = 0;
  ovNoProgAt = 0; ovLastProgT = 0; ovLastDowngradeAt = 0; ovNoProgReloads = 0;
}
try { const q0 = String(localStorage.getItem('ovq') || ''); if (OV_Q_ORDER.indexOf(q0) >= 0) ovQ = q0; } catch (e) {}
const ovCovers = {};       // 'cat/name' -> 合成帧封面
const ovJobs = {};         // 'cat/name' -> 合成任务 id (本页内复用; 服务端按事件缓存产物)
function ovVids() { return [...document.querySelectorAll('#ovgrid video')].filter(v => v._base && !v._next); }
function ovVid() { return ovVids()[0] || null; }
function ovFmt(s) { s = Math.max(0, Math.floor(s || 0)); return String(Math.floor(s / 60)).padStart(2, '0') + ':' + String(s % 60).padStart(2, '0'); }
function ovKey(ev) { return ((ev && ev._cat) || currentCat) + '/' + ((ev && ev.name) || ''); }
function ovCams(ev) {
  const out = [];
  ((ev && ev.videos) || []).forEach(v => { if (v.cam && out.indexOf(v.cam) < 0) out.push(v.cam); });
  return out.slice(0, 6);
}
function ovModeBadge() {
  const vs = ovVids();
  return (vs.length && vs[0]._composite) ? '服务端合成' : (vs.length + ' 路同步');
}
let ovBadgeAct = null;
/* 总览顶部那行文字就是模式按钮: 「服务端合成 · 1 条流」<->「六路原生 · 6 条流」, 点一下互切 */
let ovBadgeT = null;
function ovModeSync() {
  const b = document.getElementById('ovb');
  if (!b) return;
  if (ovBadgeT) { clearTimeout(ovBadgeT); ovBadgeT = null; }
  const vs = ovVids();
  const evs = (ovEv && ovEv.videos) || [];
  let comp, n;
  if (vs[0]) {
    comp = !!vs[0]._composite;
    n = (+vs[0]._nativeN) || (comp ? (ovPickVids(ovEv, ovClipIx || 0) || []).length : vs.length);
    if (!n && comp) n = Math.min(6, evs.length);
  } else if (evs.length) {
    n = Math.min(6, evs.length);
    comp = ovModeOv === 'comp' || (ovModeOv !== 'native' && wantComposite(n));
  } else {
    return;
  }
  if (n < 2) { b.style.display = 'none'; return; }
  if (comp) {
    if (ovQ !== '360p' && ovQ !== '480p') ovQ = '360p';
    const qb = document.getElementById('ovq');
    if (qb) { qb.textContent = ovQLabel(ovQ); qb.classList.toggle('hi', ovQ !== '360p'); }
  }
  b.style.display = '';
  b.classList.add('mode');
  b.classList.toggle('ok', comp);
  b.classList.toggle('nat', !comp);
  b.textContent = comp ? '服务端合成' : (n >= 5 ? '六路原生' : n + ' 路原生');
  b.title = comp ? '点一下改成每路原生' : '点一下改回服务端合成';
  ovBadgeAct = null;
  b.style.cursor = 'pointer';
}
function ovToggleMode(e) {
  if (e) { try { e.stopPropagation(); e.preventDefault(); } catch (err) {} }
  const vs = ovVids();
  const comp = !!(vs[0] && vs[0]._composite);
  const n = vs[0] ? ((+vs[0]._nativeN) || vs.length) : 6;
  const toComp = !comp;
  ovSaveMode(toComp ? 'comp' : 'native');
  compositeFallback = false;      /* 手动切合成时不要再被上一次失败卡住 */
  compositeGen++;
  /* 先把按钮本身翻过去再重建播放器: 重建慢/失败时也能立刻看到点了有反应 */
  const b = document.getElementById('ovb');
  if (b) {
    b.classList.add('mode');
    b.classList.toggle('ok', toComp);
    b.classList.toggle('nat', !toComp);
    b.textContent = toComp ? '服务端合成'
      : (n >= 5 ? '六路原生' : n + ' 路原生');
    b.title = toComp ? '点一下改成每路原生' : '点一下改回服务端合成';
  }
  if (ovEv) { try { ovBuildGrid(ovEv, ovClipIx || 0); } catch (err) {} }
  try { toast(toComp ? '已切成服务端合成: 盒子一条流' : '已切成六路原生: 每路各拉一条'); } catch (err) {}
}
function ovBadge(txt, ok, act) {
  const b = document.getElementById('ovb');
  if (!b) return;
  if (ovBadgeT) { clearTimeout(ovBadgeT); ovBadgeT = null; }
  b.style.display = '';
  b.classList.remove('mode', 'nat');
  b.textContent = txt;
  b.classList.toggle('ok', !!ok);
  /* 临时提示(降档/重试/转码) 6 秒后自动回模式胶囊, 不会把切换入口吃掉 */
  ovBadgeT = setTimeout(() => { try { ovModeSync(); } catch (e) {} }, 6000);
  /* 卡死时把提示做成可点的“重试”: 用户不用退出去重进, 点一下右上角就行 */
  ovBadgeAct = act || null;
  b.style.cursor = act ? 'pointer' : '';
  b.title = act ? '点此重试' : '';
}
/* 某一路换源后 6 秒还没拿到 metadata: 带 t= 重开一次请求, 最多两次。
   六路同时换档时服务端排队, 先重开的能出画, 整组就不会一直停在模糊占位。 */
function ovKickVid(v) {
  if (!v || !v._base) return false;
  const now = Date.now();
  if (v.readyState >= 1) return false;
  if ((v._retryN || 0) >= 2) return false;
  if (now - (v._srcAt || 0) < 6000) return false;
  v._retryN = (v._retryN || 0) + 1;
  v._srcAt = now;
  const sep = v._base.indexOf('?') >= 0 ? '&' : '?';
  try { v.src = v._base + sep + 'q=' + ovQ + '&preview=' + PREV_SEC + '&t=' + now; } catch (e) { return false; }
  try { v.load(); } catch (e) {}
  return true;
}
function ovResetNoProg() { ovNoProgAt = 0; ovLastProgT = 0; }
function ovQRank(q) { return OV_Q_ORDER.indexOf(q); }
function ovQLabel(q) { return q === 'orig' ? '原画' : q; }
function ovNextLowerQ(q) {
  const i = OV_Q_ORDER.indexOf(q);
  /* 只往下走: 360p 就是最后一档, 不再"升"到原画(4K 原片带宽更顶不住) */
  return i > 0 ? OV_Q_ORDER[i - 1] : '';
}
function ovSuggestQ(q) {
  /* 只用于提示: 原画/1080p 直接建议 720p, 不让用户再踩一次 HEVC 不兼容 */
  if (q === 'orig' || q === '1080p') return '720p';
  return ovNextLowerQ(q);
}
function ovQFromWidth(w) {
  if (w >= 1200) return '1080p';
  if (w >= 800) return '720p';
  if (w >= 560) return '480p';
  if (w >= 400) return '360p';
  return '';
}
/* 服务端目标档没建好时会先用低档顶上; 播放器按真实宽度把档位标签同步下来。
   只在完整档(duration > PREV_SEC+2)上判断, 避免把 20 秒低档预览误判成最终档。 */
function ovNoteActualQ(v) {
  if (!v || v._composite || !v.videoWidth || ovQ === 'orig' || !isFinite(v.duration) || v.duration <= PREV_SEC + 2) return;
  const actual = ovQFromWidth(v.videoWidth);
  if (!actual || ovQRank(actual) < 0 || ovQRank(actual) >= ovQRank(ovQ)) return;
  if (v._qNoteDone) return;
  v._qNoteDone = true;
  const from = ovQ;
  ovBadge(ovQLabel(from) + ' 实际只有 ' + ovQLabel(actual) + ', 可手动切换', true,
    () => ovSetQuality(actual));
  try { toast(ovQLabel(from) + ' 档没有缓存, 当前实际是 ' + ovQLabel(actual) + '; 需要的话请手动切换'); } catch (e) {}
}
function ovReloadCurrent() {
  const vs = ovVids();
  if (!vs.length) return;
  const gen = ovGen, at = vs[0].currentTime || 0;
  ovResetNoProg();
  ovSwapping = true;
  let left = vs.length;
  const done = () => { if (--left <= 0) { ovSwapping = false; ovResetNoProg(); } };
  const guard = setTimeout(() => { ovSwapping = false; }, 9000);
  vs.forEach(v => {
    v._qswapped = false;
    try { v.pause(); } catch (e) {}
    ovHoldFrame(v.parentElement); v._hasFrame = false;
    v.parentElement.classList.remove('playing', 'frame');
    v._pendingAt = at; v._srcAt = Date.now(); v._retryN = 0;
    v.src = v._base + (v._base.indexOf('?') >= 0 ? '&' : '?') + 'q=' + ovQ + '&preview=' + PREV_SEC + '&t=' + Date.now();
    try { v.load(); } catch (e) {}
    v.addEventListener('loadedmetadata', function h() {
      v.removeEventListener('loadedmetadata', h);
      if (gen !== ovGen) return;
      try { v.currentTime = Math.min(at, Math.max(0, (v.duration || 0) - 0.3)); } catch (e) {}
      try { v.playbackRate = ovRateVal; } catch (e) {}
      v.play().catch(() => {});
      done();
    });
    v.addEventListener('error', done, { once: true });
  });
  setTimeout(() => { clearTimeout(guard); ovSwapping = false; }, 9000);
}
/* 8 秒主路 currentTime 不动: 只提示可切的下一档, 绝不自动换档; 360 仍卡就重载当前段。 */
function ovNoProgressRecover() {
  const curVs = ovVids();
  if (curVs[0] && curVs[0]._composite) {
    /* 合成卡住只提示, 不替用户切回原生 */
    ovBadge('合成 8 秒无画面, 可切六路原生', true,
      () => { ovSaveMode('native'); compositeFallback = true; ovBuildGrid(ovEv, ovClipIx); });
    try { toast('服务端合成 8 秒没有画面, 建议手动切回六路原生'); } catch (e) {}
    ovResetNoProg();
    return;
  }
  const next = ovSuggestQ(ovQ);
  if (next) {
    /* 用户拍板: 选什么就播什么, 卡住只提示, 不主动换档。点提示可手动切。 */
    ovBadge(ovQLabel(ovQ) + ' 卡住, 可切 ' + ovQLabel(next), true,
      () => ovSetQuality(next));
    try { toast(ovQLabel(ovQ) + ' 8 秒没有播放进度, 建议手动切到 ' + ovQLabel(next)); } catch (e) {}
    ovResetNoProg();
    return;
  }
  ovNoProgReloads++;
  if (ovNoProgReloads >= 2) {
    /* 360p 还是没画面: 不再默默放弃。先把提示做成可点重试, 再每 10 秒自动重开一次,
       用户看到的始终是上一帧/模糊封面, 不会黑屏/露播放键 */
    ovBadge('360p 仍无画面, 点此重试', true, () => { ovNoProgReloads = 0; ovReloadCurrent(); });
    try { toast('当前片段加载很慢, 已停在上一帧; 点右上角提示可立即重试'); } catch (e) {}
    ovResetNoProg();
    setTimeout(() => {
      const v0 = ovVids()[0];
      if (ovWantPlay && v0 && !v0.videoWidth) { ovNoProgReloads = 0; ovReloadCurrent(); }
    }, 10000);
    return;
  }
  ovBadge('360p 无进度, 正在重载当前段…', true);
  try { toast('360p 8 秒无进度, 正在重载当前段'); } catch (e) {}
  ovReloadCurrent();
}
function ovMask(show, title, sub) {
  const m = document.getElementById('ovmask');
  if (!m) return;
  m.classList.toggle('hide', !show);
  if (show) {
    const b = m.querySelector('b'), s = document.getElementById('ovst');
    if (b && title !== undefined) b.textContent = title;
    if (s && sub !== undefined) s.textContent = sub;
  }
}
/* 吸顶偏移: 顶部 header 也是 sticky, 播放区要正好贴在 header 下沿 */
function ovStickTop() {
  const hd = document.querySelector('header'), op = document.getElementById('ovplay');
  if (!hd || !op) return;
  op.style.top = Math.round(hd.getBoundingClientRect().height) + 'px';
}
window.addEventListener('resize', ovStickTop);
/* 分类页点开记录: 把列表上方那套六路控件整屏弹出当二级播放页, 返回回到列表 */
let ovFullScroll = 0;
function ovOpenFull(ev) {
  if (!ev) return;
  if (!ev._cat) ev._cat = currentCat;
  ovMoveTelemetry();
  if (!document.body.classList.contains('ovfull')) {
    ovFullScroll = window.scrollY || 0;
    document.body.classList.add('ovfull');
    window.scrollTo(0, 0);
  }
  ovOpen(ev);
}
/* 行车数据面板固定挂在六路控件标题下方 (视频上方), 居中 */
function ovMoveTelemetry() {
  const tp = document.getElementById('tpanel'), host = document.getElementById('ovplay');
  const top = host && host.querySelector('.ovtop');
  if (tp && top && tp.parentElement !== host) top.insertAdjacentElement('afterend', tp);
}
function closeOvFull() {
  if (!document.body.classList.contains('ovfull')) return;
  document.body.classList.remove('ovfull');
  /* 关掉整屏页时把"横屏"旋转也复位, 免得下次打开还是歪的 */
  const pl0 = document.getElementById('ovplay');
  if (pl0) pl0.classList.remove('rot-land');
  const rb0 = document.getElementById('ovrot');
  if (rb0) rb0.textContent = '横屏';
  ovStopAll();
  ovEv = null;
  window.scrollTo(0, ovFullScroll || 0);
}
function ovOpen(ev) {
  if (!ev) return;
  ovCancelPending();          /* 先把上一条记录的待触发回调全部作废, 再开新的 */
  ovStickTop();
  ovEv = ev;
  ovCamSel = OPEN_VIEW || 'all';
  if (OLD_CAR && OLD_CAR_HIDE.indexOf(ovCamSel) >= 0) ovCamSel = 'quad';
  ovTL = { n: 0, dur: 0 };
  ovPendingSeek = null;
  const vt = document.getElementById('ovt');
  if (vt) {
    vt.textContent = ovTitle(ev);
    vt.style.cursor = '';
    vt.onclick = null;
    vt.title = '';
  }
  const vc = document.getElementById('ovcat');
  const cat = ev._cat || currentCat;
  if (vc) { vc.textContent = t(CATS_NAME[cat] || cat); vc.className = 'ovk k-' + cat; }
  const qb = document.getElementById('ovq');
  if (qb) { qb.textContent = ovQLabel(ovQ); qb.classList.toggle('hi', ovQ !== '360p'); }
  ovBuildGrid(ev, 0);
  ovRenderInfo(ev);
  /* 二级播放页: 视频上方的行车数据面板, 取本段主路片段的 SEI (无遥测只显示时间/地点) */
  if (document.body.classList.contains('ovfull')) {
    ovLoadTel();
  } else {
    /* 总览页吸顶预览不带行车数据面板 */
    const tp = document.getElementById('tpanel');
    if (tp) tp.classList.remove('show', 'plain');
  }
}
/* 取该事件第一组片段的 6 路: 总览只播第一分钟, 六格各开一个播放器同时播 */
function ovPickVids(ev, ix) {
  const groups = groupVideos((ev && ev.videos) || []);
  const g = groups.length ? (groups[ix || 0] || groups[groups.length - 1]) : null;
  let src = g ? g.vids : ((ev && ev.videos) || []);
  if (OLD_CAR) {
    src = src.filter(v => v.cam !== 'left_pillar' && v.cam !== 'right_pillar');
    if (ovCamSel === 'all') ovCamSel = 'quad';
  }
  if (ovCamSel === 'quad') {
    /* 四路全景: 1前视 2左B柱 3后视 4右B柱, 按 2x2 从左上到右下数 */
    const want = ['front', 'left_repeater', 'back', 'right_repeater'];
    const four = want.map(c => src.find(v => (v.cam || '') === c)).filter(Boolean);
    if (four.length >= 2) return four;
    ovCamSel = 'all';
  } else if (ovCamSel !== 'all') {
    const one = src.filter(v => (v.cam || '') === ovCamSel);
    if (one.length) src = one; else ovCamSel = 'all';
  }
  return camSort(src.slice()).slice(0, 6);
}
/* 播放页下方详情卡: 只在哨兵告警/手动保存/行车记录显示; 哨兵总览不显示 */
function ovRenderInfo(ev) {
  const el = document.getElementById('ovinfo');
  if (!el) return;
  const show = !!ev && currentCat !== ALL_CAT && DATA_CATS.indexOf(currentCat) >= 0;
  el.style.display = show ? '' : 'none';
  if (!show) return;
  const rows = document.getElementById('oi-rows');
  if (!rows) return;
  const md = (ev && ev.meta) || {}, trip = ev && ev._trip;
  const groups = groupVideos((ev && ev.videos) || []);
  const n = trip ? trip.count : (groups.length || 1);
  const cat = (ev && ev._cat) || currentCat;
  const out = [];
  const add = (k, v) => { if (v) out.push('<div><span class="k">' + k + '</span><span>' + v + '</span></div>'); };
  const t0 = fmtFullTime(md.timestamp, ev && ev.name);
  add('录制时间', trip ? (t0 + ' → ' + localClock(trip.end)) : t0);
  add('记录时长', n + ' 段 · 约 ' + n + ' 分钟');
  add('记录类型', t(CATS_NAME[cat] || cat));
  const rs = md.reason || '';
  if (rs && rs.indexOf('user_interaction') !== 0) add('触发原因', reasonLabel(rs) || rs);
  const addr = [md.city, md.street].filter(Boolean).join(' ');
  const href = amapHref(md);
  add('事件地点', addr ? (href ? '<a href="' + href + '" target="_blank" rel="noopener">' + addr + ' ↗</a>' : addr) : '位置未知');
  out.push('<div><span class="k">事件坐标</span><span id="oi-coord">—</span></div>');
  const cams = groups[0] ? (groups[0].vids || []).length : 0;
  add('画面路数', cams ? cams + ' 路同步' : '');
  rows.innerHTML = out.join('');
  const tel = document.getElementById('oi-tel');
  if (tel) tel.innerHTML = '<div class="oi-empty">该片段没有行车数据</div>';
}
function ovClipKey(k) {
  const m = String(k || '').match(/_(\d{2})-(\d{2})-(\d{2})/);
  return m ? m[2] + ':' + m[3] : String(k || '').slice(-5);
}
function ovRenderClips(ev, ix) {
  /* 分钟片段按钮不再显示: 播完当前段自动接下一段 */
  const el = document.getElementById('ovclips');
  if (!el) return;
  el.innerHTML = '';
  el.classList.add('hide');
}
function ovClip(i, keepHold) {
  ovClipIx = i || 0;
  ovLADone = -1;
  if (!ovEv) return;
  ovBuildGrid(ovEv, ovClipIx, !!keepHold);
  ovLoadTel();
}
/* 合成单格的隐藏 B: 提前把下一段挂到第二个 video 上, 播完直接换, 不重建网格。
   只在合成模式启用(单格=2 个解码器); 六路原生不挂 B, 避免 12 个解码器打满硬解。 */
function ovCompositeLoad(el, nextIx) {
  if (!el || !ovEv) return false;
  const n = ovTL.n || groupVideos((ovEv && ovEv.videos) || []).length || 1;
  if (nextIx >= n) return false;
  const gv = ovPickVids(ovEv, nextIx) || [];
  if (!gv.length) return false;
  const base = compositeBase(gv);
  if (!base) return false;
  el._preloadFor = nextIx;
  el._base = base;
  el._composite = true;
  el._nativeN = gv.length;
  el._next = true;
  el._compAdvance = false;
  el.style.opacity = '0';
  try {
    el.src = base + '&q=' + compositeQ(gv.length) + '&prefetch=1&t=' + Date.now();
    el.load();
    el.playbackRate = ovRateVal;
  } catch (e) { return false; }
  return true;
}
function ovCompositePreload(main, nextIx) {
  if (!main || !main._composite) return;
  const cell = main.closest ? main.closest('.ovcell') : null;
  if (!cell) return;
  const b = cell._nextVid || cell.querySelector('.ovnext');
  if (!b || b._preloadFor === nextIx) return;
  ovCompositeLoad(b, nextIx);
}
/* 播完当前合成段: B 已就绪就原地交换 DOM, 没就绪就先冻住最后一帧再等 canplay */
function ovCompositeAdvance(cell, a) {
  if (!cell || !a || !a._composite) return;
  const gen = ovGen;   /* 快速切事件/重建时, 旧的 B 交换和 2.5s 兜底必须作废 */
  const nextIx = (ovClipIx || 0) + 1;
  const n = ovTL.n || groupVideos((ovEv && ovEv.videos) || []).length || 1;
  if (nextIx >= n) return;
  let b = cell._nextVid;
  if (!b || !b._base || b._preloadFor !== nextIx) {
    b = [...cell.querySelectorAll('.ovnext')].find(v => v._next) || null;
  }
  if (!b) return;
  a._compAdvance = true;   /* 告诉 ovSyncOn 这一段由 B 交换处理, 不要同时重建网格 */
  const swap = () => {
    if (!b._base || b.readyState < 2) return false;
    try { a.pause(); } catch (e) {}
    a._next = true; a.style.opacity = '0';
    b._next = false; b.style.opacity = '1'; b._compAdvance = false;
    try { cell.insertBefore(b, a); } catch (e) {}
    cell._nextVid = a;
    /* 隐藏 B 初次转正: 补上和主 video 一样的事件监听, 否则它播完不会触发下一段 */
    if (!b._ovCompBound) {
      b._ovCompBound = true;
      ['playing','waiting','emptied','pause','ended','loadeddata','seeked','timeupdate']
        .forEach(en => b.addEventListener(en, ovCoverSync));
      ['waiting','stalled'].forEach(en => b.addEventListener(en, () => ovHoldFrame(cell)));
      b.addEventListener('ended', () => {
        ovHoldFrame(cell);
        if (b._composite) ovCompositeAdvance(cell, b);
      });
    }
    ovClipIx = nextIx;
    ovLADone = -1;
    try { b.currentTime = 0; } catch (e) {}
    if (ovWantPlay) b.play().catch(() => {});
    ovClock(0, b.duration || 0);
    try { ovLoadTel(); } catch (e) {}
    ovCompositeLoad(a, nextIx + 1);
    try { ovCoverSync(); } catch (e) {}
    return true;
  };
  if (swap()) return;
  /* B 还在起播/转码: 最后一帧已经冻住, 等 canplay; 2.5 秒仍没就绪才退回重建 */
  let done = false;
  const onCan = () => {
    if (done) return;
    if (gen !== ovGen) return;
    done = true;
    try { b.removeEventListener('canplay', onCan); } catch (e) {}
    if (!swap()) ovClip(nextIx, true);
  };
  try { b.addEventListener('canplay', onCan); } catch (e) {}
  setTimeout(() => {
    if (done) return;
    if (gen !== ovGen) return;
    done = true;
    try { b.removeEventListener('canplay', onCan); } catch (e) {}
    ovClip(nextIx, true);
  }, 2500);
}
/* 段尾提前预转码下一段: 当前段还剩 <=8s 时, 让后端先把下一段的同档位预览档建好,
   切段时直接命中缓存秒开, 不再等首播兜底那 2-3s。当前段已在播(服务端只发缓存、CPU 空闲),
   正好用来建下一段; urgent 作业仍受 Q_SEM 与车机写入闸约束, 不抢车机。 */
function ovLookahead(main) {
  if (!ovEv || !main || main.paused) return;
  /* 合成单格: 不预转六路原生档, 直接把下一段合成流挂到隐藏 B 上(服务端最低优先级预取) */
  if (main._composite) {
    const segDur = ovTL.dur || (isFinite(main.duration) ? main.duration : 0);
    const remain = segDur ? (segDur - (main.currentTime || 0)) : 0;
    /* 合成一段 60s 实测要 30s 左右才压完, 按段长 70% 提前量预取; 30s 段=21s, 60s 段=42s */
    const lead = segDur ? Math.max(18, Math.min(45, segDur * 0.7)) : 18;
    if (segDur ? remain > lead : (main.currentTime || 0) < 15) return;
    if ((ovClipIx || 0) + 1 < (ovTL.n || 1)) ovCompositePreload(main, ovClipIx + 1);
    return;
  }
  if (!playbackSid) return;
  const n = ovTL.n || 1;
  if (ovClipIx >= n - 1) return;                 // 已是最后一段, 无下一段
  const dur = main.duration || 0;
  const segDur = ovTL.dur || dur || 0;
  /* 预览档本身可能就是 30s 完整片: 不能再因 duration<=PREV_SEC 跳过, 否则下一段永远不预转 */
  if (segDur && (segDur - (main.currentTime || 0)) > 8) return; // 距段尾 >8s 不触发
  if (ovLADone === ovClipIx) return;             // 本段已触发过
  ovLADone = ovClipIx;
  const gv = ovPickVids(ovEv, ovClipIx + 1) || [];
  const paths = gv.map(v => v.url).slice(0, 8);
  if (!paths.length) return;
  /* A-4.3 六路原生只做轻量预取: 服务端预热下一段同档位, 浏览器顺手取下一段缩略图;
     不创建隐藏 video, 不增加第 7~12 个解码器。 */
  gv.forEach(v => {
    try {
      const tb = v.url.split('?')[0].replace('/media/', '/thumb/');
      const im = new Image(); im.src = tb + '?t=1';
    } catch (e) {}
  });
  try {
    fetch('/api/playback/lookahead', {method: 'POST', headers: {'Content-Type': 'application/json'},
      body: JSON.stringify({sid: playbackSid, q: effQ(gv.length), sec: PREV_SEC, paths: paths}), keepalive: true}).catch(() => {});
  } catch (e) {}
}
/* 二级播放页的行车数据: 跟随当前分钟段的 SEI */
function ovLoadTel() {
  if (!document.body.classList.contains('ovfull') || !ovEv) return;
  try {
    const gv = ovPickVids(ovEv, ovClipIx) || [];
    const tv = gv.find(v => v.cam === 'front') || gv[0];
    loadTelemetry(tv ? tv.url : null, ovEv.meta || {});
  } catch (e) { /* 遥测拿不到不影响播放 */ }
}
/* ---------- 总览工具: 前后 2 秒 / 提亮 / 截屏 / 倍速 / 方位切换 ---------- */
function ovSkip(d) {
  const vs = ovVids();
  if (!vs.length) return;
  vs.forEach(v => {
    try { v.currentTime = Math.max(0, Math.min((v.duration || 0) - 0.2, (v.currentTime || 0) + d)); } catch (e) {}
  });
}
function ovBright() {
  ovBrightOn = !ovBrightOn;
  const g = document.getElementById('ovgrid');
  if (g) g.style.filter = ovBrightOn ? 'brightness(1.9) contrast(1.15)' : '';
  const b = document.getElementById('ovbrt');
  if (b) b.classList.toggle('on', ovBrightOn);
}
function ovRateTo(r) {
  ovRateVal = r; ovRateN = r;
  ovVids().forEach(v => { try { v.playbackRate = r; } catch (e) {} });
  document.querySelectorAll('.ovrate').forEach(b => b.classList.toggle('on', +b.dataset.r === r));
  const b = document.getElementById('ovspd');
  if (b) b.textContent = r + 'x';
}
function ovShot() {
  const vs = ovVids();
  if (!vs.length) return;
  const n = vs.length, cols = n >= 5 ? 3 : (n >= 2 ? 2 : 1), rows = Math.ceil(n / cols);
  /* 每格 640×480: 六路 3 列时图宽 1920, 仪表带正好按 1920×84 原尺寸贴, 字不会糊; 单路 640 宽 → 带高 28 */
  const W = 640, H = 480;
  const totalW = W * cols;
  /* 截图与预览同款: 画面上方先铺一条 SEI 仪表带 (1920×84 基准等比缩到截图宽度), 再贴视频网格 */
  const hudH = Math.round(totalW * 84 / 1920);
  const hudCv = document.createElement('canvas');
  hudCv.width = 1920; hudCv.height = 84;
  const hudOk = !!(SEI_HUD && seiHudPaint((vs[0] && vs[0].currentTime) || 0, hudCv, Object.assign({}, SEI_LAYOUT, { clearBg: false })));
  const cv = document.createElement('canvas');
  cv.width = totalW; cv.height = hudH + H * rows;
  const ctx = cv.getContext('2d');
  if (hudOk) ctx.drawImage(hudCv, 0, 0, 1920, 84, 0, 0, totalW, hudH);
  vs.forEach((v, i) => {
    if (!v.videoWidth || !v.videoHeight) return;
    const dx = (i % cols) * W, dy = hudH + Math.floor(i / cols) * H;
    const vw = v.videoWidth, vh = v.videoHeight, boxAr = W / H, srcAr = vw / vh;
    let sw = vw, sh = vh, sx = 0, sy = 0;
    if (srcAr > boxAr) { sw = vh * boxAr; sx = (vw - sw) / 2; } else { sh = vw / boxAr; sy = (vh - sh) / 2; }
    try { ctx.drawImage(v, sx, sy, sw, sh, dx, dy, W, H); } catch (e) {}
  });
  const u = cv.toDataURL('image/jpeg', 0.92);
  /* iOS Safari 对 a.download 支持差: 直接开新窗口显示图片, 让用户长按保存 */
  if (/iPad|iPhone|iPod/.test(navigator.userAgent || '')) {
    const w = window.open('');
    if (w) w.document.write('<img src="' + u + '" style="max-width:100%;display:block">');
    try { toast('截图已生成, 长按图片可保存'); } catch (e) {}
    return;
  }
  const a = document.createElement('a');
  a.href = u;
  a.download = 'sentry_' + ((ovEv && ovEv.name) || 'shot') + '.jpg';
  a.click();
  try { toast('截图已保存到下载目录'); } catch (e) {}
}
function ovRenderCams(ev) {
  const el = document.getElementById('ovcams');
  if (!el) return;
  const groups = groupVideos((ev && ev.videos) || []);
  const base = groups.length ? groups[Math.min(ovClipIx, groups.length - 1)].vids
                             : ((ev && ev.videos) || []);
  const vs = camSort(base.slice()).filter(v => !OLD_CAR || (v.cam !== 'left_pillar' && v.cam !== 'right_pillar'));
  const bAll = document.getElementById('ovall'), bQuad = document.getElementById('ovquad');
  if (bAll) bAll.style.display = OLD_CAR ? 'none' : '';
  if (vs.length < 2) {
    el.innerHTML = ''; el.classList.remove('show');
    if (bAll) { bAll.classList.remove('on'); bAll.disabled = true; }
    if (bQuad) { bQuad.classList.remove('on'); bQuad.disabled = true; }
    return;
  }
  if (bAll) { bAll.disabled = false; bAll.classList.toggle('on', ovCamSel === 'all'); }
  if (bQuad) { bQuad.disabled = false; bQuad.classList.toggle('on', ovCamSel === 'quad'); }
  el.classList.add('show');
  el.innerHTML = vs.map(v => `<button class="${ovCamSel === (v.cam || '') ? 'on' : ''}" onclick="ovCam('${v.cam || ''}')">${camLabel(v.cam || '')}</button>`).join('');
}
function ovCam(c) {
  ovCamSel = c || 'all';
  if (OLD_CAR && OLD_CAR_HIDE.indexOf(ovCamSel) >= 0) ovCamSel = 'quad';
  if (ovEv) ovBuildGrid(ovEv, ovClipIx);
}
/* 点下载: 直接生成/复用六路合成并下载 mp4, 不再跳进播放器详情 */
async function ovDl(btn) {
  const card = btn && btn.closest ? btn.closest('.card') : null;
  const cat = (card && card.dataset.cat) || (ovEv && ovEv._cat) || 'SentryClips';
  const nm = (card && card.dataset.name) || (ovEv ? ovTarget(ovEv).name : '');
  const ev = displayEvents(ALL_CAT).find(x => (x._cat === cat) && (ovTarget(x).name === nm)) || ovEv;
  if (!ev || !nm) return;
  const old = btn ? btn.textContent : '';
  const busy = (txt, dis) => { if (!btn) return; btn.textContent = txt; btn.disabled = !!dis; };
  busy('合成中…', true);
  let jid = '';
  try {
    const r = await fetch('/api/stitch', { method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ cat: cat, name: nm, cams: ovCams(ev) }) });
    const d = await r.json().catch(() => ({ ok: false, error: '返回异常' }));
    if (!d || !d.ok) {
      busy((d && d.error) || '失败', false);
      setTimeout(() => busy(old, false), 2500);
      return;
    }
    jid = d.id;
    jobAdd(jid, (ev ? evTime(ev) : '') + (nm ? (ev ? ' · ' : '') + nm : ''));
  } catch (e) {
    busy('失败', false);
    setTimeout(() => busy(old, false), 2000);
    return;
  }
  const timer = setInterval(async () => {
    try {
      const s = await (await fetch('/api/stitch/status?id=' + encodeURIComponent(jid), { cache: 'no-store' })).json();
      if (s.state === 'running') { busy('合成 ' + (s.pct || 0) + '%', true); return; }
      clearInterval(timer);
      if (s.state === 'done') {
        jobDrop(jid);
        busy('下载中…', true);
        location.href = '/api/stitch/dl?id=' + encodeURIComponent(jid);
        setTimeout(() => busy(old, false), 1500);
      } else {
        jobDrop(jid);
        busy('失败', false);
        setTimeout(() => busy(old, false), 2000);
      }
    } catch (e) {}
  }, 1500);
}
/* 连续行程是逻辑聚合的假目录(没有 evs 字段): 从第一个视频的 url 反解真实缓存目录
   /media/<cat>/<name>/<file> -> cat/name, 总览封面与后端接口都靠它 */
function ovTarget(ev) {
  const v0 = (ev && ev.videos && ev.videos[0]) || null;
  let cat = (ev && ev._cat) || currentCat, name = (ev && ev.name) || '';
  const m = v0 && String(v0.url || '').match(/^\/media\/([^/]+)\/([^/]+)\//);
  if (m) { cat = decodeURIComponent(m[1]); name = decodeURIComponent(m[2]); }
  return { cat: cat, name: name };
}
/* 地点短名: 优先高德短名(街道/镇), 否则从完整地址里去掉门牌号, 太长只留核心地名 */
function locShort(md) {
  md = md || {};
  let s = md.short || '';
  if (!s) {
    s = md.street || '';
    if (s) {
      const cut = s.replace(/[A-Za-z]{0,2}\d+号.*$/, '').replace(/\d+号.*$/, '').trim();
      s = cut || s;
    }
  }
  if (!s) s = md.city || '';
  return s;
}

/* 高德地图: 有坐标就生成 marker 链接(手机上会直接唤起高德App) */
function amapHref(md) {
  md = md || {};
  if (!md.est_lat || !md.est_lon) return '';
  const nm = encodeURIComponent((md.city || '') + (md.street || '') || '特斯拉哨兵事件');
  return 'https://uri.amap.com/marker?position=' + md.est_lon + ',' + md.est_lat +
         '&name=' + nm + '&callnative=1';
}

/* 播放区标题: 只留紧凑时间, 地点/触发原因不再堆在顶栏 */
function ovTitle(ev) {
  const mm = (ev && ev.meta) || {};
  return fmtCompactTime(mm.timestamp, (ev && ev.name));
}
/* 卡片时间: 当年只写 26-11-24 22:51, 跨年补全年份; 没事件时间就从目录名取 */
function fmtCardTime(ts, name) {
  const m = String(ts || '').match(/^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})/);
  if (m) {
    const y = m[1] === String(new Date().getFullYear()) ? m[1].slice(2) : m[1];
    return y + '-' + m[2] + '-' + m[3] + ' ' + m[4] + ':' + m[5];
  }
  const n = String(name || '').match(/(\d{4})-(\d{2})-(\d{2})_(\d{2})-(\d{2})/);
  return n ? n[1].slice(2) + '-' + n[2] + '-' + n[3] + ' ' + n[4] + ':' + n[5] : fmtName(name || '');
}
/* 顶栏用的紧凑时间: 11.25 19:15 (省掉年份, 窄屏不跟地点挤在一起) */
function fmtCompactTime(ts, name) {
  const m = String(ts || '').match(/^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})/);
  if (m) return m[2] + '.' + m[3] + ' ' + m[4] + ':' + m[5];
  const n = String(name || '').match(/(\d{4})-(\d{2})-(\d{2})_(\d{2})-(\d{2})/);
  return n ? n[2] + '.' + n[3] + ' ' + n[4] + ':' + n[5] : fmtName(name || '');
}
/* 详情卡用的完整时间: 2026-11-25 19:15:45 */
function fmtFullTime(ts, name) {
  const m = String(ts || '').match(/^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2}))?/);
  if (m) return m[1] + '-' + m[2] + '-' + m[3] + ' ' + m[4] + ':' + m[5] + ':' + (m[6] || '00');
  const n = String(name || '').match(/(\d{4})-(\d{2})-(\d{2})_(\d{2})-(\d{2})-(\d{2})/);
  return n ? n[1] + '-' + n[2] + '-' + n[3] + ' ' + n[4] + ':' + n[5] + ':' + n[6] : (name || '—');
}
/* 精确到秒的时间 HH:MM:SS, 列表标题统一用它 */
function fmtHMS(ts, name) {
  const m = String(ts || '').match(/^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2}))/);
  if (m) return m[4] + ':' + m[5] + ':' + (m[6] || '00');
  const n = String(name || '').match(/_(\d{2})-(\d{2})-(\d{2})/);
  return n ? n[1] + ':' + n[2] + ':' + n[3] : '';
}
function ovStopAll() {
  ovCancelPending();          /* 停播也要作废待触发的开播/换档回调, 否则它会落到下一条记录上 */
  ovWantPlay = false; ovStallAt = 0;
  if (ovTimer) { clearInterval(ovTimer); ovTimer = null; }
  /* 只停播放、不删节点: 6 个格子常驻复用, 换事件只换 src, 不会重建 DOM 而闪白 */
  const g = document.getElementById('ovgrid');
  if (!g) return;
  [...g.querySelectorAll('video')].forEach(v => {
    try { v.pause(); v.removeAttribute('src'); v.load(); } catch (e) {}
    v._base = ''; v._qswapped = false;
  });
  [...g.querySelectorAll('.ovcell')].forEach(c => { c.style.display = 'none'; });
}
/* 切换播放画质: 只换当前 6 路的 src, 保留播放进度; 新档位立刻排进服务端转码队列 */
function ovSetQuality(q, opts) {
  opts = opts || {};
  const _vs0 = ovVids();
  if (_vs0.length && _vs0[0]._composite && q !== '360p' && q !== '480p') q = '360p';
  ovQ = q;
  ovResetNoProg(); ovNoProgReloads = 0;
  if (!opts.keepFail) ovQFail = [];
  try { if (opts.persist !== false) localStorage.setItem('ovq', q); } catch (e) {}
  const btn = document.getElementById('ovq');
  if (btn) { btn.textContent = ovQLabel(q); btn.classList.toggle('hi', q !== '360p'); }
  /* 合成播放器按 compositeQ()->effQ()->curQ 取档; 只改 ovQ 会让下一段跳回旧清晰度。 */
  curQ = q;
  try { localStorage.setItem(Q_STORE_KEY, curQ); } catch (e) {}
  const vs = ovVids();
  if (!vs.length) return;
  const gen = ovGen;   /* 连点换档时, 旧档位的延迟 src 赋值必须作废 */
  const at = vs[0]._composite ? 0 : (vs[0].currentTime || 0), playing = !vs[0].paused;
  ovBadge(ovQLabel(q) + (opts.auto ? ' 自动切换中…' : ' 切换中…'));
  /* 某一路一直不 loadedmetadata(转码没生成/网络卡)时不能永远挂在"切换中" */
  let left = vs.length;
  const watchdog = setTimeout(() => {
    if (left <= 0 || gen !== ovGen) return;
    /* 还没拿到 metadata 的先主动重开一次请求, 别只弹提示把恢复动作交给用户 */
    vs.forEach(v => { if (v.readyState < 1) ovKickVid(v); });
    ovBadge(q + ' 部分画面未就绪, 点此重试', true, () => ovSetQuality(q, { persist: false, keepFail: true }));
  }, 12000);
  vs.forEach((v, i) => {
    const go = () => {
      if (gen !== ovGen || !v.isConnected) return;
      /* 换档后仍是 20 秒预缓冲, 播到点时再自动换完整档 (ovSyncOn 会读 ovQ 用新档换) */
      v._qswapped = false;
      try { v.pause(); } catch (e) {}
      ovHoldFrame(v.parentElement); v._hasFrame = false;
      v.parentElement.classList.remove('playing', 'frame');
      v._pendingAt = at; v._srcAt = Date.now(); v._retryN = 0; v._qNoteDone = false;
      v.src = v._base + (v._base.indexOf('?') >= 0 ? '&' : '?') + 'q=' + q + '&preview=' + PREV_SEC;
      /* 明确 load(): 暂停态+换源时浏览器会延后取流, 六格里可能只有一路真的去拉。
         这里强制每一路立即开始, 不必等用户再点一次播放 */
      try { v.load(); } catch (e) {}
      const kick = setTimeout(() => { if (v.readyState < 1) { try { v.load(); } catch (e) {} ovKickVid(v); } }, 7000 + i * 300);
      v.addEventListener('loadedmetadata', function h() {
        v.removeEventListener('loadedmetadata', h);
        clearTimeout(kick);
        if (gen !== ovGen) return;
        try { v.currentTime = Math.min(at, Math.max(0, (v.duration || 0) - 0.3)); } catch (e) {}
        try { v.playbackRate = ovRateVal; } catch (e) {}
        if (playing || ovWantPlay) v.play().catch(() => {});
        if (--left <= 0) { clearTimeout(watchdog); ovModeSync(); }
      });
      v.addEventListener('error', function eh() { v.removeEventListener('error', eh); if (v.readyState < 1) ovKickVid(v); });
    };
    /* 六路不要同一毫秒一起发请求: 错开 250ms, 让前面几路先拿到 metadata */
    if (i) setTimeout(go, i * 250); else go();
  });
  try { if (!vs.some(v => v._composite)) fetch('/api/kick', { method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ paths: vs.map(v => v._base), q: q }) }).catch(() => {}); } catch (e) {}
  ovWatchVariants(gen, q);
}
/* 总览换了非原画档: 派生档转好后原地热切, 不靠 duration 猜(原画也是 60 秒) */
function ovWatchVariants(gen, q) {
  const vs = ovVids().filter(v => !v._composite && v._base);
  if (!vs.length || q === 'orig') return;
  let tries = 0;
  const tick = () => {
    if (gen !== ovGen || ovQ !== q) return;
    if (++tries > 150) return;
    const live = vs.filter(v => v.isConnected);
    if (!live.length) return;
    fetch('/api/variant_state?u=' + encodeURIComponent(live[0]._base) + '&q=' + encodeURIComponent(q), {cache: 'no-store'})
      .then(r => r.json()).then(d => {
        if (gen !== ovGen || ovQ !== q) return;
        if (!(d && d.ok && d.full)) { setTimeout(tick, 2000); return; }
        live.forEach(v => {
          if (!v.isConnected) return;
          const at = v.currentTime || 0, playing = !v.paused;
          v._qswapped = true;
          v.src = v._base + (v._base.indexOf('?') >= 0 ? '&' : '?') + 'q=' + q + '&hot=1&t=' + Date.now();
          v.addEventListener('loadedmetadata', () => {
            try { v.currentTime = Math.min(at, Math.max(0, (v.duration || 0) - 0.3)); } catch (e) {}
            if (playing) v.play().catch(() => {});
          }, { once: true });
        });
        ovBadge(ovQLabel(q) + ' 已就绪');
      }).catch(() => setTimeout(tick, 2000));
  };
  setTimeout(tick, 2500);
}
function ovCycleQ() {
  const vs = ovVids();
  const comp = !!(vs.length && vs[0]._composite);
  const list = comp ? ['360p', '480p'] : ['360p', '480p', '720p', '1080p', 'orig'];
  const i = list.indexOf(ovQ);
  ovSetQuality(list[(i < 0 ? 0 : i + 1) % list.length]);
}
/* 合成格未播放时的占位: 把 6 路各自的缩略图按 3x2 拼起来(和真实合成画面同布局),
   每张做高斯模糊, 不露出原始首帧, 也不放播放键 */
function ovCoverSix(cov, vids) {
  if (!cov || !vids || !vids.length) return;
  const key = vids.map(v => v.url.split('/').pop()).join('|');
  if (cov.dataset.key === key && cov.querySelector('.cov6img')) return;
  cov.dataset.key = key;
  cov.innerHTML = '';
  /* 一次拼图请求覆盖 6 格; 不再让 6 个 video 格各打三次 /thumb 把连接池占满 */
  try {
    const ps = vids[0].url.split('?')[0].split('/');
    if (ps[2] && ps[3]) {
      const img = document.createElement('img'); img.className = 'cov6img'; img.alt = '';
      img.loading = 'lazy';
      img.src = '/api/ovthumb?cat=' + encodeURIComponent(ps[2]) + '&name=' + encodeURIComponent(ps[3]);
      img.onerror = function () { img.style.visibility = 'hidden'; };
      cov.appendChild(img);
    }
  } catch (e) {}
}
function ovBuildGrid(ev, ix, keepHold) {
  const g = document.getElementById('ovgrid');
  if (!g) return;
  /* 换段前先断掉上一批 6 条 Range 请求: HTTP/1.1 同域只有 6 条连接,
     不断开的话新片段请求会排在旧连接后面, 表现为点了要等好几秒才动 */
  [...g.querySelectorAll('video')].forEach(v => {
    try { v.pause(); v.removeAttribute('src'); v.load(); } catch (e) {}
  });
  ovClipIx = ix || 0;
  ovResetNoProg(); ovLastDowngradeAt = 0; ovNoProgReloads = 0; ovNoFrameHinted = false;
  const nativeVids = ovPickVids(ev, ix);
  /* 哨兵事件的触发机位: 只用来给原生那几路的机位标签标红, 合成格不参与 */
  const trigCam = (ev && ev.meta && ev.meta.camera != null && isSentryEv(ev.meta))
    ? (CAM_IDX[+ev.meta.camera] || '') : '';
  const compOn = wantComposite(nativeVids.length);
  let vids = nativeVids;
  if (compOn) {
    /* 合成播放器在总览里也只占一个 vcell: 服务端拼好整条, 前端只解码一条流 */
    vids = [{ cam: 'all', url: compositeBase(nativeVids), _composite: true, _nativeN: nativeVids.length }];
  }
  /* 换记录/换分钟段: 上一段的冻结帧必须清掉。
     六个格子是复用的, 不清就会把上一条记录的画面继续盖在新片段上 (看起来像放错视频) */
  try {
    const evKey = ((ev && ev._cat) || '') + '/' + ((ev && ev.name) || '');
    if (g.dataset.evKey !== evKey) {
      g.dataset.evKey = evKey;
      compositeFallback = false;   /* 换一条记录允许重新试服务端合成, 不因上一条超时就永远退回六路 */
    }
    const key0 = evKey + '#' + (ix || 0) + '#' + ((vids[0] && vids[0].url) || '');
    if (g.dataset.clipKey !== key0) {
      g.dataset.clipKey = key0;
      [...g.querySelectorAll('.ovcell')].forEach(c => {
        if (keepHold) return;   /* 无缝续播: 新段首帧就绪前保留上一段最后一帧, 不要露出黑底 */
        c.classList.remove('hold');
        const fz = c.querySelector('.ovfreeze');
        if (fz) fz.removeAttribute('src');
      });
    }
  } catch (e) {}
  g.classList.toggle('one', vids.length === 1);
  g.classList.toggle('quad', vids.length === 4);
  /* 固定 6 格复用: 第一次建节点, 之后只换 src 和标签 */
  let cells = [...g.querySelectorAll('.ovcell')];
  while (cells.length < 6) {
    const cell = document.createElement('div'); cell.className = 'ovcell';
    const vid = document.createElement('video');
    vid.muted = true; vid.defaultMuted = true; vid.playsInline = true; vid.preload = 'auto';
    vid.setAttribute('playsinline', ''); vid.setAttribute('webkit-playsinline', 'true');
    cell.appendChild(vid);
    attachDbg(cell, vid);
    /* A-4.1: 合成单格专用隐藏 B 解码器; 六路原生时保持空置, 避免 12 个解码器 */
    const nvid = document.createElement('video');
    nvid.muted = true; nvid.defaultMuted = true; nvid.playsInline = true; nvid.preload = 'auto';
    nvid.setAttribute('playsinline', ''); nvid.setAttribute('webkit-playsinline', 'true');
    nvid.className = 'ovnext'; nvid._next = true;
    cell.appendChild(nvid);
    cell._nextVid = nvid;
    /* 加载/缓冲/未自动播放时: 该路缩略图高斯模糊垫底 */
    const cov = document.createElement('div'); cov.className = 'ovcover';
    const cbg = document.createElement('img'); cbg.className = 'ovcoverbg'; cbg.alt = '';
    cov.appendChild(cbg);
    cell.appendChild(cov);
    const fz = document.createElement('img'); fz.className = 'ovfreeze'; fz.alt = '';
    cell.appendChild(fz);
    ['playing','waiting','emptied','pause','ended','loadeddata','seeked','timeupdate']
      .forEach(en => vid.addEventListener(en, ovCoverSync));
    /* 每个 video 节点只绑一次: 换档/重试重新挂 src 后, metadata 一到就落到待播位置并接着播,
       不依赖某一次 ovSetQuality 里的临时回调 (那个回调一旦错过就再也播不起来) */
    if (!vid._metaBound) {
      vid._metaBound = true;
      vid.addEventListener('loadedmetadata', function () {
        const at = vid._pendingAt;
        if (at != null) {
          try { vid.currentTime = Math.min(at, Math.max(0, (vid.duration || 0) - 0.3)); } catch (e) {}
        }
        try { vid.playbackRate = ovRateVal; } catch (e) {}
        if (ovWantPlay) vid.play().catch(() => {});
      });
    }
    /* 卡顿发生的瞬间, 视频元素里还是最后一帧: 先抓成图盖住, 免得浏览器自己变黑/变白 */
    ['waiting', 'stalled'].forEach(en => vid.addEventListener(en, () => ovHoldFrame(cell)));
    vid._ovCompBound = true;
    /* 合成段播完: 优先用隐藏 B 直接换, 不重建网格; 没就绪才退化成重建 */
    vid.addEventListener('ended', () => {
      ovHoldFrame(cell);
      if (vid._composite) ovCompositeAdvance(cell, vid);
    });
    const lb = document.createElement('span'); lb.className = 'ovcam';
    cell.appendChild(lb);
    g.appendChild(cell); cells.push(cell);
  }
  ovQFail = [];
  cells.forEach((c, i) => {
    const vid = c.querySelector('video'), lb = c.querySelector('.ovcam');
    const nvid = [...c.querySelectorAll('video')].find(v => v._next)
      || c.querySelector('.ovnext');
    if (nvid) {
      c._nextVid = nvid;
      /* 每次重建先清掉上一轮的隐藏预取源; 只有合成单格才在稍后重新挂下一段 */
      try { nvid.pause(); nvid.removeAttribute('src'); nvid.load(); } catch (e) {}
      nvid._base = ''; nvid._next = true; nvid._composite = false;
      nvid._preloadFor = -1;
      nvid.style.opacity = '0';
    }
    if (i < vids.length) {
      const v = vids[i];
      const isComp = !!v._composite;
      c.style.display = '';
      if (lb) {
        lb.textContent = isComp ? '合成' : camLabel(v.cam || '');
        lb.classList.toggle('trig', !isComp && !!trigCam && (v.cam || '') === trigCam);
      }
      const cov = c.querySelector('.ovcover');
      if (cov) {
        cov.style.display = '';
        if (isComp) ovCoverSix(cov, nativeVids);
      }
      /* 占位底图: 该路自己的缩略图 (/thumb/ 与 /media/ 同路径), 高斯模糊后作为占位画面 */
      if (!isComp) {
        const cbg = c.querySelector('.ovcoverbg');
        /* 缩略图多帧兜底: t=1 不行退 t=2, 再不行 t=3; 同时给 video 挂 poster,
           这样 iOS/飞书内嵌浏览器在数据没到时画的是这张图, 而不是那个大播放键 */
        /* 只用一张事件拼图做底, 不再每格请求 /thumb?t=1/2/3; 6 格 ×3 请求会塞满
           HTTP/1.1 的 6 条连接, 把真正的视频流挤到后面, 页面看起来就是一直转圈。 */
        if (cbg) { cbg.style.display = 'none'; cbg.removeAttribute('src'); }
        try { vid.removeAttribute('poster'); } catch (e) {}
        /* 这一路自己的缩略图还没生成时, 先用列表里那张六格封面垫底: 冷启动也不会是一块纯黑 */
        try {
          const ps = v.url.split('?')[0].split('/');
          if (cov && ps[2] && ps[3]) {
            cov.style.backgroundImage = "url('/api/ovthumb?cat=" + encodeURIComponent(ps[2]) +
              "&name=" + encodeURIComponent(ps[3]) + "')";
          }
        } catch (e) {}
        /* 不再预取 t=2/t=3: 原片抽帧慢时只会把连接和 CPU 全占住 */
      }
      vid._base = v.url; vid._qswapped = false; vid._composite = isComp;
      vid._compAdvance = false;
      vid._nativeN = isComp ? (+v._nativeN || 0) : 0;
      vid._hasFrame = false;   /* 换段/换源后重新等首帧, 出过画面才停帧 */
      vid._srcAt = Date.now(); vid._retryN = 0; vid._pendingAt = null;
      const src = isComp ? (v.url + '&q=' + compositeQ(+v._nativeN || 0))
        : (v.url + (v.url.indexOf('?') >= 0 ? '&' : '?') + 'q=' + ovQ + '&preview=' + PREV_SEC);
      if (vid.getAttribute('src') !== src) {
        try { vid.pause(); } catch (e) {}
        vid.src = src;
        try { vid.load(); } catch (e) {}
        if (isComp) {
          const cg = ovGen;
          setTimeout(() => {
            if (cg !== ovGen || !vid.isConnected || !vid._composite || vid._compHinted) return;
            if (vid.readyState < 1 && !compositeFallback) {
              vid._compHinted = true;
              ovBadge('合成 20 秒无画面, 可切六路原生', true,
                () => { ovSaveMode('native'); compositeFallback = true; ovBuildGrid(ovEv, ovClipIx); });
              try { toast('服务端合成 20 秒没有画面, 建议手动切回六路原生'); } catch (e) {}
            }
          }, 20000);
        }
      } else {
        try { vid.currentTime = 0; } catch (e) {}
      }
    } else {
      c.style.display = 'none';
      try { vid.pause(); vid.removeAttribute('src'); vid.load(); } catch (e) {}
      vid._base = ''; vid._qswapped = false; vid._composite = false;
    }
  });
  if (vids.length) { ovModeSync(); setTimeout(ovModeSync, 900); setTimeout(ovModeSync, 2600); }
  else { ovBadge('没有可播放的画面', false); }
  /* 时间轴: 段数用于把进度条拉成整条视频的总长 */
  ovTL.n = groupVideos((ev && ev.videos) || []).length || 1;
  ovRenderClips(ev, ix || 0);
  const oseek = document.getElementById('ovseek');
  if (oseek) {
    oseek.disabled = compOn;   /* 合成实时流第一版不支持任意拖动 */
    oseek.title = compOn ? '服务端合成: 第一版只支持连续播放' : '';
  }
  ovClock(0, 0);            /* 一进播放页就按"段数×时长"把进度条拉到整条总长 */
  ovRenderCams(ev);
  if (vids.length) {
    ovMask(false);          /* 不再压"加载中"遮罩; 占位层负责加载/缓冲画面 */
    if (OPEN_AUTOPLAY || ovWantPlay) ovPlayAll();   /* 关掉自动播放时停在模糊占位; 但已经在播的切段要接着播 */
    if (!compOn) {
      try { fetch('/api/kick', { method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ paths: vids.map(v => v.url), q: effQ(vids.length),
          sid: playbackSid || '' }) }).catch(() => {}); } catch (e) {}
    }
  } else {
    ovMask(true, '没有可播放的画面', '这条事件没有视频文件');
  }
  ovCoverSync();
}
let ovPlayPending = null;
function ovPlayAll() {
  ovWantPlay = true;
  ovResetNoProg(); ovNoProgReloads = 0;
  const gen = ovGen;
  /* 跨段拖动切过来的: 落到目标时间点, 不要又被重置回 0 */
  const at = (ovPendingSeek != null) ? ovPendingSeek : 0;
  if (ovPlayPending) { try { ovPlayPending(); } catch (e) {} ovPlayPending = null; }
  const vs = ovVids();
  if (!vs.length) return;
  vs.forEach(v => { try { v.currentTime = at; } catch (e) {} v.muted = true;
    try { v.playbackRate = ovRateVal; } catch (e) {} });
  ovSyncOn();
  /* 六路全部解码就绪再统一开播: 没加载完先停在模糊占位, 避免某路没解码好就播导致播放失败/不同步 */
  const ready = v => v.readyState >= 3;
  let started = false, timer = null;
  const cleanup = () => {
    vs.forEach(v => { v.removeEventListener('canplay', onReady); v.removeEventListener('canplaythrough', onReady); });
    if (timer) { clearTimeout(timer); timer = null; }
    ovPlayPending = null;
  };
  const startAll = () => {
    if (started || gen !== ovGen) return; started = true; cleanup();
    const seekTo = (ovPendingSeek != null) ? ovPendingSeek : null;
    vs.forEach(v => {
      const cur = v.currentTime || 0;
      /* 关键: 兜底晚到时自愈可能已经把画面播起来了(进度已到 5~6s),
         这时再设 currentTime=0 就是用户看到的"退回开头"。
         只有用户明确拖动、或还停在落点之前, 才设一次进度。 */
      if (seekTo != null || cur < at - 0.4) {
        try { v.currentTime = (seekTo != null ? seekTo : at); } catch (e) {}
      }
      v.play().catch(() => {});
    });
    ovPendingSeek = null;
    ovCoverSync();
  };
  const onReady = () => { if (gen === ovGen && vs.every(ready)) startAll(); };
  if (vs.every(ready)) { startAll(); return; }
  /* 每路就绪就先播, 不再等六路全部 readyState>=3; 一路慢不再拖黑整个网格 */
  vs.forEach(v => {
    const one = () => { if (gen === ovGen && ovWantPlay && v.readyState >= 2 && v.paused) v.play().catch(() => {}); };
    v.addEventListener('canplay', one, { once: true });
    v.addEventListener('loadeddata', one, { once: true });
    v.addEventListener('canplay', onReady); v.addEventListener('canplaythrough', onReady);
  });
  ovPlayPending = cleanup;
  timer = setTimeout(startAll, 3000);   /* 3 秒后先把已就绪的先播, 不等一路卡住整组 */
}
function ovSyncOn() {
  if (ovTimer) return;
  ovTimer = setInterval(() => {
    const vs = ovVids();
    if (!vs.length) return;
    const main = vs[0];
    /* 跨段拖动: 新段加载好后落到段内时间点 */
    if (ovPendingSeek != null && main && main.duration) {
      const p = ovPendingSeek; ovPendingSeek = null;
      vs.forEach(v => { try { v.currentTime = p; } catch (e) {} });
    }
    /* 8 秒无进度看门狗: currentTime 不动时先降档, 360p 仍卡再重载当前段。
       手动锁定 720p 也会降, 因为这里只在已经播不动时兜底。 */
    if (main) {
      const now = Date.now();
      ovNoteActualQ(main);
      /* 任一路换源后一直没有 metadata: 主动重开请求 (最多两次), 不等用户点 */
      vs.forEach(v => { if (v.readyState < 1) ovKickVid(v); });
      const progressing = ovWantPlay && !main.paused && !main.ended && !main.seeking &&
        !ovSwapping && ovPendingSeek == null && !ovAutoLock;
      if (progressing) {
        const ct = main.currentTime || 0;
        if (!ovLastProgT || Math.abs(ct - ovLastProgT) > 0.02 || ct < ovLastProgT - 0.5) {
          ovLastProgT = ct; ovNoProgAt = now; ovNoProgReloads = 0;
        } else if (!ovNoProgAt) {
          ovNoProgAt = now;
        }
        if (ovNoProgAt && now - ovNoProgAt >= 12000 && now - ovLastDowngradeAt > 30000) {
          ovLastDowngradeAt = now; ovNoProgAt = now;
          ovNoProgressRecover();
        }
      } else {
        ovResetNoProg();
      }
      /* 选了高档但一直没画面(1080p 还没转好/原画太大): 14 秒只提示可切换的下一档,
         绝不替用户换档; 和"卡住没进度"是两件事: 这里连第一帧都没有 */
      if (ovWantPlay && !ovSwapping && ovPendingSeek == null && !ovAutoLock && !main.videoWidth) {
        if (!ovNoFrameAt) ovNoFrameAt = now;
        else if (now - ovNoFrameAt >= 14000 && now - ovLastDowngradeAt > 30000) {
          const nq0 = ovSuggestQ(ovQ);
          if (nq0 && ovQFail.indexOf(ovQ) < 0) {
            ovQFail.push(ovQ);
            ovLastDowngradeAt = now; ovNoFrameAt = 0;
            /* 只提示可切换, 不替用户换档 */
            ovBadge(ovQLabel(ovQ) + ' 迟迟没画面, 可切 ' + ovQLabel(nq0), true,
              () => ovSetQuality(nq0, { persist: false, keepFail: true }));
            if (!ovNoFrameHinted) {
              ovNoFrameHinted = true;
              try { toast(ovQLabel(ovQ) + ' 迟迟没有画面, 建议手动切到 ' + ovQLabel(nq0)); } catch (e) {}
            }
          } else {
            /* 已经是最低档 360p 仍没画面: 别只重置计时干等, 给可点重试并提示 */
            ovBadge('360p 仍无画面, 点此重试', true, () => { ovNoFrameAt = 0; ovReloadCurrent(); });
            if (!ovNoFrameHinted) {
              ovNoFrameHinted = true;
              try { toast('当前片段 360p 也转不出来, 已停在缩略图; 点右上角提示可重试'); } catch (e) {}
            }
            ovNoFrameAt = now;
          }
        }
      } else {
        ovNoFrameAt = 0;
      }
    }
    /* 播完这一分钟: 自动接下一段 (画面、遥测、进度条一起换), 不用再点片段按钮。
       合成流 duration 是边播边长的, 不能用"接近 duration"判段尾, 只认 ended(服务端吐完关闭)。 */
    const segDone = main && (main._composite
      ? (main.ended && !main._compAdvance)
      : (main.duration > 0 && (main.ended ||
         (main.duration > PREV_SEC + 2 && main.currentTime >= main.duration - 0.25))));
    if (!ovAutoLock && segDone) {
      const groups = groupVideos((ovEv && ovEv.videos) || []);
      if (ovClipIx + 1 < groups.length) {
        ovAutoLock = true;
        ovClip(ovClipIx + 1, true);
        setTimeout(() => { ovAutoLock = false; }, 2500);
      }
    }
    vs.forEach((v, i) => {
      if (i === 0 || !v.duration || v.seeking) return;
      if (Math.abs((v.currentTime || 0) - (main.currentTime || 0)) > 0.45) {
        try { v.currentTime = main.currentTime || 0; } catch (e) {}
      }
      if (main.paused && !v.paused) { try { v.pause(); } catch (e) {} }
      if (!main.paused && v.paused && main.currentTime > 0.2) v.play().catch(() => {});
    });
    /* 意外停播自愈: 切段/换档/完整档还没转好时, 主路会停在暂停态不动。
       只要用户没主动点暂停(ovWantPlay), 停住超过 1.2 秒就自动接着播, 不用人再点一次 */
    if (ovWantPlay && main && !ovAutoLock && !ovSwapping && ovPendingSeek == null) {
      if (main.paused && !main.ended) {
        if (!ovStallAt) ovStallAt = Date.now();
        else if (Date.now() - ovStallAt > 1200) {
          ovStallAt = 0;
          if (main.error || main.networkState === 3) {   /* 源加载失败: 只提示, 不替用户换档, 同档重挂 */
            const nq = ovSuggestQ(ovQ);
            if (nq && ovQFail.indexOf(ovQ) < 0) {
              ovQFail.push(ovQ);
              ovBadge(ovQLabel(ovQ) + ' 加载失败, 可切 ' + ovQLabel(nq), true,
                () => ovSetQuality(nq, { persist: false, keepFail: true }));
              if (!ovNoFrameHinted) {
                ovNoFrameHinted = true;
                try { toast(ovQLabel(ovQ) + ' 播不出来, 建议手动切到 ' + ovQLabel(nq)); } catch (e) {}
              }
            }
            const keep = main.currentTime || 0;          /* 记住进度, 重挂后落回原处, 不退回开头 */
            try {
              main.addEventListener('loadedmetadata', () => {
                try { main.currentTime = Math.min(keep, Math.max(0, (main.duration || 0) - 0.3)); } catch (e) {}
              }, { once: true });
              ovHoldFrame(main.parentElement); main._hasFrame = false;
              main.parentElement.classList.remove('playing', 'frame');
              main.src = main._base + (main._base.indexOf('?') >= 0 ? '&' : '?') + 'q=' + ovQ + '&t=' + Date.now();
            } catch (e) {}
          }
          vs.forEach(v => { try { v.playbackRate = ovRateVal; } catch (e) {} v.play().catch(() => {}); });
        }
      } else ovStallAt = 0;
    }
    /* 预缓冲只覆盖 PREV_SEC 秒: 到点给每路换成 360p 完整档, 接着当前位置继续播;
       完整档还没转好(duration 仍是 20 秒)就隔 2.5 秒再试, 最多 8 次 */
    if (!main._composite && !main._qswapped && main.currentTime > Math.max(8, PREV_SEC - 5)) {
      main._qswapped = true;
      ovSwapFull(0);
    }
    ovCoverSync();
  }, 400);
}
function ovSwapFull(tries) {
  const vs = ovVids();
  if (!vs.length) return;
  const gen = ovGen;
  if (ovSwapRetry) { clearTimeout(ovSwapRetry); ovSwapRetry = null; }
  if (ovSwapGuard) { clearTimeout(ovSwapGuard); ovSwapGuard = null; }
  const main = vs[0], at = main.currentTime || 0;
  const six = vs.length >= 5;
  /* 六路短片段(30s)的 360p 预览就是整条, 不要为了“完整档”再换 720p/4K,
     一到 25s 就换大文件正是六路同时卡在缓冲的主要原因。 */
  if (six && (main.duration || 0) <= PREV_SEC + 2) {
    main._qswapped = true;
    return;
  }
  const swapQ = six ? '360p' : ovQ;
  ovSwapping = true;
  let pending = vs.length, doneFlag = false;
  const finish = () => {
    if (doneFlag || gen !== ovGen) return;
    doneFlag = true;
    ovSwapping = false;
    ovSwapGuard = null;
    if ((main.duration || 0) <= PREV_SEC + 2 && tries < 8) {
      ovBadge('转码中');
      ovSwapRetry = setTimeout(() => {
        ovSwapRetry = null;
        if (gen === ovGen) ovSwapFull(tries + 1);   /* 换过记录就作废, 不去动新记录的进度 */
      }, 2500);
    }
  };
  /* 某一路加载失败也不能一直等: 8 秒兜底收尾 */
  ovSwapGuard = setTimeout(finish, 8000);
  const done = () => { if (--pending <= 0) finish(); };
  vs.forEach(v => {
    try { v.pause(); } catch (e) {}
    ovHoldFrame(v.parentElement); v._hasFrame = false;
    v.parentElement.classList.remove('playing', 'frame');
    v.src = v._base + (v._base.indexOf('?') >= 0 ? '&' : '?') + 'q=' + swapQ +
      (six ? '&preview=' + PREV_SEC : '') + '&t=' + Date.now();
    v.addEventListener('loadedmetadata', () => {
      if (gen !== ovGen) return;
      try { v.currentTime = Math.min(at, Math.max(0, (v.duration || 0) - 0.5)); } catch (e) {}
      try { v.playbackRate = ovRateVal; } catch (e) {}
      v.play().catch(() => {});
      done();
    }, { once: true });
    /* 完整档还没转好时可能直接加载失败: 也要走 done, 交给上面的重试/自愈, 不能停在暂停态 */
    v.addEventListener('error', () => { done(); }, { once: true });
  });
}
function ovPlayToggle() {
  const vs = ovVids();
  if (!vs.length) { if (ovEv) ovOpen(ovEv); return; }
  const main = vs[0];
  if (main.paused) {
    ovWantPlay = true; ovStallAt = 0; ovResetNoProg();
    /* 已经播到末尾再点播放: 从头来, 否则 play() 会立刻又结束 */
    const ended = main.ended || (main.duration && main.currentTime >= main.duration - 0.3);
    const t = ended ? 0 : (main.currentTime || 0);
    vs.forEach(v => { try { v._qswapped = false; v.currentTime = t; } catch (e) {} v.play().catch(() => {}) ; });
    ovSyncOn();
  } else {
    ovWantPlay = false; ovStallAt = 0; ovResetNoProg();   /* 用户主动暂停: 自愈不能跟用户抢 */
    vs.forEach(v => { try { v.pause(); } catch (e) {} });
  }
}
function ovSyncBtn() {
  const v = ovVids()[0], b = document.getElementById('ovpp');
  if (b) b.textContent = (v && !v.paused) ? '⏸' : '▶';
}
/* 占位显隐: 主路真正在播才揭开, 加载/缓冲/暂停/未自动播放都露出模糊画面 */
/* 把该格当前画面冻成一张图, 换源/卡顿时盖上去: 用户要求永远是"上一帧", 绝不黑屏/露播放键 */
function ovHoldFrame(cell) {
  const v = cell.querySelector('video');
  const img = cell.querySelector('.ovfreeze');
  if (!v || !img) return;
  if (!v.videoWidth || v.readyState < 2) return;   /* 还没有画面就什么都不冻, 免得冻出破图 */
  try {
    const cv = document.createElement('canvas');
    cv.width = v.videoWidth; cv.height = v.videoHeight;
    cv.getContext('2d').drawImage(v, 0, 0, cv.width, cv.height);
    img.src = cv.toDataURL('image/jpeg', 0.7);
    cell.classList.add('hold');
  } catch (e) {}
}
function ovCoverSync() {
  const g = document.getElementById('ovgrid');
  if (!g) return;
  const main = ovVids()[0];
  const playing = !!(main && !main.paused && !main.ended && main.readyState >= 3);
  g.classList.toggle('playing', playing);
  /* 关键: 逐格标记。
     - 已经出过画面的那一路: 只保留它自己的上一帧(不加模糊、不盖缩略图);
     - 从没出过画面的那一路: 才盖模糊缩略图, 免得露出浏览器的白色播放键 */
  g.querySelectorAll('.ovcell').forEach(c => {
    const v = c.querySelector('video');
    if (!v) return;
    /* 换源瞬间 readyState 会掉到 0: 这时不能再当"有帧", 否则占位不盖、只剩黑屏 */
    if (v.readyState >= 2 && v.videoWidth) v._hasFrame = true; else v._hasFrame = false;
    const playing = !!( !v.paused && !v.ended && v.readyState >= 3);
    c.classList.toggle('playing', playing);
    c.classList.toggle('frame', !!v._hasFrame);
    if (playing) c.classList.remove('hold');   /* 真播起来了才撤掉冻结帧 */
  });
}
function ovSeek(val) {
  const vs = ovVids(), main = vs[0];
  if (!main) return;
  /* 进度条是整条视频的总长: 拖到别的分钟就切段再落到段内位置。
     六路预览每段 30s, 不能再用 60s 兜底, 否则所有落点都被算到段尾并回跳。 */
  const sixView = vs.length >= 5;
  const segDur = ovTL.dur || ((sixView && main.duration > 2) ? main.duration : ((main.duration && main.duration > PREV_SEC + 2) ? main.duration : 60));
  const n = ovTL.n || 1, total = segDur * n;
  const gt = total * (+val / 1000);
  const idx = Math.max(0, Math.min(n - 1, Math.floor(gt / segDur)));
  const local = Math.max(0, Math.min(segDur - 0.1, gt - idx * segDur));
  if (idx !== ovClipIx) {
    ovPendingSeek = local; updateHud(local);
    clearTimeout(ovSeekTimer);                 // 拖动中别反复重建六路, 停手 120ms 再切段
    ovSeekTimer = setTimeout(() => { if (ovPendingSeek != null) ovClip(idx); }, 120);
    return;
  }
  /* 又拖回当前段: 撤销还在排队的那次跨段切换, 否则 120ms 后会被甩到别的分钟 */
  ovPendingSeek = null;
  clearTimeout(ovSeekTimer);
  vs.forEach(v => { try { v.currentTime = local; } catch (e) {} });
  updateHud(local);
}
function ovRate() {
  const rates = [0.5, 1, 2];
  ovRateTo(rates[(rates.indexOf(ovRateVal) + 1) % rates.length] || 1);
}
function ovFull() {
  const fs = document.fullscreenElement || document.webkitFullscreenElement;
  if (fs) { try { (document.exitFullscreen || document.webkitExitFullscreen).call(document); } catch (e) {} return; }
  const pl = document.getElementById('ovplay');
  if (!pl) return;
  const lockLand = () => { try { if (screen.orientation && screen.orientation.lock) screen.orientation.lock('landscape').catch(() => {}); } catch (e) {} };
  try {
    if (pl.requestFullscreen) pl.requestFullscreen().then(lockLand).catch(() => {});
    else if (pl.webkitRequestFullscreen) { pl.webkitRequestFullscreen(); lockLand(); }
  } catch (e) {}
}
/* 竖屏/横屏切换: 有些内置浏览器(飞书/微信/Edge)压根不给全屏 API, 这时用旋转把画面摆成横屏 */
function ovRot() {
  const pl = document.getElementById('ovplay');
  if (!pl) return;
  const land = !pl.classList.contains('rot-land');
  pl.classList.toggle('rot-land', land);
  const b = document.getElementById('ovrot');
  if (b) b.textContent = land ? '竖屏' : '横屏';
  if (land) { try { window.scrollTo(0, 0); } catch (e) {} }
  seiHudForce();
}
/* 全屏退出解锁方向; 横屏锁不支持时(如 iOS)竖屏全屏旋转播放器模拟横屏; 控制条始终留在底部 */
let ovFsHideTimer = null;
function ovFsChange() {
  const fs = document.fullscreenElement || document.webkitFullscreenElement;
  const pl = document.getElementById('ovplay');
  if (!fs) {
    try { if (screen.orientation && screen.orientation.unlock) screen.orientation.unlock(); } catch (e) {}
    if (pl) pl.classList.remove('fs-on', 'fs-portrait', 'bar-hide');
    pl.classList.remove('rot-land');
    const rb = document.getElementById('ovrot'); if (rb) rb.textContent = '横屏';
    if (ovFsHideTimer) { clearTimeout(ovFsHideTimer); ovFsHideTimer = null; }
    seiHudForce();
    return;
  }
  if (pl) pl.classList.add('fs-on');
  seiHudForce();
  ovFsShowBar();
  setTimeout(() => {
    const portrait = window.innerHeight > window.innerWidth;
    if (pl) pl.classList.toggle('fs-portrait', portrait);
  }, 320);
}
document.addEventListener('fullscreenchange', ovFsChange);
document.addEventListener('webkitfullscreenchange', ovFsChange);
/* 全屏悬浮条: 3 秒无操作自动隐藏, 点画面再出来 (像普通播放器); 操作播放条会重置计时 */
function ovFsShowBar() {
  const pl = document.getElementById('ovplay');
  if (!pl || !pl.classList.contains('fs-on')) return;
  pl.classList.remove('bar-hide');
  if (ovFsHideTimer) clearTimeout(ovFsHideTimer);
  ovFsHideTimer = setTimeout(() => { const p = document.getElementById('ovplay'); if (p) p.classList.add('bar-hide'); }, 3000);
}
function ovFsTap() {
  const pl = document.getElementById('ovplay');
  if (!pl || !pl.classList.contains('fs-on')) return;
  if (pl.classList.contains('bar-hide')) ovFsShowBar();
  else { pl.classList.add('bar-hide'); if (ovFsHideTimer) { clearTimeout(ovFsHideTimer); ovFsHideTimer = null; } }
}
(function () {
  /* 顶部那行「服务端合成 · 1 条流」: 用捕获阶段统一接管点击。
     之前挂在元素 onclick 上, 会被降档/重试等提示反复覆盖掉, 结果就是点了没反应 */
  document.addEventListener('click', function (e) {
    const b = e.target && e.target.closest && e.target.closest('#ovb');
    if (!b) return;
    if (b.style.display === 'none') return;
    try { e.stopPropagation(); e.preventDefault(); } catch (err) {}
    if (ovBadgeAct) { const act = ovBadgeAct; try { act(); } catch (err) {} return; }
    ovToggleMode(e);
  }, true);
  const st = document.getElementById('ovstage'), bar = document.querySelector('.ovbar'), pl = document.getElementById('ovplay');
  if (st) st.addEventListener('click', ovFsTap);
  if (bar) { bar.addEventListener('pointerdown', ovFsShowBar); bar.addEventListener('input', ovFsShowBar); }
  if (pl) pl.addEventListener('mousemove', () => { if (pl.classList.contains('fs-on')) ovFsShowBar(); });
})();
/* 整条时间轴: 进度条/时钟按"段数 × 单段时长"算, 拖到别的分钟就切段 */
function ovClock(ct, dur) {
  const sixView = ovVids().length >= 5;
  /* 六路的 360p 预览正好是 30s 整段, duration 不会大于 PREV_SEC+2;
     旧逻辑因此一直拿 60s 估算, 拖到 40% 就被算到下一段并落点超界, 回跳 0/1s。 */
  if (dur && (dur > PREV_SEC + 2 || (sixView && dur > 2)) && dur > (ovTL.dur || 0)) ovTL.dur = dur;
  const n = ovTL.n || 1;
  /* 还没拿到任何一段时长时按 60 秒/段估算, 免得一进页面显示成 00:59 */
  const segDur = ovTL.dur || ((sixView && dur > 2) ? dur : (dur && dur > PREV_SEC + 2 ? dur : 60));
  const total = segDur * n;
  const gt = Math.min(total, (ovClipIx || 0) * segDur + (ct || 0));
  const s = document.getElementById('ovseek'), c = document.getElementById('ovcur');
  if (total && s) s.value = Math.round(gt / total * 1000);
  if (c) c.textContent = ovFmt(gt) + ' / ' + ovFmt(total);
}
function ovBind() {
  const g = document.getElementById('ovgrid');
  if (!g || g._ovBound) return;
  g._ovBound = true;
  /* timeupdate 不冒泡: 用捕获阶段接主路(第一格)的事件, 驱动进度条与时钟 */
  g.addEventListener('timeupdate', function (e) {
    const main = ovVids()[0];
    if (e.target !== main) return;
    const v = e.target;
    /* 播放条走整条视频的总时间轴: 第 N 段之前的时间 + 段内时间 */
    ovClock(v.currentTime || 0, v.duration || 0);
    updateHud(v.currentTime);   // 视频上方的车速/挡位/油门/刹车跟随播放进度
    ovLookahead(v);             // 段尾前 8s 提前预转码下一段, 切段秒开
  }, true);
  /* 新档/低档兜底加载后, 按真实宽度把档位标签同步下来 */
  g.addEventListener('loadedmetadata', function (e) {
    if (e.target && e.target.tagName === 'VIDEO') ovNoteActualQ(e.target);
  }, true);
  g.addEventListener('play', function (e) { if (e.target === ovVids()[0]) ovSyncBtn(); }, true);
  g.addEventListener('pause', function (e) { if (e.target === ovVids()[0]) ovSyncBtn(); }, true);
  /* 1080p 档现在是 HEVC(hvc1): 老设备/没装解码器的浏览器会直接报不支持 -> 自动降 720p(h264) */
  g.addEventListener('error', function (e) {
    const v = e.target;
    if (!v || v.tagName !== 'VIDEO') return;
    /* 合成流加载失败(503/编码挂了): 退回六路原生, 不让自愈反复重挂同一条坏流 */
    if (v._composite && !compositeFallback && !v._compHinted) {
      v._compHinted = true;
      ovBadge('合成加载失败, 可切六路原生', true,
        () => { ovSaveMode('native'); compositeFallback = true; ovBuildGrid(ovEv, ovClipIx); });
      try { toast('服务端合成加载失败, 建议手动切回六路原生'); } catch (err) {}
      return;
    }
    if (ovQ === '1080p' && (v.src || '').indexOf('q=1080p') >= 0) {
      /* 浏览器不支持 HEVC: 只提示, 用户自己决定切不切 */
      ovBadge('1080p 不被当前浏览器支持, 可切 720p', true, () => ovSetQuality('720p', { persist: false }));
      try { toast('1080p 是 HEVC, 当前浏览器解码不了; 建议手动切到 720p'); } catch (e) {}
    }
  }, true);
  g.addEventListener('waiting', function (e) { if (e.target === ovVids()[0]) ovBadge('缓冲中'); }, true);
  g.addEventListener('playing', function (e) { if (e.target === ovVids()[0]) ovBadge(ovModeBadge(), true); }, true);
}

/* 支持 ?ev=SentryClips/2026-11-04_12-30-00 直接打开某个事件 */
function openDeepLink() {
  const q = new URLSearchParams(location.search);
  /* ?lib=1 直接打开「我的作品库」(飞书推送卡片上的按钮用这个) */
  if (q.get('lib') === '1' && typeof openLib === 'function') setTimeout(openLib, 50);
  /* ?date=2026-11-03 只看某一天 */
  const qd = q.get('date');
  if (/^\d{4}-\d{2}-\d{2}$/.test(qd || '')) { dateFilter = qd; render(currentCat); }
  /* ?cat=SavedClips 直接切到某个分类 (也支持 ?cat=__all__) */
  const qc = q.get('cat');
  if (qc && (qc === ALL_CAT || Object.keys(data).includes(qc))) {
    const tabs = document.getElementById('tabs');
    [...tabs.children].forEach(b => b.classList.remove('active'));
    const tb = [...tabs.children].find(b => b.dataset.cat === qc);
    if (tb) tb.classList.add('active');
    currentCat = qc; reasonFilter = 'all'; render(qc);
  }
  const m = q.get('ev');
  const cam = q.get('cam');
  if (!m) return;
  const keys = Object.keys(data);
  for (const c of keys) {
    const ev = (data[c] || []).find(e => e.name === m || (c + '/' + e.name) === m);
    if (!ev) continue;
    const tabs = document.getElementById('tabs');
    [...tabs.children].forEach(b => b.classList.remove('active'));
    const tb = [...tabs.children].find(b => b.dataset.cat === c);
    if (tb) tb.classList.add('active');
    currentCat = c; reasonFilter = 'all'; render(c);
    /* 分享链接落地: 总览页定位到卡片并开播; 分类页直接进二级播放页, 不弹详情小窗 */
    setTimeout(() => {
      if (c === ALL_CAT) {
        const want = m.includes('/') ? m.split('/').slice(1).join('/') : m;
        const cd = [...document.querySelectorAll('#grid .card')].find(x => x.dataset.name === want || x.dataset.name === ev.name);
        if (cd) {
          cd.scrollIntoView({ block: 'center' });
          cd.classList.add('flash');
          setTimeout(() => cd.classList.remove('flash'), 1800);
        }
        ovOpen(ev);
        if (cam) setCam(cam);
      } else {
        ovOpenFull(ev);
        if (cam) setCam(cam);
      }
    }, 0);
    if (q.get('exp') === '1') setTimeout(openExport, 600);
    return;
  }
}

/* 分享: 复制一条能直接打开这条记录详情页的链接 (对方打开后可导出/保存) */
function shareEventFor(ev) {
  if (!ev) { toast('❌ 没有可分享的记录'); return; }
  const cat = ev._cat || currentCat || 'SentryClips';
  const nm = (typeof ovTarget === 'function' ? ovTarget(ev).name : ev.name);
  const u = location.origin + '/?ev=' + encodeURIComponent(cat + '/' + nm);
  const ok = () => toast('✅ 链接已复制, 对方打开就是这条记录');
  if (navigator.clipboard && navigator.clipboard.writeText) {
    navigator.clipboard.writeText(u).then(ok).catch(() => { window.prompt('复制这条链接发给对方', u); });
  } else {
    window.prompt('复制这条链接发给对方', u);
  }
}
function shareEvent() { shareEventFor(cur); }
/* 列表里直接导出: 不打开详情页, 直接把这条当"当前记录"喂给导出面板 */
function exportFromList(ev) {
  if (!ev) return;
  if (!ev._cat) ev._cat = currentCat;
  cur = ev;
  curClips = groupVideos(ev.videos || []);
  curClipIx = 0;
  camSel = pickDefaultCam();
  TEL = null;          // 列表直出没加载遥测, 水印就只有时间+地点
  openExport();
}
/* 详情小弹窗: 记录信息 + 导出/分享, 不再进全屏详情页 */
let dpEv = null;
/* 列表「详情」要看的字段: 录制时间/时长/类型/触发原因/地点/坐标/路数;
   这里独立生成, 不依赖播放页; 坐标直接用 event.json 的 est_lat/est_lon。 */
function dpInfoRows(ev) {
  const md = (ev && ev.meta) || {}, trip = ev && ev._trip;
  const groups = groupVideos((ev && ev.videos) || []);
  const n = trip ? trip.count : (groups.length || 1);
  const cat = (ev && ev._cat) || currentCat;
  const out = [];
  const add = (k, v) => { if (v) out.push('<div><span class="k">' + k + '</span><span>' + v + '</span></div>'); };
  const t0 = fmtFullTime(md.timestamp, ev && ev.name);
  add('录制时间', trip ? (t0 + ' → ' + localClock(trip.end)) : t0);
  add('记录时长', n + ' ' + t('段') + ' · ' + t('约') + ' ' + n + ' ' + t('分钟'));
  add('记录类型', t(CATS_NAME[cat] || cat));
  const rs = md.reason || '';
  if (rs && rs.indexOf('user_interaction') !== 0) add('触发原因', reasonLabel(rs) || rs);
  const addr = [md.city, md.street].filter(Boolean).join(' ');
  const href = amapHref(md);
  add('事件地点', addr ? (href ? '<a href="' + href + '" target="_blank" rel="noopener">' + addr + ' ↗</a>' : addr) : t('位置未知'));
  add('事件坐标', (md.est_lat && md.est_lon) ? (md.est_lat + ', ' + md.est_lon) : '—');
  const cams = groups[0] ? (groups[0].vids || []).length : (ev.videos || []).length;
  add('画面路数', cams ? cams + ' ' + t('路同步') : '');
  return out.join('');
}
function openDetailPop(ev) {
  if (!ev) return;
  if (!ev._cat) ev._cat = currentCat;
  dpEv = ev;
  const md = ev.meta || {};
  const cat = ev._cat || 'SentryClips';
  document.getElementById('dpc').textContent = t(CATS_NAME[cat] || cat);
  document.getElementById('dpt').textContent = evTime(ev) + (locShort(md) ? ' · ' + locShort(md) : '');
  const mb = (ev.size || 0) / 1048576;
  const sz = mb >= 1 ? mb.toFixed(1) + ' MB' : Math.round(mb * 1024) + ' KB';
  /* 路数/段数已在下面的详情行里, 这行只留体积, 不重复 */
  document.getElementById('dpi').textContent = sz;
  const rows = document.getElementById('dp-rows');
  if (rows) rows.innerHTML = dpInfoRows(ev);
  document.getElementById('dpop').classList.add('open');
}
function closeDetailPop() { document.getElementById('dpop').classList.remove('open'); }
/* 弹窗里不再放导出/分享/关闭三个按钮 (卡片右侧本来就有分享和导出):
   只保留右上角 ✕, 另外点灰色遮罩也能关, 手机上顺手。 */
(function () {
  const m = document.getElementById('dpop');
  if (m) m.addEventListener('click', e => { if (e.target === m) closeDetailPop(); });
})();
/* ---------- 分享: 勾选要合成的分钟, 合成成一条视频再复制链接 ---------- */
let shEv = null, shCam = 'front';
function openSharePop(ev) {
  if (!ev) { toast('❌ 没有可分享的记录'); return; }
  if (!ev._cat) ev._cat = currentCat;
  shEv = ev;
  const groups = groupVideos(ev.videos || []);
  const md = ev.meta || {};
  document.getElementById('sh-title').textContent = '分享 · ' + (evTime(ev) || ovTarget(ev).name);
  document.getElementById('sh-sub').textContent = groups.length > 1
    ? ('共 ' + groups.length + ' 段 · 勾选要合成的分钟, 生成一条完整视频的链接')
    : ('共 1 段 · 直接合成这条记录, 生成可分享的下载链接');
  const seg = document.getElementById('sh-segs');
  seg.innerHTML = groups.map((g, i) =>
    '<label><input type="checkbox" value="' + i + '" checked>' + ovClipKey(g.key) +
    ' <span style="color:var(--muted2);font-size:11px">' + g.vids.length + ' 路</span></label>').join('')
    || '<div style="color:var(--muted)">这条记录没有片段</div>';
  const vid0 = (groups.length ? groups[0].vids : (ev.videos || []))[0] || {};
  shCam = (md.camera !== undefined && isSentryEv(md) && CAM_IDX[+md.camera]) ? CAM_IDX[+md.camera]
        : ((vid0.cam) || 'front');
  const cams = camSort(groups.length ? groups[0].vids : (ev.videos || []));
  document.getElementById('sh-cams').innerHTML = cams.map(v =>
    '<button type="button" data-cam="' + (v.cam || '') + '" onclick="shPickCam(this.dataset.cam)">' +
    camLabel(v.cam) + '</button>').join('');
  shPickCam(shCam);
  const pr = document.getElementById('sh-prog');
  pr.style.display = 'none'; pr.textContent = '';
  document.getElementById('sh-go').disabled = false;
  document.getElementById('shpop').classList.add('open');
}
function closeSharePop() { document.getElementById('shpop').classList.remove('open'); }
function shPickCam(c) {
  shCam = c || 'front';
  document.querySelectorAll('#sh-cams button').forEach(b => b.classList.toggle('on', b.dataset.cam === shCam));
}
function copyText(txt, msg) {
  if (navigator.clipboard && navigator.clipboard.writeText) {
    navigator.clipboard.writeText(txt).then(() => toast('✅ ' + (msg || '已复制')))
      .catch(() => window.prompt('复制这条链接', txt));
  } else window.prompt('复制这条链接', txt);
}
function copyEventLink() { if (shEv) shareEventFor(shEv); }
function doShareBuild() {
  const ev = shEv;
  if (!ev) return;
  const groups = groupVideos(ev.videos || []);
  const sel = [...document.querySelectorAll('#sh-segs input:checked')].map(c => +c.value);
  if (!sel.length) { toast('❌ 至少勾选一分钟'); return; }
  const files = [];
  sel.forEach(i => {
    const g = groups[i] || { vids: [] };
    g.vids.forEach(v => {
      if ((v.cam || '') !== shCam) return;
      const f = v.f || String(v.url || '').split('/').pop();
      if (f) files.push(f);
    });
  });
  if (!files.length) { toast('❌ 勾选的片段里没有这个画面'); return; }
  const tg = ovTarget(ev);
  const btn = document.getElementById('sh-go'), pr = document.getElementById('sh-prog');
  btn.disabled = true;
  pr.style.display = ''; pr.textContent = '提交合成…';
  fetch('/api/share/build', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ cat: tg.cat, name: tg.name, cam: shCam, files: files })
  }).then(r => r.json()).then(d => {
    if (!d.ok) { btn.disabled = false; pr.textContent = '❌ ' + (d.error || '提交失败'); return; }
    pollShareBuild(d.id);
  }).catch(e => { btn.disabled = false; pr.textContent = '❌ ' + e; });
}
function pollShareBuild(id) {
  fetch('/api/stitch/status?id=' + encodeURIComponent(id), { cache: 'no-store' })
    .then(r => r.json()).then(d => {
      const pr = document.getElementById('sh-prog');
      if (d.state === 'error') {
        pr.textContent = '❌ ' + (d.err || '合成失败');
        document.getElementById('sh-go').disabled = false;
        return;
      }
      if (d.state === 'done') {
        pr.textContent = '✅ 合成完成';
        const u = location.origin + '/api/library/dl?f=' + encodeURIComponent(d.f || '');
        copyText(u, '合成好的视频链接已复制, 发给对方直接打开/下载');
        document.getElementById('sh-go').disabled = false;
        setTimeout(closeSharePop, 900);
        return;
      }
      pr.textContent = '合成中… ' + (d.pct || 0) + '%';
      setTimeout(() => pollShareBuild(id), 1200);
    }).catch(() => setTimeout(() => pollShareBuild(id), 1500));
}
function readEventsCache() {
  try {
    const c = JSON.parse(localStorage.getItem(eventsCacheKey) || 'null');
    if (!c || !c.data || !c.sig || !Object.keys(c.data).length) return null;
    if (c.ts && Date.now() - c.ts > 7 * 86400000) return null;
    return c;
  } catch (e) { return null; }
}
function saveEventsCache() {
  try { localStorage.setItem(eventsCacheKey, JSON.stringify({sig: lastSig, data, ts: Date.now()})); } catch (e) {}
}
function fetchEventsShared() {
  /* 首屏 load() 和 refreshLive() 会同时想要事件列表: 共用一个请求, 不再重复下 286KB */
  if (!eventsLoading) {
    eventsLoading = fetch('/api/events').then(r => r.json()).finally(() => { eventsLoading = null; });
  }
  return eventsLoading;
}
function applyEvents(d, s) {
  lastSig = s; data = d; saveEventsCache();
  renderTabs();
  const st = document.getElementById('stat');
  if (st) st.textContent = `${t('缓存')} ${totalDisplayCount()} ${t('条')}`;
  if (!document.getElementById('player').classList.contains('open')) render(currentCat);
  prekickList();
}
async function syncEvents() {
  /* 每 10 秒只拉几十字节的签名; 真有新增事件才下载完整列表 */
  if (!lastSig) return null;          // 首屏由 load() 负责, 避免两路并发拉同一份
  let m = null;
  try { m = await (await fetch('/api/events_meta', {cache: 'no-store'})).json(); } catch (e) { return null; }
  if (!m || !m.sig || m.sig === lastSig) return null;
  let d = null;
  try { d = await fetchEventsShared(); } catch (e) { return null; }
  if (!d) return null;
  const s = sigOf(d);
  if (s === lastSig) return null;
  applyEvents(d, s);
  return d;
}
function sigOf(d) {  return Object.keys(d).map(c => c + ':' + d[c].map(e => e.name + '/' + e.videos.length).join(',')).join('|');
}

/* 容量条配色: <30% 绿 / 30%~85% 蓝 / >85% 红 (三行同规则) */
function storColor(pct) {
  if (!(pct > 0)) return '#4cc38a';
  if (pct > 85) return '#e8443f';
  if (pct < 30) return '#4cc38a';
  return '#2f6ee0';
}

/* 缓存同步状态胶囊 (实时登记) + 新片段自动出现 */
async function refreshLive() {
  /* 三个接口同时发出: 手机上一次串行要 3 个往返, 并行后首屏少等 2 个 RTT */
  const pLive = fetch('/api/live').then(r => r.json()).catch(() => null);
  const pEv = syncEvents();   // 只拉轻量签名, 真有新事件才下完整列表
  const live = await pLive;
  if (!live) return;
  const dot = document.getElementById('livedot'), txt = document.getElementById('livetxt');
  if (live.running) {
    dot.style.background = '#4cc38a';
    if (txt) txt.textContent = t('实时缓存');
  } else {
    dot.style.background = '#e8443f';
    if (txt) txt.textContent = t('缓存服务未运行');
  }
  // 存储卡: 默认只显示虚拟U盘, 点右下角小箭头再展开缓存区/总占用
  const sw = document.getElementById('storwrap');  const dk = live.disk;
  if (dk && dk.disk_total > 0) {
    const GB = 1073741824;
    const gb = n => {
      if (!n || n < 0) return '0MB';
      return n >= GB ? (n / GB).toFixed(1) + 'GB' : Math.round(n / 1048576) + 'MB';
    };
    const tset = (v, used, total, bar) => {
      document.getElementById(v).textContent = total > 0 ? gb(used) + ' / ' + gb(total) : gb(used);
      const pct = total > 0 ? Math.min(100, used / total * 100) : 0;
      const el = document.getElementById(bar);
      el.style.width = pct.toFixed(1) + '%';
      el.style.background = storColor(pct);
    };
    /* 缓存首页恢复存储卡: 缓存区占用/总占用/温度·CPU·内存; 虚拟U盘行已隐藏, 只留在「车机U盘」子页 */
    sw.style.display = '';
    // 虚拟U盘: 卷内实际写入 / 镜像标称容量
    // (img_real 是镜像在宿主盘上的预分配占用, 几乎等于标称容量, 永远 100% 不直观)
    tset('storvusb', dk.img_used != null ? dk.img_used : dk.img_real, dk.img_nominal,
         'storvusbbar');
    const vu = document.getElementById('storvusb');
    if (vu) vu.title = t('车机 U 盘里已写入的数据 / 车机看到的容量');
    // 缓存区: 已缓存 / 用户分配额度; 未设额度才回退到已缓存+盘剩余
    /* 数据盘占用卡: 统一显示「实际占用 / 容量」, 实际占用扣掉虚拟U盘镜像, 不被镜像撑成 90%+ */
    const xfsUsed = dk.disk_file_used != null ? dk.disk_file_used : dk.disk_used;
    const xfsTotal = dk.disk_area_total != null ? dk.disk_area_total : dk.disk_total;
    const xfsSet = (id, bar) => {
      const v = document.getElementById(id);
      if (!v) return;
      const pct = xfsTotal ? Math.min(100, (xfsUsed * 100 / xfsTotal)) : 0;
      v.textContent = fsz(xfsUsed || 0) + ' / ' + fsz(xfsTotal || 0) + ' · ' + pct.toFixed(1) + '%';
      const b = document.getElementById(bar);
      if (b) { b.style.width = pct.toFixed(1) + '%'; b.style.background = storColor(pct); }
    };
    xfsSet('pwarc', 'pwarcbar');
    xfsSet('stortot', 'stortotbar');
    xfsSet('pwtot', 'pwtotbar');
    xfsSet('muarc', 'muarcbar');
    xfsSet('mutot', 'mutotbar');
    // 系统状态 (同一折叠区): 三等分指标格, 标签在上/数值在下; 温度异常时染色
    const sy = live.sys, syEl = document.getElementById('storsys');
    if (syEl) {
      const cell = (k, v, color) =>
        '<div class="syscell"><span class="k">' + k + '</span>' +
        '<span class="v"' + (color ? ' style="color:' + color + '"' : '') + '>' + v + '</span></div>';
      const tp = (sy && sy.cpu_temp != null) ? sy.cpu_temp : null;
      const tc = tp == null ? '' : tp > 70 ? '#e8443f' : tp < 40 ? '#4cc38a' : '';
      const mem = (sy && sy.mem_total > 0)
        ? gb(sy.mem_used) + '<span class="u">/' + gb(sy.mem_total) + '</span>' : '—';
      /* eMMC 系统盘: 程序、派生档缓存都在这; 快满时染色提醒 */
      const gb1 = n => (n / 1073741824).toFixed(1);
      const emmcTotal = (sy && sy.emmc_total) || 0;
      const emmcUsed = (sy && sy.emmc_used) || 0;
      const emmcPct = emmcTotal > 0 ? emmcUsed * 100 / emmcTotal : 0;
      const emmc = emmcTotal > 0
        ? gb1(emmcUsed) + '<span class="u">/' + gb1(emmcTotal) + 'GB</span>' : '—';
      const emmcColor = emmcPct > 90 ? '#e8443f' : emmcPct > 75 ? '#e8a13f' : '';
      /* 转码 CPU: 与 CPU 格同口径(整机百分比), ×N 是当前转码进程数; 空闲显示"空闲" */
      const trn = (sy && sy.trans_n) || 0;
      const trv = !sy ? '—'
        : (trn > 0
          ? (sy.trans_pct != null ? sy.trans_pct + '%<span class="u">×' + trn + '</span>' : '×' + trn + '<span class="u">路</span>')
          : '空闲');
      const trc = (sy && sy.trans_pct > 60) ? '#e8a13f' : '';
      /* 磁盘读写: USB盘+系统盘合计, MB/s 一位小数; 悬停看字节精确值 */
      const ios = (sy && sy.io_read != null)
        ? (sy.io_read / 1048576).toFixed(1) + '/' + (sy.io_write / 1048576).toFixed(1) +
          '<span class="u">MB/s</span>' : '—';
      /* 硬件转码自检: 正常=绿, 降级=红 (悬停看缺什么) */
      const hw = sy && sy.hw;
      const hwv = hw && hw.ok != null ? (hw.ok ? '正常' : '降级') : '—';
      const hwc = hw && hw.ok === false ? '#e8443f' : (hw && hw.ok ? '#4cc38a' : '');
      syEl.innerHTML =
        cell('温度', tp != null ? tp + '°C' : '—', tc) +
        cell('CPU', (sy && sy.cpu_pct != null) ? sy.cpu_pct + '%' : '—') +
        cell('内存', mem) +
        cell('eMMC', emmc, emmcColor) +
        cell('转码', trv, trc) +
        cell('读写', ios) +
        cell('硬转', hwv, hwc);
      const emEl = syEl.children[3], trEl = syEl.children[4], ioEl = syEl.children[5], hwEl = syEl.children[6];
      if (emEl) emEl.title = t('eMMC 系统盘占用 (程序 + 派生档缓存)');
      if (trEl) trEl.title = t('转码进程占整机 CPU 的百分比 (ffmpeg 硬解硬编), ×N 为进程数');
      if (ioEl) ioEl.title = t('磁盘读取/写入速率 (USB 硬盘 + 系统盘合计)');
      if (hwEl) hwEl.title = (hw && hw.detail) || 'rkmpp 硬解硬编自检';
    }
  } else {
    sw.style.display = 'none';
  }
  /* 顶栏系统状态+网速 chip (设置→存储与系统状态 可开关) */
  const ts = document.getElementById('topstat');
  if (ts) {
    const on = localStorage.getItem('tsf_topstat') !== '0';
    ts.style.display = on ? 'inline-flex' : 'none';
    if (on) {
      const sy2 = live.sys || {};
      const tp2 = sy2.cpu_temp != null ? Math.round(sy2.cpu_temp) + '°C' : '—';
      const cp2 = sy2.cpu_pct != null ? sy2.cpu_pct + '%' : '—';
      ts.innerHTML = '<span>' + tp2 + '</span><span class="ts-cpu">CPU ' + cp2 +
        '</span><span>↓' + fmtRate(sy2.net_rx) + '<span class="ts-tx"> ↑' + fmtRate(sy2.net_tx) + '</span></span>';
    }
  }
  await pEv;   // syncEvents 内部已经按签名变化重绘, 这里不再重复处理
}
refreshLive();
setInterval(refreshLive, 10000);

/* 缩略图: 服务端抽帧的静态图, 原生懒加载; 不再用 <video> 预览 (会把设备和解码器一起拖死) */
function reasonOf(ev) {
  return (ev.meta && ev.meta.reason) || 'unknown';
}
/* 事件目录名以 YYYY-MM-DD_HH-MM-SS 开头, 取前 10 位作为日期 */
/* 哨兵事件: reason 以 sentry_ 开头; camera 字段只有哨兵触发才有意义 */
function isSentryEv(md) {
  return String((md || {}).reason || '').indexOf('sentry_') === 0;
}
/* event.json 的 camera 编号 -> 片段文件后缀 (社区公认映射: 0前 3左前 4右前 5左B 6右B 7后) */
const CAM_IDX = {0:'front', 3:'left_pillar', 4:'right_pillar', 5:'left_repeater', 6:'right_repeater', 7:'back'};
/* 片段组 key (YYYY-MM-DD_HH-MM-SS) -> 墙钟毫秒; 车机片段名与 event.json timestamp 同一时基, 直接比较 */
function clipEpoch(k) {
  const m = String(k || '').match(/^(\d{4})-(\d{2})-(\d{2})_(\d{2})-(\d{2})-(\d{2})/);
  return m ? new Date(+m[1], +m[2] - 1, +m[3], +m[4], +m[5], +m[6]).getTime() : 0;
}
/* 哨兵封面: 触发摄像头 + 触发那一帧; 找不到对应片段/摄像头返回 null 回落默认封面 */
function sentryThumbSrc(ev, groups) {
  const md = ev.meta || {};
  const camKey = CAM_IDX[+md.camera];
  const m = String(md.timestamp || '').match(/^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})/);
  if (!camKey || !m) return null;
  const tg = new Date(+m[1], +m[2] - 1, +m[3], +m[4], +m[5], +m[6]).getTime();
  if (!tg) return null;
  for (const g of groups) {                       // groups 已按片段开始时间升序
    const s = clipEpoch(g.key);
    if (!s || tg < s || tg > s + 70e3) continue;  // 触发时刻落在这 1 分钟片段内
    const v = g.vids.find(x => x.cam === camKey);
    if (!v) return null;                          // 触发摄像头该分钟没录到, 回落
    return v.url.replace('/media/', '/thumb/') + '?t=' + Math.max(0, Math.round((tg - s) / 1000));
  }
  return null;
}
function dateOf(ev) {
  const m = String(ev.name || '').match(/^(\d{4})-(\d{2})-(\d{2})/);
  return m ? m[1] + '-' + m[2] + '-' + m[3] : '';
}
/* 官方App哨兵分类: 警觉 / 车门拉动 / 遭遇袭击 (reason 前缀映射, 未知 sentry_ 值归入警觉) */
function reasonTab(r) {
  if (r.indexOf('sentry_panic') === 0 || r.indexOf('sentry_aware_accel') === 0) return 'panic';
  if (r.indexOf('sentry_aware_door') === 0 || r.indexOf('sentry_aware_handle') === 0) return 'door';
  return 'aware';
}
const SENTRY_TABS = [['all', '全部'], ['aware', '哨兵警觉'], ['door', '车门拉动'], ['panic', '遭遇袭击']];
/* 筛选匹配: 哨兵分类按官方三分类的 key 匹配, 其他分类按原始 reason 精确匹配 */
function matchReason(cat, ev) {
  if (reasonFilter === 'all') return true;
  /* 总览是三类混排, 原因维度不统一, 不做原因筛选(切页签时已经复位成 all) */
  if (cat === ALL_CAT) return true;
  if (cat === 'SentryClips') return reasonTab(reasonOf(ev)) === reasonFilter;
  return reasonOf(ev) === reasonFilter;
}
/* 两行筛选: 触发原因 / 日期, 互为主次 (计数按对方的筛选结果算) */
function renderFilters(cat) {
  const evs = displayEvents(cat);
  const rbox = document.getElementById('filters'), dbox = document.getElementById('dfilters');
  const byDate = dateFilter === 'all' ? evs : evs.filter(ev => dateOf(ev) === dateFilter);
  const byReason = reasonFilter === 'all' ? evs : evs.filter(ev => matchReason(cat, ev));

  // 原因筛选在新分类里可能不存在, 自动回落避免"空列表卡死"; 日期允许选到没有事件的那天(会显示空态提示)
  if (reasonFilter !== 'all' && !evs.some(ev => matchReason(cat, ev))) reasonFilter = 'all';

  if (cat === 'SentryClips') {
    // 官方App样式: 固定分类行常驻, 计数为 0 也显示 (和车机/官方App一致)
    const cnt = { all: byDate.length };
    byDate.forEach(ev => { const t = reasonTab(reasonOf(ev)); cnt[t] = (cnt[t] || 0) + 1; });
    rbox.className = 'filters show';
    rbox.innerHTML = SENTRY_TABS.map(([k, label]) =>
      `<button class="chip${k === reasonFilter ? ' on' : ''}" onclick="setReason('${k}')">${t(label)}<span class="n">${cnt[k] || 0}</span></button>`
    ).join('');
  } else if (cat === ALL_CAT) {
    /* 总览里混着哨兵/手动/行车三类, 触发原因维度各不相同, 只保留日期筛选 */
    rbox.className = 'filters'; rbox.innerHTML = '';
  } else {
    const rcnt = {};
    byDate.forEach(ev => { const r = reasonOf(ev); rcnt[r] = (rcnt[r] || 0) + 1; });
    const rkeys = Object.keys(rcnt).sort((a, b) => rcnt[b] - rcnt[a]);
    if (rkeys.length < 2) { rbox.className = 'filters'; rbox.innerHTML = ''; }
    else {
      rbox.className = 'filters show';
      const items = [['all', t('全部'), byDate.length]].concat(
        rkeys.map(k => [k, reasonLabel(k) !== k ? reasonLabel(k) : t('未标注原因'), rcnt[k]]));
      rbox.innerHTML = '<span class="flab">' + t('原因') + '</span>' + items.map(([k, label, n]) =>
        `<button class="chip${k === reasonFilter ? ' on' : ''}" onclick="setReason('${k}')">${label}<span class="n">${n}</span></button>`
      ).join('');
    }
  }

  const dcnt = {};
  byReason.forEach(ev => { const d = dateOf(ev); if (d) dcnt[d] = (dcnt[d] || 0) + 1; });
  DAY_COUNTS = dcnt;
  if (dateFilter !== 'all' && !/^\d{4}-\d{2}-\d{2}$/.test(dateFilter)) dateFilter = 'all';
  const alldays = [...new Set(evs.map(dateOf).filter(Boolean))].sort().reverse();
  let days = alldays.filter(d => dcnt[d] > 0 || d === dateFilter);
  // 自选日期可能当天没有事件, 仍然把选中的那天显示出来, 方便点回「全部日期」
  if (dateFilter !== 'all' && !days.includes(dateFilter)) days = [dateFilter].concat(days);
  if (!alldays.length && dateFilter === 'all') { dbox.className = 'filters'; dbox.innerHTML = ''; return; }
  dbox.className = 'filters show';
  const items = [['all', t('全部日期'), byReason.length]].concat(
    days.map(d => [d, d.slice(5).replace('-', '/'), dcnt[d] || 0]));
  dbox.innerHTML = '<span class="flab">' + t('日期') + '</span>' + items.map(([k, label, n]) =>
    `<button class="chip d${k === dateFilter ? ' on' : ''}" onclick="setDate('${k}')">${label}<span class="n"> · ${n}</span></button>`
  ).join('') + '<button class="chip pick" onclick="pickDate()" title="' + t('选择日期…') + '">' + t('选择日期…') + '</button>';
}
/* 自建日期选择器 (跟随当前主题/配色, 不再弹系统白色日历) */
let DAY_COUNTS = {};
let dpMonth = null;
function pad2(n) { return String(n).padStart(2, '0'); }
function fmtYMD(d) { return d.getFullYear() + '-' + pad2(d.getMonth() + 1) + '-' + pad2(d.getDate()); }
function pickDate() {
  const base = /^\d{4}-\d{2}-\d{2}$/.test(dateFilter) ? dateFilter : fmtYMD(new Date());
  dpMonth = new Date(base + 'T00:00:00');
  dpMonth.setDate(1);
  renderDatePick();
  document.getElementById('datepop').classList.add('open');
}
function closeDatePick() { const p = document.getElementById('datepop'); if (p) p.classList.remove('open'); }
function dpMonthMove(n) { if (!dpMonth) dpMonth = new Date(); dpMonth.setMonth(dpMonth.getMonth() + n); renderDatePick(); }
function datePickToday() { setDate(fmtYMD(new Date())); closeDatePick(); }
function cdpSelectAll() { setDate('all'); closeDatePick(); }
function renderDatePick() {
  if (!dpMonth) dpMonth = new Date();
  const y = dpMonth.getFullYear(), m = dpMonth.getMonth();
  document.getElementById('dpm').textContent = LANG === 'zh'
    ? (y + '年' + (m + 1) + '月')
    : dpMonth.toLocaleDateString(LANG, {year: 'numeric', month: 'long'});
  const wk = LANG === 'zh' ? ['日', '一', '二', '三', '四', '五', '六'] : ['S', 'M', 'T', 'W', 'T', 'F', 'S'];
  const startW = new Date(y, m, 1).getDay();
  const days = new Date(y, m + 1, 0).getDate();
  const today = fmtYMD(new Date());
  const cells = wk.map(w => '<div class="dw">' + w + '</div>');
  for (let i = 0; i < startW; i++) cells.push('<div class="dd empty"></div>');
  for (let d = 1; d <= days; d++) {
    const ds = y + '-' + pad2(m + 1) + '-' + pad2(d);
    const has = !!DAY_COUNTS[ds];
    const cls = 'dd' + (ds === dateFilter ? ' sel' : '') + (ds === today ? ' today' : '') +
      (has ? '' : ' nodata') + (ds > today ? ' off' : '');
    cells.push('<div class="' + cls + '"' + (ds > today ? '' : ' onclick="pickDay(\'' + ds + '\')"') + '>' + d + '</div>');
  }
  document.getElementById('dpgrid').innerHTML = cells.join('');
}
function pickDay(ds) { setDate(ds); closeDatePick(); }
function setReason(k) {
  reasonFilter = k;
  render(currentCat);
}
function setDate(k) {
  dateFilter = k;
  render(currentCat);
}
/* 缩略图失败多半是临时的 (磁盘满/片段刚同步完还没落稳), 自动重试两次再显示占位图 */
function thumbErr(img) {
  const n = +(img.dataset.r || 0);
  if (n < 2) {
    img.dataset.r = n + 1;
    setTimeout(() => { img.src = img.src.split('?')[0] + '?r=' + (n + 1); }, n ? 8000 : 2500);
    return;
  }
  img.parentNode.innerHTML = '<div class="ph">🎞</div>';
}
/* 日期分组小标题: 今天/昨天/M月D日 */
function dheadLabel(d) {
  const now = new Date(), today = now.getFullYear() + '-' + String(now.getMonth() + 1).padStart(2, '0') + '-' + String(now.getDate()).padStart(2, '0');
  const y = new Date(now.getTime() - 864e5), yd = y.getFullYear() + '-' + String(y.getMonth() + 1).padStart(2, '0') + '-' + String(y.getDate()).padStart(2, '0');
  const m = d.match(/^(\d{4})-(\d{2})-(\d{2})$/);
  if (!m) return d;
  if (d === today) return t('今天');
  if (d === yd) return t('昨天');
  if (LANG === 'zh') return (+m[2]) + '月' + (+m[3]) + '日';
  try { return new Date(+m[1], +m[2] - 1, +m[3]).toLocaleDateString(LANG, { month: 'short', day: 'numeric' }); }
  catch (e) { return d.slice(5); }
}
function render(cat) {
  /* 只有「哨兵总览」保留吸顶六路播控; 手动保存/哨兵告警/行车记录 不再常驻播放器,
     点开列表里的卡片才进二级播放页 */
  const isAll = cat === ALL_CAT;
  document.body.classList.toggle('ovmode', isAll);
  document.body.classList.toggle('allmode', isAll);
  if (!isAll && !document.body.classList.contains('ovfull')) { ovStopAll(); ovEv = null; }
  const g = document.getElementById('grid'), e = document.getElementById('empty');
  g.innerHTML = '';
  renderFilters(cat);
  let evs = displayEvents(cat);
  evs = evs.filter(ev => matchReason(cat, ev));
  if (dateFilter !== 'all') evs = evs.filter(ev => dateOf(ev) === dateFilter);
  e.style.display = evs.length ? 'none' : 'block';
  if (!evs.length) {
    e.innerHTML = (reasonFilter !== 'all' || dateFilter !== 'all')
      ? '<div class="big">🔍</div><div>' + t('该筛选下暂无事件') + '<br><small style="font-size:12px">' + t('换个日期或点「全部」查看本分类所有事件') + '</small></div>'
      : EMPTY_HTML;
  }
  let prevDay = null;
  for (const ev of evs) {
    const day = dateOf(ev);
    if (day && day !== prevDay) {           // 日期分组小标题 (像官方App的"下午 14:00-17:59 · 3条")
      const n = evs.filter(x => dateOf(x) === day).length;
      const h = document.createElement('div'); h.className = 'dhead';
      h.innerHTML = '<b>' + dheadLabel(day) + '</b><span class="n">' + n + ' ' + t('条') + '</span>';
      g.appendChild(h);
      prevDay = day;
    }
    const card = document.createElement('div'); card.className = 'card';
    card.dataset.name = ovTarget(ev).name;
    const isTrip = !!ev._trip;
    /* 哨兵总览: 大六路封面 + 时间/下载 + 文件名, 点开就在上面六路一起播 */
    if (cat === ALL_CAT) {
      const groups0 = groupVideos(ev.videos || []);
      const vids0 = camSort(groups0.length ? groups0[0].vids : (ev.videos || []));
      const fb0 = sentryThumbSrc(ev, groups0) ||
        (vids0.length ? (vids0.find(v => v.cam === 'front') || vids0[0]).url.replace('/media/', '/thumb/') : '');
      const ovSrc0 = '/api/ovthumb?cat=' + encodeURIComponent(ev._cat || 'SentryClips') +
        '&name=' + encodeURIComponent(ovTarget(ev).name) + '&v=' + Math.round(ev.size || 0);
      const src0 = fb0 || ovSrc0;   /* 首图先直出: /api/ovthumb 拼图慢时不再让整张卡片空着 */
      const mm0 = ev.meta || {};
      const full0 = String(mm0.timestamp || '').replace('T', ' ').slice(0, 19) || fmtName(ev.name);
      card.className = 'card ovcard';
      const cat0 = ev._cat || 'SentryClips';
      card.dataset.cat = cat0;
      card.dataset.name = ovTarget(ev).name;
      card.innerHTML = `<div class="ovthumb"><img loading="lazy" decoding="async" src="${src0}" alt="" onerror="this.onerror=null;this.src='${fb0}'"><span class="cnum">${vids0.length} ${t('路')}</span></div>` +
        `<div class="ovrow"><span class="ovcat k-${cat0}">${t(CATS_NAME[cat0] || cat0)}</span>` +
        `<span class="ovtime">${fmtHMS(mm0.timestamp, ev.name)}</span></div>`;
      card.onclick = () => ovOpen(ev);
      g.appendChild(card);
      continue;
    }
    const groups = groupVideos(ev.videos);
    /* 行程卡用第一分钟的前视画面当封面; 普通事件仍用最后一组 */
    const vids = camSort(groups.length ? (isTrip ? groups[0] : groups[groups.length - 1]).vids : []);
    let th;
    if (vids.length) {
      /* 哨兵事件: 用触发摄像头在触发那一帧当封面; 其他/回落: 前摄像头第1秒 */
      const fbSrc = sentryThumbSrc(ev, groups) ||
        (vids.find(v => v.cam === 'front') || vids[0]).url.replace('/media/', '/thumb/');
      /* 总览卡片封面: 服务端把 6 路各抽一帧拼成 3x2 一张图; 生成失败就回落单路封面 */
      const ovSrc = (cat === ALL_CAT)
        ? '/api/ovthumb?cat=' + encodeURIComponent(ev._cat || 'SentryClips') +
          '&name=' + encodeURIComponent(ovTarget(ev).name) : '';
      const src = ovSrc || fbSrc;
      th = `<div class="thumb"><img loading="lazy" decoding="async" src="${src}" alt="" onerror="this.onerror=null;this.src='${fbSrc}'"><span class="cnum">${vids.length} ${t('路')}</span></div>`;
    } else {
      th = `<div class="thumb"><div class="ph">🎞</div></div>`;
    }
    const mm = ev.meta || {};
    const evCat = (cat === ALL_CAT) ? (ev._cat || 'SentryClips') : cat;
    /* 列表上只显示一个时间 HH:MM:SS; 地点/路数/大小 全部收进「详情」弹窗 */
    const tm = fmtHMS(mm.timestamp, ev.name);
    const tmTxt = isTrip ? tripHMS(ev._trip) : (tm || fmtName(ev.name));
    const title = tmTxt;
    /* 行程卡: 第二行补"→ 结束时刻 · N分", 一眼看出这是合并后的整段而不是一分钟 */
    const tripTag = isTrip
      ? `<div class="l2"><span class="tripdur">→ ${localClock(ev._trip.end)} · ${ev._trip.count}${t('分')}</span></div>` : '';
    card.innerHTML = th + `<div class="meta"><div class="mcol"><div class="l1"><span class="rt" title="${title}">${title}</span>${cat === ALL_CAT ? `<span class="ky k-${evCat}">${t(CATS_NAME[evCat] || evCat)}</span>` : ''}</div>${tripTag}</div></div>`;
    /* 卡片按钮竖排: 分享(上) / 导出(中) / 详情(下, 贴着图标那一列) */
    const metaEl = card.querySelector('.meta');
    if (metaEl) {
      const acts = document.createElement('div'); acts.className = 'acts';
      [['分享', () => openSharePop(ev)],
       ['导出', () => exportFromList(ev)],
       ['详情', () => openDetailPop(ev)]].forEach(([txt, fn]) => {
        const b = document.createElement('button');
        b.type = 'button'; b.className = 'dcbtn'; b.textContent = t(txt);
        b.onclick = (e) => { e.stopPropagation(); fn(); };
        acts.appendChild(b);
      });
      metaEl.appendChild(acts);
    }
    card.onclick = () => (cat === ALL_CAT ? ovOpen(ev) : ovOpenFull(ev));
    g.appendChild(card);
  }
  /* 总览页: 播放器默认放最新一条; 分类页不再自动开播, 等用户点卡片 */
  if (evs.length) {
    document.body.classList.remove('ovnone');
    if (isAll) {
      const same = ovEv && evs.some(x => ovTarget(x).name === ovTarget(ovEv).name);
      if (!same) {
        const f = evs[0];
        setTimeout(() => { if (document.body.classList.contains('ovmode')) ovOpen(f); }, 0);
      }
    }
  } else {
    /* 空分类: 把播放器收起, 别留一个带旧标题的黑框 */
    document.body.classList.add('ovnone');
    ovStopAll();
    ovEv = null;
  }
  applyLang();
}

function layoutPlayer() {
  const vg = document.getElementById('vgrid');
  if (vg.querySelector('.vcell.focused')) return;  // 单路放大时保持满屏
  const n = vg.children.length;
  if (!n) return;
  const d = gridDims(n);
  vg.style.gridTemplateColumns = `repeat(${d[0]},1fr)`;
  // 显式像素行高: 不依赖 CSS aspect-ratio (老版 iOS Safari 不支持时格子会塌陷/视频层溢出遮挡)
  const w = vg.clientWidth || 0;
  if (w > 0) {
    const gap = 3;
    const cw = (w - gap * (d[0] - 1)) / d[0];
    /* 单路: 按画面真实比例 (哨兵片源多为 4:3), 不然 16:9 的格子会把上下裁掉 */
    let ar = 9 / 16;
    if (n === 1) {
      const v0 = vg.querySelector('video');
      if (v0 && v0.videoWidth > 0 && v0.videoHeight > 0) ar = v0.videoHeight / v0.videoWidth;
    }
    vg.style.gridAutoRows = Math.round(cw * ar) + 'px';
  }
}
/* 点击任意一路: 单路铺满; 再点一次(或 Esc)恢复多路 */
function focusCell(cell) {
  const vg = document.getElementById('vgrid');
  const cells = [...vg.children];
  if (cells.length < 2) return;     // 单路模式已经是满宽, 再放大没有意义
  const wasFocused = cell.classList.contains('focused');
  cells.forEach(c => { c.classList.remove('focused'); c.style.display = ''; });
  if (wasFocused) { layoutPlayer(); return; }
  cell.classList.add('focused');
  cells.forEach(c => { if (c !== cell) c.style.display = 'none'; });
  vg.style.gridTemplateColumns = '1fr';
  vg.style.gridTemplateRows = '1fr';
}
/* 本次渲染要定位到的秒数 (触发时刻), 0 = 从头播 */
let pendSeek = 0;
/* 找出 event.json 触发时刻落在哪一段, 返回 {ix, off}; 对不上返回 null。
   一组哨兵片段通常是「触发前 1 分钟 + 触发 + 后续几分钟」, 触发点在中间某段,
   取 start <= 触发时刻 且最接近的那段 (片段实长约 60 秒, 上限放宽到 70 秒)。*/
function triggerClip(ev, clips) {
  const m = String((ev.meta || {}).timestamp || '').match(/^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})/);
  if (!m) return null;
  const tg = new Date(+m[1], +m[2] - 1, +m[3], +m[4], +m[5], +m[6]).getTime();
  if (!tg) return null;
  let best = null;
  (clips || []).forEach((c, i) => {
    const s = clipEpoch(c.key);
    if (!s || s > tg) return;
    const off = (tg - s) / 1000;
    if (off <= 70 && (!best || s > best.s)) best = { ix: i, off: off, s: s };
  });
  return best;
}
/* 画面模式: 'all' = 全览 (所有方位同屏), 其他 = 单路 (只加载这一路的视频)。
   默认是触发摄像头那一路 —— 单路既秒开又省流量, 其他方位等用户点按钮再加载。 */
let camSel = 'all';
function triggerCam(ev) {
  const md = (ev && ev.meta) || {};
  const c = md.camera;
  if (c === undefined || c === null || String(c).trim() === '' || !isSentryEv(md)) return '';
  return CAM_IDX[+c] || '';
}
function pickDefaultCam() {
  const vs = curVids();
  const tc = triggerCam(cur);
  if (tc && vs.some(v => (v.cam || '') === tc)) return tc;
  const s = camSort(vs);
  return s.length ? (s[0].cam || '') : 'all';   // 没有触发画面信息就用第一路(通常是前视)
}
/* 单路 ↔ 全览切换: 保留当前进度, 只加载被选中的那一路 */
function setCam(c) {
  if (c === camSel) return;
  const old = document.querySelector('#vgrid video');
  const t0 = old ? (old.currentTime || 0) : 0;
  camSel = c;
  pendSeek = t0;          // 换画面不回到片头, 接着刚才的位置播
  renderClip();
}
function renderCamBar() {
  const bar = document.getElementById('cambar');
  const all = camSort(curVids());
  if (!bar) return;
  /* 只有一路画面时没必要显示选择条 */
  if (all.length < 2) { bar.className = 'cambar'; bar.innerHTML = ''; return; }
  const tc = triggerCam(cur);
  bar.className = 'cambar show';
  bar.innerHTML =
    `<button class="${camSel === 'all' ? 'on' : ''}" onclick="setCam('all')">${t('六路全景')}</button>` +
    `<button class="${camSel === 'quad' ? 'on' : ''}" onclick="setCam('quad')">${t('四路全景')}</button>` +
    all.map(v => {
      const c = v.cam || '';
      const isTrig = !!c && c === tc;
      return `<button class="${camSel === c ? 'on' : ''}${isTrig ? ' trig' : ''}"` +
        (isTrig ? ' title="触发画面"' : '') + ` onclick="setCam('${c}')">${camLabel(c)}</button>`;
    }).join('');
}
let detailNoPlay = false;   // 从列表「详情」进入: 只显示首帧+信息, 不自动起播
function openPlayer(ev, noPlay) {
  /* 从总览点开时事件已经带 _cat; 从分类页点开就用当前分类补上 */
  if (ev && !ev._cat) ev._cat = currentCat;
  cur = ev;
  detailNoPlay = !!noPlay;
  startPlaybackSession();
  autoNext = true;   // 所有记录都连续播: 行车行程整段、哨兵/手动保存事件内的多分钟段
  autoNexting = false;
  curClips = groupVideos(ev.videos);
  kicked = new Set();      // 新事件重新计算预转范围
  /* 多分钟事件从第一段开始连续播完; 触发时刻仍在片段条上用 trig 标出,
     想直接看触发瞬间就点那个带标记的片段。行程卡本来就从第一分钟开始。 */
  curClipIx = 0;
  pendSeek = 0;
  camSel = pickDefaultCam();     // 默认单路: 触发摄像头
  renderClip();
}
/* 播放器打开/切段时, 把相邻段的当前清晰度让服务端提前转好。
   预热只覆盖触发段±1 组, 但用户会点任意片段芯片 —— 现看现转要每路十几秒,
   提前一分钟踢一脚, 切过去基本就是秒开。 */
let kicked = new Set();
function kickGroup(ix) {
  const c = curClips[ix];
  const q = effQ();                 // 多路时自动压到最高 360p
  if (!c || q === 'orig') return;
  const tag = q + ' ' + c.key + ' ' + camSel;
  if (kicked.has(tag)) return;
  kicked.add(tag);
  /* 6 路全览时只预转前 2 路: 一次把六路全塞进转码队列会占满 4 核, 连正在播的画面都跟着卡;
     其余几路等播放时按需转, 谁先看谁先转。 */
  const vids = (camSel === 'all' || camSel === 'quad') ? camSort(c.vids).slice(0, 2)
                                : c.vids.filter(v => (v.cam || '') === camSel);
  const paths = vids.map(v => v.url);
  if (!paths.length) return;
  try { fetch('/api/kick', {method: 'POST', headers: {'Content-Type': 'application/json'},
    body: JSON.stringify({paths: paths, q: q, sid: playbackSid})}).catch(() => {}); } catch (e) {}
}
/* 数据盘占用: 单一数据盘(ext4) + 派生/缩略图内部缓存; 无预缓冲/自动清理 */
async function pollDataDisk() {
  try {
    const r = await fetch('/api/storage/status', {cache: 'no-store'});
    if (!r.ok) return;
    const d = await r.json();
    const fsz = n => n >= 1073741824 ? (n / 1073741824).toFixed(1) + 'GB' : Math.round(n / 1048576) + 'MB';
    const pctOf = (a, b) => (b > 0 ? Math.round(a * 100 / b) + '%' : '-');
    /* 数据盘按「实际占用 / 分区容量」显示：实际占用扣掉虚拟U盘镜像, 不被镜像撑成 90%+ */
    const fileUsed = (d.data_file_used !== undefined) ? d.data_file_used : (d.data_used || 0);
    const areaTotal = (d.data_area_total !== undefined) ? d.data_area_total : (d.data_total || 0);
    const dp = areaTotal ? Math.min(100, fileUsed * 100 / areaTotal) : 0;
    const av = document.getElementById('pwarc'), ab = document.getElementById('pwarcbar');
    if (av) av.textContent = fsz(fileUsed) + ' / ' + fsz(areaTotal) + ' · ' + dp.toFixed(1) + '%';
    if (ab) { ab.style.width = dp + '%'; ab.style.background = storColor(dp); }
    const note = document.getElementById('xfs-note');
    if (note) {
      const left = Math.max(0, areaTotal - fileUsed);
      const imgSize = d.img_size || 0, imgUsed = d.img_used || 0;
      const lowPct = Number(d.data_area_pct || 0);
      const warn = lowPct >= 90 ? ('⚠ 数据区已用 ' + lowPct.toFixed(0) + '%，已自动清理缓存，请清理旧作品 · ') : '';
      note.textContent = warn + '分区 ' + fsz(d.data_total || 0) + ' · 镜像 ' + fsz(imgSize) +
        (imgUsed ? '（车机可用 ' + fsz(imgUsed) + '，' + pctOf(Math.max(0, imgSize - imgUsed), imgSize) + ' 安全保留不外占）' : '') +
        ' · 数据区 ' + fsz(areaTotal) + '，已用 ' + fsz(fileUsed) + '，可再用 ' + fsz(left);
    }
    const fv = document.getElementById('pwfm4'), fb2 = document.getElementById('pwfm4bar');
    if (fv) fv.textContent = fsz(d.derived_used || 0);
    if (fb2) fb2.style.width = (d.data_total ? Math.min(100, (d.derived_used || 0) * 100 / d.data_total) : 0) + '%';
    const tv = document.getElementById('pwthumb'), tb = document.getElementById('pwthumbbar');
    if (tv) tv.textContent = fsz(d.thumb_used || 0);
    if (tb) tb.style.width = (d.data_total ? Math.min(100, (d.thumb_used || 0) * 100 / d.data_total) : 0) + '%';
  } catch (e) {}
}
setInterval(pollDataDisk, 8000);
pollDataDisk();
probeNetKind();   // 让服务端判断当前是局域网还是公网, 自动模式下据此选默认画质
if (dbgPlay) measureSpeed();   // 开了播放详情就马上测一次下行
/* 缓存同步已实时化(5 秒轻扫登记), 定时调度面板已移除 */
/* 多路同看: 直接等目标档(最高 360p), 有更低替代档先播; 不再让六格各自拉原画把上行打满。 */
function waitVariantMulti(vid, baseUrl, cl) {
  /* 多路全览不再先拉 6 路原画(那是 40Mbps 级别), 最高只等 360p; 没就绪先显示生成中,
     有更低替代档先播。等太久就提示改单路看, 不偷偷回原画。 */
  let tries = 0, done = false;
  const q = effQ();
  const swap = (url) => {
    const t0 = vid.currentTime || 0, wasPlaying = !vid.paused;
    vid.src = url; vid.load();
    vid.addEventListener('loadedmetadata', () => {
      try { if (t0 > 0.2) vid.currentTime = t0; } catch (e) {}
      if (wasPlaying) vid.play().catch(() => {});
    }, {once: true});
    cl.style.display = 'none';
  };
  cl.innerHTML = '<span class="spin"></span><span>' + t('生成') + ' ' + q + '…</span>';
  const tick = async () => {
    if (done || !vid.isConnected) return;
    let note = '';
    try {
      const r = await fetch(baseUrl + '?q=' + q +
        (playbackSid ? '&sid=' + encodeURIComponent(playbackSid) : '') + '&probe=1',
        {headers: {Range: 'bytes=0-0'}, cache: 'no-store'});
      note = r.headers.get('X-TSF-Variant') || '';
    } catch (e) {}
    if (!note || note === q) { done = true; swap(qUrl(baseUrl)); return; }
    if (note.indexOf('alt:') === 0 && !vid._altQ) {
      vid._altQ = note.slice(4);
      swap(baseUrl + '?q=' + vid._altQ + (playbackSid ? '&sid=' + encodeURIComponent(playbackSid) : ''));
    }
    if (++tries < 40) setTimeout(tick, 1500);
    else cl.innerHTML = '<span>' + t('生成较慢, 可切单路先看') + '</span>';
  };
  setTimeout(tick, 400);
}
const PREV_SEC = __PREVIEW_SEC__;   // 预解码秒数, 由服务端设置注入
function renderClip() {
  const ev = cur;
  compositeGen++;
  resetMainNoProg(); mainNoProgReloads = 0;
  const seekTo = pendSeek;   // 本次渲染消费掉定位点, 之后换语言等重渲染不会又跳一次
  pendSeek = 0;
  const clip = curClips[curClipIx] || { key: '', vids: [] };
  const vg = document.getElementById('vgrid');
  /* 换渲染前必须亲手停掉旧 video: 只 innerHTML='' 的话 Chrome 会把旧源继续下载完,
     僵尸请求占满同域 6 连接和服务端媒体并发名额, 新播放排队 20s 吃 503 → 「加载失败」。
     预缓冲时代僵尸只下 770KB 瞬间结束看不出问题; 回退原画(几十MB)后立刻暴露。 */
  vg.querySelectorAll('video').forEach(v => {
    try { v.pause(); v.removeAttribute('src'); v.load(); } catch (e) {}
  });
  vg.innerHTML = '';
  /* 单路模式: 只这一路进 DOM —— 没被选中的方位连请求都不会发出去 */
  const allVids = camSort(clip.vids);
  let shown = allVids;
  if (camSel === 'quad') {
    /* 四路全景: 1前视 2左B柱 3后视 4右B柱 (2x2 从左上到右下) */
    const want = ['front', 'left_repeater', 'back', 'right_repeater'];
    const four = want.map(c => allVids.find(v => (v.cam || '') === c)).filter(Boolean);
    if (four.length >= 2) shown = four; else camSel = 'all';
  } else if (camSel !== 'all') {
    const one = allVids.filter(v => (v.cam || '') === camSel);
    if (one.length) shown = one;
    else camSel = 'all';          // 这一段没有该方位, 退回全览
  }
  /* 最小双播放器: 远程/手动选了合成时, 用一个合成流替换 N 个原生 video。
     单路不合成(本来就只有一条流), 合成失败由 8 秒看门狗或 error 退回六路原生。 */
  const nativeN = shown.length;
  if (wantComposite(nativeN)) {
    shown = [{ cam: 'all', url: compositeUrl(shown, nativeN), _composite: true, _nativeN: nativeN }];
  }
  multiMode = shown.length > 1;   // 仅标记多路, 不再据此改档位
  shown.forEach((v, vi) => {
    const cell = document.createElement('div'); cell.className = 'vcell';
    cell.dataset.cam = v.cam || '';
    const vid = document.createElement('video');
    /* 每格封面: 哨兵/手动保存用该机位首分钟抽帧; 行车记录仪用车机单张 thumb.png。
       起播前/卡顿时先显示封面, 不黑屏。 */
    {
      const pm = (v.url || '').split('?')[0].match(/\/media\/([^/]+)\/([^/]+)\//);
      if (pm) {
        vid.poster = pm[1] === 'RecentClips'
          ? '/thumb/' + pm[1] + '/' + pm[2] + '/' + (v.url.split('?')[0].split('/').pop())
          : '/api/camthumb?cat=' + encodeURIComponent(pm[1]) + '&name=' + encodeURIComponent(pm[2]) + '&cam=' + encodeURIComponent(v.cam === 'all' ? 'front' : v.cam);
      }
    }
    const srcGen = (vid._srcGen = (vid._srcGen || 0) + 1);
    /* 画质按用户选择: 先拿同档位的 15 秒预缓冲秒开, 播到 14 秒无缝切完整档;
       预缓冲没命中时后端先给原画 + 后台马上转, 这里轮询到预览就原地热切,
       不再出现「选了 360p 却整段放原画」 */
    vid._composite = !!v._composite;
    vid._baseUrl = vid._composite ? '' : v.url;
    /* 多路时按实际路数算档位: 3 路以上自动压到 720p, 单路按用户选择 */
    vid._fullUrl = vid._composite ? v.url : qUrl(v.url, shown.length);
    let vsrc = vid._fullUrl;
    /* 合成播放器: 只支持连续播放, 不做预缓冲/任意拖动; 由主看门狗做 8 秒回退 */
    if (vid._composite) {
      vsrc = v.url;
      /* 哨兵事件: 已预合成好时把播放头直接落在事发时刻(往后拖能回看触发前的画面)。
         没合成好的首次流式播放不能 seek, 保持从头播。 */
      try {
        fetch('/api/comp_meta?' + (v.url.split('?')[1] || ''), {cache: 'no-store'})
          .then(r => r.json()).then(d => {
            const off = d && d.cached ? Number(d.offset || 0) : 0;
            if (!vid.isConnected || !(off > 0.5)) return;
            const jump = () => {
              try { if (off < (vid.duration || 1e9) - 1) vid.currentTime = off; } catch (e) {}
            };
            if (vid.readyState >= 1) jump();
            else vid.addEventListener('loadedmetadata', jump, {once: true});
          }).catch(() => {});
      } catch (e) {}
    }
    /* 多路(3路以上)+选了非原画档: 目标档没就绪时先用 360p 预缓冲顶上。
       6 路同时等其他档要十几秒, 这期间播 4K 原画手机必卡; 360p 转码最快, 首帧 3 秒内,
       播到 14 秒由 tick/switchPreviewVideos 自动切回目标档。先 0 字节 probe 一次确认,
       目标档已就绪(响应头无 X-TSF-Variant)就保持原 src, 不做多余降档。 */
    const multiLow = !vid._composite && shown.length >= 3 && effQ(shown.length) !== 'orig' && vi < 2;
    if (multiLow) {
      const sep0 = vid._fullUrl.indexOf('?') >= 0 ? '&' : '?';
      fetch(vid._fullUrl + sep0 + 'probe=1', {headers: {Range: 'bytes=0-0'}, cache: 'no-store'})
        .then(r => r.headers.get('X-TSF-Variant') || '')
        .then(note => {
          /* 探测回调不能在 renderClip 刚赋值 vid.src 之前插进来; 放到下一拍执行。 */
          setTimeout(() => {
          if (!vid.isConnected || !note || vid._preview || vid._srcGen !== srcGen) return;
          vid._preview = true; vid._wantPreview = true;
          const t0 = vid.currentTime || 0;
          vid.src = v.url + '?q=360p&preview=' + PREV_SEC +
            (playbackSid ? '&sid=' + encodeURIComponent(playbackSid) : '');
          /* 换了 360p 顶上, 目标档就没人请求过, 后台也不会生成 -> 永远停在 360p。
             这里再打一个目标档的 0 字节请求, 服务端据此把目标 preview + 完整档排进队列。 */
          try { fetch(vid._fullUrl + sep0 + 'preview=' + PREV_SEC,
            {headers: {Range: 'bytes=0-0'}, cache: 'no-store'}).catch(() => {}); } catch (e) {}
          vid.addEventListener('loadedmetadata', () => {
            try { if (t0 > 0.2) vid.currentTime = t0; } catch (e) {}
          }, {once: true});
          }, 0);
        }).catch(() => {});
    }
    if (!vid._composite && seekTo < PREV_SEC - 1) {
      vsrc += (vsrc.indexOf('?') >= 0 ? '&' : '?') + 'preview=' + PREV_SEC;
      vid._wantPreview = true;
      vid.addEventListener('loadedmetadata', () => {
        if (!vid.duration) return;
        if (vid.duration <= PREV_SEC + 1.5) { vid._preview = true; return; }
        vid._wantPreview = false;   // 拿到的是原画: 预览还没转好, 轮询等它
        const qAt = curQ;
        let tries = 0;
        const hot = () => {
          if (!vid.isConnected || vid._preview || curQ !== qAt) return;
          if (++tries > 40) return;                       // 最多等 60 秒, 之后保持原画
          variantStateOf(vid, (d) => {
            if (!vid.isConnected || vid._preview || curQ !== qAt) return;
            /* 目标完整档已经好了: 不要再退回短预览(会把画质降下来), 交给 waitFullQ 原地切 */
            if (d && d.ok && d.full) { vid._wantPreview = false; return; }
            if (!(d && d.ok && d.preview)) { setTimeout(hot, 1500); return; }
            const sep = vid._fullUrl.indexOf('?') >= 0 ? '&' : '?';
            const keep = vid.currentTime || 0;
            const wasPlaying = !vid.paused;
            vid._preview = true; vid._wantPreview = true;
            vid.src = vid._fullUrl + sep + 'preview=' + d.preview;
            vid.addEventListener('loadedmetadata', () => {
              try { vid.currentTime = Math.min(keep, Math.max(0, (vid.duration || 0) - 0.2)); } catch (e) {}
              if (wasPlaying) tryPlay(vid);
            }, { once: true });
          });
        };
        setTimeout(hot, 1000);
      });
    }
    /* 目标档没转好时服务端会先给原画/低档顶上: 元数据一到就静默等目标完整档, 就绪后原地热切。
       若拿到的是 20 秒左右的预缓冲档(服务端低档兜底), 按预缓冲处理, 到点由 tick 切完整档。 */
    vid.addEventListener('loadedmetadata', () => {
      if (!vid.isConnected) return;
      if (vid._composite) {
        /* 合成的 fMP4 没有预缓冲/完整档概念; 元数据到了就按单格重新算高度 */
        layoutPlayer();
        return;
      }
      if (!vid._preview && !vid._wantPreview && vid.duration
          && vid.duration <= PREV_SEC + 1.5 && String(vid.src).indexOf('preview=') < 0) {
        vid._preview = true;
      }
      if (vid._preview || !vid.isConnected) return;
      const qAt = effQ(shown.length);
      if (qAt && qAt !== 'orig') waitFullQ(vid, qAt);
    });
    vid.src = vsrc;
    if (vid._composite) {
      const cg = compositeGen;
      setTimeout(() => {
        if (cg !== compositeGen || !vid.isConnected || !vid._composite || vid._compHinted) return;
        if (vid.readyState < 1 && !compositeFallback) {
          vid._compHinted = true;
          try { toast('服务端合成 20 秒没有画面, 建议手动切回六路原生'); } catch (e) {}
        }
      }, 20000);
    }
    vid.muted = true; vid.defaultMuted = true; vid.preload = 'metadata';
    /* 每格加载状态: 转码/缓冲时显示提示, 避免黑屏让人以为坏了 */
    const cl = document.createElement('div'); cl.className = 'cload';
    cl.innerHTML = '<span class="spin"></span><span>加载中…</span>';
    const clDone = () => { cl.style.display = 'none'; };
    vid.addEventListener('loadeddata', clDone);
    vid.addEventListener('playing', clDone);
    /* 抓当前帧生成整张静态图。卡顿时用它顶住画面: 直接留着 video 会因解码器重置
       把画面切成 2~4 块(硬件解码局部刷新), 看着像拼贴。 */
    const freezeFrame = () => {
      if (vid.readyState < 2 || !vid.videoWidth) return null;
      try {
        const cv = document.createElement('canvas');
        cv.width = vid.videoWidth; cv.height = vid.videoHeight;
        cv.style.cssText = 'position:absolute;inset:0;width:100%;height:100%;object-fit:contain;background:#000;z-index:3';
        cv.getContext('2d').drawImage(vid, 0, 0, cv.width, cv.height);
        cell.appendChild(cv);
        return cv;
      } catch (e) { return null; }
    };
    vid.addEventListener('error', () => {
      if (vid._composite && !compositeFallback && !vid._compHinted) {
        vid._compHinted = true;
        try { toast('服务端合成加载失败, 建议手动切回六路原生'); } catch (e) {}
        return;
      }
      /* 卡顿/断流: 用整帧静态图保持画面, 后台静默重试, 重试期间不显示解码中的 video。 */
      cl.style.display = 'none';
      const u = vid.currentSrc || vid.src;
      if (!vid._freeze) vid._freeze = freezeFrame();
      if (vid._freeze) vid.style.visibility = 'hidden';
      if ((vid._camRetry || 0) >= 5) return;
      vid._camRetry = (vid._camRetry || 0) + 1;
      setTimeout(() => {
        if (!vid.isConnected || vid._srcGen !== srcGen) return;
        const keep = vid.currentTime || 0;
        try {
          vid.src = u + (u.indexOf('?') >= 0 ? '&' : '?') + 'r=' + vid._camRetry;
          vid.load();
          vid.addEventListener('loadedmetadata', () => {
            try { if (keep > 0.2) vid.currentTime = Math.min(keep, (vid.duration || keep) - 0.2); } catch (e) {}
          }, { once: true });
        } catch (e) {}
      }, 2000 * vid._camRetry);
    });
    const camResumed = () => {
      vid._camRetry = 0;
      if (vid._freeze) { vid._freeze.remove(); vid._freeze = null; }
      vid.style.visibility = '';
    };
    vid.addEventListener('loadeddata', camResumed);
    vid.addEventListener('playing', camResumed);
    vid.addEventListener('waiting', () => { cl.style.display = ''; });
    /* 注意: 这里不再往 #qhint 塞「正在转码」的提示 —— 那段文案是 2.8.x 早期「点开才转码」的残留,
       现在新事件触发段已经预热好了, 中途一次带宽抖动也会触发 waiting, 提示纯属误导。
       每格自己有「缓冲中…」遮罩, 足够表达状态; #qhint 只留给手动切清晰度时用。
       现在 /media 未命中画质缓存会先给原画 + 后台转码, 首帧不再干等十几秒。*/
    vid.addEventListener('canplay', () => { document.getElementById('qhint').style.display = 'none'; });
    if (autoNext) {
      vid.addEventListener('ended', () => {
        /* 预览档结束由 tick/switchPreviewVideos 接管, 这里只处理完整档 */
        if (vid._preview || vid._wantPreview) return;
        tripMaybeNext();
      });
    }
    vid.setAttribute('muted', ''); vid.setAttribute('playsinline', '');
    vid.setAttribute('webkit-playsinline', ''); vid.setAttribute('x5-playsinline', '');
    /* 触发段: metadata 一到就跳到触发前几秒, 不然会先从片段开头播一遍 */
    if (seekTo > 0) {
      const ap = () => {
        const d0 = isFinite(vid.duration) ? vid.duration : 0;
        try { vid.currentTime = d0 ? Math.min(seekTo, Math.max(0, d0 - 0.4)) : seekTo; } catch (e) {}
      };
      vid.addEventListener('loadedmetadata', ap);
      if (vid.readyState >= 1) ap();
    }
    const lb = document.createElement('span'); lb.className = 'clabel'; lb.textContent = camShort(v.cam);
    cell.appendChild(vid); cell.appendChild(cl); cell.appendChild(lb);
    attachDbg(cell, vid);
    cell.onclick = () => focusCell(cell);
    /* 单路: 拿到真实宽高后按画面比例重算格子高度 (4:3 片源不再被裁) */
    if (shown.length === 1) {
      vid.addEventListener('loadedmetadata', () => { if (vg.children.length === 1) layoutPlayer(); });
    }
    vg.appendChild(cell);
  });
  vg.classList.toggle('one', shown.length === 1);   // 单路: 交给 JS 按画面比例定行高
  renderCamBar();
  document.getElementById('ic-time').textContent = evTime(ev);
  const pt = document.getElementById('ptitle');
  /* 总览里混着三类事件, 标题按这条事件真实归属的分类走 */
  const pcat = (cur && cur._cat) ? cur._cat : currentCat;
  /* 标题: 时间 · 地点 (分类已由下面的小标签体现, 不在这里重复"手动保存") */
  const _mP = ev.meta || {};
  const locP = locShort(_mP);
  const _rsP = _mP.reason || '';
  const _rlP = (_rsP && _rsP.indexOf('user_interaction') !== 0) ? (reasonLabel(_rsP) || '') : '';
  if (pt) pt.textContent = evTime(ev) + (locP ? ' · ' + locP : '') + (_rlP ? ' · ' + _rlP : '');
  document.getElementById('ic-cat').textContent = t(CATS_NAME[pcat] || pcat);
  const md0 = ev.meta || {};
  /* 大字也用短名: 地点 > 哨兵触发原因 > 分类; 手动保存这类不再写"点击行车记录仪图标保存" */
  const _bigLoc = locShort(md0);
  const _bigR = (md0.reason && md0.reason.indexOf('user_interaction') !== 0) ? (reasonLabel(md0.reason) || '') : '';
  document.getElementById('ic-big').textContent = _bigLoc || _bigR || t(CATS_NAME[pcat] || pcat);
  const mb = (ev.size || 0) / 1048576;
  /* 详情页不再放播放器, 这里只报这条记录有几路画面 */
  const camTxt = clip.vids.length ? (clip.vids.length + ' ' + t('路画面')) : t('无画面');
  document.getElementById('ic-sub').innerHTML = camTxt + ' · <span id="ic-dur">--:--</span>' + (mb >= 0.05 ? ' · ' + (mb >= 1 ? mb.toFixed(1) + ' MB' : Math.round(mb * 1024) + ' KB') : '');
  const cb = document.getElementById('clipbar');
  if (curClips.length > 1) {
    const hitClip = triggerClip(ev, curClips);
    cb.classList.add('show');
    cb.innerHTML = '<span class="ick" style="min-width:auto;align-self:center">片段</span>' +
      curClips.map((c, i) => {
        const t = (c.key.split('_')[1] || c.key).replace(/-/g, ':');
        const isTrig = hitClip && hitClip.ix === i;
        return `<button class="${i === curClipIx ? 'on' : ''}${isTrig ? ' trig' : ''}"` +
          (isTrig ? ' title="触发时刻在这段"' : '') +
          ` onclick="switchClip(${i})">${t}</button>`;
      }).join('');
  } else {
    cb.classList.remove('show');
    cb.innerHTML = '';
  }
  const md = ev.meta || {};
  let rh = '';
  rh += '<div data-k="time"><span class="ick">时间</span>' + (md.timestamp ? md.timestamp.replace('T', ' ') : fmtFull(ev.name)) + '</div>';
  if (md.city) rh += '<div data-k="city"><span class="ick">城市</span>' + md.city + '</div>';
  const _ah = amapHref(md);
  if (md.street || _ah) rh += '<div data-k="street"><span class="ick">位置</span>' + (md.street || md.city || '') + (_ah ? ' <a class="icmap" href="' + _ah + '" target="_blank" rel="noopener">看地图</a>' : '') + '</div>';
  if (md.est_lat && md.est_lon) rh += '<div data-k="coord"><span class="ick">坐标</span>' + md.est_lat + ', ' + md.est_lon + '</div>';
  if (md.reason) rh += '<div><span class="ick">触发原因</span>' + (reasonLabel(md.reason) || md.reason) + '</div>';
  /* camera 字段只有哨兵事件有意义; 手动保存等也会带 camera:"0" */
  if (md.campaign_id) rh += '<div><span class="ick">活动ID</span>' + md.campaign_id + '</div>';
  rh += '<div><span class="ick">画面</span>' + clip.vids.length + ' 路</div>';
  if (curClips.length > 1) rh += '<div><span class="ick">片段</span>共 ' + curClips.length + ' 段, 当前第 ' + (curClipIx + 1) + ' 段</div>';
  rh += camSort(clip.vids).map(v => '<div><span class="ick">' + camLabel(v.cam) + '</span>' + v.url.split('/').pop() + '</div>').join('');
  if (!md.timestamp) rh += '<div><span class="ick">元数据</span>无 event.json（该事件未写入元数据）</div>';
  const rows = document.getElementById('ic-rows');
  rows.innerHTML = rh;
  rows.classList.remove('open');
  document.getElementById('ic-fold').textContent = '展开详细数据 ⌄';
  layoutPlayer();
  document.getElementById('player').classList.add('open');
  requestAnimationFrame(layoutPlayer);  // 可见后再算一次, 保证拿到真实宽度设置像素行高
  const sm = document.getElementById('startmask');
  if (detailNoPlay) {
    /* 列表「详情」进来: 画面停在首帧, 点遮罩才开始播, 不跟顶部播放器抢解码 */
    detailNoPlay = false;
    sm.classList.add('show');
  } else {
    if ('ontouchstart' in window) { sm.classList.add('show'); }
    playAll();
  }
  /* 相邻组预热只在单路时做: 6 路全览时再预热前后两组, 等于同时排十几条转码, 反而把当前播放拖死 */
  if (camSel !== 'all' && camSel !== 'quad') {
    kickGroup(curClipIx + 1);   // 前后相邻组提前转码, 切段不再等十几秒
    kickGroup(curClipIx - 1);
  }
  if (syncTimer) clearInterval(syncTimer);
  syncTimer = setInterval(tick, 250);
  const sortedVids = camSort(shown);
  loadTelemetry(sortedVids.length ? sortedVids[0].url : null, md);
}

/* ---------- 行车遥测面板 (SEI, 视频上方) ---------- */
let telT0 = null, TEL_META = {};
let telReq = 0, TEL_URL = '';      // 请求序号 + 当前已加载的片段, 防止返回几次后数据被旧请求清掉
function loadTelemetry(url, meta) {
  const token = ++telReq;
  TEL_META = meta || {};
  const p = document.getElementById('tpanel'), card = document.getElementById('infocard');
  /* 换段立即失效上一段遥测: 数值重置 + 灰显, 等新段数据回来再点亮。
     旧做法"先保留旧数据等新的"会在无 SEI 段残留上一分钟的车速/时间戳。 */
  if (url !== TEL_URL) {
    TEL = null; TEL_URL = url; seiPrevT = -1;
    /* 换片段(尤其从有 SEI 的行车记录切到无 SEI 的哨兵告警): 面板立刻收起,
       等新片段真的有遥测再点亮; 旧做法留 stale 灰显会先露出一条全 "—" 的空框 */
    p.classList.remove('show', 'stale', 'plain');
    const q = id => document.getElementById(id);
    q('tp-spd').textContent = '—'; q('tp-gear').textContent = '—'; q('tp-thr-n').textContent = '—';
    q('tp-brk').classList.remove('on');
    q('tp-bl').classList.remove('on'); q('tp-br').classList.remove('on');
  }
  if (!TEL && !p.classList.contains('stale')) p.classList.remove('show', 'plain');
  if (card) card.classList.remove('plain');
  p.classList.add('folded');   // 详细数据默认折叠
  document.getElementById('tp-fold').textContent = '详细 ⌄';
  document.getElementById('tp-loc').textContent = locShort(TEL_META);
  const _co = document.getElementById('tp-coord');
  if (_co) _co.textContent = (TEL_META.est_lat && TEL_META.est_lon) ? (TEL_META.est_lat + ', ' + TEL_META.est_lon) : '—';
  /* 地点和坐标都没有时整块不占位, 免得留两行空标签 */
  const _pl = document.querySelector('#tpanel .tp-place');
  const _hasPlace = !!(locShort(TEL_META) || (TEL_META.est_lat && TEL_META.est_lon));
  if (_pl) _pl.style.display = _hasPlace ? '' : 'none';
  if (!_hasPlace && !TEL) p.classList.remove('show');   /* 没遥测又没地点: 整块别显示 */
  // 触发画面摄像头: 只有哨兵事件显示 (手动保存等也会带无意义的 camera:"0")
  /* 触发机位不再单独写一行文字: 直接标在对应那一路的机位标签上(标红) */
  const camTag = document.getElementById('tp-tag');
  if (camTag) { camTag.classList.remove('show'); camTag.innerHTML = ''; }
  telT0 = null;
  if (!url) { TEL = null; TEL_URL = ''; p.classList.remove('show', 'plain', 'stale'); return; }
  const m = url.match(/(\d{4})-(\d{2})-(\d{2})_(\d{2})-(\d{2})-(\d{2})/);
  if (m) telT0 = new Date(+m[1], +m[2]-1, +m[3], +m[4], +m[5], +m[6]);
  // 顶部时间: 优先 event.json 的 timestamp, 否则退回片段文件名里的时间
  const ts = String(TEL_META.timestamp || '').replace('T', ' ').replace(/\.\d+/, '').replace(/Z$/, '').slice(0, 19);
  document.getElementById('tp-date').textContent = ts || (telT0 ? fmtTelDate(telT0) : '—');
  const fp = url.replace('/media/', '/archive/');
  const okTel = d => !!(d && d.ok && d.frames && d.frames.length);
  const apply = d => {
    if (token !== telReq) return;      // 已有更新的请求: 旧结果直接丢弃, 别覆盖新段数据
    if (!okTel(d)) { if (!TEL) showPlainPanel(); return; }
    TEL = d;
    p.classList.add('show');
    /* 上一段无遥测时留下的 plain 必须清掉, 否则后面有 SEI 的段驾驶数据一直被隐藏 */
    p.classList.remove('stale', 'plain');
    if (card) card.classList.remove('plain');
    renderHud(d.frames[0]);
    /* 技能包仪表: 模块就绪后按当前播放位置画一帧 (预览与截图/导出共用同一份模块) */
    seiHudReady().then(() => seiHudForce(seiNowTime()));
    const rows = document.getElementById('ic-rows');
    if (!rows) return;
    ['time', 'city', 'street', 'coord', 'camera'].forEach(k => {
      const el = rows.querySelector('div[data-k="' + k + '"]');
      if (el) el.remove();
    });
    rows.insertAdjacentHTML('beforeend',
      '<div><span class="ick">刹车占比</span>' + d.brake_ratio + '%</div>' +
      '<div><span class="ick">遥测</span>SEI 元数据 · ' + d.count + ' 帧 @ ' + d.fps + 'fps</div>');
  };
  /* 六路播放会占满同域连接, 遥测请求偶尔超时: 重试两次, 不要直接降级成"只有时间地点" */
  const attempt = left => {
    fetch('/api/telemetry?path=' + encodeURIComponent(fp), { cache: 'no-store' })
      .then(r => r.json())
      .then(d => {
        if (token !== telReq) return;
        if (okTel(d)) { apply(d); return; }
        if (left > 0) { setTimeout(() => attempt(left - 1), 1200); return; }
        showPlainPanel();
      })
      .catch(() => {
        if (token !== telReq) return;
        if (left > 0) { setTimeout(() => attempt(left - 1), 1200); return; }
        if (!TEL) showPlainPanel();
      });
  };
  attempt(2);
}
/* 哨兵/停车片段没有 SEI 遥测: 顶部仍然显示 时间 + 城市·位置, 只是不带车速/挡位 */
function showPlainPanel() {
  const p = document.getElementById('tpanel'), card = document.getElementById('infocard');
  p.classList.add('plain');            /* 只切样式, 不展开: 无 SEI 时整个面板不显示 */
  p.classList.remove('show', 'stale');
  /* 连地点/坐标都没有(或地点文字是空的)就别留一个空面板: 否则播放区上面会多出一条白框 */
  const _pl2 = document.querySelector('#tpanel .tp-place');
  const _txt = _pl2 ? (_pl2.innerText || '').replace(/\s+/g, '') : '';
  const _hasPlace2 = !!_txt && _txt.replace(/位置未知|未知/g, '') !== '';
  if (!_pl2 || _pl2.style.display === 'none' || !_hasPlace2) p.classList.remove('show');
  if (card) card.classList.add('plain');
  ['time', 'city', 'street', 'camera'].forEach(k => {
    const el = document.querySelector('#ic-rows > div[data-k="' + k + '"]');
    if (el) el.remove();
  });
  layoutPlayer();
}
function fmtTelDate(dt) {
  const z = n => (n < 10 ? '0' : '') + n;
  return dt.getFullYear() + '/' + z(dt.getMonth()+1) + '/' + z(dt.getDate()) + ' ' +
    z(dt.getHours()) + ':' + z(dt.getMinutes()) + ':' + z(dt.getSeconds());
}
/* ---------- SEI 仪表带 (技能包 tesla-hud.mjs, 预览/截图/导出共用同一套字段与样式) ---------- */
const SEI_ASSET_BASE = '/sei-hud/live-assets/';
const SEI_LAYOUT = { width: 1920, hudHeight: 84, previewCheap: true, clearBg: true,
  slots: [['front',0,84,1920,1244],['left_pillar',0,84,1920,1244],['right_pillar',0,84,1920,1244],
          ['left_repeater',0,84,1920,1244],['back',0,84,1920,1244],['right_repeater',0,84,1920,1244]] };
let SEI_HUD = null, SEI_HUD_REQ = null;
const SEI_NOFRAMES = {};          /* 原生 video 播放不做背景采样, 传稳定空帧集 */
function seiGearNum(g) { const m = { P: 0, D: 1, R: 2, N: 3 }; return (g in m) ? m[g] : null; }
/* 后端 /api/telemetry 帧 → 技能包字段: [0]t [1]挡位字母 [2]km/h [3]油门% [4]方向盘° [5]刹车 [6]转向灯 [7]AP [8]lat [9]lon */
function seiTelOfFrame(f) {
  if (!f) return null;
  const turn = f[6] | 0;
  return { valid: true, gear: seiGearNum(f[1]), autopilot: f[7] | 0,
    speed_mps: (Number(f[2]) || 0) / 3.6, steering_angle: Number(f[4]) || 0,
    accelerator: Number(f[3]) || 0,
    left: turn === 1, right: turn === 2, brake: !!f[5],
    latitude_deg: Number.isFinite(+f[8]) ? +f[8] : null,
    longitude_deg: Number.isFinite(+f[9]) ? +f[9] : null };
}
async function seiHudReady() {
  if (SEI_HUD) return SEI_HUD;
  if (SEI_HUD_REQ) return SEI_HUD_REQ;
  SEI_HUD_REQ = (async () => {
    try {
      const mod = await import('/sei-hud/tesla-hud.mjs');
      const h = new mod.HUD();
      await h.init({ assetBase: SEI_ASSET_BASE });
      SEI_HUD = h; return h;
    } catch (e) { SEI_HUD_REQ = null; return null; }
  })();
  return SEI_HUD_REQ;
}
function seiFrameAt(t) {
  const fr = TEL && TEL.frames;
  if (!fr || !fr.length) return null;
  let lo = 0, hi = fr.length - 1, ans = fr[0];
  while (lo <= hi) { const mid = (lo + hi) >> 1; if (fr[mid][0] <= t) { ans = fr[mid]; lo = mid + 1; } else { hi = mid - 1; } }
  return ans;
}
/* t = 片段内秒数; canvas 可指定(截图/导出画到自己的画布, 尺寸同 1920×84 基准) */
function seiFsOn() {
  /* 全屏/横屏旋转都算全屏态: 仪表必须用 1920 基准居中卡片, 不走主页面拉伸 */
  return !!(document.fullscreenElement || document.webkitFullscreenElement ||
    document.querySelector('.ovplay.fs-on') || document.querySelector('.ovplay.rot-land'));
}
function seiOuterInk() {
  /* 透明带外侧文字跟底色反差: 全屏浮在画面上用白字, 其余浅色主题深字/深色主题白字 */
  if (seiFsOn()) return '#f2f5f7';
  return document.documentElement.dataset.theme === 'light' ? '#4a5158' : '#f2f5f7';
}
function seiHudPaint(t, canvas, lay) {
  const cv = canvas || document.getElementById('tp-sei');
  if (!SEI_HUD || !cv) return false;
  /* 窄屏换小设计基准: 卡片横向铺满、字更大, 不再把 1920 基准缩成小条 */
  let dw = 1920;
  const fsOn = seiFsOn();
  if (!canvas && !fsOn) { const cw = cv.clientWidth || 0; if (cw && cw < 700) dw = 640; else if (cw && cw < 1100) dw = 980; }
  const L = Object.assign({}, lay || SEI_LAYOUT, { width: dw, fill: !canvas && !fsOn });
  L.outerInk = seiOuterInk();
  const f = seiFrameAt(t);
  const tel = seiTelOfFrame(f);
  if (!tel) return false;
  if (cv.width !== dw || cv.height !== 84) { cv.width = dw; cv.height = 84; cv.style.aspectRatio = dw + ' / 84'; }
  const ctx = cv.getContext('2d');
  ctx.setTransform(1, 0, 0, 1, 0, 0);
  ctx.clearRect(0, 0, cv.width, cv.height);
  const wall = telT0 ? telT0.getTime() + t * 1000 : Date.now();
  const md = TEL_META || {};
  const ev = {};
  const loc = locShort(md);
  if (loc) ev.location = loc;
  if (md.est_lat && md.est_lon) ev.coordinates = [+md.est_lat, +md.est_lon];
  SEI_HUD.draw(ctx, L, SEI_NOFRAMES, tel, wall, ev, t);
  return true;
}
let seiPaintAt = 0, seiPaintT = -1;
function seiNowTime() {
  /* 二级页视频在 #vgrid, 哨兵总览全屏在 #ovgrid —— 两处都要取到, 否则总览全屏仪表停在 0 秒 */
  const vg = document.getElementById('vgrid');
  let v = vg && vg.querySelector('video');
  if (!v) { const og = document.getElementById('ovgrid'); v = og && og.querySelector('video'); }
  return v ? (v.currentTime || 0) : 0;
}
function seiHudForce(t) { seiPaintAt = 0; seiPaintT = -1; seiHudTick(t == null ? seiNowTime() : t); }
/* 播放/拖动时补画, 约 11 次/秒节流 (转向灯闪烁靠 frameTime, 不必每帧) */
function seiHudTick(t) {
  if (!SEI_HUD) return;
  const now = performance.now();
  const moved = Math.abs((t || 0) - seiPaintT) > 0.5;
  /* 播放中 90ms 节流; 拖动/跳段(时间变化>0.5s)立即重画, 否则暂停状态下拖动会被节流吞掉 */
  if (!moved && now - seiPaintAt < 90) return;
  seiPaintAt = now; seiPaintT = t || 0;
  seiHudPaint(t);
}
let seiPrevT = -1;
function renderHud(f) {
  // f: 0=t 1=挡位 2=车速km/h 3=油门% 4=方向盘角度 5=刹车 6=转向灯 7=AP 8=lat 9=lon 10=heading 11=Ax 12=Ay 13=Az
  const q = id => document.getElementById(id);
  const gEl = q('tp-gear');
  gEl.textContent = f[1];
  gEl.className = 'tp-gear g-' + (f[1] || '');
  const gLab = q('tp-gearlab');
  if (gLab) gLab.textContent = '档位·' + ({ D: '前进', R: '倒车', N: '空挡', P: '驻车' }[f[1]] || '—');
  q('tp-spd').textContent = Math.max(0, Math.round(f[2]));   // 停车时 SEI 可能给微负值
  q('tp-date').textContent = telT0 ? fmtTelDate(new Date(telT0.getTime() + f[0]*1000)) : '—';
  q('tp-thr-n').textContent = f[3] + '%';
  q('tp-brk').classList.toggle('on', !!f[5]);   // 刹车只有布尔量, 不给百分比
  // 转向灯: HUD 由 CSS 的 tpBlink 动画负责闪 (.on 只表示"打了哪边的灯")
  q('tp-bl').classList.toggle('on', f[6] === 1);
  q('tp-br').classList.toggle('on', f[6] === 2);
  const apNames = { 1: 'FSD', 2: 'AP', 3: 'TACC' };
  // 自动驾驶状态就挂在方向盘那颗图标上 (AP/EAP/FSD 共用同一个方向盘, 不再单独占一个 "AP" 徽标);
  // 启动时橙红渐变, 未启动时灰底, 图标本身按方向盘角度旋转
  const apv = f[7] | 0, st = q('tp-st');
  st.classList.toggle('ap-on', !!apv);
  st.title = '方向盘角度 ' + f[4] + '° · ' + (apv ? ((apNames[apv] || 'AP') + ' 已启动') : '自动驾驶未启动');
  const ang = Math.max(-400, Math.min(400, Number(f[4]) || 0));
  st.querySelector('svg').style.transform = 'rotate(' + ang + 'deg)';
  const stLab = q('tp-stlab');
  if (stLab) stLab.textContent = '方向盘 ' + (Number(f[4]) || 0).toFixed(1) + '°';
  const apLab = q('tp-ap');
  if (apLab) apLab.textContent = apv ? (apNames[apv] || 'AP') : '手动';
  const md = TEL_META || {};
  const co = q('tp-coord');
  if (co) co.textContent = (md.est_lat && md.est_lon) ? (md.est_lat + ', ' + md.est_lon) : '—';
  q('tp-rows').innerHTML =
    (md.est_lat && md.est_lon ? '<div><span class="k">坐标</span>' + md.est_lat + ', ' + md.est_lon + '</div>' : '') +
    '<div><span class="k">方向盘角度</span>' + f[4] + '°</div>' +
    '<div><span class="k">横向加速度 Ax</span>' + f[11].toFixed(2) + ' m/s²</div>' +
    '<div><span class="k">前后加速度 Ay</span>' + f[12].toFixed(2) + ' m/s²</div>' +
    '<div><span class="k">垂直加速度 Az</span>' + f[13].toFixed(2) + ' m/s²</div>';
  /* 下方详情卡同步一份遥测明细 (仅告警/手动保存/行车记录显示; 总览隐藏) */
  const oiTel = document.getElementById('oi-tel');
  if (oiTel) {
    oiTel.innerHTML = q('tp-rows').innerHTML;
    const f0 = oiTel.firstElementChild;
    if (f0 && f0.textContent.indexOf('坐标') === 0) f0.remove();
  }
  const oiCo = document.getElementById('oi-coord');
  if (oiCo) oiCo.textContent = (md.est_lat && md.est_lon) ? (md.est_lat + ', ' + md.est_lon) : '—';
}
function toggleTelRows() {
  const p = document.getElementById('tpanel'), b = document.getElementById('tp-fold');
  p.classList.toggle('folded');
  b.textContent = p.classList.contains('folded') ? '详细 ⌄' : '收起 ⌃';
  layoutPlayer();
}

/* ---------- 导出视频水印 (与遥测面板同款) ---------- */
function telFrameAt(t) {
  const fr = TEL.frames;
  let lo = 0, hi = fr.length - 1, ans = fr[0];
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    if (fr[mid][0] <= t) { ans = fr[mid]; lo = mid + 1; } else { hi = mid - 1; }
  }
  return ans;
}
function rrPath(ctx, x, y, w, h, r) {
  ctx.beginPath();
  ctx.moveTo(x + r, y);
  ctx.arcTo(x + w, y, x + w, y + h, r);
  ctx.arcTo(x + w, y + h, x, y + h, r);
  ctx.arcTo(x, y + h, x, y, r);
  ctx.arcTo(x, y, x + w, y, r);
  ctx.closePath();
}
function wmPill(ctx, xRight, yMid, text, bg, fg, s) {
  const fs = Math.round(12 * s);
  ctx.font = '700 ' + fs + 'px system-ui,"Segoe UI",sans-serif';
  const pw = ctx.measureText(text).width + Math.round(18 * s), ph = Math.round(24 * s);
  const x = xRight - pw;
  const sh = ctx.shadowBlur;
  ctx.shadowBlur = 0;               // 胶囊是实心色块, 不需要投影
  ctx.fillStyle = bg;
  rrPath(ctx, x, yMid - ph / 2, pw, ph, ph / 2); ctx.fill();
  ctx.shadowBlur = sh;
  ctx.fillStyle = fg;
  ctx.fillText(text, x + Math.round(9 * s), yMid + Math.round(fs * 0.36));
  return x;
}
function drawWm(ctx, t, W) {
  if (!TEL || !TEL.frames || !TEL.frames.length) return;
  const f = telFrameAt(t);
  const s = W / 1280, pad = Math.round(14 * s);
  const h = Math.round(46 * s), yc = h / 2;   // 单行窄条: 1280 宽时约 46px, 仅占画面高度 ~5%
  ctx.save();
  ctx.textBaseline = 'middle';
  // 极淡底 (15% 不透明): 只做一块轻微压暗, 天空/路面几乎不受影响
  ctx.shadowBlur = 0;
  ctx.fillStyle = 'rgba(13,18,26,.15)';
  ctx.fillRect(0, 0, W, h);
  // 文字加深色投影, 保证在明亮天空上也能看清
  ctx.shadowColor = 'rgba(0,0,0,.8)';
  ctx.shadowBlur = Math.round(5 * s);
  ctx.shadowOffsetY = Math.round(1.2 * s);
  // 左: 日期时间 + 城市/位置
  ctx.textAlign = 'left';
  ctx.font = '600 ' + Math.round(14 * s) + 'px system-ui,"Segoe UI",sans-serif';
  ctx.fillStyle = '#fff';
  const dateStr = telT0 ? fmtTelDate(new Date(telT0.getTime() + f[0] * 1000)) : '';
  ctx.fillText(dateStr, pad, yc + Math.round(1 * s));
  const dw = ctx.measureText(dateStr).width;
  const loc = locShort(TEL_META || {});
  if (loc) {
    ctx.font = '500 ' + Math.round(13 * s) + 'px system-ui,"Segoe UI",sans-serif';
    ctx.fillStyle = '#eef3f8';
    ctx.fillText(loc, pad + dw + Math.round(10 * s), yc + Math.round(1 * s));
  }
  // 右侧自右向左: 油门 / 刹车 / 挡位 / 转向灯 / 车速
  let xr = W - pad;
  xr = wmPill(ctx, xr, yc, f[3] + '%', '#1f7ae0', '#fff', s) - Math.round(8 * s);
  xr = wmPill(ctx, xr, yc, '刹车',
    f[5] ? '#ff453a' : 'rgba(32,40,50,.5)', f[5] ? '#fff' : '#eef3f8', s) - Math.round(12 * s);
  // 挡位圆徽
  ctx.shadowBlur = 0;

  const gr = Math.round(13 * s);
  ctx.fillStyle = '#34c759';
  ctx.beginPath(); ctx.arc(xr - gr, yc, gr, 0, Math.PI * 2); ctx.fill();
  ctx.fillStyle = '#fff'; ctx.textAlign = 'center';
  ctx.font = '800 ' + Math.round(14 * s) + 'px system-ui,"Segoe UI",sans-serif';
  ctx.fillText(f[1], xr - gr, yc + Math.round(1 * s));
  xr -= gr * 2 + Math.round(10 * s);
  // 转向灯三角 (右/左): 打灯是"一闪一闪", 不是常亮 (0.4s 一个节拍, 与导出视频里的水印同相位)
  const triS = Math.round(9 * s);
  const blinkOn = (Math.floor(t / 0.4) % 2) === 0;
  ctx.fillStyle = (f[6] === 2 && blinkOn) ? '#f59e0b' : '#4a545f';
  ctx.beginPath(); ctx.moveTo(xr - triS, yc - triS * 0.62); ctx.lineTo(xr - triS, yc + triS * 0.62); ctx.lineTo(xr, yc); ctx.closePath(); ctx.fill();
  xr -= triS + Math.round(7 * s);
  ctx.fillStyle = (f[6] === 1 && blinkOn) ? '#f59e0b' : '#4a545f';
  ctx.beginPath(); ctx.moveTo(xr, yc - triS * 0.62); ctx.lineTo(xr, yc + triS * 0.62); ctx.lineTo(xr - triS, yc); ctx.closePath(); ctx.fill();
  xr -= triS + Math.round(12 * s);
  // 车速 (先画右侧单位, 再画数字, 保证 "数字 km/h" 顺序)
  ctx.shadowBlur = Math.round(4 * s);   // 文字恢复投影
  ctx.textAlign = 'right';
  ctx.font = '500 ' + Math.round(11 * s) + 'px system-ui,"Segoe UI",sans-serif';
  ctx.fillStyle = '#eef3f8';
  ctx.fillText('km/h', xr, yc + Math.round(1 * s));
  xr -= ctx.measureText('km/h').width + Math.round(6 * s);
  ctx.font = '800 ' + Math.round(22 * s) + 'px system-ui,"Segoe UI",sans-serif';
  ctx.fillStyle = '#fff';
  const sp = String(Math.max(0, Math.round(f[2])));
  ctx.fillText(sp, xr, yc + Math.round(1 * s));
  // AP 方向盘徽标: 开了辅助驾驶 = 橙红实心圆 + 白色方向盘, 没开 = 深灰半透明圆 + 灰色方向盘
  // (以前没开就直接不画, 看起来像"没有这个图标"; 现在常显, 只区分状态)
  xr -= ctx.measureText(sp).width + Math.round(9 * s);
  const apv = f[7] | 0;
  wmApWheel(ctx, xr, yc, s, apv !== 0);
  ctx.restore();
}
function wmApWheel(ctx, xRight, yMid, s, on) {
  // 圆形徽标 + 方向盘图形 (与遥测面板里的方向盘图标同款): 圆环 + 横辐 + 竖辐 + 中心毂
  const R = Math.round(11 * s), cx = xRight - R, cy = yMid;
  const sh = ctx.shadowBlur;
  ctx.shadowBlur = 0;                       // 实心色块, 不要投影
  if (on) {
    // 启动: 蓝色渐变 (与车机上 AP 图标同色), 不再是橙红
    const g = ctx.createLinearGradient(cx - R, cy - R, cx + R, cy + R);
    g.addColorStop(0, '#2f7cf6'); g.addColorStop(1, '#1d5fd0');
    ctx.fillStyle = g;
  } else {
    ctx.fillStyle = 'rgba(38,46,56,.62)';   // 未启动: 中性灰底, 图标可见但明显灰掉
  }
  ctx.beginPath(); ctx.arc(cx, cy, R, 0, Math.PI * 2); ctx.fill();
  const ir = R * 0.60, lw = Math.max(1.2 * s, R * 0.13);
  const col = on ? '#fff' : '#c3ccd6';
  ctx.strokeStyle = col; ctx.fillStyle = col; ctx.lineWidth = lw;
  ctx.beginPath(); ctx.arc(cx, cy, ir, 0, Math.PI * 2); ctx.stroke();
  ctx.beginPath();
  ctx.moveTo(cx - ir, cy); ctx.lineTo(cx + ir, cy);
  ctx.moveTo(cx, cy); ctx.lineTo(cx, cy + ir);
  ctx.stroke();
  ctx.beginPath(); ctx.arc(cx, cy, R * 0.16, 0, Math.PI * 2); ctx.fill();
  ctx.shadowBlur = sh;
  return cx - R - Math.round(8 * s);
}
function updateHud(t) {
  if (!TEL || !TEL.frames || !TEL.frames.length) return;
  const fr = TEL.frames;
  let lo = 0, hi = fr.length - 1, ans = fr[0];
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    if (fr[mid][0] <= t) { ans = fr[mid]; lo = mid + 1; } else { hi = mid - 1; }
  }
  renderHud(ans);
  /* SEI 仪表带跟随同一条帧: 拖动(时间跳>1s)强制重画, 正常播放按节流补画 */
  const jump = seiPrevT < 0 || Math.abs(t - seiPrevT) > 1;
  seiPrevT = t;
  if (SEI_HUD) { if (jump) seiPaintAt = 0; seiHudTick(t); }
}
window.addEventListener('resize', () => { if (document.getElementById('player').classList.contains('open')) layoutPlayer(); });

/* ---------- 准实时浏览 ---------- */
/* 画面框跟片源尺寸匹配 (与哨兵/记录仪播放器同一套思路):
   单路按 videoWidth/Height 定宽高, 最高 58vh 并居中; 全览按第一路比例算
   像素行高。Tesla 片源多为 4:3, 固定 16/9 + cover 会把上下裁掉一截。 */
function layoutLive() {
  const v = document.getElementById('lv-video');
  if (!v) return;
  /* 固定 16:9 满宽大框(与哨兵总览同一尺寸), 六路/四路/单路都用它, 画面 contain 居中。
     这里只负责清掉历史内联像素尺寸, 尺寸全交给 CSS, 不再按片源比例缩框。 */
  v.style.width = '';
  v.style.height = '';
}
function layoutLiveGrid() {
  const g = document.getElementById('lv-grid');
  if (!g || !g.classList.contains('on')) return;
  const n = g.querySelectorAll('.lvcell').length;
  /* 6 路按总览同样的 3x2 排: 左前翼/前视/右前翼 + 左B柱/后视/右B柱; 四路 2x2; 单路 1 格 */
  const cols = n >= 5 ? 3 : (n <= 1 ? 1 : 2);
  const rows = n >= 5 ? 2 : (n <= 1 ? 1 : 2);
  g.style.gridTemplateColumns = 'repeat(' + cols + ',1fr)';
  g.style.gridTemplateRows = 'repeat(' + rows + ',1fr)';
  /* 整体框照「哨兵总览」播放器(.ovstage): 固定 16:9 满宽, 六格在里面 3 列 2 行等分。
     不再按片源比例算行高(那会缩成一条矮带, 就是原生模式显小的原因) */
  g.style.aspectRatio = '16 / 9';
  g.classList.add('ready');
}
window.addEventListener('resize', () => { layoutLive(); layoutLiveGrid(); });
/* 首帧标记: 有 requestVideoFrameCallback 就等真正出帧, 没有就退化成时间前进 */
function armFirstFrame(v) {
  if (!v || v._frameArmed) return;
  v._frameArmed = true;
  const mark = () => { v._hasFrame = true; };
  if (typeof v.requestVideoFrameCallback === 'function') {
    const arm = () => { if (!v._hasFrame && v.requestVideoFrameCallback) v.requestVideoFrameCallback(mark); };
    arm();
    v.addEventListener('play', arm);
    v.addEventListener('loadeddata', arm);
  } else {
    v.addEventListener('timeupdate', () => { if ((v.currentTime || 0) > 0.2) mark(); });
  }
  v.addEventListener('emptied', () => { v._hasFrame = false; });
}
const _lvSingle = document.getElementById('lv-video');
if (_lvSingle) { _lvSingle.addEventListener('loadedmetadata', layoutLive); armFirstFrame(_lvSingle); }
/* 播放状态一变就同步: 播起来收播放键, 暂停/播完/重新加载再把键露出来 */
if (_lvSingle) ['play','pause','ended','canplay','playing','emptied','waiting'].forEach(
  en => _lvSingle.addEventListener(en, () => { try { lvCoverSync(); } catch (e) {} }));

let liveCam = localStorage.getItem('tsflivecam') || 'front';
/* 画质: 与回放共用本地/远程默认档位, 并按网络类型分别记住手动选择 */
const LIVE_Q_STORE_KEY = 'tsfliveq-' + Q_NET_MODE;
let liveQ = localStorage.getItem(LIVE_Q_STORE_KEY) || '';
let liveFolder = '', liveTimer = null, liveBusy = false, liveLoading = false, liveSyncTimer = null, liveEv = null;
let liveFailN = 0;   /* 连续检查失败次数: 上行被视频占满时偶发超时, 不立刻吓唬用户 */
let liveUserPaused = false;   /* 用户主动按过暂停: 多路全景不要自动给他恢复 */
let liveCompFallback = false; /* 全景合成失败一次后本次浏览就退回六路原生, 不再反复试 */
/* 单路实时默认 480p: 直接播 4K 原片时手机要 5~8 秒才解出首帧, 现场就是长时间黑屏;
   用户仍可在画质菜单里手动选 原画/1080p。 */
function liveQv() { if (liveQ) return liveQ; return (curQ && curQ !== 'orig') ? curQ : '480p'; }
/* 准实时: 只合成片段的最后 LIVE_TAIL 秒 —— 六路各自定位到自己的末尾再拼,
   点开看到的就是"刚刚", 而不是十分钟前那段的一开头。 */
const LIVE_TAIL = 15;
function liveCompositeUrl(list, q, tail) {
  let u = '/api/composite/stream?' + list.map(v => 'p=' + encodeURIComponent(v.url)).join('&') + '&q=' + encodeURIComponent(q);
  if (tail && tail > 0) u += '&tail=' + tail;
  return u;
}
/* 全景 = 服务端合成一条流: 盒子只跑一个 ffmpeg 进程, 浏览器只拉一路, 不用 6 路抢上行 */
/* 六路合成在盒子上约 1.3x 实时供给(4K 硬解六路是瓶颈), 直接开播等于边播边等,
   一点抖动就顿一下。这里先攒 3.5 秒缓冲再开播, 最多等 8 秒(总比黑屏强)。 */
function lvBufferThenPlay(v) {
  const t0 = Date.now(), need = 3.5;
  const st = document.getElementById('lv-status');
  const tick = () => {
    if (v.readyState >= 3 && (v.buffered.length ?
        (v.buffered.end(v.buffered.length - 1) - (v.currentTime || 0)) : 0) >= need) {
      if (st) st.textContent = '';
      v.play().catch(() => {}); return;
    }
    if (Date.now() - t0 > 20000) { if (st) st.textContent = ''; v.play().catch(() => {}); return; }
    if (st) st.textContent = '缓冲中…';
    setTimeout(tick, 300);
  };
  tick();
}
/* 关掉自动播放时(或手动暂停后)的播放入口: 以前只有模糊占位、没有播放键, 画面就卡死 */
function lvBigPlay(ev) {
  if (ev) { try { ev.preventDefault(); ev.stopPropagation(); } catch (e) {} }
  const v = document.getElementById('lv-video');
  if (!v) return;
  const b = document.getElementById('lv-big');
  if (b) b.style.display = 'none';
  liveUserPaused = false;
  if (v.readyState >= 3) { v.play().catch(() => {}); lvCoverSync(); }
  else lvBufferThenPlay(v);
}

/* 全景取流模式: 服务端合成(盒子一条流) / 每路原生(浏览器各拉一条)
   用户可在准实时浏览标题栏那颗胶囊上点一下切换 */
const LIVE_MODE_KEY = 'tsflive_native';
let liveForceNative = localStorage.getItem(LIVE_MODE_KEY) === '1';
function lvModeSync(kind, n) {
  const b = document.getElementById('lv-mode');
  if (!b) return;
  if (kind === 'single') { b.style.display = ''; b.classList.remove('nat'); b.classList.add('solo');
    b.textContent = '单路直连'; b.title = '单视角直接读该路原文件, 不经过盒子合成'; return; }
  b.style.display = '';
  b.classList.remove('solo');
  const nat = (kind === 'native');
  b.classList.toggle('nat', nat);
  if (nat) b.textContent = (n >= 5 ? '六路原生' : n === 4 ? '四路原生' : n === 3 ? '三路原生' : '双路原生');
  else b.textContent = '服务端合成';
  b.title = nat
    ? '当前: 每路各拉一条原生视频, 上行占用高 — 点一下改回服务端合成'
    : '当前: 盒子合成一条流, 上行只占一路 — 点一下改成每路原生';
}
function lvToggleMode(ev) {
  if (ev) { try { ev.preventDefault(); ev.stopPropagation(); } catch (e) {} }
  const list = liveVidsForMode();
  if (list.length < 2) return;
  liveForceNative = !liveForceNative;
  try { localStorage.setItem(LIVE_MODE_KEY, liveForceNative ? '1' : '0'); } catch (e) {}
  liveCompFallback = false;            /* 切回合成时清掉自动回退标记, 否则永远停留在原生 */
  if (liveEv) renderLive(liveEv);
}
/* 当前视角对应的视频列表(给模式判断用, 不依赖 DOM) */
function liveVidsForMode() {
  if (!liveEv) return [];
  const vids = camSort(liveEv.videos || []);
  if (liveCam === '__all') return vids;
  if (liveCam === '__quad') {
    const Q = ['front', 'left_repeater', 'back', 'right_repeater'];
    return Q.map(c => vids.find(v => v.cam === c)).filter(Boolean);
  }
  return [];
}

/* 点画面: 全屏走悬浮条显隐, 非全屏切换播放/暂停 */
function lvTap(ev) {
  const p = document.getElementById('livep');
  if (p && p.classList.contains('lvfs')) { lvFsTap(ev); return; }
  const v = document.getElementById('lv-video');
  if (!v || v.style.display === 'none') return;
  if (v.paused || v.ended) {
    liveUserPaused = false;
    if (v.readyState >= 3) v.play().catch(() => {}); else lvBufferThenPlay(v);
  } else {
    liveUserPaused = true;
    v.pause();
  }
  lvCoverSync();
}
function liveCompositePlay(list, ev) {
  const vid = document.getElementById('lv-video');
  const stage = document.getElementById('lvstage');
  clearLiveGrid();
  vid.style.display = '';
  if (stage) stage.style.display = '';
  /* 占位底图: 第一路缩略图模糊垫底, 与单路一致 */
  const cbg = document.getElementById('lvcoverbg');
  const turl = list[0].url.replace('/media/', '/thumb/');
  if (cbg && cbg.getAttribute('src') !== turl) cbg.src = turl;
  let failed = false;
  const fail = () => {
    if (failed) return;
    /* 仍处在合成模式且本流还挂着才报合成失败: 切去原生/单路后 #lv-video 无 src,
       旧定时器/error 事件不得再污染画质按钮 (曾把原生档位盖成「合成无画面」) */
    if (liveForceNative || liveCompFallback || (liveCam !== '__all' && liveCam !== '__quad')) return;
    if (!vid.getAttribute('src')) return;
    failed = true;
    /* 全景合成卡住只提示, 不自动退回原生; 用户自己点"六路全景/原生"切换 */
    try { toast('全景合成无画面, 建议手动切到六路原生'); } catch (e) {}
    const b = document.getElementById('lv-q');
    if (b) b.textContent = '合成无画面';
  };
  vid.addEventListener('loadedmetadata', () => {
    try { vid.currentTime = 0.05; } catch (e) {}
    layoutLive(); lvCoverSync();
    if (OPEN_AUTOPLAY) lvBufferThenPlay(vid);
  }, { once: true });
  vid.addEventListener('error', fail, { once: true });
  vid._lvBase = ''; vid._lvSwapped = true;   /* 合成流不做 20 秒档替换 */
  /* 六路硬解只有约 1.0x 实时, 冷缓存要整段拼完(约十几秒)才会回全片;
     这段时间必须明说"合成中", 不能像以前那样 9 秒就判死并写"合成无画面" */
  const st = document.getElementById('lv-status');
  if (st) st.textContent = '合成中…（首次约 15 秒）';
  vid.src = liveCompositeUrl(list, lvGridQ(), LIVE_TAIL);
  try { vid.load(); } catch (e) {}
  setTimeout(() => {
    if (!vid.isConnected || vid.readyState >= 1) return;
    if (st) st.textContent = '';
    fail();
  }, 26000);
}
function lvUrl(u, full, qOverride) {
  const q = qOverride || liveQv();
  /* live=1: 服务端据此把实时浏览在看的文件提到转码优先级第一档 (与哨兵告警并列) */
  const sep = u.indexOf('?') < 0 ? '?' : '&';
  if (q === 'orig') return u + sep + 'live=1';
  /* 先要 20 秒快速短档秒开 (与主播放器一致), 播到点再换完整档; full=true 取完整档 */
  return u + sep + 'q=' + q + (full ? '' : '&preview=' + PREV_SEC) + '&live=1';
}
/* 多路全景画质与哨兵总览同口径: 选项全档一致, 原生多路按用户所选档显示并播放;
   上行/转码顶不住时由 liveSyncTimer 自动降档 (只往下走), 与总览自动降档同保护。
   服务端合成单流只支持 360p/480p, 超档落 480p (与总览合成格一致)。 */
function lvGridQ() {
  const q = liveQv();
  if (lvCompActive() && q !== '360p' && q !== '480p') return '480p';
  return q;
}
/* 实时浏览快速起播后换完整档: 播过预缓冲秒数就把 src 换成完整档并接回当前位置, 只换一次 */
function lvArmSwap(el, baseUrl, qOverride) {
  const q = qOverride || liveQv();
  if (q === 'orig') return;
  el._lvSwapped = false;
  el.addEventListener('timeupdate', function h() {
    if (el._lvSwapped || (el.currentTime || 0) <= Math.max(8, PREV_SEC - 5)) return;
    el._lvSwapped = true;
    el.removeEventListener('timeupdate', h);
    const at = el.currentTime || 0;
    const resume = () => { el.removeEventListener('loadedmetadata', resume);
      try { el.currentTime = Math.min(at, Math.max(0, (el.duration || 0) - 0.3)); } catch (e) {}
      el.play().catch(() => {}); };
    el.addEventListener('loadedmetadata', resume);
    try { el.src = lvUrl(baseUrl, true, q); } catch (e) {}
    /* 完整档转不出来/太慢: 5 秒还没 metadata 就退回 20 秒预览档继续播,
       否则多路全景会一直停在模糊封面 (视频已 paused, 画面永远不揭开) */
    setTimeout(() => {
      if (!el.isConnected || el.readyState >= 1) return;
      try { el.src = lvUrl(baseUrl, false, q); } catch (e) {}
      el.addEventListener('loadedmetadata', resume, { once: true });
      el.play().catch(() => {});
    }, 5000);
  });
}
/* ===== 实时浏览全屏: 悬浮播放条 + 自动隐藏 + 锁横屏 (与主播放器一致体验) ===== */
function lvVids() {
  const grid = document.getElementById('lv-grid');
  if (grid && grid.classList.contains('on')) {
    const vs = [...grid.querySelectorAll('video')];
    if (vs.length) return vs;
  }
  const v = document.getElementById('lv-video');
  return v ? [v] : [];
}
/* 占位显隐: 与主播放器 ovCoverSync 同一判据 (解码就绪且真在播才撤掉模糊占位) */
function lvCoverSync() {
  const st = document.getElementById('lvstage'), v = document.getElementById('lv-video');
  if (st && v) {
    st.classList.toggle('playing',
      !!(v.style.display !== 'none' && v.readyState >= 3 && !v.paused && !v.ended));
    /* 出过帧就记 frame: 暂停/未自动播放时不再盖模糊占位 */
    /* 只认“真的画出一帧”: 4K 片源 metadata 到了但首帧解码要好几秒,
       之前按 videoWidth/readyState 提前撤占位, 现场就是一块纯黑。 */
    st.classList.toggle('frame', !!(v.style.display !== 'none' && v.videoWidth > 0 && v.readyState >= 2 && (v._hasFrame || (v.currentTime || 0) > 0.15)));
    const big = document.getElementById('lv-big');
    if (big) {
      /* 页面只留中间这一颗播放入口(用户要求去掉底部白色原生条):
         未出帧 / 暂停 / 播完 都显示, 正在播则隐藏; 全屏态交给悬浮条, 大钮让位。 */
      const p = document.getElementById('livep');
      const fs = !!(p && p.classList.contains('lvfs'));
      const vis = (!fs && v.style.display !== 'none'
                   && (v.paused || v.ended || v.readyState < 2));
      big.style.display = vis ? 'flex' : 'none';
    }
  }
  const g = document.getElementById('lv-grid');
  if (g) {
    const lead = g.querySelector('video');
    g.classList.toggle('playing', !!(lead && lead.readyState >= 3 && !lead.paused && !lead.ended));
  }
}
function lvSyncBar() {
  const vs = lvVids(); if (!vs.length) return;
  const v = vs[0];
  const pp = document.getElementById('lvpp');
  if (pp) pp.textContent = (v.paused || v.ended) ? '▶' : '❚❚';
  const cur = document.getElementById('lvcur');
  if (cur) cur.textContent = ovFmt(v.currentTime || 0);
  const sk = document.getElementById('lvseek');
  if (sk && v.duration) sk.value = Math.round((v.currentTime / v.duration) * 1000);
}
function lvPlayToggle() {
  const vs = lvVids(); if (!vs.length) return;
  const any = vs.some(v => !v.paused && !v.ended);
  liveUserPaused = any;
  vs.forEach(v => { if (any) v.pause(); else v.play().catch(() => {}); });
  lvSyncBar();
}
function lvSeek(val) {
  const vs = lvVids(); if (!vs.length) return;
  const dur = vs[0].duration || 0; if (!dur) return;
  const t = (val / 1000) * dur;
  vs.forEach(v => { try { v.currentTime = t; } catch (e) {} });
}
const LV_RATES = [1, 2, 0.5]; let lvRateIx = 0;
function lvRate() {
  lvRateIx = (lvRateIx + 1) % LV_RATES.length;
  const r = LV_RATES[lvRateIx];
  lvVids().forEach(v => { v.playbackRate = r; });
  const b = document.getElementById('lvspd'); if (b) b.textContent = (r === 0.5 ? '0.5x' : r + 'x');
}
let lvBarTimer = null;
function lvFsShowBar() {
  const p = document.getElementById('livep'); if (!p) return;
  p.classList.remove('lvbar-hide');
  clearTimeout(lvBarTimer);
  lvBarTimer = setTimeout(() => { p.classList.add('lvbar-hide'); }, 3000);
}
function lvFsTap(e) {
  const p = document.getElementById('livep');
  if (!p || !p.classList.contains('lvfs')) return;
  if (e && e.target && e.target.closest && e.target.closest('.lvbar')) return;
  if (p.classList.contains('lvbar-hide')) lvFsShowBar();
  else { p.classList.add('lvbar-hide'); clearTimeout(lvBarTimer); }
}
function lvFsChange() {
  const p = document.getElementById('livep'); if (!p) return;
  const el = document.fullscreenElement || document.webkitFullscreenElement;
  const on = (el === p);
  p.classList.toggle('lvfs', on);
  const v = document.getElementById('lv-video');
  if (v) { v.controls = false; if (on) { v.style.width = ''; v.style.height = ''; } }
  if (on) {
    try { if (screen.orientation && screen.orientation.lock) screen.orientation.lock('landscape').catch(() => {}); } catch (e) {}
    lvFsShowBar();
    lvVids().forEach(x => x.play().catch(() => {}));
  } else {
    p.classList.remove('lvbar-hide'); clearTimeout(lvBarTimer);
    try { if (screen.orientation && screen.orientation.unlock) screen.orientation.unlock(); } catch (e) {}
    layoutLive();   /* 退出全屏恢复按片源比例的居中尺寸 */
  }
}
function lvFull() {
  const p = document.getElementById('livep'); if (!p) return;
  const el = document.fullscreenElement || document.webkitFullscreenElement;
  if (el) { const ex = document.exitFullscreen || document.webkitExitFullscreen; if (ex) ex.call(document); return; }
  const req = p.requestFullscreen || p.webkitRequestFullscreen;
  if (req) { const r = req.call(p); if (r && r.catch) r.catch(() => {}); }
}
document.addEventListener('fullscreenchange', lvFsChange);
document.addEventListener('webkitfullscreenchange', lvFsChange);
(function () {
  const v = document.getElementById('lv-video');
  if (v) {
    v.addEventListener('click', lvTap);
    ['playing','waiting','pause','ended','emptied','canplay','canplaythrough'].forEach(en => v.addEventListener(en, lvCoverSync));
  }
  const lg = document.getElementById('lv-grid');
  if (lg) lg.addEventListener('pointerdown', e2 => {
    const p = document.getElementById('livep');
    /* 只有点在格子之外(缝隙等空白)时才顺手唤出, 格子点击交给 lvFsTap 切换 */
    if (p && p.classList.contains('lvfs') && !(e2.target && e2.target.closest && e2.target.closest('.lvcell'))) lvFsShowBar();
  });
  const p = document.getElementById('livep');
  if (p) p.addEventListener('mousemove', () => { if (p.classList.contains('lvfs')) lvFsShowBar(); });
  const bar = document.getElementById('lvbar');
  if (bar) { bar.addEventListener('pointerdown', lvFsShowBar); bar.addEventListener('input', lvFsShowBar); }
  setInterval(() => { if (p && p.classList.contains('lvfs')) lvSyncBar(); }, 400);
})();
const LIVE_Q_ORDER = ['360p', '480p', '720p', '1080p', 'orig'];
function lvQText(q) { return q === 'orig' ? '原画' : q; }
function lvQSync() {
  const b = document.getElementById('lv-q');
  if (b) b.textContent = lvQText(liveQv());
}
/* 当前实时浏览是否走服务端合成 (与 renderLive 的判定一致):
   合成流只支持 360p/480p, 与哨兵总览合成格同口径 */
function lvCompActive() {
  if (!liveEv || liveCompFallback || liveForceNative) return false;
  if (liveCam !== '__all' && liveCam !== '__quad') return false;
  const vids = camSort(liveEv.videos || []);
  const n = liveCam === '__quad'
    ? ['front', 'left_repeater', 'back', 'right_repeater'].filter(c => vids.some(v => v.cam === c)).length
    : vids.length;
  return n >= 2;
}
function lvCycleQ() {
  /* 档位与哨兵总览一致: 合成 360p/480p; 单路/原生多路 360p→480p→720p→1080p→原画 */
  const list = lvCompActive() ? ['360p', '480p'] : LIVE_Q_ORDER;
  const i = list.indexOf(liveQv());
  setLiveQ(list[(i < 0 ? 0 : i + 1) % list.length]);
}
function setLiveQ(v) {
  liveQ = v;
  liveCompFallback = false;
  localStorage.setItem(LIVE_Q_STORE_KEY, v);
  lvQSync();
  if (liveEv) renderLive(liveEv);
}
function latestLiveEv() { const arr = (data && data.RecentClips) || []; return arr[0] || null; }
function openLive() {
  liveCompFallback = false;
  closeOvFull();   /* 行车记录等全屏播放浮层开着时切实时浏览: 先收掉, 免得盖住实时浏览且无法返回 */
  try { localStorage.setItem('tsf_cat', '__live__'); } catch (e) {}
  document.getElementById('livep').classList.add('open');
  document.body.classList.add('livemode');       /* 隐藏分类/日期筛选与缓存列表 */
  document.body.classList.remove('ovmode');      /* 实时浏览时不显示总览播放控件 */
  if (typeof ovStopAll === 'function') ovStopAll();   /* 同停掉 6 路播放, 别和实时浏览抢带宽 */
  const qs = document.getElementById('lv-q');
  if (qs) qs.value = liveQv();
  lvQSync();
  /* 从播放器切过来时把播放器收起, 免得浮层盖在实时浏览上 */
  if (document.getElementById('player').classList.contains('open')) closePlayer();
  const ev = latestLiveEv();
  if (ev) { liveFolder = ev.name; renderLive(ev); }
  try { window.scrollTo({ top: 0, behavior: 'smooth' }); } catch (e) { window.scrollTo(0, 0); }
  liveTick();
  liveRestart();
}
function closeLive() {
  const lp = document.getElementById('livep');
  const fel = document.fullscreenElement || document.webkitFullscreenElement;
  if (fel === lp) { const ex = document.exitFullscreen || document.webkitExitFullscreen; if (ex) ex.call(document); }
  lp.classList.remove('lvfs', 'lvbar-hide'); clearTimeout(lvBarTimer);
  lp.classList.remove('open');
  const lst = document.getElementById('lvstage'); if (lst) lst.classList.remove('playing');
  const lgr = document.getElementById('lv-grid'); if (lgr) lgr.classList.remove('playing');
  document.body.classList.remove('livemode');
  if (liveTimer) { clearInterval(liveTimer); liveTimer = null; }
  clearLiveGrid();
  const v = document.getElementById('lv-video');
  try { v.pause(); v.removeAttribute('src'); v.load(); } catch (err) {}
  /* 从实时浏览返回时, 高亮恢复到当前分类页签 (不是固定第一个) */
  const tl = document.getElementById('tab-live');
  if (tl && tl.classList.contains('active')) {
    tl.classList.remove('active');
    const all = document.querySelectorAll('#tabs .tab');
    const ix = Object.keys(data || {}).indexOf(currentCat);
    const target = all[ix >= 0 ? ix : 0];
    if (target && target !== tl) target.classList.add('active');
  }
}
function renderLive(ev) {
  liveEv = ev;
  liveUserPaused = false;   /* 换片段/换视角默认继续播 */
  document.getElementById('lv-name').textContent = '最新片段: ' + ev.name.replace(/_/g, ' ');
  const vids = camSort(ev.videos || []);
  if (!vids.length) return;
  /* 四路全景固定顺序: 1前视 2左B柱 3后视 4右B柱 (2x2 从左上到右下) */
  const QUAD_CAMS = ['front', 'left_repeater', 'back', 'right_repeater'];
  const quadVids = QUAD_CAMS.map(c => vids.find(v => v.cam === c)).filter(Boolean);
  if (liveCam !== '__all' && liveCam !== '__quad' && !vids.find(v => v.cam === liveCam)) liveCam = '__all';
  if (OLD_CAR && (liveCam === '__all' || liveCam === 'left_pillar' || liveCam === 'right_pillar')) liveCam = '__quad';
  const row = document.getElementById('lv-cams');
  row.innerHTML = '';
  const mkBtn = (cam, label) => {
    const b = document.createElement('button');
    b.className = 'lvbtn' + (cam === liveCam ? ' on' : '');
    b.textContent = label;
    b.onclick = () => { liveCam = cam; liveCompFallback = false; localStorage.setItem('tsflivecam', liveCam); renderLive(ev); };
    row.appendChild(b);
  };
  /* 顺序固定: 六路全景 / 四路全景 / 左前翼 / 前视 / 右前翼 / 左B柱 / 后视 / 右B柱; 老车模式隐藏六路与前翼 */
  if (!OLD_CAR) mkBtn('__all', t('六路全景'));
  if (quadVids.length >= 2) mkBtn('__quad', t('四路全景'));
  vids.forEach(v => { if (!OLD_CAR || (v.cam !== 'left_pillar' && v.cam !== 'right_pillar')) mkBtn(v.cam, camLabel(v.cam)); });
  const vid = document.getElementById('lv-video');
  const grid = document.getElementById('lv-grid');
  const stage = document.getElementById('lvstage');
  if (liveCam === '__all' || liveCam === '__quad') {
    const list = (liveCam === '__quad' ? quadVids : vids);
    /* 全景优先走服务端合成: 一条流顶 6 路, 上行从 6 份降到 1 份 */
    const useComp = (!liveCompFallback && !liveForceNative && list.length >= 2);
    lvModeSync(useComp ? 'comp' : 'native', list.length);
    if (useComp) {
      /* 合成流只支持 360p/480p: 带着单路的高档切进全景时落回 480p, 按钮同步显示实际档 */
      const cq = liveQv();
      if (cq !== '360p' && cq !== '480p') {
        liveQ = '480p';
        try { localStorage.setItem(LIVE_Q_STORE_KEY, '480p'); } catch (e) {}
        lvQSync();
      }
      liveCompositePlay(list, ev);
    } else {
      vid.style.display = 'none';
      if (stage) { stage.style.display = 'none'; stage.classList.remove('playing'); }
      try { vid.pause(); vid.removeAttribute('src'); vid.load(); } catch (err) {}
      buildLiveGrid(list);
    }
  } else {
    clearLiveGrid();
    lvModeSync('single');
    lvQSync();
    vid.style.display = '';
    if (stage) stage.style.display = '';
    const v = vids.find(x => x.cam === liveCam) || vids[0];
    const want = lvUrl(v.url);
    /* 占位底图: 该路缩略图 (/thumb 与 /media 同路径), 高斯模糊后作为占位画面 */
    const cbg = document.getElementById('lvcoverbg');
    const turl = v.url.replace('/media/', '/thumb/');
    if (cbg && cbg.getAttribute('src') !== turl) cbg.src = turl;
    if (v && vid.getAttribute('src') !== want) {
      vid.src = want; lvArmSwap(vid, v.url);
      if (OPEN_AUTOPLAY) vid.play().catch(() => {}); else lvCoverSync();   /* 关掉自动播放时: 露播放键等用户点 */
    }
    layoutLive();
    lvCoverSync();
  }
}
/* 全览: 每路一个 video, 同屏播放并互相对齐进度 */
function clearLiveGrid() {
  if (liveSyncTimer) { clearInterval(liveSyncTimer); liveSyncTimer = null; }
  const g = document.getElementById('lv-grid');
  g.classList.remove('on', 'n1', 'ready');
  g.style.gridAutoRows = '';
  g.style.gridTemplateColumns = '';
  g.style.gridTemplateRows = '';
  g.style.aspectRatio = '';
  [...g.querySelectorAll('video')].forEach(v => { try { v.pause(); v.removeAttribute('src'); v.load(); } catch (e) {} });
  g.innerHTML = '';
}
function buildLiveGrid(vids) {
  const g = document.getElementById('lv-grid');
  [...g.querySelectorAll('video')].forEach(v => { try { v.pause(); v.removeAttribute('src'); v.load(); } catch (e) {} });
  g.innerHTML = '';
  g.classList.add('on');
  g.classList.toggle('n1', vids.length === 1);
  const gq = lvGridQ();
  lvQSync();   /* 清掉合成失败残留的「合成无画面」角标, 恢复真实档位标签 */
  g._lvDowngraded = false;
  g._lvBuildAt = Date.now();
  vids.forEach((v, ix) => {
    const cell = document.createElement('div');
    cell.className = 'lvcell';
    const el = document.createElement('video');
    el.playsInline = true; el.muted = true; el.preload = 'auto';
    el.onloadedmetadata = () => { el.currentTime = 0.05; if (OPEN_AUTOPLAY) el.play().catch(() => {}); lvCoverSync(); };
    armFirstFrame(el);
    el.addEventListener('loadedmetadata', layoutLiveGrid);
    ['playing','waiting','pause','ended','emptied','canplay'].forEach(en => el.addEventListener(en, lvCoverSync));
    /* 该路缩略图高斯模糊垫底, 整组只留模糊占位 */
    const cov = document.createElement('div'); cov.className = 'lvcover';
    const cbg = document.createElement('img'); cbg.className = 'lvcoverbg'; cbg.alt = '';
    cbg.src = v.url.replace('/media/', '/thumb/');
    cov.appendChild(cbg);
    const lb = document.createElement('div');
    lb.className = 'clabel';
    lb.textContent = camLabel(v.cam);
    cell.appendChild(el); cell.appendChild(cov); cell.appendChild(lb);
    cell.onclick = (e2) => {
      const p = document.getElementById('livep');
      /* 全屏里点画面只负责唤出/收起悬浮条, 不切视角 (切视角留在非全屏) */
      if (p && p.classList.contains('lvfs')) { lvFsTap(e2); return; }
      liveCam = v.cam; localStorage.setItem('tsflivecam', liveCam); if (liveEv) renderLive(liveEv);
    };
    g.appendChild(cell);
    /* 逐路上屏: 每路错开 500ms, 避免 4/6 路同时抢占上行 */
    el.oncanplay = null;
    el._lvBase = v.url; el._lvQ = gq; el._srcAt = Date.now(); el._retryN = 0;
    setTimeout(() => { if (!el.getAttribute('src')) { el.src = lvUrl(v.url, false, gq); try { el.load(); } catch (e) {} lvArmSwap(el, v.url, gq); } }, ix * 500);
  });
  layoutLiveGrid();   /* 建好格子立刻定型: 3x2 比例, 不等某一路的 metadata */
  lvCoverSync();
  /* 每秒对齐一次进度, 任一路拖进度条/暂停 → 其余跟随 */
  if (liveSyncTimer) clearInterval(liveSyncTimer);
  liveSyncTimer = setInterval(() => {
    const vs = [...g.querySelectorAll('video')];
    if (!vs.length) return;
    /* 多路全景某一路 8 秒还没 metadata: 自动重挂一次 (带 t= 破缓存), 不再让格子永远模糊 */
    const now0 = Date.now();
    vs.forEach(v => {
      if (v.readyState < 1 && v._lvBase && now0 - (v._srcAt || 0) > 8000 && (v._retryN || 0) < 1) {
        v._retryN = 1; v._srcAt = now0;
        try { v.src = lvUrl(v._lvBase, false, v._lvQ) + '&t=' + now0; v.load(); } catch (e) {}
      }
    });
    const lead = vs.find(v => !v.paused && !v.seeking) || vs[0];
    /* 与哨兵总览同保护: 高挡多路全格 16 秒无 metadata = 上行顶不住; 或 ≥2 格 25 秒仍饿死
       (转码队列被占, 实测左前翼/左B柱排不到) → 自动降一档再试, 只往下走, 480p 兜底不再降 */
    const stuckN = vs.filter(v => v.readyState < 1).length;
    const age0 = now0 - (g._lvBuildAt || now0);
    if (!liveUserPaused && !g._lvDowngraded && (gq === '1080p' || gq === '720p' || gq === 'orig')
        && vs.length >= 2 && ((stuckN === vs.length && age0 > 16000) || (stuckN >= 2 && age0 > 25000))) {
      g._lvDowngraded = true;
      const order = ['360p', '480p', '720p', '1080p', 'orig'];
      const next = order[Math.max(0, order.indexOf(gq) - 1)];
      try { toast('多路全景上行不足, 已自动降档 ' + lvQText(next)); } catch (e) {}
      setLiveQ(next);
      return;
    }
    /* 换完整档会先把视频暂停, 数据到了要自己接着播; 用户主动暂停过就不插手 */
    if (!liveUserPaused) {
      vs.forEach(v => { if (v.paused && !v.ended && v.readyState >= 2) v.play().catch(() => {}); });
    }
    vs.forEach(v => {
      if (v === lead) return;
      if (Math.abs((v.currentTime || 0) - (lead.currentTime || 0)) > 0.45) v.currentTime = lead.currentTime;
    });
  }, 1000);
}
async function liveTick() {
  if (liveBusy || !document.getElementById('livep').classList.contains('open')) return;
  liveBusy = true;
  const st = document.getElementById('lv-status');
  if (!st.textContent) st.textContent = '正在检查…';   /* 首次进入先给占位, 不让状态栏空白 */
  try {
    /* 网络抖动/上行被视频占满时响应可能为空或迟迟不回, 6 秒超时后放行, 下轮再试 */
    const ctrl = new AbortController();
    const to = setTimeout(() => ctrl.abort(), 6000);
    let txt;
    try { txt = await fetch('/api/live/status', { signal: ctrl.signal }).then(x => x.text()); }
    finally { clearTimeout(to); }
    let r = null;
    try { r = JSON.parse(txt); } catch (e) {}
    if (!r) {
      /* 偶发一次超时 (多路视频占满上行) 不改状态栏; 连续两次才提示, 避免误报 */
      liveFailN++;
      if (liveFailN >= 2) st.textContent = '检查暂时不可达, 下轮重试…';
      return;
    }
    liveFailN = 0;
    /* 状态文字先更新: 下面的全量列表刷新可能很慢 (设备负载高时数秒), 不能让它挡住状态栏 */
    if (!r.folder) st.textContent = '缓存里还没有行车片段';
    else {
      /* age = 入库时刻 - 当前时刻 (负数), -1 表示目录里还没有可读文件 */
      const ago = (typeof r.age === 'number' && r.age < -1) ? -r.age : 0;
      st.textContent = !ago ? '' : ago < 60 ? '刚刚入库'
        : ago < 3600 ? Math.round(ago / 60) + ' 分钟前入库'
        : Math.round(ago / 3600) + ' 小时前入库';
    }
    /* 列表刷新异步进行, 不阻塞轮询; 防止上一次还没完成又发起一次 */
    if (r.folder && r.folder !== liveFolder && !liveLoading) {
      liveFolder = r.folder;
      liveLoading = true;
      load().then(() => {
        const ev = latestLiveEv();
        if (ev && document.getElementById('livep').classList.contains('open')) renderLive(ev);
      }).catch(() => {}).finally(() => { liveLoading = false; });
    }
  } catch (e) {
    liveFailN++;
    if (liveFailN >= 2) st.textContent = '检查暂时不可达, 下轮重试…';
  }
  finally { liveBusy = false; }
}
function liveRestart() {
  if (liveTimer) { clearInterval(liveTimer); liveTimer = null; }
  const iv = +document.getElementById('lv-iv').value;
  if (iv > 0) liveTimer = setInterval(liveTick, iv * 1000);
}

/* ---------- 导出 ---------- */
let expQ = 'orig';
function renderExpQ() {
  const curLabel = (Q_LIST.find(x => x[0] === expQ) || Q_LIST[0])[1];
  document.getElementById('expq').innerHTML =
    `<button class="qbtn ${expQ !== 'orig' ? 'on' : ''}" onclick="toggleExpQ(event)">${curLabel} ⌃</button>` +
    '<div class="qmenu">' + Q_LIST.map(([k, label]) =>
      `<button class="${k === expQ ? 'on' : ''}" onclick="expQ='${k}';renderExpQ();closeQ()">${label}</button>`).join('') + '</div>';
}
function toggleExpQ(e) {
  if (e) e.stopPropagation();
  document.getElementById('expq').classList.toggle('open');
}
function openExport() {
  if (!cur) return;
  const box = document.getElementById('expchks'); box.innerHTML = '';
  camSort(curVids()).forEach(v => {
    const lb = document.createElement('label'); lb.className = 'expitem';
    const cb = document.createElement('input'); cb.type = 'checkbox'; cb.value = v.cam; cb.checked = true;
    lb.appendChild(cb);
    lb.appendChild(document.createTextNode(camLabel(v.cam) + ' (' + v.cam + ')'));
    box.appendChild(lb);
  });
  const segBox = document.getElementById('expsegs');
  const gs = groupVideos(cur.videos || []);
  const segIx = document.body.classList.contains('ovfull') ? ovClipIx : curClipIx;
  segBox.innerHTML = gs.map((g, i) =>
    '<label><input type="checkbox" value="' + i + '"' + (i === segIx ? ' checked' : '') + '>' +
    ovClipKey(g.key) + '</label>').join('') ||
    '<div style="color:var(--muted);font-size:12px">这条记录没有片段</div>';
  // 水印勾选: 默认勾上。没有遥测的片段(停车哨兵)也允许加, 只是水印里只有时间+地点
  const hasTel = !!(TEL && TEL.frames && TEL.frames.length);
  const wm = document.getElementById('expwm'), wmRow = document.getElementById('expwm-row');
  wm.disabled = false;
  wm.checked = true;
  wmRow.style.opacity = '';
  wmRow.title = hasTel ? '' : '该片段没有行车遥测 (SEI), 水印只显示时间与地点';
  expQ = curQ;  // 默认跟随当前播放清晰度
  renderExpQ();
  checkFont();
  document.getElementById('expp').classList.add('open');
}
function closeExport() { document.getElementById('expp').classList.remove('open'); }
/* ---- 水印字体: 设备端烧 ASS 字幕必须有中文字体, 没有就烧不出水印 (以前是静默跳过) ---- */
let fontReady = null, fontInfo = null;
/* 字体状态: 页面加载时预热一次, 导出面板直接用缓存值 —— 播放器开着 4~6 路视频时
   浏览器对同域的 6 个连接会被视频占满, 面板里临时发的请求会一直排在"检查中" */
function paintFont() {
  const txt = document.getElementById('expfont-txt'), btns = document.getElementById('expfont-btns');
  if (!txt) return;
  if (fontReady === null) {
    txt.textContent = '水印字体: 状态未知 (不影响其它功能)';
    if (btns) btns.style.display = 'none';
    return;
  }
  if (fontReady) {
    txt.innerHTML = '<span style="color:#34c759">✓ 水印字体已就绪</span> ' +
      '<span style="color:#5b646d">' + ((fontInfo || {}).name || '') + ' · ' +
      (Math.round(((fontInfo || {}).size || 0) / 1048576 * 10) / 10) + 'MB</span>';
    if (btns) btns.style.display = 'none';
  } else {
    txt.innerHTML = '<span style="color:#ff453a">✕ 缺少中文字体, 水印烧不进去</span><br>' +
      '<span style="color:#5b646d;font-size:11px">点「安装字体」自动下载 (约17MB), 也可上传本地 ttf/otf</span>';
    if (btns) btns.style.display = 'flex';
  }
}
function loadFontInfo(force) {
  if (!force && fontInfo !== null) return Promise.resolve(fontInfo);
  return new Promise(res => {
    let done = false;
    const fin = d => {
      if (done) return;
      done = true;
      fontInfo = d && typeof d === 'object' ? d : null;
      fontReady = fontInfo ? !!fontInfo.ok : null;
      res(fontInfo);
    };
    const tm = setTimeout(() => fin(null), 3000);   // 连接被视频占满时别一直卡住
    fetch('/api/font', { cache: 'no-store' }).then(r => r.json())
      .then(d => { clearTimeout(tm); fin(d); })
      .catch(() => { clearTimeout(tm); fin(null); });
  });
}
function checkFont() {
  paintFont();
  if (fontInfo === null) loadFontInfo().then(paintFont);
}
function installFont() {
  const b = document.getElementById('expfont-btn'), txt = document.getElementById('expfont-txt');
  const old = b.textContent;
  b.disabled = true; b.textContent = '下载中…';
  txt.innerHTML = '<span style="color:#ffb340">正在从镜像下载字体 (约17MB, 可能 1~3 分钟)…</span>';
  fetch('/api/font/dl', { method: 'POST' }).then(r => r.json()).then(d => {
    toast(d.msg || (d.ok ? '字体已安装' : '安装失败'));
  }).catch(() => toast('安装失败: 网络不通? 试试「上传」本地字体'))
    .finally(() => { b.disabled = false; b.textContent = old; loadFontInfo(true).then(paintFont); });
}
function uploadFont(inp) {
  const f = inp.files && inp.files[0];
  if (!f) return;
  const fd = new FormData(); fd.append('file', f);
  document.getElementById('expfont-txt').textContent = '正在上传字体…';
  fetch('/api/font/upload', { method: 'POST', body: fd }).then(r => r.json()).then(d => {
    toast(d.msg || (d.ok ? '字体已安装' : '上传失败'));
  }).catch(() => toast('上传失败')).finally(() => { inp.value = ''; loadFontInfo(true).then(paintFont); });
}
function expChk(on) { [...document.querySelectorAll('#expchks input')].forEach(c => c.checked = on); }
function doExport() {
  if (!cur) return;
  const sel = [...document.querySelectorAll('#expchks input:checked')].map(c => c.value);
  if (!sel.length) { toast('请至少选择一路'); return; }
  const wm = document.getElementById('expwm').checked;
  // 设备端烧水印必须有中文字体, 缺了就明确拦住 (别静默给一段没有水印的视频)
  if (wm && fontReady === false) {
    toast('设备缺少中文字体, 水印烧不进去: 请先点「安装字体」');
    return;
  }
  closeExport();
  if (sel.length === 1 && !wm) {
    const v = curVids().find(x => x.cam === sel[0]);
    if (v) location.href = '/dl?path=' + encodeURIComponent('/archive/' + v.url.replace(/^\/media\//, '')) + (expQ !== 'orig' ? '&q=' + expQ : '');
    return;
  }
  // 带水印/多路一律交给设备端 ffmpeg: 直接出标准 H.264 mp4,
  // 浏览器 canvas 合成只能出 webm (微信发不出去), iOS 上还会被截断
  startServerExport(sel, wm);
}
/* 设备端合成导出: 提交后在设备后台跑, 页面可以关掉; 成品进「我的作品」随时下载 */
let lastStitchPush = false;
function startServerExport(sel, wm, push) {
  const parts = ((curVids()[0] || {}).url || '').replace(/^\/media\//, '').split('/');
  const cat = parts[0] || '', name = parts[1] || '';
  if (!name) { toast('取不到当前事件信息, 请刷新重试'); return; }
  /* 只导出用户当前正在看的这一分钟, 把真实文件名告诉设备端 */
  /* 选中的片段 (默认当前一分钟): 逐段取所选画面的文件, 服务端按时间顺序拼成一条 */
  const groups = groupVideos((cur && cur.videos) || []);
  const segSel = [...document.querySelectorAll('#expsegs input:checked')].map(c => +c.value);
  const want = segSel.length ? segSel
            : [document.body.classList.contains('ovfull') ? ovClipIx : curClipIx];
  /* 选了多分钟只能配一个画面(多段按时间拼成一条); 要多画面就只导一段 */
  let camsUse = sel.slice();
  if (want.length > 1 && sel.length > 1) {
    camsUse = [sel[0]];
    toast('多分钟合成只支持一个画面, 已用「' + camLabel(sel[0]) + '」');
  }
  const files = [];
  want.forEach(i => {
    const g = groups[i] || { vids: [] };
    (g.vids || []).forEach(v => {
      if (camsUse.indexOf(v.cam) < 0) return;
      const f = v.f || String(v.url || '').split('/').pop();
      if (f) files.push(f);
    });
  });
  const st = document.getElementById('stitch');
  const fill = document.getElementById('stfill'), pct = document.getElementById('stpct'),
        hint = document.getElementById('sthint');
  lastStitchPush = !!push;
  fill.style.width = '0%'; pct.textContent = '0%';
  hint.textContent = push
    ? '已提交后台合成, 完成后自动推送到飞书 (可以关掉这个窗口)…'
    : '已提交后台合成, 完成后进「我的作品」下载 (可以关掉这个窗口)…';
  st.classList.add('open');
  fetch('/api/export/burn', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ cat: cat, name: name, cams: camsUse, wm: !!wm, files: files,
                           push: push ? 1 : 0,
                           q: ({ 'orig': 'orig', '1080p': '1080p', '720p': '720p', '480p': '480p', '360p': '360p' })[expQ] || '720p' })
  }).then(r => r.json()).then(d => {
    if (!d.ok) { stitchFail(d.error || '导出失败'); return; }
    jobAdd(d.id, (push ? '推送飞书 · ' : '合成导出 · ') +
      (cur ? evTime(cur) + (locShort(cur.meta || {}) ? ' · ' + locShort(cur.meta || {}) : '') : name));
    pollExport(d.id);
  }).catch(e => stitchFail('导出失败: ' + e));
}
function pollExport(id) {
  fetch('/api/stitch/status?id=' + encodeURIComponent(id)).then(r => r.json()).then(d => {
    if (d.state === 'error') { jobDrop(id); stitchFail(d.err || '导出失败'); return; }
    const pct = d.pct || 0;
    document.getElementById('stfill').style.width = pct + '%';
    document.getElementById('stpct').textContent = pct + '%';
    if (d.state === 'done') {
      jobDrop(id);
      const H = document.getElementById('sthint');
      H.textContent = lastStitchPush ? '合成完成, 已保存并推送到飞书' : '合成完成, 已保存到「我的作品」';
      document.getElementById('stfill').style.width = '100%';
      document.getElementById('stpct').textContent = '100%';
      setTimeout(() => {
        document.getElementById('stitch').classList.remove('open');
        toast(lastStitchPush ? '合成完成, 已推送飞书' : '合成完成, 已保存到「我的作品」');
        openLib();
      }, 1200);
      return;
    }
    setTimeout(() => pollExport(id), 1000);
  }).catch(() => setTimeout(() => pollExport(id), 1500));
}
function doPushFeishu() {
  if (!cur) return;
  const sel = [...document.querySelectorAll('#expchks input:checked')].map(c => c.value);
  if (!sel.length) { toast('请至少选择一路'); return; }
  /* 水印只依赖时间和地点, 不依赖 SEI 遥测; 停车哨兵无遥测时也应能加时间/地点水印。 */
  const wm = document.getElementById('expwm').checked;
  closeExport();
  /* 不再用浏览器 MediaRecorder 实时录制(会把页面锁住 1 分钟), 改交设备后台合成 + 自动推送 */
  startServerExport(sel, wm, true);
}
function uploadPushVideo(blob, push) {
  const fill = document.getElementById('stfill'), pct = document.getElementById('stpct'),
        hint = document.getElementById('sthint');
  fill.style.width = '60%'; pct.textContent = '';
  hint.textContent = '已上传到设备, 正在转码并推送飞书 (约1-3分钟, 请保持页面打开)…';
  fetch('/api/push/upload?cat=' + encodeURIComponent(push.cat) + '&name=' + encodeURIComponent(push.name) +
        '&q=' + encodeURIComponent(push.q),
        { method: 'POST', body: blob, headers: { 'Content-Type': blob.type || 'video/webm' } })
    .then(r => r.json()).then(d => {
      if (d.ok) {
        fill.style.width = '100%'; pct.textContent = '100%';
        hint.textContent = '✅ ' + d.msg;
        setTimeout(() => document.getElementById('stitch').classList.remove('open'), 6000);
      } else stitchFail(d.msg || d.error || '推送失败');
    })
    .catch(e => stitchFail('推送失败: ' + e));
}
/* 浏览器本机合成: 设备端 ffmpeg 多路 1080p 会触发内核重启, 改由电脑实时录制合成 */
let recBusy = false;
function startLocalStitch(sel, st, wm, push) {
  if (recBusy) { toast('已有合成在进行'); return; }
  const vids = camSort(curVids()).filter(v => sel.includes(v.cam));
  if (!vids.length) { toast('请至少选择一路'); return; }
  if (!window.MediaRecorder || !HTMLCanvasElement.prototype.captureStream) {
    /* iOS/旧浏览器: 本机合成不可用, 转到设备端 rkmpp 硬解硬编合成 (最多 6 路) */
    startDeviceStitch(vids); return;
  }
  const fill = document.getElementById('stfill'), pct = document.getElementById('stpct'),
        hint = document.getElementById('sthint');
  fill.style.width = '0%'; pct.textContent = '0%';
  hint.textContent = '正在本机合成 ' + vids.length + ' 路画面 (实时录制, 约 1 分钟), 请保持页面前台';
  st.classList.add('open');
  recBusy = true;
  const n = vids.length;
  let cols, CW, CH;
  if (n === 1) { cols = 1; CW = 1280; CH = 960; }        // 单路保持 4:3 原比例
  else { cols = n <= 4 ? 2 : 3; CW = 640; CH = 360; }
  const canvas = document.createElement('canvas');
  canvas.width = cols * CW; canvas.height = Math.ceil(n / cols) * CH;
  const ctx = canvas.getContext('2d');
  ctx.fillStyle = '#000'; ctx.fillRect(0, 0, canvas.width, canvas.height);
  const els = vids.map(v => {
    const el = document.createElement('video');
    el.muted = true; el.defaultMuted = true; el.preload = 'auto';
    el.setAttribute('muted', ''); el.setAttribute('playsinline', '');
    el.setAttribute('webkit-playsinline', ''); el.setAttribute('x5-playsinline', '');
    el.src = v.url;
    return el;
  });
  const cleanup = () => {
    els.forEach(e => { try { e.pause(); e.removeAttribute('src'); e.load(); } catch (err) {} });
    recBusy = false;
  };
  Promise.all(els.map(el => new Promise(res => {
    if (el.readyState >= 2) return res();
    el.addEventListener('loadeddata', res, { once: true });
    el.addEventListener('error', () => { toast('有画面加载失败, 请重试'); res(); }, { once: true });
    setTimeout(res, 30000);
  }))).then(() => {
    let mime = '';
    // 优先录 mp4 (微信/相册直接可发), 浏览器不支持再退 webm
    for (const m of ['video/mp4;codecs=avc1.42E01E', 'video/mp4',
                     'video/webm;codecs=vp9', 'video/webm;codecs=vp8', 'video/webm']) {
      if (MediaRecorder.isTypeSupported(m)) { mime = m; break; }
    }
    if (!mime) { cleanup(); st.classList.remove('open'); toast('此浏览器不支持本机合成'); return; }
    const ext = mime.indexOf('mp4') >= 0 ? 'mp4' : 'webm';
    const dur = Math.max(1, ...els.map(e => isFinite(e.duration) ? e.duration : 0));
    const chunks = [];
    const rec = new MediaRecorder(canvas.captureStream(30), { mimeType: mime, videoBitsPerSecond: 5000000 });
    rec.ondataavailable = e => { if (e.data && e.data.size) chunks.push(e.data); };
    rec.onerror = () => { cleanup(); st.classList.remove('open'); toast('录制失败, 请重试'); };
    rec.onstop = () => {
      cleanup();
      const blob = new Blob(chunks, { type: mime.split(';')[0] });
      if (push) { uploadPushVideo(blob, push); return; }
      const a = document.createElement('a');
      a.href = URL.createObjectURL(blob);
      a.download = (cur ? cur.name : 'teslacam') + '_' + sel.length + '路.' + ext;
      document.body.appendChild(a); a.click(); a.remove();
      setTimeout(() => URL.revokeObjectURL(a.href), 30000);
      hint.textContent = t('合成完成') + ', ' + t('已开始下载');
      pct.textContent = '100%'; fill.style.width = '100%';
      setTimeout(() => st.classList.remove('open'), 2500);
    };
    els.forEach(e => { try { e.currentTime = 0; e.play().catch(() => {}); } catch (err) {} });
    rec.start(1000);
    const t0 = performance.now();
    (function draw() {
      const t = (performance.now() - t0) / 1000;
      els.forEach((e, i) => {
        try { ctx.drawImage(e, (i % cols) * CW, Math.floor(i / cols) * CH, CW, CH); } catch (err) {}
      });
      if (wm) drawWm(ctx, t, canvas.width);
      const p = Math.min(99, Math.round(t / dur * 100));
      fill.style.width = p + '%'; pct.textContent = p + '%';
      const allDone = els.every(e => e.ended || (isFinite(e.duration) && e.currentTime >= e.duration - 0.05));
      if (t >= dur + 0.8 || allDone) { try { rec.stop(); } catch (err) {} return; }
      requestAnimationFrame(draw);
    })();
  });
}
function startDeviceStitch(vids) {
  /* 设备端合成: 浏览器不支持 MediaRecorder 时兜底 (iOS Safari 录 webm 微信发不出,
     iOS 26 录 mp4 还会截断)。设备已换成 rkmpp 硬解 + 顺序降采样 + 硬编, 4 路 29s 实测约 46s。 */
  const st = document.getElementById('stitch');
  const parts = ((curVids()[0] || {}).url || '').replace(/^\/media\//, '').split('/');
  const cat = parts[0] || currentCat, name = parts[1] || (cur && cur.name);
  if (!cat || !name) { toast('找不到当前片段'); return; }
  document.getElementById('stfill').style.width = '0%';
  document.getElementById('stpct').textContent = '0%';
  document.getElementById('sthint').textContent = '浏览器不支持本机合成, 已转到设备端合成 ' + vids.length + ' 路 (约 1 分钟)';
  st.classList.add('open');
  fetch('/api/stitch', {method: 'POST', headers: {'Content-Type': 'application/json'},
    body: JSON.stringify({cat: cat, name: name, cams: vids.map(v => v.cam)})})
    .then(r => r.json()).then(d => {
      if (!d.ok) { stitchFail(d.error || '合成失败'); return; }
      jobAdd(d.id, (cur ? (evTime(cur) + (locShort(cur.meta || {}) ? ' · ' + locShort(cur.meta || {}) : '')) : name));
      pollStitch(d.id);
    }).catch(e => stitchFail('合成请求失败: ' + e));
}
function pollStitch(id) {
  fetch('/api/stitch/status?id=' + encodeURIComponent(id)).then(r => r.json()).then(d => {
    if (d.state === 'error') { jobDrop(id); stitchFail(d.err || t('合成失败')); return; }
    const pct = d.pct || 0;
    document.getElementById('stfill').style.width = pct + '%';
    document.getElementById('stpct').textContent = pct + '%';
    if (d.state === 'done') {
      jobDrop(id);
      document.getElementById('sthint').textContent = '合成完成, 开始下载…';
      location.href = '/api/stitch/dl?id=' + encodeURIComponent(id);
      setTimeout(() => document.getElementById('stitch').classList.remove('open'), 2500);
      return;
    }
    setTimeout(() => pollStitch(id), 800);
  }).catch(() => setTimeout(() => pollStitch(id), 1500));
}
/* ---------- 我的作品: 后台合成/导出的成品在这里下载、补推飞书、删除 ---------- */
/* 任务进度: 合成/导出记在本地, 打开「我的作品」就能看到进度条 */
const JOBS_KEY = 'tsf_jobs';
let pushJobs = {};      // 运行期的推送任务 (没有服务端 id, 只在本次打开期间显示)
function jobsRead() {
  try { return JSON.parse(localStorage.getItem(JOBS_KEY) || '[]') || []; } catch (e) { return []; }
}
function jobsWrite(list) {
  try { localStorage.setItem(JOBS_KEY, JSON.stringify(list.slice(-20))); } catch (e) {}
}
function jobAdd(id, title) {
  const l = jobsRead().filter(x => x.id !== id);
  l.push({ id: id, title: title || '', ts: Date.now() });
  jobsWrite(l);
}
function jobDrop(id) { jobsWrite(jobsRead().filter(x => x.id !== id)); }
function libJobRows() {
  const l = jobsRead()
    .filter(j => j && j.id && (Date.now() - (Number(j.ts) || 0) < 30 * 60 * 1000))
    .map(j => ({ id: j.id, label: j.title || ('合成 ' + String(j.id).slice(-6)), pct: null }));
  Object.keys(pushJobs).forEach(k => l.push({ id: k, label: pushJobs[k].label, pct: 'push' }));
  return l;
}
function renderLibJobs() {
  const box = document.getElementById('libjobs');
  if (!box) return;
  const rows = libJobRows();
  if (!rows.length) { box.style.display = 'none'; box.innerHTML = ''; return; }
  box.style.display = '';
  box.innerHTML = rows.map(r => `<div class="libjob" data-jid="${r.id}">
      <div class="ljh"><span class="ljn"></span><span class="ljp">${r.pct === 'push' ? '推送中…' : '排队中'}</span></div>
      <div class="ljb"><div class="ljf${r.pct === 'push' ? ' pending' : ''}" style="width:${r.pct === 'push' ? '35' : '0'}%"></div></div>
    </div>`).join('');
  rows.forEach(r => {
    const row = box.querySelector('.libjob[data-jid="' + String(r.id).replace(/"/g, '') + '"]');
    if (row) row.querySelector('.ljn').textContent = r.label;
  });
  rows.filter(r => r.pct !== 'push').forEach(r => pollLibJob(r.id));
}
function pollLibJob(id) {
  const row = document.querySelector('#libjobs .libjob[data-jid="' + String(id).replace(/"/g, '') + '"]');
  if (!row) return;
  fetch('/api/stitch/status?id=' + encodeURIComponent(id), { cache: 'no-store' })
    .then(r => r.json()).then(d => {
      const pctEl = row.querySelector('.ljp'), fill = row.querySelector('.ljf');
      if (!d || !d.state) { jobDrop(id); renderLibJobs(); return; }
      if (d.state === 'error') { jobDrop(id); row.remove(); renderLibJobs(); return; }
      const pct = d.pct || 0;
      if (pctEl) pctEl.textContent = pct + '%';
      if (fill) fill.style.width = pct + '%';
      if (d.state === 'done') {
        jobDrop(id);
        toast('✅ 合成完成, 已存到「我的作品」');
        setTimeout(openLib, 300);
        return;
      }
      setTimeout(() => { if (document.getElementById('lib').classList.contains('open')) pollLibJob(id); }, 1500);
    }).catch(() => setTimeout(() => {
      if (document.getElementById('lib').classList.contains('open')) pollLibJob(id);
    }, 2500));
}
function fmtSize(n) {
  n = Number(n) || 0;
  if (n >= 1048576) return (n / 1048576).toFixed(1) + 'MB';
  if (n >= 1024) return Math.max(1, Math.round(n / 1024)) + 'KB';
  return Math.max(0, Math.round(n)) + 'B';
}
function libTtlSel(days) {
  const sel = document.getElementById('libttl');
  if (!sel) return;
  let opts = [1, 3, 7, 14, 30, 60, 90, 180];
  if (days && opts.indexOf(days) < 0) opts.push(days);
  opts = opts.sort((a, b) => a - b);
  sel.innerHTML = opts.map(v => '<option value="' + v + '"' + (v === days ? ' selected' : '') + '>' + v + '</option>').join('');
  window.__libTtl = days;
}
function libSetTtl(v) {
  const days = Number(v) || 7;
  toast('正在设置作品保留 ' + days + ' 天…');
  fetch('/api/library/ttl', {method: 'POST', headers: {'Content-Type': 'application/json'},
    body: JSON.stringify({days: days})})
    .then(r => r.json()).then(d => {
      if (!d.ok) { toast('设置失败: ' + (d.msg || '未知错误')); return; }
      toast('作品保留 ' + d.days + ' 天，超期的已清理');
      openLib();
    })
    .catch(e => toast('设置失败: ' + e));
}
function openLib() {
  const p = document.getElementById('lib');
  if (!p) return;
  p.classList.add('open');
  document.getElementById('librows').innerHTML = '<div style="color:var(--muted);font-size:13px;padding:14px">加载中…</div>';
  fetch('/api/library', {cache: 'no-store'}).then(r => r.json())
    .then(d => { libTtlSel(d.ttl_days || 7); renderLib(d.items || []); renderLibJobs(); })
    .catch(() => { document.getElementById('librows').innerHTML = '<div style="color:var(--muted);font-size:13px;padding:14px">读取失败</div>'; });
}
function renderLib(items) {
  const box = document.getElementById('librows');
  const ttl = window.__libTtl || 7;
  document.getElementById('libmeta').textContent =
    (items.length ? '共 ' + items.length + ' 条 · ' + fmtSize(items.reduce((s, x) => s + (x.size || 0), 0)) : '') +
    ' · 保留 ' + ttl + ' 天';
  if (!items.length) {
    box.innerHTML = '<div style="color:var(--muted);font-size:13px;padding:20px;text-align:center">还没有作品<br>去「合成视频」或「推送飞书」生成</div>';
    return;
  }
  box.innerHTML = '';
  items.forEach(it => {
    const row = document.createElement('div');
    row.className = 'librow';
    row.innerHTML = '<img loading="lazy" src="/api/library/thumb?f=' + encodeURIComponent(it.f) + '">' +
      '<div class="lmeta"><div class="lname"></div><div class="lsub"></div></div><div class="lbtns"></div>';
    const w = (it.cams && it.cams.length) ? (it.cams.length + ' 路 · ') : '';
    row.querySelector('.lname').textContent = (it.name || it.f).replace(/_/g, ' ');
    let when = '';
    try { when = new Date((it.ts || 0) * 1000).toLocaleString('zh-CN', {month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit'}); } catch (e) {}
    row.querySelector('.lsub').textContent = w + (it.dur || 0) + 's · ' + fmtSize(it.size) + (when ? ' · ' + when : '');
    const btns = row.querySelector('.lbtns');
    const mk = (txt, fn) => { const b = document.createElement('button'); b.className = 'mini'; b.textContent = txt; b.onclick = fn; btns.appendChild(b); };
    mk('下载', () => { location.href = '/api/library/dl?f=' + encodeURIComponent(it.f); });
    mk('推飞书', () => libPush(it.f));
    mk('删除', () => { if (confirm('删除这个作品?\n' + it.f)) libDel(it.f); });
    box.appendChild(row);
  });
}
function libPush(f) {
  toast('正在推送到飞书…');
  const key = 'push:' + f;
  pushJobs[key] = { label: '推送飞书: ' + String(f || '').replace(/_/g, ' '), ts: Date.now() };
  renderLibJobs();
  fetch('/api/library/push', {method: 'POST', headers: {'Content-Type': 'application/json'},
    body: JSON.stringify({f: f})})
    .then(r => r.json()).then(d => {
      delete pushJobs[key]; renderLibJobs();
      toast(d.ok ? (d.msg || '已推送到飞书') : ('推送失败: ' + (d.msg || '未知错误')));
      if (d.ok) openLib();
    })
    .catch(e => { delete pushJobs[key]; renderLibJobs(); toast('推送失败: ' + e); });
}
function libDel(f) {
  fetch('/api/library/del', {method: 'POST', headers: {'Content-Type': 'application/json'},
    body: JSON.stringify({f: f})})
    .then(r => r.json()).then(() => openLib())
    .catch(e => toast('删除失败: ' + e));
}
function stitchFail(msg) {
  document.getElementById('sthint').textContent = t('合成失败') + ': ' + msg;
  document.getElementById('stpct').textContent = '';
  setTimeout(() => document.getElementById('stitch').classList.remove('open'), 5000);
}
function doExportZip() {
  if (!cur) return;
  const sel = [...document.querySelectorAll('#expchks input:checked')].map(c => c.value);
  if (!sel.length) { toast('请至少选择一路'); return; }
  closeExport();
  /* 行程卡是前端虚拟事件, 导出仍落到当前这一分钟的真实目录 */
  const parts = ((curVids()[0] || {}).url || '').replace(/^\/media\//, '').split('/');
  const cat = parts[0] || currentCat, name = parts[1] || cur.name;
  location.href = '/api/export/' + encodeURIComponent(cat) + '/' + encodeURIComponent(name) + '?cams=' + encodeURIComponent(sel.join(',')) + (expQ !== 'orig' ? '&q=' + expQ : '');
}
document.getElementById('startmask').addEventListener('click', playAll);
function tryPlay(v) { const p = v.play(); if (p && p.catch) p.catch(() => {}); }
function playAll() {
  const vs = [...document.querySelectorAll('#vgrid video')];
  resetMainNoProg(); mainNoProgReloads = 0;
  // iOS/微信只允许在用户手势里逐个调 play(); 同步循环内依次触发
  vs.forEach(tryPlay);
  const m = document.getElementById('startmask');
  if (m) m.classList.remove('show');
  const pp = document.getElementById('ppbtn'); if (pp) pp.textContent = '⏸';
}
function pauseAll() {
  document.querySelectorAll('#vgrid video').forEach(v => v.pause());
  const pp = document.getElementById('ppbtn'); if (pp) pp.textContent = '▶';
}
let baseRate = 1;
/* 单路/四路主播放器的 8 秒无进度兜底: 和六路总览各自一套状态 */
let mainNoProgAt = 0, mainLastProgT = 0, mainLastDowngradeAt = 0, mainNoProgReloads = 0;
function resetMainNoProg() { mainNoProgAt = 0; mainLastProgT = 0; }
function mainNextQ(n) {
  const order = Q_LIST.map(x => x[0]);
  const target = effQ(n);
  /* 原画卡住不要再绕 1080p 一圈: 1080p 是 HEVC, 很多手机浏览器根本不支持,
     切过去只会黑屏再跳 720p, 用户看到的就是"原画→1080p→720p"连环跳。
     直接一步落到 720p(H.264, 兼容且码率低), 还播不动再继续 480p→360p。 */
  if (target === 'orig') return '720p';
  if (target === '1080p') return '720p';
  let i = order.indexOf(target);
  return i >= 0 ? (order[i + 1] || '') : '';
}
function setQualityFallback(q, n) {
  if (effQ(n) === q) return;
  if (qMode !== 'auto') {
    qMode = q;
    try { localStorage.setItem(Q_MODE_KEY, q); } catch (e) {}
  }
  setQuality(q);
}
function mainNoProgRecover(vs) {
  if (vs[0] && vs[0]._composite) {
    try { toast('服务端合成 8 秒没有画面, 建议手动切回六路原生'); } catch (e) {}
    mainNoProgAt = Date.now();
    return;
  }
  const n = vs.length, next = mainNextQ(n);
  if (next) {
    /* 用户拍板: 选什么就播什么, 卡住只提示, 不主动换档 */
    mainLastDowngradeAt = Date.now(); mainNoProgAt = Date.now();
    try { toast(qName(effQ(n)) + ' 8 秒没有播放进度, 建议手动切到 ' + qName(next)); } catch (e) {}
    return;
  }
  mainNoProgReloads++;
  if (mainNoProgReloads >= 2) {
    try { toast('360p 仍无进度, 请切换片段或重试'); } catch (e) {}
    return;
  }
  try { toast('360p 8 秒无进度, 正在重载当前段'); } catch (e) {}
  pendSeek = vs[0].currentTime || 0;
  renderClip();
}
function mainNoteActualQ(vs) {
  const v = vs[0], n = vs.length;
  if (!v || !v.videoWidth || !isFinite(v.duration) || v.duration <= PREV_SEC + 2) return;
  const target = effQ(n);
  if (!target || target === 'orig') return;
  const actual = ovQFromWidth(v.videoWidth);
  if (!actual || ovQRank(actual) < 0 || ovQRank(actual) >= ovQRank(target)) return;
  if (actual === curQ || v._qNoteDone) return;
  v._qNoteDone = true;
  try { toast(qName(target) + ' 档没有缓存, 当前实际是 ' + qName(actual) + '; 需要的话请手动切换'); } catch (e) {}
}
/* 单格自救: 四格同播时偶尔有一格的连接在 frp 隧道里卡死 (readyState 长期为 1/0,
   其余几格正常播放)。7 秒还拿不到数据就给这一格重发请求 —— 浏览器会换一条新连接,
   卡死的旧连接由服务端的断开感知回收。每格每次渲染最多自救一次, 防止死循环。 */
function kickStalled() {
  const vs = [...document.querySelectorAll('#vgrid video')];
  if (vs.length < 2) return;
  if (!vs.some(v => v.readyState >= 3 && !v.paused)) {
    vs.forEach(v => { v._st = 0; });      // 全体都没在播 (刚打开/暂停), 不算卡死
    return;
  }
  const now = Date.now();
  vs.forEach(v => {
    if (v.readyState >= 2 || v.ended) { v._st = 0; return; }
    if (!v._st) { v._st = now; return; }
    if (now - v._st > 7000 && !v._re) {
      v._re = 1;
      const ct = vs[0].currentTime || v.currentTime || 0;
      v.src = v.src;
      v.addEventListener('loadedmetadata', () => {
        try { if (ct) v.currentTime = Math.min(ct, Math.max(0, (v.duration || 0) - 0.4)); } catch (e) {}
        tryPlay(v);
      }, { once: true });
      tryPlay(v);
    }
  });
}
function setSpeed(s) {
  const r = parseFloat(s);
  baseRate = r;
  document.querySelectorAll('#vgrid video').forEach(v => v.playbackRate = r);
  const b = document.getElementById('spdbtn'); if (b) b.textContent = r + 'x';
}
const SPEEDS = [0.5, 1, 2, 4];
function cycleSpeed() {
  const now = parseFloat(document.getElementById('spdbtn').textContent) || 1;
  setSpeed(SPEEDS[(SPEEDS.indexOf(now) + 1) % SPEEDS.length]);
}
function togglePlay() {
  const vs = [...document.querySelectorAll('#vgrid video')];
  if (!vs.length) return;
  if (vs.some(v => v.paused)) playAll(); else pauseAll();
}
function variantStateOf(v, cb) {
  fetch('/api/variant_state?u=' + encodeURIComponent(v._baseUrl) + '&q=' + encodeURIComponent(curQ), {cache: 'no-store'})
    .then(r => r.json()).then(d => cb(d)).catch(() => cb(null));
}
/* 目标档还没转好时, 服务端会先用已缓存的低档/原画顶上(秒开), 这里静默等目标完整档,
   就绪后用服务端给的 d.w 核对 videoWidth, 不一致才原地热切 —— 不会把低档误当目标档。*/
function waitFullQ(vid, qAt) {
  if (!vid || !vid.isConnected || !qAt || qAt === 'orig' || vid._preview) return;
  if (vid._waitFullQ === qAt) return;                 // 同一档只挂一个等待
  vid._waitFullQ = qAt;
  let tries = 0;
  const go = () => {
    if (!vid.isConnected || curQ !== qAt || vid._preview) { vid._waitFullQ = ''; return; }
    if (++tries > 120) { vid._waitFullQ = ''; return; }  // 最多等 3 分钟(盒子转码约 1 分钟)
    variantStateOf(vid, (d) => {
      if (!vid.isConnected || curQ !== qAt || vid._preview) { vid._waitFullQ = ''; return; }
      if (!(d && d.ok && d.full)) { setTimeout(go, 1500); return; }
      const wNow = vid.videoWidth || 0, hNow = vid.videoHeight || 0;
      /* 必须同时核对宽高, 且不能比目标档更大: 原画 1448x938 与 1080p 1440x928 只差 8 像素,
         只看宽度会把原画误判成目标档, 用户就一直停在原画上。 */
      if (d.w && d.h && wNow && hNow
          && wNow <= d.w + 4 && hNow <= d.h + 4
          && wNow >= d.w * 0.94 && hNow >= d.h * 0.94) { vid._waitFullQ = ''; return; }
      const ct = vid.currentTime || 0, wasPlaying = !vid.paused;
      const sep = vid._fullUrl.indexOf('?') >= 0 ? '&' : '?';
      vid._preview = false;
      vid.src = vid._fullUrl + sep + 'hot=1';           // 加参数绕过浏览器对同一 URL 的旧响应缓存
      vid.addEventListener('loadedmetadata', () => {
        try { vid.currentTime = Math.min(ct, Math.max(0, (vid.duration || 0) - 0.2)); } catch (e) {}
        if (wasPlaying) tryPlay(vid);
        vid._waitFullQ = '';
      }, { once: true });
    });
  };
  setTimeout(go, 1200);
}
function swapToFull(v, ct) {
  v.loop = false;
  v.src = v._fullUrl;
  v.addEventListener('loadedmetadata', () => {
    try { v.currentTime = Math.min(ct, Math.max(0, (v.duration || 0) - 0.2)); } catch (e) {}
    tryPlay(v);
  }, { once: true });
}
function swapToPreview(v, sec, ct) {
  /* 换到更长的预解码档: 保持进度续播, 避免短档播完就循环 */
  v.loop = false;
  v._preview = true;
  v._wantPreview = true;
  const sep = v._fullUrl.indexOf('?') >= 0 ? '&' : '?';
  v.src = v._fullUrl + sep + 'preview=' + sec;
  v.addEventListener('loadedmetadata', () => {
    try { v.currentTime = Math.min(ct, Math.max(0, (v.duration || 0) - 0.2)); } catch (e) {}
    tryPlay(v);
  }, { once: true });
}
/* 从 15 秒预缓冲切到完整档: 先确认完整档真的转好了再切, 免得掉回 4K 原画在公网上卡死。
   等待期间让预缓冲循环播放, 画面不黑不冻。 */
function switchPreviewVideos(target) {
  const vs = [...document.querySelectorAll('#vgrid video')];
  vs.forEach(v => {
    if (!v._preview) return;
    v._preview = false;
    v._wantPreview = false;
    const ct = (target != null) ? target : (v.currentTime || 0);
    const goFull = (tries) => {
      variantStateOf(v, (d) => {
        if (!d || !d.ok) { swapToFull(v, ct); return; }
        if (d.full) { swapToFull(v, ct); return; }
        /* 完整档没好, 但后台已经补出更长的预解码档: 先换长的续播, 不再原地循环短档 */
        if (d.preview && d.preview > (v.duration || 0) + 2) { swapToPreview(v, d.preview, ct); return; }
        if (tries === 0) {
          v.loop = true;     // 等完整档期间循环预缓冲
          /* 预缓冲刚好播完时 loop 后不会自动重新 play, 这里补一脚 */
          if (v.paused || v.ended || v.currentTime >= (v.duration || 0) - 0.1) {
            try { v.currentTime = 0; } catch (e) {}
            tryPlay(v);
          }
        }
        if (tries < 20) { setTimeout(() => goFull(tries + 1), 1500); return; }
        /* 目标档迟迟没好: 绝不掉回 4K 原画(公网/手机必卡死), 继续循环当前低档慢慢等,
           5 分钟还没转出来才最后兜底切完整档(原画或替代档) */
        if (tries < 150) { setTimeout(() => goFull(tries + 1), 2000); return; }
        swapToFull(v, ct);
      });
    };
    goFull(0);
  });
}
function tick() {
  kickStalled();
  const vs = [...document.querySelectorAll('#vgrid video')];
  if (!vs.length || (!vs[0].duration && !vs[0]._composite)) return;
  const t = vs[0].currentTime;
  const main = vs[0], now = Date.now();
  mainNoteActualQ(vs);
  /* 主播放器 8 秒无进度: 原画/1080p 一步落到 720p, 再 480p→360p; 360p 仍卡就重载当前段。
     不再原画→1080p→720p 连环跳: 1080p 是 HEVC, 不支持的浏览器会多黑一次。
     手动固定画质也照此兜底, 只在确实播不动时降, 不按网络预先猜档。 */
  if (!main.paused && !main.ended && !main.seeking) {
    if (!mainLastProgT || Math.abs(t - mainLastProgT) > 0.02 || t < mainLastProgT - 0.5) {
      mainLastProgT = t; mainNoProgAt = now; mainNoProgReloads = 0;
    } else if (!mainNoProgAt) {
      mainNoProgAt = now;
    }
    if (mainNoProgAt && now - mainNoProgAt >= 8000 && now - mainLastDowngradeAt > 30000) {
      mainLastDowngradeAt = now; mainNoProgAt = now;
      mainNoProgRecover(vs);
    }
  } else {
    resetMainNoProg();
  }
  const anyPrev = vs.some(v => v._preview);
  /* 播到 14 秒切完整档; 命中的是老 10 秒预览时, 播完(ended)也必须切, 否则会停在 10 秒。
     另外从第 3 秒起就提前检查目标档: 720p 完整档约 7 秒、1080p 完整档约 6.5 秒就转好了,
     转好立刻切, 不要干等预缓冲播到 19 秒 —— 那是"点开以后画质半天不上去"的主因。
     提前切换时若目标档还没好, 内部会让当前预缓冲循环播放并每 2 秒复查, 不黑屏不跳段。 */
  if (anyPrev) {
    if (t >= PREV_SEC - 1 || vs[0].ended) switchPreviewVideos(t);
    /* 提前切换只对单路做: 多路同时换档会一瞬间打出一串 Range 请求 + 排队转码,
       把正在播的连接全顶掉(实测客户端连续 BrokenPipe), 多路仍按播到 14 秒再切。 */
    else if (t >= 3 && vs.length === 1) switchPreviewVideos(null);
  }
  /* 绝对时间对齐: 以主轨"录制起点 + currentTime"推算绝对时刻, 再反算每路应到的位置;
     六路文件名里的起始时间可能差几百毫秒, 按各自 currentTime 对齐会永久错位。 */
  const masterStart = camEpochMs(main._base || main.currentSrc || main.src);
  vs.forEach((v, i) => {
    if (i && v.paused && !vs[0].paused && !v.ended) {
      if (v.readyState >= 2) tryPlay(v);   // 还在缓冲(waiting)的视频不要反复强拉, 会卡
      return;
    }
    if (vs[0].paused || v.paused || v.ended) return;
    const vStart = camEpochMs(v._base || v.currentSrc || v.src);
    const desired = (masterStart && vStart)
      ? Math.max(0, (masterStart + t * 1000 - vStart) / 1000) : t;
    const d = v.currentTime - desired;
    if (Math.abs(d) > 1.25 && v.readyState >= 2 && camBufferedAt(v, desired)) {
      v.currentTime = desired;                                  // 大漂移且目标已缓冲才硬 seek
      v.playbackRate = baseRate;
    } else if (Math.abs(d) > 0.15) {                            // 0.15~1.25s: ±3% 倍速平滑收敛
      v.playbackRate = baseRate * (d > 0 ? 0.97 : 1.03);
    } else if (v.playbackRate !== baseRate) {
      v.playbackRate = baseRate;
    }
  });
  const sk = document.getElementById('seek');
  if (main._composite) {
    /* 实时 fMP4 的总时长由 moov 分片滚动给出, 不拿它算进度, 也不允许拖 —— 第一版只连续播 */
    sk.value = 0; sk.disabled = true;
    document.getElementById('ic-dur').textContent = '—:—';
  } else {
    sk.disabled = false;
    sk.value = Math.round(t / vs[0].duration * 1000);
    document.getElementById('ic-dur').textContent = fmtSec(vs[0].duration);
  }
  document.getElementById('ptime').textContent = fmtSec(t);
  updateHud(t);
  /* 兜底: ended 事件在部分浏览器/预缓冲切换时会漏, tick 里再查一次;
     v.loop=true 是还在等完整档, 不能在这时跳下一段。 */
  if (autoNext && !autoNexting && !vs[0]._composite) {
    const allDone = vs.every(v => v.ended || (isFinite(v.duration) && v.duration > 0 && v.currentTime >= v.duration - 0.05));
    if (allDone && !vs.some(v => v.loop)) tripMaybeNext();
  }
}
function camEpochMs(u) {
  const m = String(u || '').match(/(\d{4})-(\d{2})-(\d{2})_(\d{2})-(\d{2})-(\d{2})/);
  if (!m) return 0;
  return new Date(+m[1], +m[2] - 1, +m[3], +m[4], +m[5], +m[6]).getTime();
}
function camBufferedAt(v, time) {
  try {
    for (let i = 0; i < v.buffered.length; i++) {
      if (time >= v.buffered.start(i) + 0.05 && time <= v.buffered.end(i) - 0.05) return true;
    }
  } catch (e) {}
  return false;
}
function fmtSec(x) {
  x = Math.max(0, Math.floor(x || 0));
  return String(Math.floor(x / 60)).padStart(2, '0') + ':' + String(x % 60).padStart(2, '0');
}
let scrubT = 0;
/* 跳到某个时间点: 目标档完整文件就绪才跳过去; 没就绪就等一下后台转码, 不让 4K 原画顶上来 */
function seekToTime(tt) {
  const vs = [...document.querySelectorAll('#vgrid video')];
  if (!vs.length) return;
  const hint = document.getElementById('qhint');
  if (!curQ || curQ === 'orig') {
    vs.forEach(v => { try { v.currentTime = tt; } catch (e) {} });
    return;
  }
  let waited = 0;
  if (hint) { hint.style.display = ''; hint.textContent = '正在准备该位置…'; }
  const finish = () => {
    vs.forEach(v => {
      if (v._preview || String(v.src).indexOf('preview=') >= 0) swapToFull(v, tt);
      else { try { v.currentTime = tt; } catch (e) {} }
    });
    if (hint) setTimeout(() => { hint.style.display = 'none'; }, 600);
  };
  const poll = () => {
    variantStateOf(vs[0], (d) => {
      if ((d && d.full) || waited >= 15) { finish(); return; }
      waited += 1.5;
      setTimeout(poll, 1500);
    });
  };
  poll();
}
function applySeekAll(frac) {
  const vs = [...document.querySelectorAll('#vgrid video')];
  if (!vs.length || !vs[0].duration) return;
  const tt = frac / 1000 * vs[0].duration;
  if (tt >= PREV_SEC - 1 && vs.some(v => v._preview)) { switchPreviewVideos(tt); return; }
  /* 进度条拖到预缓冲覆盖不到的位置: 先确认完整档就绪, 没好就让后端先转, 别播 4K 原画 */
  if (tt >= PREV_SEC - 1) { seekToTime(tt); return; }
  vs.forEach(v => { try { v.currentTime = tt; } catch (e) {} });
}
document.getElementById('seek').oninput = function () {
  const now = Date.now();
  if (now - scrubT < 250) return;   // 拖动时节流, 避免 4-6 路同时连发 seek 卡顿
  scrubT = now;
  applySeekAll(+this.value);
};
document.getElementById('seek').onchange = function () {
  scrubT = 0;
  applySeekAll(+this.value);   // 松手必须对齐全部, 否则节流会吞掉最后位置
};
function closePlayer() {
  pauseAll();
  autoNext = false; autoNexting = false;
  stopPlaybackSession();
  if (syncTimer) clearInterval(syncTimer);
  [...document.querySelectorAll('#vgrid video')].forEach(v => {
    try { v.removeAttribute('src'); v.load(); } catch (e) {}
  });
  [...document.querySelectorAll('#vgrid .vcell')].forEach(c => { c.classList.remove('focused'); c.style.display = ''; });
  document.getElementById('player').classList.remove('open');
}
document.addEventListener('keydown', e => {
  if (e.key !== 'Escape') return;
  const f = document.querySelector('#vgrid .vcell.focused');
  if (f) { focusCell(f); return; }
  closeExport(); closePlayer(); closePanel();
});

/* ---------- 设置面板 ---------- */
function toast(msg) {
  const box = document.getElementById('toast');
  box.textContent = t(msg); box.style.display = 'block';
  setTimeout(() => box.style.display = 'none', 2500);
}
/* ---------- 个性化系统优化: 实时日志回传 (设置→系统优化, 服务端 settings.json) ---------- */
function logShipRender(j) {
  if (!j) return;
  const on = document.getElementById('lgship-on');
  if (on) on.checked = !!j.enabled;
  const u = document.getElementById('lgship-url');
  if (u && j.url !== undefined && document.activeElement !== u) u.value = j.url || '';
  const it = document.getElementById('lgship-int');
  if (it && j.interval_sec) it.value = String(j.interval_sec);
  const st = document.getElementById('lgship-stat');
  if (st) {
    const q = [j.enabled ? '已开启' : '未开启'];
    if (j.url) q.push('目标 ' + j.url);
    if (j.interval_sec) q.push('每 ' + j.interval_sec + ' 秒');
    q.push('已传 ' + (j.pushed || 0) + ' 行');
    q.push('积压 ' + (j.queued || 0));
    if (j.last_ok) q.push('上次成功 ' + j.last_ok);
    if (j.last_err) q.push('错误: ' + j.last_err);
    st.textContent = q.join(' · ');
  }
}
function logShipLoad() {
  fetch('/api/logs/ship', { cache: 'no-store' }).then(r => r.json()).then(logShipRender).catch(() => {});
}
function logShipBody(enabled) {
  const u = document.getElementById('lgship-url');
  const it = document.getElementById('lgship-int');
  return { enabled: !!enabled, url: (u ? u.value : '').trim(), interval_sec: it ? +it.value : 5 };
}
function logShipSend(body, tip) {
  const msg = document.getElementById('lgship-msg');
  fetch('/api/logs/ship', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
    .then(r => r.json())
    .then(j => {
      if (msg) msg.textContent = j.ok ? (tip || '已保存') : ('失败: ' + (j.msg || ''));
      logShipLoad();
    })
    .catch(e => { if (msg) msg.textContent = '保存失败: ' + e; });
}
function logShipToggle(v) { logShipSend(logShipBody(v), v ? '已开启回传' : '已关闭回传'); }
function logShipSave() {
  const on = document.getElementById('lgship-on');
  logShipSend(logShipBody(on && on.checked), '已保存');
}
function logShipTest() {
  const msg = document.getElementById('lgship-msg');
  fetch('/api/logs/test', { method: 'POST' })
    .then(r => r.json())
    .then(j => { if (msg) msg.textContent = j.ok ? ('测试已发送 ' + (j.sent || 0) + ' 行') : ('失败: ' + (j.msg || '')); })
    .catch(e => { if (msg) msg.textContent = '测试失败: ' + e; });
}
function logTailLoad() {
  fetch('/api/logs/tail?n=150', { cache: 'no-store' }).then(r => r.json()).then(j => {
    const box = document.getElementById('lgship-log');
    if (!box) return;
    const lines = j.lines || [];
    box.textContent = lines.length ? lines.join('\n') : '暂无日志';
    box.scrollTop = box.scrollHeight;
  }).catch(() => {});
}
function doLogout() {
  if (!confirm(t('确定要退出登录吗？'))) return;
  location.href = '/logout';
}
let storageTimer = null;
function stab(which) {
  /* 一个页签可以带多块内容: 车辆个性化=锁车语音+涂装, 设置=风扇+杂项 */
  const GROUPS = { car: ['audio', 'wraps'], settings: ['opt', 'debug', 'skin', 'lang', 'update'], doctor: ['doctor'] };
  const ALL = ['net', 'files', 'audio', 'wraps', 'notify', 'app', 'auth', 'doctor', 'lang', 'skin', 'brand', 'opt', 'debug', 'update', 'carplay'];
  const show = GROUPS[which] || [which];
  ALL.forEach(k => {
    const t = document.getElementById('tab-' + k);
    if (t) t.style.display = (show.indexOf(k) >= 0) ? '' : 'none';
  });
  document.querySelectorAll('.stabs .stab').forEach(b => b.classList.remove('active'));
  const cur = document.getElementById('st-' + which);
  if (cur) cur.classList.add('active');
  if (netTimer) { clearInterval(netTimer); netTimer = null; }
  if (storageTimer) { clearInterval(storageTimer); storageTimer = null; }
  if (which === 'settings') {
    topstatUI();
    loadDriveLock();
    logShipLoad();
    dbgLoad();
    applyStyle(savedStyle());
    renderLangGrid();
    otaCheck(false); autoLoad();
  }
  if (which === 'doctor') { if (!doctorLoaded) doctorHistoryLoad(); }
  if (which === 'net') { netLoad(); usbNetLoad(); netTimer = setInterval(netTick, 5000); }
  if (which === 'notify') ntLoad();
  if (which === 'app') appLoad();
  if (which === 'auth') { pwLoad(); refreshBrand(); }
  if (which === 'files') {           /* 进虚拟磁盘默认展开存储信息, 10 秒自动刷新 */
    refreshRebuild();
    refreshStorage(); loadDriveLock();
    if (!storageTimer) storageTimer = setInterval(() => { if (!document.hidden) refreshStorage(); }, 10000);
  }
  if (which === 'car') { refreshWraps(); refreshCarUsb(); }
  if (which === 'skin') applyStyle(savedStyle());
  if (which === 'debug') dbgLoad();
  if (which === 'carplay') cpLoad();
  if (which === 'update') { otaCheck(false); autoLoad(); }
}

/* ---------- 系统体检 (Go tsf-doctor 只读接口) ---------- */
let doctorBusy = false;
let doctorLoaded = false;
function doctorGroupName(g) {
  return ({system: '系统', api: '接口', media: '媒体', archive: '缓存', doctor: '工具'})[g] || g || '';
}
function doctorRender(j) {
  const box = document.getElementById('doctor-box');
  const state = document.getElementById('doctor-state');
  if (!box || !state) return;
  const s = j.summary || {};
  const fail = +(s.fail || 0), warn = +(s.warn || 0), pass = +(s.pass || 0);
  let head = fail ? '发现 ' + fail + ' 个故障' : (warn ? '有 ' + warn + ' 个注意项' : '全部通过');
  let meta = pass + ' 通过 · ' + warn + ' 注意 · ' + fail + ' 故障';
  if (j.at) meta += ' · ' + j.at;
  if (j.cached) meta += ' · 缓存';
  if (j.busy) meta += ' · 上一次结果';
  state.textContent = head + ' · ' + meta;
  const rows = (j.checks || []).map(c => {
    const lv = (c.level === 'pass' || c.level === 'warn' || c.level === 'fail') ? c.level : 'info';
    return '<div class="doctor-row"><span class="doctor-dot ' + lv + '"></span>' +
      '<div class="doctor-main"><div class="doctor-title">' + esc(c.title || c.id) +
      '<span class="doctor-group">' + esc(doctorGroupName(c.group)) + '</span></div>' +
      '<div class="doctor-detail">' + esc(c.detail || '') + '</div></div></div>';
  }).join('');
  box.innerHTML = rows || '<div class="hint" style="margin:2px 0">没有检查项</div>';
  box.style.display = '';
  doctorLogRender(j.history || []);
}
function doctorLogRender(list, emptyText) {
  const sec = document.getElementById('doctor-log');
  const box = document.getElementById('doctor-log-box');
  const cnt = document.getElementById('doctor-log-count');
  if (!sec || !box) return;
  sec.style.display = '';
  const items = (list || []).slice(0, 120);
  if (!items.length) {
    if (cnt) cnt.textContent = '';
    box.innerHTML = '<div class="hint" style="margin:2px 0">' + (emptyText || '还没有记录，点「立即检查」后会写入一条') + '</div>';
    return;
  }
  if (cnt) cnt.textContent = '最近 ' + items.length + ' 次';
  box.innerHTML = items.map(e => {
    const fail = +(e.fail || 0), warn = +(e.warn || 0), pass = +(e.pass || 0);
    const cls = fail ? 'fail' : (warn ? 'warn' : 'pass');
    const status = fail ? '故障' : (warn ? '注意' : '通过');
    const trig = e.trigger === 'manual' ? '手动' : '自动';
    const allIssues = (e.issues || []);
    const issues = allIssues.slice(0, 2).map(x => {
      const t = x.title || x.id || '';
      const d = String(x.detail || '').slice(0, 80);
      return esc(t + (d ? '：' + d : ''));
    }).filter(Boolean).join('；');
    const more = allIssues.length > 2 ? ' 等 ' + allIssues.length + ' 项' : '';
    const ms = +(e.ms || 0);
    const checks = (e.checks || []);
    const detail = checks.length ? '<details class="doctor-logdetails"><summary>全部 ' + checks.length + ' 项检查</summary>' +
      checks.map(c => {
        const lv = (c.level === 'pass' || c.level === 'warn' || c.level === 'fail') ? c.level : 'info';
        return '<div class="doctor-logcheck"><span class="doctor-dot ' + lv + '"></span>' +
          '<span class="doctor-title">' + esc(c.title || c.id || '') + '</span>' +
          '<span class="doctor-group">' + esc(doctorGroupName(c.group)) + '</span>' +
          '<div class="doctor-detail">' + esc(c.detail || '') + '</div></div>';
      }).join('') + '</details>' : '';
    const sysDetail = doctorSysDetail(e.system_logs || {});
    const dlId = e.id || e.at || '';
    const dl = dlId ? ('<div class="doctor-logdownload"><a href="/api/doctor/history/entry/download?id=' + encodeURIComponent(dlId) + '" download>下载本条</a></div>') : '';
    return '<div class="doctor-logrow"><span class="doctor-dot ' + cls + '"></span>' +
      '<div class="doctor-logmain"><div><span class="doctor-logtime">' + esc(e.at || '') + '</span>' +
      '<span class="doctor-logstatus ' + cls + '">' + status + '</span></div>' +
      '<div class="doctor-logsum">' + pass + ' 通过 · ' + warn + ' 注意 · ' + fail + ' 故障' +
      (ms ? ' · ' + (ms / 1000).toFixed(1) + 's' : '') + ' · ' + trig + '</div>' +
      (issues ? '<div class="doctor-logissue">' + issues + more + '</div>' : '') +
      detail + sysDetail + dl + '</div></div>';
  }).join('');
}
function doctorSysDetail(s) {
  const otg = s.otg || {}, dec = s.decode || {};
  if (!Object.keys(otg).length && !Object.keys(dec).length) return '';
  const conn = otg.connected ? '已连接' : '未连接';
  const reset = (otg.watch_reset_total == null ? '?' : otg.watch_reset_total);
  const nulln = (otg.watch_null_total == null ? '?' : otg.watch_null_total);
  const win = dec.mpp_null_window || 8000;
  let body = '<div class="doctor-logissue">OTG: ' + esc(otg.state || '?') + ' · ' + conn +
    ' · ' + esc(otg.speed || '?') + ' · LUN ' + esc(otg.lun || '无') +
    ' · reset ' + reset + ' · null ' + nulln + '</div>' +
    '<div class="doctor-logissue">解码: MPP NULL ' + (dec.mpp_null_total == null ? '?' : dec.mpp_null_total) +
    ' 次（页面采样最近' + win + '行；下载本条含本次开机全量）· 等待中断 ' + (dec.wait_break_total == null ? '?' : dec.wait_break_total) + ' 次</div>' +
    (dec.mpp_null_reason ? '<div class="doctor-logissue">原因: ' + esc(dec.mpp_null_reason) + '</div>' : '');
  const ev = [];
  (otg.events || []).slice(-6).forEach(x => ev.push('[OTG] ' + esc(x)));
  (dec.mpp_null_events || []).slice(-4).forEach(x => ev.push('[MPP] ' + esc(x)));
  (s.kernel || []).slice(-4).forEach(x => ev.push('[内核] ' + esc(x)));
  (s.gadget || []).slice(-3).forEach(x => ev.push('[Gadget] ' + esc(x)));
  if (ev.length) body += '<div class="doctor-logissue">' + ev.join('<br>') + '</div>';
  return '<details class="doctor-logdetails"><summary>系统日志 · OTG/视频解码</summary>' + body + '</details>';
}
async function doctorLogClear() {
  if (!confirm('确定清空所有体检日志？此操作不可恢复。')) return;
  try {
    const r = await fetch('/api/doctor/history/clear', {method: 'POST', cache: 'no-store', credentials: 'same-origin'});
    let j = null;
    try { j = await r.json(); } catch (e) {}
    if (!r.ok || !j || !j.ok) throw new Error((j && j.msg) || ('HTTP ' + r.status));
    doctorLogRender([], '体检日志已清空');
  } catch (e) {
    alert('清空失败: ' + (e && e.message ? e.message : '请求失败'));
  }
}
async function doctorHistoryLoad() {
  /* 进入页签只加载已有记录，不跑体检、不读日志；真正检查由「立即检查」触发。 */
  doctorLoaded = true;
  const state = document.getElementById('doctor-state');
  try {
    const r = await fetch('/api/doctor/history', {cache: 'no-store', credentials: 'same-origin'});
    const j = await r.json();
    const history = (j && j.history) || [];
    doctorLogRender(history, '还没有记录，点「立即检查」后会写入一条');
    if (state) {
      state.textContent = history.length
        ? ('已加载最近 ' + history.length + ' 次记录 · 点「立即检查」重新检查')
        : '尚未检查 · 点「立即检查」开始';
    }
  } catch (e) {
    doctorLogRender([], '记录读取失败，点「立即检查」可重新体检');
    if (state) state.textContent = '记录读取失败';
  }
}
async function doctorRun(force) {
  if (doctorBusy) return;
  const btn = document.getElementById('doctor-run');
  const state = document.getElementById('doctor-state');
  const box = document.getElementById('doctor-box');
  if (!btn || !state) return;
  doctorBusy = true;
  btn.disabled = true;
  btn.textContent = '检查中…';
  state.textContent = '正在读取服务、接口与媒体…';
  try {
    const r = await fetch('/api/doctor' + (force ? '?refresh=1' : ''), {cache: 'no-store', credentials: 'same-origin'});
    let j = null;
    try { j = await r.json(); } catch (e) {}
    if (!j) throw new Error('HTTP ' + r.status);
    doctorRender(j);
    doctorLoaded = true;
  } catch (e) {
    state.textContent = '体检失败: ' + (e && e.message ? e.message : '请求失败');
    if (box) box.style.display = 'none';
  } finally {
    doctorBusy = false;
    btn.disabled = false;
    btn.textContent = '立即检查';
  }
}

/* ---------- 网络设置 ---------- */
let netTimer = null;
let netApUp = false;
function netWMode() {
  document.getElementById('net-static').style.display =
    document.getElementById('net-wmode').value === 'static' ? '' : 'none';
}
function netErr(msg) {
  const e = document.getElementById('net-err');
  if (msg) { e.textContent = t(msg); e.style.display = ''; }
  else e.style.display = 'none';
}
function netLive(j) {
  const w = j.wired || {}, wi = j.wifi || {};
  const wtag = w.present ? ((w.bus === 'usb' ? 'USB 网卡 ' : '有线网卡 ') + (w.iface || '')) : '未检测到 USB 网卡';
  document.getElementById('net-wired-live').textContent =
    wtag + ' · ' + (w.present ? (w.link || '--') : '--') + ' · IP ' + ((w.ipv4 || []).join(', ') || '未获取') +
    (w.present ? ' · GW ' + (w.gw || '--') + ' · DNS ' + ((w.dns || []).join(', ') || '--') : '');
  document.getElementById('net-wifi-live').textContent = wi.present
    ? ((wi.ssid || '--') + ' · ' + (wi.link || '--') + ' · IP ' + ((wi.ipv4 || []).join(', ') || '--'))
    : t('未检测到无线网卡');
  netSavedRender(wi.networks || [], wi.ssid || '');
  const ap = j.ap || {}, bt = j.bt || {};
  netApUp = !!ap.up;
  const nowBtn = document.getElementById('net-wifi-now-btn');
  if (nowBtn) nowBtn.textContent = t(netApUp ? '立即切换 (会断开热点)' : '连接无线');
  document.getElementById('net-ap-live').textContent =
    t(ap.mode === 'auto' ? '自动' : (ap.mode === '1' ? '开启' : '关闭')) + ' · ' + (ap.ssid || '--') + ' · ch' + (ap.channel || '-') +
    '(' + (ap.hw_mode || '-') + ') · ' + (ap.up ? 'UP' : 'DOWN') + ' · ' + t('客户端') + ' ' + (ap.clients || 0);
  document.getElementById('net-bt-live').textContent = bt.present
    ? (t('蓝牙') + ' ' + (bt.powered ? t('开启') : t('关闭')) + ' · ' +
       (bt.discoverable ? t('可被发现') : t('不可被发现')) + ' · ' + (bt.name || '--'))
    : t('未检测到蓝牙');
  const pan = bt.pan || {};
  document.getElementById('net-bt-pan').textContent = pan.active
    ? (t('蓝牙网络已连接') + ' · ' + (pan.iface || 'bnep') + ' · ' + (pan.ipv4 || '--'))
    : t('蓝牙网络未连接');
  const roll = document.getElementById('net-roll'), row = document.getElementById('net-roll-row');
  if (j.roll_pending) {
    roll.textContent = t('网络已应用: 90 秒内确认连接, 否则自动回滚');
    roll.style.display = ''; row.style.display = '';
  } else { roll.style.display = 'none'; row.style.display = 'none'; }
}
async function netLoad() {
  try {
    const j = await (await fetch('/api/net')).json();
    const w = j.wired || {};
    document.getElementById('net-wmode').value = w.dhcp ? 'dhcp' : 'static';
    document.getElementById('net-ip').value = w.cfg_ip || '';
    document.getElementById('net-prefix').value = w.cfg_prefix || '24';
    document.getElementById('net-gw').value = w.cfg_gw || '';
    document.getElementById('net-dns').value = (w.cfg_dns || []).join(', ');
    const ap = j.ap || {}, bt = j.bt || {};
    document.getElementById('net-ap-enable').value = ap.mode || '0';
    document.getElementById('net-ap-ssid').value = ap.ssid || '';
    document.getElementById('net-ap-psk').value = ap.psk || '';
    document.getElementById('net-ap-band').value = ap.band || 'auto';
    document.getElementById('net-ap-chmode').value = ap.ch_mode || 'auto';
    document.getElementById('net-ap-ch').value = ap.ch_manual || '';
    netApChMode();
    document.getElementById('net-bt-power').value = bt.powered ? '1' : '0';
    document.getElementById('net-bt-disc').value = bt.discoverable ? '1' : '0';
    document.getElementById('net-bt-name').value = bt.name || '';
    netBtRender(bt.devices || [], bt.pan || {});
    netWMode();
    netLive(j);
    netErr('');
    usbNetLoad();
  } catch (e) {
    netErr('应用失败');
  }
}
/* USB 网络开关: 关=纯车机U盘; rndis=Windows 免驱网卡, ecm=Linux/macOS 免驱网卡(电脑直连 10.10.10.2) */
async function usbNetLoad() {
  try {
    const j = await (await fetch('/api/usbnet', {cache: 'no-store'})).json();
    const el = document.getElementById('net-usb-live');
    const sel = document.getElementById('net-usb-enable');
    if (sel && document.activeElement !== sel) sel.value = j.enabled ? (j.mode || 'rndis') : '0';
    const modeTxt = j.mode === 'ecm' ? 'Linux/macOS (ECM)' : 'Windows (RNDIS)';
    if (el) el.textContent = (j.enabled ? t('已开启') + ' · ' + modeTxt : t('已关闭')) +
      ' · ' + (j.active ? (j.active_fn || '').toUpperCase() + ' ' + t('运行中') : t('未运行')) +
      ' · usb0 ' + (j.up ? 'UP' : 'DOWN') + ' · IP ' + (j.ipv4 || '--') +
      (j.enabled && j.up ? (j.carrier ? ' · ' + t('电脑已接入') : ' · ' + t('电脑未接入')) : '');
  } catch (e) {}
}
async function netApplyUsb() {
  const v = document.getElementById('net-usb-enable').value;
  const en = v !== '0';
  if (!confirm(en ? '开启 USB 网络（' + (v === 'ecm' ? 'Linux/macOS ECM' : 'Windows RNDIS') + '）？USB 会短暂重枚举一次，电脑侧将出现新网卡。' :
    '关闭 USB 网络？只保留车机U盘，USB 会短暂重枚举一次。')) return;
  toast('⏳ 正在切换 USB 网络…');
  try {
    const body = {enable: en};
    if (en) body.mode = v;
    const j = await netPost('/api/usbnet', body);
    toast(j.ok ? ('✅ ' + (j.msg || '已切换')) : ('❌ ' + (j.msg || '切换失败')));
  } catch (e) { toast('❌ 请求失败'); }
  usbNetLoad();
}
function fsz(n) { n = +n || 0; return n >= 1073741824 ? (n / 1073741824).toFixed(1) + 'GB' : Math.round(n / 1048576) + 'MB'; }
function fmtRate(b) { b = +b || 0; return b >= 1048576 ? (b / 1048576).toFixed(1) + 'MB/s' : (b / 1024).toFixed(1) + 'KB/s'; }
function topstatSave(on) { localStorage.setItem('tsf_topstat', on ? '1' : '0'); topstatUI(); }
function topstatUI() {
  const el = document.getElementById('set-topstat');
  if (el) el.checked = localStorage.getItem('tsf_topstat') !== '0';
  const ts = document.getElementById('topstat');
  if (ts && localStorage.getItem('tsf_topstat') === '0') ts.style.display = 'none';
}
async function netTick() {
  try { netLive(await (await fetch('/api/net')).json()); } catch (e) {}
}
async function netPost(url, body) {
  const r = await fetch(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body || {}) });
  return r.json();
}
async function netApplyWired() {
  const mode = document.getElementById('net-wmode').value;
  const body = {
    mode,
    ip: document.getElementById('net-ip').value.trim(),
    prefix: document.getElementById('net-prefix').value.trim(),
    gw: document.getElementById('net-gw').value.trim(),
    dns: document.getElementById('net-dns').value.split(',').map(s => s.trim()).filter(Boolean)
  };
  try {
    const j = await netPost('/api/net/wired', body);
    if (j.ok) { netErr(''); netLoad(); } else netErr(j.msg || '应用失败');
  } catch (e) { netErr('应用失败'); }
}
async function netApplyWifi() {
  if (netApUp && !confirm(t('热点正在运行：同一张网卡不能同时做热点和上网，立即切换会断开热点和当前页面。\n\n确定立即切换吗？建议改用下方“保存，重启后自动连接”。'))) return;
  const body = { ssid: document.getElementById('net-ssid').value.trim(), psk: document.getElementById('net-psk').value };
  try {
    const j = await netPost('/api/net/wifi', body);
    if (j.ok) { netErr(''); netLoad(); } else netErr(j.msg || '应用失败');
  } catch (e) { netErr('应用失败'); }
}
async function netSaveBootWifi() {
  const ssid = document.getElementById('net-boot-ssid').value.trim();
  const psk = document.getElementById('net-boot-psk').value;
  const msg = document.getElementById('net-boot-msg');
  if (!ssid) { netErr(t('请填写 WiFi 名称')); return; }
  try {
    const j = await netPost('/api/net/wifi/save', { ssid: ssid, psk: psk });
    if (j.ok) {
      netErr('');
      if (msg) { msg.textContent = t('已保存“') + ssid + t('”，重启盒子后会自动连接'); msg.style.display = ''; }
      netLoad();
    } else netErr(j.msg || t('保存失败'));
  } catch (e) { netErr(t('保存失败')); }
}
async function netForget() {
  try {
    const j = await netPost('/api/net/wifi/forget', {});
    if (j.ok) { netErr(''); netLoad(); } else netErr(j.msg || '应用失败');
  } catch (e) { netErr('应用失败'); }
}
async function netConfirm() {
  try {
    const j = await netPost('/api/net/confirm', {});
    netErr(j.msg || '');
    netLoad();
  } catch (e) { netErr('应用失败'); }
}
function netSavedRender(list, current) {
  const box = document.getElementById('net-saved');
  if (!box) return;
  box.textContent = '';
  if (!list.length) {
    const d = document.createElement('div');
    d.className = 'hint';
    d.textContent = t('暂无已保存网络');
    box.appendChild(d);
    return;
  }
  list.forEach(it => {
    const row = document.createElement('div');
    row.style.cssText = 'display:flex;align-items:center;gap:8px;flex-wrap:wrap;border:1px solid var(--line2);border-radius:8px;padding:6px 9px';
    const name = document.createElement('span');
    name.style.cssText = 'font-size:12.5px;flex:1;min-width:120px';
    name.textContent = it.ssid + (it.ssid === current ? ' · ' + t('已连接') : '');
    row.appendChild(name);
    const lab = document.createElement('label');
    lab.style.cssText = 'display:flex;align-items:center;gap:4px;font-size:12px;cursor:pointer';
    const cb = document.createElement('input');
    cb.type = 'checkbox'; cb.checked = !!it.auto;
    cb.onchange = () => netAuto(it.ssid, cb.checked);
    lab.appendChild(cb); lab.appendChild(document.createTextNode(t('自动连接')));
    row.appendChild(lab);
    const b1 = document.createElement('button');
    b1.className = 'storage-btn'; b1.textContent = t('连接');
    b1.onclick = () => netConnectSaved(it.ssid);
    row.appendChild(b1);
    const b2 = document.createElement('button');
    b2.className = 'storage-btn'; b2.textContent = t('忘记网络');
    b2.onclick = () => netForgetSsid(it.ssid);
    row.appendChild(b2);
    box.appendChild(row);
  });
}
async function netConnectSaved(ssid) {
  try {
    const j = await netPost('/api/net/wifi', { ssid: ssid, psk: '' });
    if (j.ok) { netErr(''); netLoad(); } else netErr(j.msg || '应用失败');
  } catch (e) { netErr('应用失败'); }
}
async function netForgetSsid(ssid) {
  if (!confirm(t('忘记网络') + ' ' + ssid + ' ?')) return;
  try {
    const j = await netPost('/api/net/wifi/forget', { ssid: ssid });
    if (j.ok) { netErr(''); netLoad(); } else netErr(j.msg || '应用失败');
  } catch (e) { netErr('应用失败'); }
}
async function netAuto(ssid, on) {
  try {
    const j = await netPost('/api/net/wifi/auto', { ssid: ssid, auto: !!on });
    if (j.ok) { netErr(''); netLoad(); } else netErr(j.msg || '应用失败');
  } catch (e) { netErr('应用失败'); }
}
async function netScan() {
  const box = document.getElementById('net-aps');
  box.textContent = t('扫描中…');
  try {
    const j = await netPost('/api/net/wifi/scan', {});
    box.textContent = '';
    if (!j.ok) { netErr(j.msg || '应用失败'); return; }
    netErr('');
    (j.aps || []).forEach(a => {
      const b = document.createElement('button');
      b.className = 'storage-btn';
      b.textContent = a.ssid + ' (' + a.signal + ' dBm, ' + t(a.sec) + ')';
      b.onclick = () => {
        document.getElementById('net-ssid').value = a.ssid;
        const bs = document.getElementById('net-boot-ssid');
        if (bs && !bs.value.trim()) bs.value = a.ssid;
        document.getElementById('net-psk').focus();
      };
      box.appendChild(b);
    });
    if (!(j.aps || []).length) box.textContent = '--';
  } catch (e) {
    box.textContent = '';
    netErr('应用失败');
  }
}
function netApChMode() {
  document.getElementById('net-ap-ch').style.display =
    document.getElementById('net-ap-chmode').value === 'manual' ? '' : 'none';
}
async function netApplyAp() {
  const body = {
    enable: document.getElementById('net-ap-enable').value,
    ssid: document.getElementById('net-ap-ssid').value.trim(),
    psk: document.getElementById('net-ap-psk').value,
    band: document.getElementById('net-ap-band').value,
    channel_mode: document.getElementById('net-ap-chmode').value,
    channel: parseInt(document.getElementById('net-ap-ch').value, 10) || 0
  };
  try {
    const j = await netPost('/api/net/ap', body);
    if (j.ok) { netErr(''); netLoad(); } else netErr(j.msg || '应用失败');
  } catch (e) { netErr('应用失败'); }
}
async function netApplyBt() {
  const body = {
    power: document.getElementById('net-bt-power').value === '1',
    discoverable: document.getElementById('net-bt-disc').value === '1',
    name: document.getElementById('net-bt-name').value.trim()
  };
  try {
    const j = await netPost('/api/net/bt', body);
    if (j.ok) { netErr(''); netLoad(); } else netErr(j.msg || '应用失败');
  } catch (e) { netErr('应用失败'); }
}
function netBtRender(devs, pan) {
  const box = document.getElementById('net-bt-devs');
  box.textContent = '';
  devs.forEach(d => {
    const b = document.createElement('button');
    b.className = 'storage-btn';
    b.textContent = d.name + (d.connected ? ' ✓' : '') + (d.paired ? ' (' + t('已配对') + ')' : '');
    b.title = d.mac;
    b.onclick = () => d.paired ? netBtPan(d.mac, !(pan && pan.active && d.connected)) : netBtPair(d.mac);
    box.appendChild(b);
    if (d.paired) {
      const rm = document.createElement('button');
      rm.className = 'storage-btn';
      rm.textContent = t('移除');
      rm.title = d.mac;
      rm.onclick = () => netBtRemove(d.mac);
      box.appendChild(rm);
    }
  });
}
async function netBtPair(mac) {
  try {
    const j = await netPost('/api/net/bt/pair', { mac });
    if (!j.ok) netErr(j.msg || '配对失败'); else netErr('');
    netLoad();
  } catch (e) { netErr('配对失败'); }
}
async function netBtRemove(mac) {
  try {
    const j = await netPost('/api/net/bt/remove', { mac });
    if (!j.ok) netErr(j.msg || '移除失败'); else netErr('');
    netLoad();
  } catch (e) { netErr('移除失败'); }
}
async function netBtPan(mac, connect) {
  try {
    const j = await netPost('/api/net/bt/pan', { mac, action: connect ? 'connect' : 'disconnect' });
    if (!j.ok) netErr(j.msg || '蓝牙网络连接失败'); else netErr('');
    netLoad();
  } catch (e) { netErr('蓝牙网络连接失败'); }
}
async function netBtScan() {
  const box = document.getElementById('net-bt-devs');
  box.textContent = t('扫描中…');
  try {
    const j = await netPost('/api/net/bt/scan', {});
    if (!j.ok) { box.textContent = ''; netErr(j.msg || '应用失败'); return; }
    netErr('');
    netBtRender(j.devices || []);
    if (!(j.devices || []).length) box.textContent = '--';
  } catch (e) {
    box.textContent = '';
    netErr('应用失败');
  }
}

/* ---------- 飞书推送 ---------- */
const NT_SENS = ['nt-to', 'nt-appid', 'nt-hook', 'nt-url'];
let ntHidden = true;            // 默认隐藏, 截图安全
function ntMask(v) {
  v = (v || '').trim();
  if (!v) return '';
  if (v.length <= 8) return '•'.repeat(10);
  return v.slice(0, 4) + '•'.repeat(Math.min(20, v.length - 7)) + v.slice(-3);
}
function ntMaskUrl(v) {
  v = (v || '').trim();
  if (!v) return '';
  const m = /^([a-z]+:\/\/)/i.exec(v);
  return (m ? m[1] : '') + '•'.repeat(12);
}
function ntClearReal() {
  NT_SENS.forEach(id => { const el = document.getElementById(id); if (el) delete el.dataset.real; });
}
function ntReal(id) {
  const el = document.getElementById(id);
  if (!el) return '';
  return (el.dataset.real !== undefined ? el.dataset.real : el.value || '').trim();
}
function ntSetEye(hide) {
  ntHidden = !!hide;
  NT_SENS.forEach(id => {
    const el = document.getElementById(id);
    if (!el) return;
    if (ntHidden) {
      if (el.dataset.real === undefined) el.dataset.real = el.value || '';
      el.value = id === 'nt-url' ? ntMaskUrl(el.dataset.real) : ntMask(el.dataset.real);
      el.readOnly = true;
      el.classList.add('masked');
    } else {
      if (el.dataset.real !== undefined) { el.value = el.dataset.real; delete el.dataset.real; }
      el.readOnly = false;
      el.classList.remove('masked');
    }
  });
  const sec = document.getElementById('nt-secret');
  if (sec) sec.placeholder = ntHidden ? 'App Secret ••••••••••'
    : (sec.dataset.has === '1' ? 'App Secret 已保存, 留空表示不修改' : 'App Secret');
  const btn = document.getElementById('nt-eye'), tip = document.getElementById('nt-eyetip');
  if (btn) btn.innerHTML = '<svg class="ic"><use href="#' + (ntHidden ? 'i-eye' : 'i-eye-off') + '"/></svg>'
    + (ntHidden ? '显示' : '隐藏');
  if (tip) tip.textContent = ntHidden ? '敏感信息已隐藏（截图安全）' : '敏感信息已明文显示，注意别外发';
}
function ntToggleEye() { ntSetEye(!ntHidden); }

async function ntLoad() {
  try {
    const j = await (await fetch('/api/notify', { cache: 'no-store' })).json();
    document.getElementById('nt-en').checked = !!j.enabled;
    document.getElementById('nt-saved').checked = !!j.saved;
    document.getElementById('nt-login').checked = j.login_notify !== false;
    document.getElementById('nt-mode').value = j.mode || 'dm';
    document.getElementById('nt-media').value = j.media || 'thumb';
    document.getElementById('nt-quality').value = j.quality || '480p';
    document.getElementById('nt-vdur').value = j.vdur || 30;
    ntMediaUI();
    ntClearReal();
    document.getElementById('nt-to').value = j.receive_id || '';
    document.getElementById('nt-hook').value = j.webhook || '';
    document.getElementById('nt-appid').value = j.app_id || '';
    document.getElementById('nt-secret').value = '';
    document.getElementById('nt-secret').dataset.has = j.has_secret ? '1' : '0';
    document.getElementById('nt-url').value = j.public_url || '';
    document.getElementById('nt-delay').value = j.delay || 20;
    for (const [k, id] of WATCH_IDS) {
      const el = document.getElementById(id);
      if (el) el.checked = !!j[k];
    }
    ntSetEye(ntHidden);
    const m = document.getElementById('nt-msg');
    if (j.last && j.last.msg) {
      m.textContent = t('最近一次') + ': ' + (j.last.ok ? '✅ ' : '❌ ') + j.last.msg + ' (' + new Date(j.last.at * 1000).toLocaleString() + ')';
      m.style.color = j.last.ok ? '#4cc38a' : 'var(--accent)';
    } else if (!j.enabled) { m.textContent = t('未启用'); m.style.color = ''; }
    else if (j.dm_ready) { m.textContent = t('已启用私聊推送, 等下一个哨兵事件'); m.style.color = ''; }
    else { m.textContent = t('已启用, 但接收人/应用凭据未配全'); m.style.color = 'var(--accent)'; }
  } catch (e) { document.getElementById('nt-msg').textContent = t('读取设置失败') + ': ' + e; }
}
const WATCH_IDS = [['watch_svc', 'watch-svc'], ['watch_mem', 'watch-mem'], ['watch_mpp', 'watch-mpp'],
                   ['watch_lun', 'watch-lun'], ['watch_oom', 'watch-oom']];
async function watchSave(key, val) {
  try {
    const j = await (await fetch('/api/notify/save', { method: 'POST',
      headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ [key]: !!val }) })).json();
    toast(j.ok ? '✅ ' + t('已保存') : '❌ ' + (j.msg || t('保存失败')));
  } catch (e) { toast('❌ ' + t('保存失败')); }
}
async function ntSave() {
  const body = {
    enabled: document.getElementById('nt-en').checked,
    saved: document.getElementById('nt-saved').checked,
    login_notify: document.getElementById('nt-login').checked,
    mode: document.getElementById('nt-mode').value,
    media: document.getElementById('nt-media').value,
    quality: document.getElementById('nt-quality').value,
    vdur: +document.getElementById('nt-vdur').value || 30,
    receive_id: ntReal('nt-to'),
    webhook: ntReal('nt-hook'),
    app_id: ntReal('nt-appid'),
    app_secret: document.getElementById('nt-secret').value.trim(),
    public_url: ntReal('nt-url'),
    delay: +document.getElementById('nt-delay').value || 20,
  };
  if (body.enabled) {
    const secSaved = document.getElementById('nt-secret').dataset.has === '1';
    const hasApp = body.app_id && (body.app_secret || secSaved);
    if (body.mode === 'dm' && (!hasApp || !body.receive_id)) { toast('私聊需要 App ID / Secret + 接收人'); return; }
    if (body.mode === 'group' && !body.webhook) { toast('请先填群机器人 webhook'); return; }
  }
  const m = document.getElementById('nt-msg');
  m.textContent = t('保存中…');
  try {
    const j = await (await fetch('/api/notify/save', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })).json();
    m.textContent = (j.ok ? '✅ ' + t('已保存') : '❌ ' + j.msg) + (j.warn ? ' · ' + j.warn : '');
    m.style.color = j.ok ? '#4cc38a' : 'var(--accent)';
    if (j.ok) ntLoad();
  } catch (e) { m.textContent = t('保存失败') + ': ' + e; m.style.color = 'var(--accent)'; }
}
async function ntTest() {
  const m = document.getElementById('nt-msg');
  m.textContent = t('正在发送测试卡片…'); m.style.color = '';
  try {
    const j = await (await fetch('/api/notify/test', { method: 'POST' })).json();
    m.textContent = (j.ok ? '✅ ' : '❌ ') + j.msg;
    m.style.color = j.ok ? '#4cc38a' : 'var(--accent)';
  } catch (e) { m.textContent = t('发送失败') + ': ' + e; m.style.color = 'var(--accent)'; }
}

/* ---------- APP 设置: WebToApp / PWA 轮询通道 ---------- */
let appReal = '', appHidden = true, appBase = '', appWsBase = '';
function appSetToken(v) {
  appReal = String(v || '');
  const el = document.getElementById('app-token');
  if (el) el.value = appReal ? (appHidden ? '••••••••••••' : appReal) : '';
  const url = document.getElementById('app-url');
  if (url) url.value = appReal
    ? appBase + (appHidden ? '?token=••••••••' : '?token=' + encodeURIComponent(appReal))
    : appBase;
  const ws = document.getElementById('app-ws');
  if (ws) ws.value = appReal
    ? appWsBase + (appHidden ? '?token=••••••••' : '?token=' + encodeURIComponent(appReal))
    : appWsBase;
}
function appToggleEye() {
  appHidden = !appHidden;
  appSetToken(appReal);
}
function appUrlFull() {
  return appBase + (appReal ? '?token=' + encodeURIComponent(appReal) : '');
}
function appWsFull() {
  return appWsBase + (appReal ? '?token=' + encodeURIComponent(appReal) : '');
}
function appCopyToken() {
  if (!appReal) { toast('请先保存并启用 APP 通知'); return; }
  copyText(appReal, 'APP 令牌已复制');
}
function appCopyUrl() {
  if (!appReal) { toast('请先保存并启用 APP 通知'); return; }
  copyText(appUrlFull(), '轮询地址已复制');
}
function appCopyWs() {
  if (!appReal) { toast('请先保存并启用 APP 通知'); return; }
  copyText(appWsFull(), 'WebSocket 地址已复制');
}
async function appLoad() {
  appBase = location.origin + '/api/app/poll';
  appWsBase = location.origin.replace(/^http/, 'ws') + '/api/app/ws';
  const m = document.getElementById('app-msg');
  try {
    const j = await (await fetch('/api/notify', { cache: 'no-store' })).json();
    document.getElementById('app-en').checked = !!j.app_enabled;
    const openEl = document.getElementById('app-open');
    if (openEl) openEl.checked = !!j.app_ws_open;
    appSetToken(j.app_token || '');
    const st = document.getElementById('app-stat');
    if (st) {
      const pending = Number(j.app_pending || 0);
      const last = j.app_last || {};
      st.textContent = '待取 ' + pending + ' 条'
        + ' · WebSocket ' + (Number(j.app_ws_active || 0) > 0 ? '已连接' : '未连接')
        + (last.title ? ' · 最近: ' + last.title : '');
    }
    if (m) {
      m.textContent = j.app_enabled
        ? '已启用；优先用 WebSocket 实时推送，轮询地址作为备用。'
        : '未启用；勾选后保存会生成随机令牌。';
      m.style.color = j.app_enabled ? '#4cc38a' : '';
    }
  } catch (e) {
    if (m) { m.textContent = '读取 APP 设置失败: ' + e; m.style.color = 'var(--accent)'; }
  }
}
async function appSave() {
  const on = document.getElementById('app-en').checked;
  const open = document.getElementById('app-open').checked;
  const m = document.getElementById('app-msg');
  if (m) { m.textContent = '保存中…'; m.style.color = ''; }
  try {
    const j = await (await fetch('/api/notify/save', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ app_enabled: on, app_ws_open: open })
    })).json();
    if (m) {
      m.textContent = (j.ok ? '✅ 已保存' : '❌ ' + (j.msg || '保存失败'));
      m.style.color = j.ok ? '#4cc38a' : 'var(--accent)';
    }
    if (j.ok) appLoad();
  } catch (e) {
    if (m) { m.textContent = '保存失败: ' + e; m.style.color = 'var(--accent)'; }
  }
}
async function appRotate() {
  if (!confirm('重新生成令牌后，旧 APP 轮询地址会立即失效。继续？')) return;
  const m = document.getElementById('app-msg');
  try {
    const j = await (await fetch('/api/app/token/rotate', { method: 'POST' })).json();
    if (!j.ok) throw j.msg || '生成失败';
    if (m) { m.textContent = '✅ 已生成新令牌'; m.style.color = '#4cc38a'; }
    await appLoad();
  } catch (e) {
    if (m) { m.textContent = '生成失败: ' + e; m.style.color = 'var(--accent)'; }
  }
}
async function appTest() {
  const m = document.getElementById('app-msg');
  if (m) { m.textContent = '正在写入测试通知…'; m.style.color = ''; }
  try {
    const j = await (await fetch('/api/app/test', { method: 'POST' })).json();
    if (m) {
      m.textContent = (j.ok ? '✅ ' : '❌ ') + (j.msg || '');
      m.style.color = j.ok ? '#4cc38a' : 'var(--accent)';
    }
    if (j.ok) appLoad();
  } catch (e) {
    if (m) { m.textContent = '发送失败: ' + e; m.style.color = 'var(--accent)'; }
  }
}

function ntMediaUI() {
  const v = document.getElementById('nt-media').value === 'video';
  document.getElementById('nt-vwrap').style.display = v ? '' : 'none';
}

/* ---------- 账号: 改登录密码 ---------- */
async function pwLoad() {
  try {
    const j = await (await fetch('/api/auth/info', { cache: 'no-store' })).json();
    document.getElementById('pw-user').textContent = j.user || 'admin';
    const m = document.getElementById('pw-msg');
    if (!j.on) { m.textContent = t('当前未开启登录保护, 设置密码后即开启'); m.style.color = 'var(--muted2)'; }
  } catch (e) {}
}
async function pwSave() {
  const m = document.getElementById('pw-msg');
  const o = document.getElementById('pw-old').value;
  const n = document.getElementById('pw-new').value;
  const n2 = document.getElementById('pw-new2').value;
  if (n.length < 6) { m.textContent = t('新密码至少 6 位'); m.style.color = 'var(--accent)'; return; }
  if (n !== n2) { m.textContent = t('两次输入的新密码不一致'); m.style.color = 'var(--accent)'; return; }
  m.textContent = t('提交中…'); m.style.color = '';
  try {
    const j = await (await fetch('/api/auth/pass', { method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ old: o, 'new': n }) })).json();
    if (!j.ok) { m.textContent = '❌ ' + t(j.msg); m.style.color = 'var(--accent)'; return; }
    // 旧 cookie 已随 secret 更换失效, 用新密码立即重新登录, 保持本机不掉线
    try {
      await fetch('/login', { method: 'POST', headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
        body: 'u=' + encodeURIComponent(j.user || 'admin') + '&p=' + encodeURIComponent(n) });
    } catch (e) {}
    document.getElementById('pw-old').value = '';
    document.getElementById('pw-new').value = '';
    document.getElementById('pw-new2').value = '';
    m.textContent = '✅ ' + j.msg;
    m.style.color = '#4cc38a';
  } catch (e) { m.textContent = t('修改失败') + ': ' + e; m.style.color = 'var(--accent)'; }
}
/* 改用户名: 后端验证密码后重写 auth.conf, 并直接下发新 cookie, 本机不掉线 */
async function saveUserName() {
  const m = document.getElementById('usr-msg');
  const u = (document.getElementById('usr-new').value || '').trim();
  const p = document.getElementById('usr-pass').value || '';
  if (!/^[A-Za-z0-9_.\-]{2,24}$/.test(u)) { m.textContent = t('用户名 2-24 位, 仅字母/数字/下划线/点/横线'); m.style.color = 'var(--accent)'; return; }
  if (!p) { m.textContent = t('请输入当前密码'); m.style.color = 'var(--accent)'; return; }
  m.textContent = t('提交中…'); m.style.color = '';
  try {
    const j = await (await fetch('/api/auth/user', { method: 'POST', headers: { 'Content-Type': 'application/json' },
      cache: 'no-store', body: JSON.stringify({ user: u, pass: p }) })).json();
    if (!j.ok) { m.textContent = '❌ ' + t(j.msg); m.style.color = 'var(--accent)'; return; }
    document.getElementById('usr-new').value = '';
    document.getElementById('usr-pass').value = '';
    m.textContent = '✅ ' + j.msg;
    m.style.color = '#4cc38a';
    setTimeout(() => location.reload(), 900);
  } catch (e) { m.textContent = t('修改失败') + ': ' + e; m.style.color = 'var(--accent)'; }
}

/* ---------- 系统更新 (OTA) ---------- */
let otaInfo = null;
function esc(s) { return String(s == null ? '' : s).replace(/[<>&]/g, c => ({'<':'&lt;','>':'&gt;','&':'&amp;'}[c])); }
async function otaCheck(force) {
  const tag = document.getElementById('upd-tag'), msg = document.getElementById('upd-msg');
  tag.className = 'updtag'; tag.textContent = t('检查中…');
  msg.textContent = t('正在连接 GitHub…');
  try {
    const ctl = new AbortController();
    const to = setTimeout(() => ctl.abort(), 40000);
    let j;
    try { j = await (await fetch('/api/ota/check' + (force ? '?force=1' : ''), { cache: 'no-store', signal: ctl.signal })).json(); }
    finally { clearTimeout(to); }
    otaInfo = j;
    document.getElementById('upd-cur').textContent = 'v' + j.current;
    document.getElementById('upd-new').textContent = j.latest ? 'v' + j.latest : '—';
    tag.className = 'updtag' + (j.has_update ? ' new' : '');
    tag.textContent = j.error ? t('检查失败') : (j.has_update ? t('有新版本') : (j.latest_note ? t('源版本落后') : (j.channel_mismatch ? t('当前为测试版') : t('已是最新'))));
    const n = document.getElementById('upd-notes');
    /* 发布源版本低于本机时, 它带的更新说明属于更老的版本, 不要当成"待更新内容"展示 */
    if (j.latest_note) { n.style.display = 'none'; n.innerHTML = ''; }
    else if (j.notes && j.notes.length) {
      n.innerHTML = j.notes.map(x => '· ' + esc(x)).join('<br>');
      n.style.display = 'block';
    } else { n.style.display = 'none'; n.innerHTML = ''; }
    document.getElementById('upd-go').disabled = !j.has_update;
    document.getElementById('upd-rb').style.display = j.rollback_ready ? '' : 'none';
    renderAutoUpdate(j);
    msg.textContent = j.error
      ? t('连不上 GitHub') + ': ' + j.error + ' ' + t('(可稍后重试)')
      : j.latest_note
      ? t(j.latest_note)
      : (j.channel_mismatch
          ? t('当前安装的是测试版；稳定版最新') + ' v' + j.latest
          : (t('来源') + ': ' + (j.source || '-') + (j.date ? ' · ' + j.date : '') + (j.has_update ? '' : ' · ' + t('已是最新'))));
    document.getElementById('gear').classList.toggle('hasupd', !!j.has_update);
  } catch (e) {
    tag.className = 'updtag'; tag.textContent = t('检查失败');
    msg.textContent = t('检查失败') + ': ' + e;
  }
}
/* 自动更新开关: 勾选即写入 settings.json (默认开启) */
function renderAutoUpdate(j) {
  const cb = document.getElementById('upd-auto'), el = document.getElementById('upd-autohint');
  if (!cb || !el) return;
  cb.checked = !!j.auto;
  let s = j.auto
    ? '已开启: 每 5 分钟检查一次, 发现新版本且没人看视频时自动升级'
    : '已关闭: 只用下方按钮手动升级';
  if (j.auto) {
    const when = j.auto_checked ? new Date(j.auto_checked * 1000).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' }) : '';
    if (when || j.auto_msg) s += '<br>上次 ' + (when ? when + ' · ' : '') + (j.auto_msg || '');
  }
  el.innerHTML = s;
}
/* 打开"更新"页时同步一次自动更新开关的真实状态 (不依赖检查结果) */
async function autoLoad() {
  try {
    const s = await (await fetch('/api/settings', { cache: 'no-store' })).json();
    const cb = document.getElementById('upd-auto'), el = document.getElementById('upd-autohint');
    if (!cb || !el) return;
    cb.checked = !!s.auto_update;
    const chSel = document.getElementById('upd-channel');
    if (chSel && s.update_channel) chSel.value = s.update_channel;
    let txt = s.auto_update
      ? '已开启: 每 5 分钟检查一次, 发现新版本且没人看视频时自动升级'
      : '已关闭: 只用下方按钮手动升级';
    const when = s.auto_checked ? new Date(s.auto_checked * 1000).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' }) : '';
    if (s.auto_update && (when || s.auto_msg)) txt += '<br>上次 ' + (when ? when + ' · ' : '') + (s.auto_msg || '');
    el.innerHTML = txt;
  } catch (e) {}
}
async function setAutoUpdate(on) {
  const cb = document.getElementById('upd-auto'), el = document.getElementById('upd-autohint');
  try {
    const j = await (await fetch('/api/ota/auto', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ on: !!on })
    })).json();
    if (!j.ok) throw new Error(j.msg || '保存失败');
    el.innerHTML = on
      ? '已开启: 每 5 分钟检查一次, 发现新版本且没人看视频时自动升级'
      : '已关闭: 只用下方按钮手动升级';
    if (on) setTimeout(() => otaCheck(false), 800);
  } catch (e) {
    cb.checked = !on;
    toast('❌ 自动更新设置失败: ' + (e.message || e));
  }
}
async function setUpdateChannel(ch) {
  const sel = document.getElementById('upd-channel'), hint = document.getElementById('upd-chanhint');
  const prev = sel ? sel.value : '';
  try {
    const j = await (await fetch('/api/ota/channel', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ channel: ch })
    })).json();
    if (!j.ok) throw new Error(j.msg || '保存失败');
    if (hint) hint.textContent = ch === 'beta'
      ? '已切换到测试版: 更新更早、可能有 bug；出问题可点下方「回滚到上一版本」。'
      : '已切换到稳定版: 只接收正式发布。';
    toast(ch === 'beta' ? '✅ 已切换到测试版' : '✅ 已切换到稳定版');
    setTimeout(() => otaCheck(true), 400);
  } catch (e) {
    if (sel) sel.value = prev;
    toast('❌ 切换更新渠道失败: ' + (e.message || e));
  }
}
/* 服务重启期间轮询, 起来后自动刷新页面 */
async function otaWaitBack() {
  for (let i = 0; i < 40; i++) {
    await new Promise(r => setTimeout(r, 1500));
    try {
      const r = await fetch('/api/live', { cache: 'no-store' });
      if (r.ok) { location.reload(); return; }
    } catch (e) {}
  }
  location.reload();
}
async function otaApply() {
  if (!otaInfo || !otaInfo.has_update) return;
  if (!confirm('升级到 v' + otaInfo.latest + ' ?\n程序文件会被覆盖, 服务自动重启约 5 秒, 期间页面会短暂打不开。')) return;
  const btn = document.getElementById('upd-go'), msg = document.getElementById('upd-msg');
  btn.disabled = true;
  msg.textContent = t('正在下载并校验新版本…');
  const prog = document.getElementById('upd-prog'), bar = document.getElementById('upd-prog-bar'), ptxt = document.getElementById('upd-prog-txt');
  prog.style.display = ''; bar.style.width = '0%'; ptxt.textContent = '准备下载…';
  let pDone = 0, pT = Date.now();
  const ptimer = setInterval(async () => {
    try {
      const p = await (await fetch('/api/ota/progress', { cache: 'no-store' })).json();
      if (p.total > 0) {
        const pc = Math.max(0, Math.min(100, Math.round(p.done * 100 / p.total)));
        bar.style.width = pc + '%';
        const now = Date.now(), dt = (now - pT) / 1000;
        let sp = '';
        if (dt > 0.4 && p.done >= pDone) { sp = ' · ' + Math.round((p.done - pDone) / 1024 / dt) + ' KB/s'; pDone = p.done; pT = now; }
        ptxt.textContent = '下载中 ' + pc + '%（' + (p.done / 1048576).toFixed(1) + ' / ' + (p.total / 1048576).toFixed(1) + ' MB）' + sp;
      } else if (p.stage === 'verifying') { ptxt.textContent = '校验 sha256…'; }
      else if (p.stage === 'installing') { bar.style.width = '100%'; ptxt.textContent = '替换程序…'; }
      else if (p.stage === 'restarting') { bar.style.width = '100%'; ptxt.textContent = '重启服务…'; }
    } catch (e) {}
  }, 600);
  try {
    const j = await (await fetch('/api/ota/apply', { method: 'POST' })).json();
    clearInterval(ptimer);
    msg.textContent = j.msg;
    if (!j.ok) { btn.disabled = false; prog.style.display = 'none'; return; }
    bar.style.width = '100%'; ptxt.textContent = '重启服务…';
    otaWaitBack();
  } catch (e) {
    clearInterval(ptimer);
    msg.textContent = t('升级失败') + ': ' + e;
    btn.disabled = false;
  }
}
async function otaRollback() {
  if (!confirm('回滚到升级前的版本?\n适合新版本出现问题时使用, 服务会自动重启。')) return;
  const msg = document.getElementById('upd-msg');
  msg.textContent = '正在回滚…';
  try {
    const j = await (await fetch('/api/ota/rollback', { method: 'POST' })).json();
    msg.textContent = j.msg;
    if (j.ok) otaWaitBack();
  } catch (e) { msg.textContent = '回滚失败: ' + e; }
}
/* 打开首页后静默检查一次 (结果缓存 10 分钟), 有新版本时齿轮上亮红点 */
setTimeout(() => {
  fetch('/api/ota/check', { cache: 'no-store' }).then(r => r.json()).then(j => {
    if (j && j.has_update) {
      const g = document.getElementById('gear');
      g.classList.add('hasupd');
      g.title = '有新版本 v' + j.latest + ' · 点开设置可升级';
    }
  }).catch(() => {});
}, 5000);
document.getElementById('gear').onclick = () => {
  document.getElementById('mask').classList.add('open');
  document.getElementById('panel').classList.add('open');
  stab('auth');
  refreshSkins(); refreshAudio(); refreshFiles();
};
function closePanel() {
  document.getElementById('mask').classList.remove('open');
  document.getElementById('panel').classList.remove('open');
}

async function uploadFile(input, url, fields) {
  const f = input.files[0]; if (!f) return;
  const fd = new FormData(); fd.append('file', f);
  for (const k in (fields || {})) fd.append(k, fields[k]);
  const r = await fetch(url, { method: 'POST', body: fd });
  const j = await r.json();
  toast(j.ok ? '✅ ' + j.msg : '❌ ' + j.msg);
  input.value = '';
  return j;
}

/* 皮肤 */
async function refreshSkins() {
  const j = await (await fetch('/api/skins')).json();
  const list = document.getElementById('skin-list'); list.innerHTML = '';
  if (!j.skins.length) { list.innerHTML = '<div class="hint">暂无皮肤, 使用默认外观</div>'; return; }
  for (const s of j.skins) {
    const d = document.createElement('div'); d.className = 'item';
    d.innerHTML = `<span class="n">${s}</span>` + (s === j.active ? '<span class="tag">使用中</span>' : '') +
      (s === j.active ? '' : `<button class="primary" onclick="applySkin('${s}')">应用</button>`) +
      `<button class="danger" onclick="delSkin('${s}')">删除</button>`;
    list.appendChild(d);
  }
}
async function applySkin(s) {
  await fetch('/api/skin/activate', { method: 'POST', headers: {'Content-Type':'application/json'}, body: JSON.stringify({ name: s }) });
  toast('皮肤已应用: ' + s); injectSkin(); refreshSkins();
}
async function delSkin(s) {
  if (!confirm('删除皮肤 ' + s + ' ?')) return;
  await fetch('/api/skin/' + encodeURIComponent(s), { method: 'DELETE' });
  toast('已删除'); injectSkin(); refreshSkins();
}
async function injectSkin() {
  let el = document.getElementById('userskin');
  if (!el) { el = document.createElement('style'); el.id = 'userskin'; document.head.appendChild(el); }
  const r = await fetch('/api/skin');
  el.textContent = r.ok ? await r.text() : '';
}
document.getElementById('skin-file').onchange = async function () {
  const j = await uploadFile(this, '/api/upload/skin');
  if (j && j.ok) { refreshSkins(); if (j.activated) { injectSkin(); } }
};

/* 品牌: 标题栏的图标与名称 (服务端存 settings.json, 所有访客共用一套) */
const BRAND = { custom: '', logo: '', ver: 0 };
const BRAND_DEFAULT_NAME = 'TSL哨兵云';
function brandName() { return BRAND.custom || BRAND_DEFAULT_NAME; }
function brandLogoURL() { return '/api/brand/logo?v=' + (BRAND.ver || 'd'); }
function applyBrand() {
  const nm = brandName();
  const n = document.getElementById('bname');
  if (n) n.textContent = nm;
  const p = document.getElementById('brand-prevname');
  if (p) p.textContent = nm;
  document.title = nm;
  const u = brandLogoURL();
  ['blogo', 'brand-prev'].forEach(id => {
    const el = document.getElementById(id);
    if (el && el.getAttribute('src') !== u) el.src = u;
  });
}
async function refreshBrand() {
  try {
    const j = await (await fetch('/api/settings', { cache: 'no-store' })).json();
    BRAND.custom = (j.brand_name || '').trim();
    BRAND.logo = j.brand_logo || '';
    BRAND.ver = j.brand_logo_v || 0;
  } catch (e) { /* 拿不到就用默认 */ }
  applyBrand();
  const inp = document.getElementById('brand-name');
  if (inp) inp.value = BRAND.custom;
}
async function saveBrandName() {
  const inp = document.getElementById('brand-name');
  const v = ((inp && inp.value) || '').trim();
  const j = await (await fetch('/api/brand/name', { method: 'POST',
    headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ name: v }) })).json();
  if (!j.ok) { toast('❌ ' + (j.msg || '保存失败')); return; }
  BRAND.custom = v;
  applyBrand();
  toast(v ? '✅ 名称已改为 ' + v : '✅ 已恢复默认名称');
}
/* 图标裁切: 选图后先弹方形/圆形取景框, 拖 + 缩放选好再上传, 长图不会被压扁 */
const CROP = { img: null, stage: 300, scale: 1, min: 1, ox: 0, oy: 0, drag: null, busy: false };
function cropStagePx() {
  return Math.max(180, Math.min(320, Math.round(Math.min(window.innerWidth - 120, window.innerHeight - 300))));
}
function cropStart(img) {
  CROP.busy = false;
  CROP.img = img; CROP.ox = 0; CROP.oy = 0;
  CROP.stage = cropStagePx();
  CROP.min = Math.max(CROP.stage / img.width, CROP.stage / img.height);
  CROP.scale = CROP.min;
  const st = document.getElementById('crop-stage');
  st.style.width = CROP.stage + 'px'; st.style.height = CROP.stage + 'px';
  const cv = document.getElementById('crop-canvas');
  const dpr = window.devicePixelRatio || 1;
  cv.width = CROP.stage * dpr; cv.height = CROP.stage * dpr;
  cv.style.width = CROP.stage + 'px'; cv.style.height = CROP.stage + 'px';
  cv.getContext('2d').setTransform(dpr, 0, 0, dpr, 0, 0);
  document.getElementById('crop-zoom').value = '1';
  document.getElementById('crop').classList.add('open');
  cropDraw();
}
function cropOpen(file) {
  if (!file) return;
  CROP.busy = true;
  const fr = new FileReader();
  fr.onload = () => {
    const img = new Image();
    img.onload = () => cropStart(img);
    /* 浏览器自己解不了 (iPhone 的 HEIC 在部分手机上就是这样) → 先让设备转成 PNG 再裁 */
    img.onerror = () => cropViaServer(file);
    img.src = fr.result;
  };
  fr.readAsDataURL(file);
}
async function cropViaServer(file) {
  toast('正在用设备转换这张图…');
  const fd = new FormData(); fd.append('file', file, file.name || 'logo.heic');
  let j = {};
  try {
    const r = await fetch('/api/brand/preview', { method: 'POST', body: fd });
    j = await r.json();
  } catch (e) { j = { ok: false, msg: '网络异常' }; }
  if (!j.ok || !j.data) { CROP.busy = false; toast('❌ ' + (j.msg || '这张图打不开, 换一张试试')); return; }
  const img = new Image();
  img.onload = () => cropStart(img);
  img.onerror = () => { CROP.busy = false; toast('❌ 转换后的图还是打不开, 换一张试试'); };
  img.src = j.data;
}
function cropClamp(v, d) {
  const lim = Math.max(0, (d - CROP.stage) / 2);
  return Math.min(lim, Math.max(-lim, v));
}
function cropDraw() {
  const img = CROP.img; if (!img) return;
  const cv = document.getElementById('crop-canvas');
  const ctx = cv.getContext('2d');
  const st = CROP.stage;
  const dw = img.width * CROP.scale, dh = img.height * CROP.scale;
  CROP.ox = cropClamp(CROP.ox, dw); CROP.oy = cropClamp(CROP.oy, dh);
  ctx.clearRect(0, 0, st, st);
  ctx.fillStyle = '#1d1d1d'; ctx.fillRect(0, 0, st, st);
  ctx.imageSmoothingQuality = 'high';
  ctx.drawImage(img, st / 2 - dw / 2 + CROP.ox, st / 2 - dh / 2 + CROP.oy, dw, dh);
}
function cropSetZoom(v) {
  const img = CROP.img; if (!img) return;
  CROP.scale = CROP.min * parseFloat(v || '1');
  cropDraw();
}
function cropCancel() {
  document.getElementById('crop').classList.remove('open');
  CROP.img = null;
}
function cropOk() {
  const img = CROP.img; if (!img) return;
  const st = CROP.stage, sc = CROP.scale;
  const dw = img.width * sc, dh = img.height * sc;
  const tx = st / 2 - dw / 2 + CROP.ox, ty = st / 2 - dh / 2 + CROP.oy;
  const side = st / sc;
  const sx = Math.max(0, (0 - tx) / sc), sy = Math.max(0, (0 - ty) / sc);
  const sw = Math.min(side, img.width - sx), sh = Math.min(side, img.height - sy);
  const out = document.createElement('canvas'); out.width = out.height = 256;
  const o = out.getContext('2d');
  o.imageSmoothingQuality = 'high';
  o.drawImage(img, sx, sy, sw, sh, 0, 0, 256, 256);
  out.toBlob(async blob => {
    if (!blob) { toast('❌ 裁切失败, 换张图试试'); return; }
    cropCancel();
    const fd = new FormData(); fd.append('file', blob, 'logo.png');
    const r = await fetch('/api/upload/brand-logo', { method: 'POST', body: fd });
    const j = await r.json().catch(() => ({}));
    toast(j.ok ? '✅ ' + j.msg : '❌ ' + (j.msg || '上传失败'));
    if (j.ok) await refreshBrand();
  }, 'image/png');
}
(function cropBind() {
  const cv = document.getElementById('crop-canvas');
  const pos = e => ({ x: e.clientX, y: e.clientY });
  cv.addEventListener('pointerdown', e => {
    if (!CROP.img) return;
    cv.setPointerCapture(e.pointerId);
    CROP.drag = Object.assign(pos(e), { ox: CROP.ox, oy: CROP.oy });
  });
  cv.addEventListener('pointermove', e => {
    if (!CROP.drag) return;
    const p = pos(e), d = CROP.drag;
    CROP.ox = d.ox + (p.x - d.x); CROP.oy = d.oy + (p.y - d.y);
    cropDraw();
  });
  const end = () => { CROP.drag = null; };
  cv.addEventListener('pointerup', end);
  cv.addEventListener('pointercancel', end);
  cv.addEventListener('wheel', e => {
    if (!CROP.img) return;
    e.preventDefault();
    const z = document.getElementById('crop-zoom');
    const v = Math.min(3, Math.max(1, parseFloat(z.value) + (e.deltaY < 0 ? 0.06 : -0.06)));
    z.value = String(v); cropSetZoom(v);
  }, { passive: false });
})();
document.getElementById('brand-file').onchange = function () {
  const f = this.files && this.files[0];
  this.value = '';
  cropOpen(f);
};
async function resetBrand() {
  if (!confirm('恢复默认图标与名称?')) return;
  const j = await (await fetch('/api/brand/reset', { method: 'POST' })).json();
  if (!j.ok) { toast('❌ ' + (j.msg || '操作失败')); return; }
  BRAND.custom = ''; BRAND.logo = ''; BRAND.ver = Date.now();
  const inp = document.getElementById('brand-name');
  if (inp) inp.value = '';
  applyBrand();
  toast('✅ 已恢复默认');
}

/* 锁车语音 */
async function refreshAudio() {
  const j = await (await fetch('/api/audio')).json();
  const mk = (arr, elid, isDone) => {
    const list = document.getElementById(elid); list.innerHTML = '';
    if (!arr.length) { list.innerHTML = '<div class="hint" style="margin:0">无</div>'; return; }
    for (const f of arr) {
      const d = document.createElement('div'); d.className = 'item';
      const lockTag = f === 'LockChime.wav' ? '<span class="tag">锁车音</span>' : '';
      d.innerHTML = `<span class="n">${f}</span>${lockTag}` +
        (isDone ? '' : `<button class="primary" onclick="setLock('${f}')">设为锁车音</button>`) +
        `<button class="danger" onclick="delAudio('${f}',${isDone})">删除</button>`;
      list.appendChild(d);
    }
  };
  mk(j.queue, 'audio-list', false);
  mk(j.done, 'audio-done', true);
}
async function setLock(f) {
  const r = await fetch('/api/audio/setlockchime', { method: 'POST', headers: {'Content-Type':'application/json'}, body: JSON.stringify({ name: f }) });
  const j = await r.json();
  toast(j.ok ? '✅ 已设为锁车音 (LockChime.wav)' : '❌ ' + j.msg);
  refreshAudio();
}
async function delAudio(f, isDone) {
  if (!confirm('删除 ' + f + ' ?')) return;
  await fetch('/api/audio/' + encodeURIComponent(f) + '?done=' + (isDone ? 1 : 0), { method: 'DELETE' });
  refreshAudio();
}
document.getElementById('audio-file').onchange = async function () {
  if (!this.files || !this.files.length) return;
  if (!carUsbManage) {
    toast('⏳ 正在连接车机U盘…');
    const a = await (await fetch('/api/usb/attach', {method: 'POST'})).json().catch(() => ({}));
    if (!a.ok) { toast('❌ ' + (a.msg || '连接失败')); this.value = ''; refreshCarUsb(); return; }
  }
  const j = await uploadFile(this, '/api/upload/audio');
  if (j && j.ok) { toast('✅ 已加入队列，连接期间会写入U盘根目录'); refreshAudio(); }
  this.value = '';
  refreshCarUsb();
};

/* 文件管理器 */
let curDir = '';
let area = 'usb';  // 'usb' = 车机U盘镜像, 'archive' = 缓存区
let fmSel = new Set();      // 已勾选的完整路径
let fmPending = null;       // 等待填目标目录的移动/复制任务
let usbAttached = false;    // 车机U盘是否处于网页管理(已挂载)状态
function fmUpdate() {
  const cnt = document.getElementById('fm-count');
  if (!cnt) return;
  cnt.textContent = '已选 ' + fmSel.size + ' 项';
  const all = document.getElementById('fm-all');
  const boxes = Array.from(document.querySelectorAll('#file-list .fm-chk'));
  const on = boxes.filter(b => b.checked).length;
  if (!all) return;
  all.checked = boxes.length > 0 && on === boxes.length;
  all.indeterminate = on > 0 && on < boxes.length;
}
function fmToggle(p, checked, row) {
  if (checked) fmSel.add(p); else fmSel.delete(p);
  if (row) row.classList.toggle('fm-sel', !!checked);
  fmUpdate();
}
function fmAll(checked) {
  fmSel.clear();
  document.querySelectorAll('#file-list .fm-chk').forEach(b => {
    b.checked = checked;
    const row = b.closest('.item');
    if (row) row.classList.toggle('fm-sel', !!checked);
    if (checked) fmSel.add(b.dataset.p);
  });
  fmUpdate();
}
function fmDestCancel() {
  fmPending = null;
  const box = document.getElementById('fm-dest');
  if (box) box.style.display = 'none';
}
function fmOp(op) {
  if (!fmSel.size) { toast('请先勾选文件或文件夹'); return; }
  const items = Array.from(fmSel);
  if (op === 'rename') {
    if (items.length !== 1) { toast('重命名只能选中一项'); return; }
    const cur = items[0].split('/').pop();
    const nn = prompt('新名称 (可含中文):', cur);
    if (!nn || nn === cur) return;
    fmSend({ area, op, items, name: nn });
    return;
  }
  if (op === 'delete') {
    const preview = items.slice(0, 3).map(x => x.split('/').pop()).join('、');
    if (!confirm('确定删除选中的 ' + items.length + ' 项吗？\n' + preview + (items.length > 3 ? ' …' : '') +
      '\n\n文件夹会连同里面所有内容一起删除，且不可恢复。')) return;
    fmSend({ area, op, items });
    return;
  }
  fmPending = { area, op, items };
  const box = document.getElementById('fm-dest');
  const inp = document.getElementById('fm-dest-input');
  box.style.display = 'flex';
  inp.value = curDir;
  inp.placeholder = area === 'usb' ? '目标目录, 留空=U盘根目录' : '目标目录, 如 /archive/files';
  inp.focus();
}
function fmDestGo() {
  if (!fmPending) return;
  const dest = document.getElementById('fm-dest-input').value.trim();
  if (area === 'usb' && dest.startsWith('/')) { toast('车机U盘请填相对路径 (留空=根目录)'); return; }
  if (area === 'archive' && !dest.startsWith('/archive')) { toast('缓存区请填 /archive 开头的绝对路径'); return; }
  const b = fmPending;
  fmDestCancel();
  const verb = b.op === 'move' ? '移动' : '复制';
  if (!confirm('把选中的 ' + b.items.length + ' 项' + verb + '到\n' + (dest || '(U盘根目录)') +
    ' ?\n\n同名会被跳过；复制大视频可能占满U盘空间。')) return;
  fmSend({ area: b.area, op: b.op, items: b.items, dest });
}
async function fmSend(payload) {
  toast('⏳ 正在处理…');
  let j;
  try {
    const r = await fetch('/api/fm', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) });
    j = await r.json();
  } catch (e) { toast('❌ 请求失败: ' + e); return; }
  let msg = (j.ok ? '✅ ' : '❌ ') + (j.msg || '');
  if (j.failed && j.failed.length) msg += ' | ' + j.failed.slice(0, 2).join('; ');
  toast(msg);
  fmSel.clear();
  fmDestCancel();
  refreshFiles();
}
async function purgeTeslaCam_removed() {
  if (area !== 'usb') { toast('请先切换到「车机U盘」'); return; }
  if (!usbAttached) { toast('请先点「连接车机U盘」, 连上后才能清空录像'); return; }
  if (!confirm('⚠️ 将永久删除车机U盘 TeslaCam/ 内的全部录像文件与事件文件夹。\n\n' +
    '• 保留 TeslaCam 及 RecentClips / SavedClips / SentryClips 目录结构\n' +
    '• 不影响 Boombox、Wraps 等其他根目录\n' +
    '• 需先连接 U 盘 (会临时断开车机读取)\n\n确定继续吗？')) return;
  if (!confirm('再次确认：此操作不可撤销，确认清空全部录像？')) return;
  await fmSend({ area: 'usb', op: 'purge_teslacam', items: [] });
}
/* ---------- 涂装 (Wraps) ---------- */
let wrapAttached = false;   // 与文件管理共用同一个 U 盘管理状态
let carUsbManage = false;
function carUsbHtml(manage) {
  if (manage) return '<div class="usbstrip on"><span class="ust-dot"></span><div class="ust-body">' +
    '<div class="ust-t">已连接 · 可写入车机U盘</div>' +
    '<div class="ust-s">车机导出已临时断开；写完点「恢复车机导出」，久不操作也会自动恢复</div></div>' +
    '<button class="ust-btn" onclick="usbDetach()">恢复车机导出</button></div>';
  return '<div class="usbstrip"><span class="ust-dot"></span><div class="ust-body">' +
    '<div class="ust-t">未连接 · 车机正在正常读写</div>' +
    '<div class="ust-s">上传锁车音 / 涂装时会自动连接（车机读取中断几秒），写完可手动恢复</div></div>' +
    '<button class="ust-btn" onclick="usbAttach()">连接车机U盘</button></div>';
}
async function refreshCarUsb() {
  const box = document.getElementById('car-usb');
  if (!box) return;
  try {
    const j = await (await fetch('/api/usb/guard', {cache:'no-store'})).json();
    carUsbManage = !j.attached;
    box.innerHTML = carUsbHtml(carUsbManage);
  } catch (e) { /* 保持上一帧 */ }
}
function wrapStatusHtml(attached) {
  if (!attached) return '';
  return '<div class="usbstrip on" style="margin-bottom:10px"><span class="ust-dot"></span><div class="ust-body">' +
    '<div class="ust-t">已连接 · 图片写入车机U盘 Wraps/</div>' +
    '<div class="ust-s">断开满 3 分钟自动恢复车机导出</div></div>' +
    '<button class="ust-btn" onclick="wrapDetach()">恢复车机导出</button></div>';
}
async function wrapAttach() {
  toast('⏳ 正在做即时 SEI 复检并连接 (车机读取将断开几秒)...');
  const j = await (await fetch('/api/usb/attach', { method: 'POST' })).json();
  toast(j.ok ? '✅ 已连接车机U盘' : '❌ ' + (j.msg || '连接失败'));
  await refreshWraps(); refreshCarUsb();
}
async function wrapDetach() {
  const j = await (await fetch('/api/usb/detach', { method: 'POST' })).json().catch(() => ({}));
  toast(j.ok ? '✅ ' + t('已恢复车机导出') : '❌ ' + t(j.msg || '恢复失败'));
  await refreshWraps(); refreshCarUsb();
}
async function refreshWraps() {
  const st = document.getElementById('wraps-status');   /* 状态条已统一上移，旧容器不存在 */
  const grid = document.getElementById('wraps-grid');
  let j;
  try {
    j = await (await fetch('/api/usb/browse?dir=' + encodeURIComponent('Wraps'))).json();
  } catch (e) { return; }
  wrapAttached = !!(j.manage || (!j.attached && !j.lun_backed));
  if (st) st.innerHTML = wrapStatusHtml(wrapAttached);
  grid.innerHTML = '';
  if (!j.ok) {
    if (wrapAttached) grid.innerHTML = '<div class="hint">Wraps 目录不存在, 上传图片会自动创建</div>';
    return;
  }
  const files = j.files || [];
  if (!files.length) { grid.innerHTML = '<div class="hint">Wraps 目录为空, 上传图片即可在车机上选用</div>'; return; }
  for (const f of files) {
    const box = document.createElement('div');
    box.style.cssText = 'width:110px;text-align:center';
    const img = document.createElement('img');
    img.src = '/usbdl?path=' + encodeURIComponent('Wraps/' + f.name);
    img.style.cssText = 'width:100px;height:68px;object-fit:contain;background:#0d1117;border-radius:8px;border:1px solid #2a3440;cursor:pointer';
    img.onclick = () => window.open('/usbdl?path=' + encodeURIComponent('Wraps/' + f.name));
    const cap = document.createElement('div');
    cap.textContent = f.name;
    cap.style.cssText = 'font-size:11px;color:#c9d1d9;margin:4px 0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap';
    const btn = document.createElement('button');
    btn.className = 'danger'; btn.textContent = t('删除');
    btn.style.cssText = 'font-size:11px;padding:4px 12px';
    btn.onclick = async () => {
      if (!confirm(t('删除') + ' Wraps/' + f.name + ' ?')) return;
      const r = await fetch('/api/usb?path=' + encodeURIComponent('Wraps/' + f.name), { method: 'DELETE' });
      const rj = await r.json().catch(() => ({}));
      toast(rj.ok ? '✅ ' + t('已删除') : '❌ ' + (rj.msg || t('删除失败')));
      refreshWraps();
    };
    box.append(img, cap, btn);
    grid.appendChild(box);
  }
}
document.getElementById('wraps-file').onchange = async function () {
  if (!this.files || !this.files.length) return;
  if (!wrapAttached) {   /* 未连接时点上传即自动连接一次, 不再常驻警告块 */
    toast('⏳ 正在连接车机U盘…');
    const a = await (await fetch('/api/usb/attach', {method: 'POST'})).json().catch(() => ({}));
    if (!a.ok) { toast('❌ ' + (a.msg || '连接失败')); this.value = ''; await refreshWraps(); return; }
    wrapAttached = true;
  }
  for (const f of this.files) {
    const fd = new FormData(); fd.append('file', f); fd.append('path', 'Wraps');
    try {
      const r = await fetch('/api/upload/usb', { method: 'POST', body: fd });
      const j = await r.json();
      toast((j.ok ? '✅ ' : '❌ ') + f.name + ' — ' + (j.msg || ''));
    } catch (e) { toast('❌ ' + f.name + ' — ' + t('上传失败')); }
  }
  this.value = '';
  await refreshWraps();
};
function escH(s) { return String(s || '').replace(/[&<>"]/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c])); }
function fmtSz(n) { n = +n || 0; const u = ['B','K','M','G','T']; let i = 0; while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; } return (i ? n.toFixed(1) : n) + u[i]; }
let storageData = null;
function storageFindPart(dev) {
  for (const d of (storageData && storageData.disks) || []) for (const p of d.parts) if (p.dev === dev) return {disk: d, part: p};
  return null;
}
function storageFindDisk(dev) {
  for (const d of (storageData && storageData.disks) || []) if (d.disk === dev) return d;
  return null;
}
function storageSerial(d) { return d ? (d.serial || d.disk.split('/').pop()) : ''; }
/* U盘图标: 上部接口 + 圆角盘体 + 指示灯条 */
const USB_ICON = '<svg class="usb-ico" viewBox="0 0 14 20" width="13" height="18" aria-hidden="true">' +
  '<rect x="4.6" y="0.6" width="4.8" height="5" rx="1" fill="currentColor" opacity=".55"></rect>' +
  '<rect x="1.4" y="5.2" width="11.2" height="13.6" rx="2.6" fill="none" stroke="currentColor" stroke-width="1.5"></rect>' +
  '<rect x="4.4" y="9.4" width="5.2" height="2" rx="1" fill="currentColor" opacity=".5"></rect></svg>';
let storageFirst = true;
let storageReq = 0;
let storageBusy = false;
let usbStatusTimer = null;
function storageInitButtonOk(sizeOk) {
  const btn = document.querySelector('.storage-init');
  if (!btn) return;
  const linked = !!(storageData && storageData.host_connected);
  btn.disabled = linked || !sizeOk;
  btn.title = linked ? 'OTG 已连接主机, 请先拔出数据线' : (!sizeOk ? '整块硬盘至少 8G, 且虚拟盘与缓存区各至少 4G' : '');
}
function otgBadge(j) {
  const k = j.otg_kind || '';
  if (k === 'ready' || k === 'configfs') return '<span class="storage-ok">主机已连接</span>';
  if (k === 'ejected') return '<span class="storage-warn">主机已连接 · 车机把U盘弹出了</span>';
  if (k === 'manage') return '<span class="storage-meta">网页管理中 · 主机已断开</span>';
  if (k === 'none') return '<span class="storage-warn">无 OTG 控制器</span>';
  return '<span class="storage-warn">未连接主机</span>';
}
async function refreshStorage() {
  const req = ++storageReq;
  const st = document.getElementById('storage-status'), box = document.getElementById('storage-disks');
  if (!st || !box) return;
  let j;
  try { j = await (await fetch('/api/storage/status', {cache:'no-store'})).json(); } catch (e) { if (req === storageReq) st.textContent = '存储状态读取失败'; return; }
  if (req !== storageReq) return;
  if (!j.ok) { st.textContent = j.msg || '存储状态读取失败'; return; }
  storageData = j;
  /* 自愈状态条已移除，USB 页只保留存储/性能面板 */
  const linked = j.host_connected === true;
  const config = j.img_configured === true;
  const summary = document.getElementById('storage-summary');
  if (summary) summary.textContent = config ? ('虚拟U盘 ' + fmtSz(j.img_size)) : '未配置虚拟U盘';
  const firsthint = document.getElementById('storage-firsthint');
  if (firsthint) firsthint.innerHTML = config
    ? ''
    : '<b style="color:var(--amber)">还没有创建虚拟U盘。</b> 插入 USB 硬盘（≥8G），选择硬盘、填虚拟U盘容量、输入序列号即可创建；盘上有数据请先备份。';
  st.innerHTML = '存储盘: ' + (!config ? '<span class="storage-warn">未选择 · 请在下方创建</span>' : (j.storage_ready ? '<span class="storage-ok">已挂载</span>' : '<span class="storage-warn">未挂载 · 当前仅可管理存储，不会写入系统盘</span>')) + '<br>' +
    'OTG 连接: ' + otgBadge(j) +
    ' <span class="storage-meta">(' + escH(j.host_connected && j.speed_text ? j.speed_text : 'no') + ')</span><br>' +
    (j.lun_backed ? '' : ('车机U盘: ' + (j.otg_kind === 'ejected'
        ? '<span class="storage-warn">空 · 已被车机弹出, 重新插拔数据线恢复</span>'
        : '<span class="storage-meta">未导出到车机</span>') + '<br>')) +
    '虚拟U盘容量: ' + (!config ? '<span class="storage-warn">未创建</span>' : fmtSz(j.img_size) + ' (实际占用 ' + fmtSz(j.img_used) + ')') + '<br>' +
    'USB 序列号: <b>' + escH(j.gadget_serial || '无') + '</b>';
  let h = '';
  for (const d of j.disks || []) {
    h += '<div class="storage-disk">' + USB_ICON + ' ' + escH(d.brand || 'USB硬盘') + ' · ' + escH(d.size) +
      ' · 序列号: <b>' + escH(storageSerial(d)) + '</b></div>';
    for (const p of d.parts) {
      const cur = p.dev === j.source;
      const many = (d.parts || []).length > 1;
      h += '<div class="storage-part">' +
        (many ? '<span class="storage-part-name">' + escH(p.size) + '</span>' : '') +
        (cur ? '<span class="storage-current">当前使用</span>' :
          '<button class="storage-use" onclick="storageUse(\'' + p.dev + '\')">使用此盘</button>' +
          '<button class="storage-format" onclick="storageFormat(\'' + p.dev + '\')"' + (linked ? ' disabled' : '') + '>格式化</button>') + '</div>';
    }
  }
  box.innerHTML = h || '<div class="hint">数据盘已初始化并挂载：' + escH(j.storage_mount || '/mnt/tsf-storage') + '。存储重建请在下方「底层存储初始化」操作，无需另插盘。</div>';
  const sel = document.getElementById('alloc-device'), old = sel.value;
  sel.innerHTML = '';
  for (const d of j.disks || []) {
    const op = document.createElement('option');
    op.value = d.disk;
    op.textContent = (d.brand || 'USB硬盘') + ' · ' + d.size + ' · 序列号 ' + storageSerial(d);
    sel.appendChild(op);
  }
  if (old) sel.value = old;
  else {
    const current = storageFindPart(j.source);
    if (current) sel.value = current.disk.disk;
  }
  storageAllocCalc();
  if (storageFirst) {
    storageFirst = false;
    const body = document.getElementById('storage-body');
    if (body) body.hidden = false;
  }
}
/* 自愈狗轻量状态: USB 页打开时 2s 轮询，不重复枚举磁盘 */
async function refreshUsbGuard() {
  if (!document.getElementById('usb-status')) return;   /* 状态条已下线 */
  try {
    const j = await (await fetch('/api/usb/guard', {cache:'no-store'})).json();
    if (!j.ok) return;
    storageData = Object.assign({}, storageData || {}, {
      attached: j.attached, otg_kind: j.otg_kind,
      host_connected: j.host_connected, lun_backed: j.lun_backed, guard: j.guard
    });
    const el = document.getElementById('usb-status');
    if (el && el.style.display !== 'none') el.innerHTML = usbStatusHtml(j.attached, '');
  } catch (e) { /* 页面短暂断网时保持上一帧状态 */ }
}
let allocSizeTouched = false;
function storageAllocCalc() {
  const sizeEl = document.getElementById('alloc-size');
  const devEl = document.getElementById('alloc-device');
  const out = document.getElementById('alloc-calc');
  const maxEl = document.getElementById('alloc-size-max');
  if (!sizeEl || !devEl || !out) return;
  const dev = devEl.value, info = storageFindDisk(dev);
  if (!info) { out.textContent = '请选择要分配的 USB 硬盘'; storageInitButtonOk(false); return; }
  const total = info.size_bytes / 1073741824;
  const maxV = Math.floor(total) - 4;
  if (maxEl) maxEl.textContent = '可填 4 - ' + maxV + 'G，剩下留给缓存区';
  if (!allocSizeTouched || !sizeEl.value) sizeEl.value = Math.floor(total / 2);
  const v = Math.floor(+sizeEl.value || 0), a = Math.floor(total) - v;
  const sizeOk = total >= 8 && v >= 4 && a >= 4;
  out.innerHTML = '虚拟U盘: <b>' + v + 'G</b> · 缓存区: <b>' + a + 'G</b> (整块硬盘约 ' + total.toFixed(1) + 'G)' +
    (sizeOk ? '' : '<br><span style="color:var(--amber)">' +
      (total < 8 ? '整块盘至少 8G' : '虚拟盘与缓存区各需 4G 以上（虚拟盘最多 ' + maxV + 'G）') + '</span>');
  storageInitButtonOk(sizeOk);
}
async function storageInit() {
  if (storageBusy) return;
  const dev = document.getElementById('alloc-device').value;
  const sizeG = Math.floor(+document.getElementById('alloc-size').value || 0);
  const info = storageFindDisk(dev);
  if (!info) { toast('请选择硬盘'); return; }
  const total = info.size_bytes / 1073741824;
  const v = sizeG, a = Math.floor(total) - v;
  if (total < 8 || v < 4 || a < 4) { toast('❌ 虚拟盘与缓存区各需 4G 以上，虚拟盘最多 ' + (Math.floor(total) - 4) + 'G'); return; }
  if (storageData && storageData.host_connected) { toast('❌ OTG 已连接主机, 请先拔出数据线'); return; }
  if (!confirm('第一遍确认：此操作会清空整块硬盘 ' + dev + '，包括全部分区与缓存区（所有录像不可恢复）。\n确定要继续吗？')) return;
  const serial = storageSerial(info);
  const c = prompt('第二遍确认：请输入该盘序列号完成最终确认。\n序列号: ' + serial);
  if (c === null) return;
  if (c !== serial) { toast('序列号不一致, 已取消'); return; }
  storageBusy = true;
  const btn = document.querySelector('.storage-init');
  if (btn) btn.disabled = true;
  toast('⏳ 初始化已提交, 正在后台执行...');
  try {
    const postInit = async (force) => (await (await fetch('/api/storage/init', { method: 'POST', headers: {'Content-Type':'application/json'}, body: JSON.stringify({device: dev, size_g: v, confirm: c, force: !!force}) })).json());
    let j = await postInit(false);
    if (!j.ok && String(j.msg || '').indexOf('当前正在使用') >= 0) {
      if (!confirm('这个盘就是当前正在使用的存储盘。\n强制初始化会清空它上面的全部数据（车机录像 + 缓存区），不可恢复。\n确定继续？')) {
        toast('已取消'); storageBusy = false; if (btn) storageInitButtonOk(total >= 8 && v >= 4 && a >= 4); return;
      }
      j = await postInit(true);
    }
    if (!j.ok) {
      toast('❌ ' + j.msg);
      storageBusy = false;
      if (btn) storageInitButtonOk(total >= 8 && v >= 4 && a >= 4);
      return;
    }
    const parts = (j.msg || '').split(':');
    initProgressStart(btn, parts[1] || '', parts[2] || '');
  } catch (e) {
    toast('❌ 初始化失败');
    storageBusy = false;
    if (btn) storageInitButtonOk(total >= 8 && v >= 4 && a >= 4);
  }
}
function initProgressStart(btn, vg, ag) {
  let box = document.getElementById('initProg');
  if (!box) {
    box = document.createElement('div');
    box.id = 'initProg';
    box.style.cssText = 'margin:10px 0;padding:12px;border:1px solid rgba(128,128,128,.4);border-radius:10px;';
    box.innerHTML = '<div style="display:flex;justify-content:space-between;font-size:13px;margin-bottom:6px"><span id="initProgStage">开始...</span><span id="initProgPct">0%</span></div>' +
      '<div style="height:10px;background:rgba(128,128,128,.25);border-radius:5px;overflow:hidden"><div id="initProgFill" style="height:100%;width:0%;background:var(--accent,#4a9eff);transition:width .4s"></div></div>';
    btn.parentNode.insertBefore(box, btn.nextSibling);
  }
  box.style.display = 'block';
  const timer = setInterval(async () => {
    try {
      const st = await (await fetch('/api/storage/init/progress')).json();
      const pct = Math.max(0, Math.min(100, st.pct | 0));
      document.getElementById('initProgFill').style.width = pct + '%';
      document.getElementById('initProgPct').textContent = pct + '%';
      document.getElementById('initProgStage').textContent = st.stage || '处理中...';
      if (st.done) {
        clearInterval(timer);
        storageBusy = false;
        if (st.ok) {
          document.getElementById('initProgStage').textContent = '✅ 完成: 虚拟U盘 ' + vg + 'G / 缓存区 ' + ag + 'G';
          toast('✅ 初始化完成');
          setTimeout(() => location.reload(), 3000);
        } else {
          document.getElementById('initProgStage').textContent = '❌ 失败';
          toast('❌ 初始化失败: ' + (st.msg || ''));
          storageInitButtonOk(true);
        }
      }
    } catch (e) {}
  }, 1000);
}
async function storageUse(dev) {
  if (!confirm('把镜像和缓存迁移到 ' + dev + ' ?\n过程中车机U盘会短暂断开, 完成后页面自动刷新。')) return;
  toast('⏳ 正在切换存储盘, 数据较多时请耐心等待...');
  try {
    const j = await (await fetch('/api/storage/use', { method: 'POST', headers: {'Content-Type':'application/json'}, body: JSON.stringify({device: dev}) })).json();
    toast(j.ok ? '✅ ' + j.msg : '❌ ' + j.msg);
    if (j.ok && j.msg.indexOf('刷新') >= 0) setTimeout(() => location.reload(), 4000);
    else refreshStorage();
  } catch (e) {
    /* 切换脚本会停 sentry-viewer 再改配置, HTTP 连接可能当场断开; 不能只报失败就停住。 */
    toast('⏳ 切换已提交, 服务重启中, 8 秒后自动刷新...');
    setTimeout(() => location.reload(), 8000);
  }
}
async function storageFormat(dev) {
  if (storageData && storageData.host_connected) { toast('❌ OTG 已连接主机, 请先拔出数据线'); return; }
  if (!confirm('第一遍确认：格式化会清空 ' + dev + ' 上的全部数据（含缓存区录像，不可恢复）！\n确定要继续吗？')) return;
  const info = storageFindPart(dev), serial = storageSerial(info && info.disk);
  const c = prompt('第二遍确认：请输入该盘序列号完成最终确认。\n序列号: ' + serial);
  if (c === null) return;
  if (c !== serial) { toast('序列号不一致, 已取消'); return; }
  toast('⏳ 正在格式化...');
  try {
    const j = await (await fetch('/api/storage/format', { method: 'POST', headers: {'Content-Type':'application/json'}, body: JSON.stringify({device: dev, confirm: c}) })).json();
    toast(j.ok ? '✅ 已格式化, 可点击「使用此盘」' : '❌ ' + j.msg);
  } catch (e) { toast('❌ 格式化失败'); }
  refreshStorage();
}

let rebuildData = null;
let rebuildTimer = null;
let rebuildBusy = false;
async function refreshRebuild() {
  const info = document.getElementById('rb-info');
  if (!info) return;
  let j;
  try { j = await (await fetch('/api/storage/rebuild/info', {cache:'no-store'})).json(); }
  catch (e) { info.textContent = '读取数据盘失败'; return; }
  rebuildData = j;
  if (!j.ok) { info.textContent = j.msg || '读取数据盘失败'; return; }
  const cur = j.current || {};
  const totalG = (cur.size_bytes || 0) / 1073741824;
  const maxG = Math.floor(((j.limits && j.limits.max_image_bytes) || 0) / 1073741824);
  info.innerHTML = '数据盘: <b>' + escH(cur.device || '?') + '</b> · ' + totalG.toFixed(1) + 'G · 序列号 <b>' + escH(cur.serial || '无') + '</b><br>' +
    '当前文件系统: <b>' + escH(cur.fstype || '未挂载') + '</b>' + (cur.is_xfs ? ' <span class="storage-ok">' + escH((cur.fstype || 'ext4').toUpperCase()) + '</span>' : ' <span class="storage-warn">不支持（需要 ext4）</span>') +
    '<br>OTG: ' + (j.host_connected ? '<span class="storage-warn">主机已连接，初始化时会先解绑再格式化</span>' : '<span class="storage-ok">已断开</span>');
  const maxEl = document.getElementById('rb-max');
  if (maxEl) maxEl.textContent = '最多 ' + maxG + 'G（保留 5% 安全区）';
  const sizeEl = document.getElementById('rb-size');
  if (sizeEl && !sizeEl.value) sizeEl.value = Math.max(32, Math.min(maxG, Math.floor(totalG * 0.8)));
  const missing = j.missing_tools || [];
  const toolsEl = document.getElementById('rb-tools');
  const btn = document.getElementById('rb-btn');
  if (toolsEl) toolsEl.innerHTML = missing.length
    ? '<span class="storage-warn">缺少工具: ' + escH(missing.join(', ')) + '</span> <button class="storage-btn" id="rb-install" onclick="installRebuildTools()">安装格式化工具</button>'
    : '<span class="storage-ok">格式化工具齐全</span>';
  if (btn) { btn.disabled = false; btn.title = ''; }
  const p = j.progress || {};
  if (p && p.done) {
    const box = document.getElementById('rb-progress');
    if (box) box.innerHTML = (p.ok ? '✅ ' : '❌ ') + escH(p.stage || '') + (p.msg ? '<br>' + escH(p.msg) : '');
    if (p.ok) { const b = document.getElementById('rb-btn'); if (b) b.disabled = true; }
  } else if (p && p.running) {
    rebuildPoll();
  }
  rebuildCalc();
}
function rebuildCalc() {
  const out = document.getElementById('rb-calc');
  const sizeEl = document.getElementById('rb-size');
  const btn = document.getElementById('rb-btn');
  if (!out || !sizeEl) return;
  const totalG = rebuildData && rebuildData.current ? (rebuildData.current.size_bytes || 0) / 1073741824 : 0;
  const maxG = rebuildData && rebuildData.limits ? Math.floor((rebuildData.limits.max_image_bytes || 0) / 1073741824) : 0;
  const v = Math.floor(+sizeEl.value || 0);
  const ok = v >= 32 && v <= maxG && totalG > 0;
  let text = '裸 exFAT 虚拟盘: <b>' + v + 'G</b> · 无 MBR/分区表 · 预置 TeslaCam 四目录';
  text += '<br>数据盘其余空间留给归档/缓存；车机可见容量: <b>' + v + 'G</b>';
  if (!ok) text += '<br><span style="color:var(--amber)">虚拟盘至少 32G，且不能超过 ' + maxG + 'G</span>';
  out.innerHTML = text;
  if (btn) btn.disabled = !ok || ((rebuildData && rebuildData.missing_tools || []).length > 0);
}
async function storageRebuild() {
  if (rebuildBusy) return;
  if (!rebuildData || !rebuildData.ok) { toast('❌ 数据盘状态未就绪'); return; }
  const cur = rebuildData.current || {};
  const v = Math.floor(+document.getElementById('rb-size').value || 0);
  const maxG = Math.floor(((rebuildData.limits && rebuildData.limits.max_image_bytes) || 0) / 1073741824);
  if (v < 32 || v > maxG) { toast('❌ 虚拟盘容量需在 32 - ' + maxG + 'G 之间'); return; }
  if (!confirm('第一遍确认：这会清空整块数据盘 ' + cur.device + '，重建 MBR 单分区 + ext4，并创建新的 0 偏移裸 exFAT 虚拟盘。\n所有旧录像、缓存和作品都会丢失，不可恢复。\n不重启整机，但哨兵服务会暂停约 1-2 分钟。\n确定继续吗？')) return;
  const c = prompt('第二遍确认：请输入数据盘序列号。\n序列号: ' + (cur.serial || ''));
  if (c === null) return;
  if (c !== (cur.serial || '')) { toast('序列号不一致，已取消'); return; }
  rebuildBusy = true;
  const btn = document.getElementById('rb-btn');
  if (btn) btn.disabled = true;
  const box = document.getElementById('rb-progress');
  if (box) box.innerHTML = '⏳ 正在提交初始化任务...';
  try {
    const j = await (await fetch('/api/storage/rebuild/start', {method:'POST', headers:{'Content-Type':'application/json'}, body: JSON.stringify({
      device: cur.device, stable_path: rebuildData.stable_path, serial: cur.serial,
      image_size_g: v, confirm: c, otg_disconnected: true
    })})).json();
    if (!j.ok) { toast('❌ ' + (j.msg || '提交失败')); rebuildBusy = false; rebuildCalc(); return; }
    if (box) box.innerHTML = '✅ ' + escH(j.msg || '任务已提交') + '<br>初始化中，服务暂停，页面会自动重连...';
    toast('✅ 初始化任务已提交');
    rebuildPoll();
  } catch (e) {
    if (box) box.innerHTML = '⏳ 初始化任务可能已提交，服务暂停中...';
    rebuildPoll();
  }
}
async function installRebuildTools() {
  const box = document.getElementById('rb-progress');
  if (box) box.innerHTML = '⏳ 正在安装 e2fsprogs / exfat-fuse...';
  try {
    const j = await (await fetch('/api/storage/rebuild/tools/install', {method:'POST'})).json();
    if (!j.ok) { toast('❌ ' + (j.msg || '安装失败')); return; }
    const timer = setInterval(async () => {
      try {
        const p = await (await fetch('/api/storage/rebuild/tools/progress', {cache:'no-store'})).json();
        if (box) box.innerHTML = (p.pct || 0) + '% · ' + escH(p.stage || '安装中...') + (p.msg ? '<br>' + escH(p.msg) : '');
        if (p.done) {
          clearInterval(timer);
          if (p.ok) { toast('✅ 格式化工具已安装'); refreshRebuild(); }
          else { toast('❌ 安装失败: ' + (p.msg || '')); }
        }
      } catch (e) {}
    }, 1500);
  } catch (e) { toast('❌ 安装请求失败'); }
}
function rebuildPoll() {
  if (rebuildTimer) return;
  const box = document.getElementById('rb-progress');
  rebuildTimer = setInterval(async () => {
    try {
      const p = await (await fetch('/api/storage/rebuild/progress', {cache:'no-store'})).json();
      if (box) box.innerHTML = (p.pct || 0) + '% · ' + escH(p.stage || '处理中...') + (p.msg ? '<br>' + escH(p.msg) : '');
      if (p.done) {
        clearInterval(rebuildTimer); rebuildTimer = null; rebuildBusy = false;
        if (p.ok) { toast('✅ 底层存储初始化完成'); setTimeout(() => location.reload(), 3000); }
        else { toast('❌ 初始化失败: ' + (p.msg || '')); const b = document.getElementById('rb-btn'); if (b) b.disabled = false; }
      }
    } catch (e) {
      if (box) box.innerHTML = '⏳ 初始化中（哨兵服务暂停），等待恢复...';
    }
  }, 2000);
}

refreshStorage();
refreshRebuild();
function switchArea(a) {
  area = a;
  document.getElementById('area-usb').classList.toggle('active', a === 'usb');
  document.getElementById('area-archive').classList.toggle('active', a === 'archive');
  /* 车机U盘说明已并入顶部状态条 */
  const sp = document.getElementById('storage-panel');
  if (sp) sp.style.display = a === 'usb' ? '' : 'none';   /* 虚拟U盘设置只在「车机U盘」子页显示 */
  const dl = document.getElementById('drivelock-panel');
  if (dl) dl.style.display = a === 'usb' ? '' : 'none';   /* 行车锁只在「车机U盘」子页显示 */
  if (a === 'usb') loadDriveLock();
  document.getElementById('arch-hint').style.display = a === 'archive' ? '' : 'none';
  const pw = document.getElementById('pwwrap');
  if (pw) pw.style.display = a === 'archive' ? '' : 'none';   /* 预缓冲/缩略图进度只在「缓存区」子页显示 */
  document.getElementById('purge-box').style.display = a === 'usb' ? 'flex' : 'none';
  /* 通用上传只在「车机U盘」子页出现: 缓存区上传的文件没有任何入口会去读, 纯占空间 */
  const up = document.getElementById('upbtn');
  if (up) up.style.display = a === 'usb' ? '' : 'none';
  if (usbStatusTimer) { clearInterval(usbStatusTimer); usbStatusTimer = null; }
  if (a === 'usb') {
    refreshStorage();
    refreshUsbGuard();
    usbStatusTimer = setInterval(() => { if (!document.hidden) refreshUsbGuard(); }, 2000);
  } else {
    pollDataDisk();   /* 数据盘: 刷新占用 */
  }
  curDir = a === 'usb' ? '' : '/archive/files';
}
function usbGuardText(g) {
  const s = (g && g.state) || '';
  if (s === 'recovering') return ' · 自愈狗正在恢复…';
  if (s === 'recovered') {
    const age = (g && g.last_recovery_age >= 0) ? g.last_recovery_age : 0;
    return ' · 自愈狗已恢复' + (age ? '（' + age + ' 秒前）' : '');
  }
  if (s === 'fault') return ' · 自愈狗恢复失败';
  if (s === 'paused') return g && g.manual_hold ? ' · 自愈狗已暂停（你主动连接中）' : ' · 自愈狗暂停（让路中）';
  if (s === 'waiting') return ' · 自愈狗待命';
  if (s === 'disabled') return '';
  return ' · 自愈狗待命';
}
function usbBootCountText(g) {
  const n = Number((g && g.boot_triggers) || 0);
  return ' · 本次开机触发 ' + n + ' 次';
}
function usbStatusHtml(attached, msg) {
  const sd = storageData || {};
  const g = sd.guard || {};
  if (!attached) {
    let cls = 'off', title = '未连接管理 · 车机正在正常读写';
    let sub = '连接会临时断开车机读取几秒，3 分钟无操作自动恢复' + usbGuardText(g) + usbBootCountText(g);
    if (g.state === 'recovering') {
      cls = 'bad';
      title = '自愈狗正在恢复车机U盘…';
      sub = '检测到U盘异常断开，正在立即重挂；车机正常写入优先' + usbBootCountText(g);
    } else if (g.state === 'fault') {
      cls = 'bad';
      title = '自愈狗恢复失败 · 车机U盘暂不可用';
      sub = (g.last_error || '可稍后点「连接」检查，或重新插拔数据线') + usbBootCountText(g);
    } else if (sd.otg_kind === 'ejected' || sd.lun_backed === false) {
      title = '未连接管理 · 车机U盘被弹出';
      sub = '自愈狗正在重新挂回车机U盘' + usbGuardText(g) + usbBootCountText(g);
    } else if (sd.otg_kind === 'off') {
      title = '未连接管理 · 车机USB已断电';
      sub = '哨兵关闭或车机休眠时 USB 口断电；自愈狗只等待，不做逻辑重插' + usbGuardText(g) + usbBootCountText(g);
    } else if (sd.host_connected === false && sd.otg_kind) {
      title = '未连接管理 · 等待车机连接';
      sub = '车机未连接时自愈狗待命；接上后自动恢复U盘' + usbGuardText(g) + usbBootCountText(g);
    }
    return '<div class="usbstrip ' + cls + '"><span class="ust-dot"></span><div class="ust-body">' +
      '<div class="ust-t">' + title + '</div>' +
      '<div class="ust-s">' + sub + '</div></div>' +
      '<button class="ust-btn" onclick="usbAttach()">连接</button></div>';
  }
  return '<div class="usbstrip on"><span class="ust-dot"></span><div class="ust-body">' +
    '<div class="ust-t">已连接 · 车机U盘可读写</div>' +
    '<div class="ust-s">改动直接写入车机U盘；你主动连接期间自愈狗不会动作，断开满 3 分钟自动恢复车机导出' + usbBootCountText(g) + '</div></div>' +
    '<button class="ust-btn" onclick="usbDetach()">恢复车机导出</button></div>';
}
async function usbAttach() {
  // 页面上的 locked 是 1 秒级旧快照, 不能拿它直接拦住用户;
  // 后端会在真正挂载前做一次即时 SEI 复检, 以复检结果为准。
  toast('⏳ 正在做即时 SEI 复检并连接 (车机读取将断开几秒)...');
  const r = await fetch('/api/usb/attach', { method: 'POST' });
  const j = await r.json();
  toast(j.ok ? '✅ 已连接车机U盘' : '❌ ' + j.msg);
  await refreshCarUsb(); refreshWraps();
}
async function usbDetach() {
  const j = await (await fetch('/api/usb/detach', { method: 'POST' })).json();
  toast(j.ok ? '✅ ' + t('已恢复车机导出') : '❌ ' + t(j.msg));
  await refreshCarUsb(); refreshWraps();
}
/* 行车锁: 车机写入(行车中)禁止读虚拟U盘镜像; 缓存/缩略图/预缓冲后台仍让路 */
let DRIVE_LOCK_STATE = {on: true, locked: false, car_writing: false};
async function loadDriveLock() {
  try {
    const j = await (await fetch('/api/drive_lock', {cache: 'no-store'})).json();
    DRIVE_LOCK_STATE = j;
    const setcb = (id, v) => { const el = document.getElementById(id); if (el) el.checked = !!v; };
    setcb('drivelock-on', j.on);
    setcb('archpace-on', j.pace);
    setcb('perfguard-on', !!j.guard);
    setcb('playunlimited-on', j.play_unlimited !== false);
    setcb('ramp-on', !!j.ramp);
    setcb('comppreheat-on', j.comp_preheat !== false);
    const vc = j.video_codec === 'hevc' ? 'hevc' : 'h264';
    document.querySelectorAll('input[name=vidcodec],input[name=vidcodec2]').forEach(el => { el.checked = el.value === vc; });
    const cores = (j.cpu_cores || '0-3');
    const has = cores === '0-3' ? ['0','1','2','3'] : cores.split(',');
    document.querySelectorAll('.cpu-core').forEach(cb => cb.checked = has.includes(cb.value));
    const setnum = (id, v) => { const el = document.getElementById(id); if (el && document.activeElement !== el) el.value = v; };
    setnum('qslots', j.q_slots || 4);
    setnum('carslots', j.car_slots || 4);
    setnum('encthreads', j.enc_threads || 4);
    setnum('bitratepct', j.bitrate_pct || 100);
    const st = document.getElementById('drivelock-state');
    if (st) {
      if (!j.on) { st.className = 'ust-pill off'; st.textContent = '行车锁已关闭'; }
      else if (j.locked) { st.className = 'ust-pill lock'; st.textContent = '行车中 · 已锁定'; }
      else { st.className = 'ust-pill ok'; st.textContent = '行车锁开启 · 车机空闲'; }
    }
  } catch (e) {}
}
async function saveVideoCodec(v) {
  const codec = v === 'hevc' ? 'hevc' : 'h264';
  try {
    const j = await (await fetch('/api/drive_lock', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify({video_codec: codec})})).json();
    if (!j || !j.ok) { toast('❌ 视频编码保存失败'); return; }
    toast(codec === 'hevc' ? '✅ 已切换 H.265（新合成/导出生效）' : '✅ 已切换 H.264');
    loadDriveLock();
  } catch (e) { toast('❌ 视频编码保存失败'); }
}
async function savePerfLimits() {
  const cores = [...document.querySelectorAll('.cpu-core:checked')].map(x => x.value);
  if (!cores.length) { toast('❌ 至少选一个 CPU 核心'); return; }
  const coreStr = cores.length === 4 ? '0-3' : cores.join(',');
  const num = id => Math.max(1, Math.min(4, parseInt(document.getElementById(id).value || '0', 10) || 1));
  const pct = Math.max(50, Math.min(200, parseInt(document.getElementById('bitratepct').value || '100', 10) || 100));
  const body = {
    guard: document.getElementById('perfguard-on').checked,
    play_unlimited: document.getElementById('playunlimited-on').checked,
    cpu_cores: coreStr,
    q_slots: num('qslots'), car_slots: num('carslots'), enc_threads: num('encthreads'),
    bitrate_pct: pct,
    ramp: document.getElementById('ramp-on').checked,
    comp_preheat: document.getElementById('comppreheat-on').checked,
    video_codec: (document.querySelector('input[name=vidcodec]:checked') || {}).value || 'h264'
  };
  try {
    const j = await (await fetch('/api/drive_lock', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify(body)})).json();
    toast(j.ok ? (body.guard ? '✅ 已保存：性能限制生效' : '✅ 已保存：全部放开') : '❌ 保存失败');
    loadDriveLock();
  } catch (e) { toast('❌ 保存失败'); }
}
async function saveDriveLock() {
  const on = document.getElementById('drivelock-on').checked;
  try {
    const j = await (await fetch('/api/drive_lock', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify({on: on})})).json();
    toast(j.ok ? (on ? '✅ 行车锁已开启' : '✅ 行车锁已关闭') : '❌ 保存失败');
    loadDriveLock();
  } catch (e) { toast('❌ 保存失败'); }
}
async function saveArchivePace() {
  const on = document.getElementById('archpace-on').checked;
  try {
    const j = await (await fetch('/api/drive_lock', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify({pace: on})})).json();
    toast(j.ok ? (on ? '✅ 缓存限速已开启' : '✅ 缓存已全速') : '❌ 保存失败');
    loadDriveLock();
  } catch (e) { toast('❌ 保存失败'); }
}
function goDir(d) {
  if (area === 'usb') {
    d = (d || '').trim().replace(/^\/+|\/+$/g, '');
    refreshFiles(d);
  } else {
    d = (d || '').trim().replace(/\/+$/, '') || '/archive';
    if (!d.startsWith('/archive')) { toast('❌ 仅支持 /archive 内的路径'); return; }
    refreshFiles(d);
  }
}
async function refreshFiles(dir) {
  /* 网页内文件管理（上传/删除/移动/复制/重命名）已整体下线，界面无入口，这里直接跳过 */
  if (!document.getElementById('dir-nav')) return;
  if (dir !== undefined) curDir = dir;
  fmSel.clear();
  fmDestCancel();
  const statusEl = document.getElementById('usb-status');
  const nav = document.getElementById('dir-nav');
  const crumb = document.getElementById('crumb');
  const list = document.getElementById('file-list');
  let j;
  if (area === 'usb') {
    j = await (await fetch('/api/usb/browse?dir=' + encodeURIComponent(curDir))).json();
    statusEl.style.display = 'block';
    statusEl.innerHTML = usbStatusHtml(j.attached, j.msg);
    usbAttached = !!j.attached;
    if (!j.attached) { nav.style.display = 'none'; list.innerHTML = ''; fmUpdate(); return; }
    nav.style.display = 'block';
  } else {
    j = await (await fetch('/api/browse?dir=' + encodeURIComponent(curDir))).json();
    statusEl.style.display = 'none';
    if (!j.ok) { toast('❌ ' + (j.msg || '目录不可访问')); return; }
    /* 缓存区不再提供手动文件管理: 事件目录由缓存/清理逻辑统一管,
       手动移动/改名会破坏同一事件的片段配对, 这里直接整块不显示 */
    nav.style.display = 'none';
  }
  curDir = area === 'usb' ? j.dir : j.dir;
  document.getElementById('dest-dir').value = curDir;
  crumb.innerHTML = '';
  const mkLink = (label, target, folder) => {
    const a = document.createElement('a');
    a.textContent = label; a.href = 'javascript:void(0)';
    a.style.cssText = 'color:' + (folder ? '#5ea9ff' : '#7d8894') + ';cursor:pointer;text-decoration:underline';
    a.onclick = () => goDir(target);
    crumb.appendChild(a);
    const s = document.createElement('span'); s.textContent = ' / '; s.style.color = '#3a4652';
    crumb.appendChild(s);
  };
  if (area === 'usb') {
    mkLink('🚗 U盘根目录', '', true);
    let acc = '';
    for (const seg of (curDir || '').split('/').filter(Boolean)) {
      acc = acc ? acc + '/' + seg : seg;
      mkLink(seg, acc, true);
    }
  } else {
    let acc = '';
    for (const seg of (curDir || '').split('/').filter(Boolean)) { acc += '/' + seg; mkLink(seg, acc, true); }
  }
  list.innerHTML = '';
  let empty = true;
  const mkChk = (full, row) => {
    const c = document.createElement('input');
    c.type = 'checkbox'; c.className = 'fm-chk'; c.dataset.p = full;
    c.onchange = () => fmToggle(full, c.checked, row);
    return c;
  };
  for (const d of j.dirs) {
    empty = false;
    const full = area === 'usb' ? (curDir ? curDir + '/' + d : d) : curDir + '/' + d;
    const el = document.createElement('div'); el.className = 'item';
    const n = document.createElement('span'); n.className = 'n';
    n.textContent = '📁 ' + d; n.style.cssText = 'cursor:pointer;color:#5ea9ff';
    n.onclick = () => goDir(full);
    el.append(mkChk(full, el), n);
    list.appendChild(el);
  }
  for (const f of j.files) {
    empty = false;
    const full = area === 'usb' ? (curDir ? curDir + '/' + f.name : f.name) : curDir + '/' + f.name;
    const el = document.createElement('div'); el.className = 'item';
    const n = document.createElement('span'); n.className = 'n'; n.textContent = f.name;
    const tag = document.createElement('span'); tag.className = 'tag'; tag.textContent = fmtSize(f.size || 0);
    const btnDl = document.createElement('button'); btnDl.className = 'primary fm-mini';
    btnDl.textContent = '⬇'; btnDl.title = t('下载');
    btnDl.onclick = async () => {
      const url = (area === 'usb' ? '/usbdl?path=' : '/dl?path=') + encodeURIComponent(full);
      if (area !== 'usb') { location.href = url; return; }   // 缓存区可能是大视频, 走浏览器流式下载
      try {   // U盘文件多为小件: fetch 成 blob, 失败只弹提示, 不再整页跳走
        const r = await fetch(url);
        if (!r.ok) { toast('❌ ' + t('文件读不到, U盘可能已自动恢复车机导出, 请重新连接')); return; }
        const b = await r.blob();
        const a = document.createElement('a');
        a.href = URL.createObjectURL(b); a.download = f.name;
        document.body.appendChild(a); a.click(); a.remove();
        setTimeout(() => URL.revokeObjectURL(a.href), 60000);
      } catch (e) { toast('❌ ' + t('下载失败')); }
    };
    const btnDel = document.createElement('button'); btnDel.className = 'danger fm-mini';
    btnDel.textContent = '✕'; btnDel.title = t('删除');
    btnDel.onclick = () => delFile(full);
    el.append(mkChk(full, el), n, tag, btnDl, btnDel);
    list.appendChild(el);
  }
  if (empty) list.innerHTML = '<div class="hint" style="margin:0">' + t('空目录') + '</div>';
  fmUpdate();
}
async function delFile(p) {
  if (!confirm('删除 ' + (area === 'usb' ? 'U盘/' : '') + p + ' ?')) return;
  const url = area === 'usb' ? '/api/usb?path=' : '/api/file?path=';
  await fetch(url + encodeURIComponent(p), { method: 'DELETE' });
  toast('已删除'); refreshFiles();
}
const anyfileEl = document.getElementById('anyfile-file');
if (anyfileEl) anyfileEl.onchange = async function () {
  const url = area === 'usb' ? '/api/upload/usb' : '/api/upload/file';
  const j = await uploadFile(this, url, { path: area === 'usb' ? curDir : curDir });
  if (j && j.ok) refreshFiles();
};

injectSkin();
applyLang();
refreshBrand();
load();
// 字体状态预热: 这时还没开播放器, 连接池是空的, 一定能拿到
loadFontInfo().then(paintFont);

/* ---------- CarPlay(DashPlay): 设置直接内置在个性化面板, 仅保留原生页链接 ---------- */
function cpURL() { return 'http://' + (location.hostname || 'dashplay.lan') + ':18081/'; }
function cpQ(id) { return document.getElementById(id); }

/* ---------- CarPlay 设置: 直接读写盒子 /etc/config/dashplay, 不走原生页面 ---------- */
function cpSetB(id, text, color) {
  var b = cpQ(id); if (!b) return;
  b.textContent = text;
  if (color) b.style.color = color; else b.style.color = '';
}
function cpOpenNative() {
  var u = cpURL();
  try { window.open(u, '_blank', 'noopener'); } catch (e) { location.href = u; }
}
function cpLoad() {
  fetch('/api/carplay', { cache: 'no-store' }).then(function (r) { return r.json(); }).then(function (d) {
    if (!d || !d.ok) return;
    cpSetB('cp-active', d.running ? '运行中' : (d.active === 'failed' ? '启动失败' : '已停止'), d.running ? '#34c759' : '#e8443f');
    cpSetB('cp-cert', d.cert ? '已安装' : '缺少（CarPlay 无法启动）', d.cert ? '#34c759' : '#e8443f');
    cpSetB('cp-ssid', d.ssid ? (d.ssid + (d.channel ? '（信道 ' + d.channel + '）' : '')) : '—');
    cpSetB('cp-ssid2', d.ssid || '—');
    cpSetB('cp-ip', d.ip || '—');
    cpSetB('cp-name', d.name || 'dashplay.lan');
    cpSetB('cp-vport', d.viewer_port || '18443');
    var vr = cpQ('cp-viewer-row');
    if (vr) vr.style.display = d.ip ? 'flex' : 'none';
    var va = cpQ('cp-viewer');
    if (va && d.ip) va.href = 'https://' + d.ip + ':' + (d.viewer_port || '18443') + '/';
    var wr = cpQ('cp-warn');
    if (wr) { wr.textContent = d.warning || ''; wr.style.display = d.warning ? 'block' : 'none'; }
    var en = cpQ('cp-enabled'); if (en) en.checked = !!d.running;
    var te = cpQ('cp-tesla'); if (te) te.checked = !!d.tesla_mode;
    var sh = cpQ('cp-shared'); if (sh) sh.checked = !!d.shared_lan;
    var shr = cpQ('cp-shared-row'); if (shr) shr.style.display = d.tesla_mode ? 'none' : '';
    var shh = cpQ('cp-shared-hint'); if (shh) shh.style.display = d.tesla_mode ? 'none' : '';
    var au = cpQ('cp-audio'); if (au && d.audio_route) au.value = d.audio_route;
    var idle = cpQ('cp-idle'); if (idle && d.idle_release !== undefined) idle.value = String(d.idle_release);
    var up = cpQ('cp-upd'); if (up) up.checked = !!d.update_check;
    var ni = cpQ('cp-name-in'); if (ni && document.activeElement !== ni && !ni.value) ni.value = d.name || '';
    var vi = cpQ('cp-vport-in'); if (vi && document.activeElement !== vi && !vi.value) vi.value = d.viewer_port || '';
    var ph = cpQ('cp-psk-hint');
    if (ph) ph.textContent = d.psk_set ? '密码已保存；要改直接输入新密码覆盖。' : '还没保存 WiFi 密码，手机无法自动入网。';
    cpLoadCert();
  }).catch(function () {});
}
function cpSave(patch) {
  fetch('/api/carplay', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(patch || {}) })
    .then(function (r) { return r.json(); }).then(function (d) {
      if (d && d.ok) { if (d.msg) toast(d.msg); cpLoad(); }
      else toast((d && d.msg) || '保存失败');
    }).catch(function () { toast('保存失败'); });
}
function cpPower(on) { cpSave({ action: on ? 'power_on' : 'power_off' }); }
function cpSavePsk() {
  var p = cpQ('cp-psk');
  if (!p || !p.value.trim()) { toast('先输入 WiFi 密码'); return; }
  cpSave({ wifi_psk: p.value.trim() });
  p.value = '';
}
function cpSaveAddr() {
  var n = cpQ('cp-name-in'), v = cpQ('cp-vport-in'), b = {};
  if (n && n.value.trim()) b.name = n.value.trim();
  if (v && v.value.trim()) b.viewer_port = +v.value.trim();
  if (!Object.keys(b).length) { toast('没有修改'); return; }
  cpSave(b);
}

/* ---------- CarPlay HTTPS 证书: DuckDNS + Let's Encrypt ---------- */
var cpCertTimer = null;
function cpLoadCert() {
  if (cpCertTimer) { clearTimeout(cpCertTimer); cpCertTimer = null; }
  fetch('/api/carplay/cert', { cache: 'no-store' }).then(function (r) { return r.json(); }).then(function (d) {
    if (!d || !d.ok) return;
    var st = d.state || 'idle';
    var txt = '未配置', color = '';
    if (st === 'working') { txt = '申请中…'; color = '#f5a623'; }
    else if (st === 'pending_restart') { txt = '切换中…'; color = '#f5a623'; }
    else if (st === 'waiting') { txt = '等待联网'; color = '#f5a623'; }
    else if (d.issued && d.active) { txt = '已启用'; color = '#34c759'; }
    else if (st === 'error') { txt = '申请失败'; color = '#e8443f'; }
    else if (d.configured) { txt = '待申请'; color = '#f5a623'; }
    cpSetB('cp-tls-state', txt, color);
    cpSetB('cp-tls-issuer', d.issuer || '—');
    cpSetB('cp-tls-expires', d.expires || '—');
    cpSetB('cp-tls-record', d.record_address || '—');
    var u = cpQ('cp-tls-url');
    if (u) {
      if (d.url) { u.textContent = d.url; u.href = d.url; u.style.pointerEvents = ''; }
      else { u.textContent = '—'; u.removeAttribute('href'); u.style.pointerEvents = 'none'; }
    }
    var di = cpQ('cp-tls-domain');
    if (di && document.activeElement !== di && !di.value) di.value = d.domain || '';
    var ti = cpQ('cp-tls-token');
    if (ti) ti.placeholder = d.token_set ? 'DuckDNS Token（已保存，留空不改）' : 'DuckDNS Token';
    var msg = cpQ('cp-tls-msg');
    if (msg) {
      msg.textContent = d.msg || (d.issued ? '证书有效，车机打开上面的地址即可。' : '填 DuckDNS 子域名和 Token 后点「保存并申请证书」。');
      msg.style.color = st === 'error' ? '#e8443f' : '';
    }
    var btn = cpQ('cp-tls-issue');
    if (btn) btn.disabled = st === 'working';
    if (st === 'working' || st === 'pending_restart') cpCertTimer = setTimeout(cpLoadCert, 5000);
    else if (st === 'waiting') cpCertTimer = setTimeout(cpLoadCert, 15000);
  }).catch(function () {});
}
function cpIssueCert() {
  var d = cpQ('cp-tls-domain'), t = cpQ('cp-tls-token');
  var domain = d ? d.value.trim() : '';
  if (!domain) { toast('先填 DuckDNS 子域名'); return; }
  var token = t ? t.value.trim() : '';
  fetch('/api/carplay/cert', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ action: 'issue', domain: domain, token: token })
  }).then(function (r) { return r.json(); }).then(function (x) {
    if (x && x.ok) {
      if (t) t.value = '';
      toast(x.msg || '正在申请证书');
      cpLoadCert();
    } else toast((x && x.msg) || '申请失败');
  }).catch(function () { toast('申请失败'); });
}

/* 从 DashPlay 设置页深链到指定页签: /#carplay 或 /#network */
function openPanelTab(which) {
  document.getElementById('mask').classList.add('open');
  document.getElementById('panel').classList.add('open');
  stab(which);
}
if (location.hash === '#carplay') openPanelTab('carplay');
else if (location.hash === '#network' || location.hash === '#net') openPanelTab('net');
