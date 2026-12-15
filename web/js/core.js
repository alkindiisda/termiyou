'use strict';
/* Shared utilities, state, API client, dialogs. */

const $ = (s, el = document) => el.querySelector(s);
const $$ = (s, el = document) => [...el.querySelectorAll(s)];
const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

const ICONS = {
  grid: '<rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/>',
  list: '<path d="M8 6h13M8 12h13M8 18h13M3.5 6h.01M3.5 12h.01M3.5 18h.01"/>',
  server: '<rect x="3" y="4" width="18" height="7" rx="2"/><rect x="3" y="13" width="18" height="7" rx="2"/><path d="M7 7.5h.01M7 16.5h.01M11 7.5h6M11 16.5h6"/>',
  key: '<circle cx="8" cy="15" r="4"/><path d="M11 12l8-8M16 7l2.5 2.5M14 9l2 2"/>',
  forward: '<path d="M4 8h13M13 4l4 4-4 4M20 16H7M11 12l-4 4 4 4"/>',
  code: '<path d="M8 7l-5 5 5 5M16 7l5 5-5 5M13.5 5l-3 14"/>',
  shield: '<path d="M12 3l8 3v6c0 4.5-3.4 8.2-8 9-4.6-.8-8-4.5-8-9V6z"/><path d="M9 12l2 2 4-4"/>',
  clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>',
  gear: '<circle cx="12" cy="12" r="3"/><path d="M12 2.5v3M12 18.5v3M2.5 12h3M18.5 12h3M5.3 5.3l2.1 2.1M16.6 16.6l2.1 2.1M5.3 18.7l2.1-2.1M16.6 7.4l2.1-2.1"/>',
  folder: '<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>',
  folderPlus: '<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/><path d="M12 10v6M9 13h6"/>',
  file: '<path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5"/>',
  plus: '<path d="M12 5v14M5 12h14"/>',
  x: '<path d="M6 6l12 12M18 6L6 18"/>',
  columns: '<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M12 4v16"/>',
  search: '<circle cx="11" cy="11" r="7"/><path d="M20 20l-4-4"/>',
  edit: '<path d="M4 20h4L19 9l-4-4L4 16z"/><path d="M13.5 6.5l4 4"/>',
  trash: '<path d="M4 7h16M10 11v6M14 11v6M9 7V4h6v3M6 7l1 13h10l1-13"/>',
  terminal: '<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M7 9l3 3-3 3M13 15h4"/>',
  copy: '<rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V6a2 2 0 0 1 2-2h8"/>',
  upload: '<path d="M12 16V4M7 9l5-5 5 5M4 20h16"/>',
  download: '<path d="M12 4v12M7 11l5 5 5-5M4 20h16"/>',
  refresh: '<path d="M20 12a8 8 0 1 1-2.3-5.6M20 4v5h-5"/>',
  up: '<path d="M12 19V5M5 12l7-7 7 7"/>',
  right: '<path d="M5 12h14M13 6l6 6-6 6"/>',
  left: '<path d="M19 12H5M11 6l-6 6 6 6"/>',
  chevron: '<path d="M9 6l6 6-6 6"/>',
  chevDown: '<path d="M6 9l6 6 6-6"/>',
  play: '<path d="M7 4l13 8-13 8z"/>',
  stop: '<rect x="6" y="6" width="12" height="12" rx="2"/>',
  user: '<circle cx="12" cy="8" r="4"/><path d="M4 21c0-4 3.6-7 8-7s8 3 8 7"/>',
  eye: '<path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12z"/><circle cx="12" cy="12" r="3"/>',
  link: '<path d="M10 14a4 4 0 0 0 5.7 0l3-3a4 4 0 0 0-5.7-5.7l-1 1M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7l1-1"/>',
  lock: '<rect x="4" y="11" width="16" height="10" rx="2"/><path d="M8 11V7a4 4 0 0 1 8 0v4"/>',
  logout: '<path d="M15 4h4a1 1 0 0 1 1 1v14a1 1 0 0 1-1 1h-4M10 17l5-5-5-5M15 12H3"/>',
  more: '<circle cx="5" cy="12" r="1.3"/><circle cx="12" cy="12" r="1.3"/><circle cx="19" cy="12" r="1.3"/>',
  zap: '<path d="M13 2L4 14h7l-1 8 9-12h-7z"/>',
  sidebar: '<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M15 4v16"/>',
  hidden: '<path d="M3 3l18 18M10.6 6.1A10 10 0 0 1 12 6c6.5 0 10 6 10 6a17 17 0 0 1-3.1 3.7M6.6 6.6A17 17 0 0 0 2 12s3.5 6 10 6a10 10 0 0 0 4.4-1"/>',
  tag: '<path d="M3 12V4a1 1 0 0 1 1-1h8l9 9-9 9z"/><circle cx="8" cy="8" r="1.4"/>',
};
const ic = (name, size = 18) =>
  `<svg class="ic" viewBox="0 0 24 24" width="${size}" height="${size}" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">${ICONS[name] || ''}</svg>`;
function hydrateIcons(root = document) {
  $$('[data-icon]', root).forEach((el) => { el.outerHTML = ic(el.dataset.icon, +el.dataset.size || 18); });
}

const COLORS = ['#5b7cfa', '#3ccf8e', '#e8615b', '#f2b84b', '#b464e8', '#28b5d6', '#e66fa8', '#7d8597', '#e08a3c', '#2fa37a'];

/* Terminal color schemes (xterm.js ITheme). */
const TERM_THEMES = {
  termiyou: { name: 'Termiyou Dark', background: '#1c1f26', foreground: '#e3e6ee', cursor: '#5b7cfa', selectionBackground: '#3a4566',
    black: '#272b35', red: '#ef5b6b', green: '#3ccf8e', yellow: '#f2b84b', blue: '#5b9cfa', magenta: '#b464e8', cyan: '#3cc8d8', white: '#d5d9e2',
    brightBlack: '#5f6577', brightRed: '#ff7d8a', brightGreen: '#68e3ab', brightYellow: '#ffd27a', brightBlue: '#82b4ff', brightMagenta: '#cf8cf5', brightCyan: '#6fe0ec', brightWhite: '#ffffff' },
  dracula: { name: 'Dracula', background: '#282a36', foreground: '#f8f8f2', cursor: '#f8f8f2', selectionBackground: '#44475a',
    black: '#21222c', red: '#ff5555', green: '#50fa7b', yellow: '#f1fa8c', blue: '#bd93f9', magenta: '#ff79c6', cyan: '#8be9fd', white: '#f8f8f2',
    brightBlack: '#6272a4', brightRed: '#ff6e6e', brightGreen: '#69ff94', brightYellow: '#ffffa5', brightBlue: '#d6acff', brightMagenta: '#ff92df', brightCyan: '#a4ffff', brightWhite: '#ffffff' },
  solarized: { name: 'Solarized Dark', background: '#002b36', foreground: '#93a1a1', cursor: '#93a1a1', selectionBackground: '#073642',
    black: '#073642', red: '#dc322f', green: '#859900', yellow: '#b58900', blue: '#268bd2', magenta: '#d33682', cyan: '#2aa198', white: '#eee8d5',
    brightBlack: '#586e75', brightRed: '#cb4b16', brightGreen: '#93a1a1', brightYellow: '#839496', brightBlue: '#839496', brightMagenta: '#6c71c4', brightCyan: '#93a1a1', brightWhite: '#fdf6e3' },
  nord: { name: 'Nord', background: '#2e3440', foreground: '#d8dee9', cursor: '#d8dee9', selectionBackground: '#434c5e',
    black: '#3b4252', red: '#bf616a', green: '#a3be8c', yellow: '#ebcb8b', blue: '#81a1c1', magenta: '#b48ead', cyan: '#88c0d0', white: '#e5e9f0',
    brightBlack: '#4c566a', brightRed: '#bf616a', brightGreen: '#a3be8c', brightYellow: '#ebcb8b', brightBlue: '#81a1c1', brightMagenta: '#b48ead', brightCyan: '#8fbcbb', brightWhite: '#eceff4' },
  monokai: { name: 'Monokai', background: '#272822', foreground: '#f8f8f2', cursor: '#f8f8f0', selectionBackground: '#49483e',
    black: '#272822', red: '#f92672', green: '#a6e22e', yellow: '#f4bf75', blue: '#66d9ef', magenta: '#ae81ff', cyan: '#a1efe4', white: '#f8f8f2',
    brightBlack: '#75715e', brightRed: '#f92672', brightGreen: '#a6e22e', brightYellow: '#f4bf75', brightBlue: '#66d9ef', brightMagenta: '#ae81ff', brightCyan: '#a1efe4', brightWhite: '#f9f8f5' },
  light: { name: 'Paper Light', background: '#fbfbfc', foreground: '#2b2f3a', cursor: '#5b7cfa', selectionBackground: '#cfd8ff',
    black: '#2b2f3a', red: '#d23f4f', green: '#23905f', yellow: '#b07d12', blue: '#3b63d6', magenta: '#9446c4', cyan: '#18899a', white: '#cfd3dc',
    brightBlack: '#6c7286', brightRed: '#e5586a', brightGreen: '#2fb07a', brightYellow: '#c8961f', brightBlue: '#5b7cfa', brightMagenta: '#ad62dc', brightCyan: '#25a2b4', brightWhite: '#ffffff' },
};

/* ---------- global state ---------- */
const S = {
  hosts: [], groups: [], keys: [], identities: [], snippets: [], forwards: [], knownhosts: [], history: [], commands: [], shares: [],
  settings: {}, info: {}, fwdStatus: {}, hostStatus: {}, statusAt: 0,
  section: 'hosts', groupId: '', search: '', tag: '',
  layout: localStorage.getItem('termiyou.layout') || 'grid',
  tab: 'vault',
};
const byId = (list, id) => list.find((x) => x.id === id);

/* ---------- API ---------- */
async function api(method, url, body) {
  const opts = { method, headers: { 'X-Termiyou': '1' } };
  if (body !== undefined) {
    if (body instanceof FormData || typeof body === 'string') opts.body = body;
    else { opts.headers['Content-Type'] = 'application/json'; opts.body = JSON.stringify(body); }
  }
  const res = await fetch(url, opts);
  const text = await res.text();
  let data = null;
  try { data = text ? JSON.parse(text) : null; } catch { data = text; }
  if (!res.ok) {
    if (res.status === 401 && data && data.code === 'auth') showLogin();
    if (res.status === 401 && data && data.code === 'login') showAuth({ setupRequired: false, tab: 'login' });
    const err = new Error((data && data.error) || res.statusText);
    err.status = res.status; err.data = data;
    throw err;
  }
  return data;
}

/* Run an SSH-backed request, prompting for host key trust / password as needed. */
async function withSSH(fn) {
  const extra = { accept: [], password: '' };
  for (let i = 0; i < 8; i++) {
    try { return await fn(extra); } catch (e) {
      const code = e.data && e.data.code;
      if (code === 'hostkey') {
        if (!(await hostKeyDialog(e.data.hostkey))) throw new Error('Host key not accepted');
        extra.accept.push(e.data.hostkey.fingerprint);
        continue;
      }
      if (code === 'password') {
        const pw = await promptDialog({ title: 'Password required', label: e.data.prompt || 'Password', type: 'password' });
        if (pw == null) throw new Error('Canceled');
        extra.password = pw;
        continue;
      }
      throw e;
    }
  }
  throw new Error('Too many attempts');
}

/* ---------- UI helpers ---------- */
function toast(msg, type = '') {
  const el = document.createElement('div');
  el.className = 'toast ' + type;
  el.textContent = msg;
  $('#toasts').append(el);
  setTimeout(() => el.remove(), type === 'error' ? 6000 : 3200);
}
const toastErr = (e) => { if (e && e.message !== 'Canceled') toast(e.message || String(e), 'error'); };

function modal({ title, body = '', buttons = [{ label: 'OK', value: true, primary: true }], width, onOpen }) {
  return new Promise((resolve) => {
    const root = document.createElement('div');
    root.className = 'modal-backdrop';
    root.innerHTML = `<div class="modal" style="${width ? `width:${width}px` : ''}">
      <div class="modal-head"><h3>${esc(title)}</h3><button class="icon-btn" data-close>${ic('x')}</button></div>
      <div class="modal-body">${body}</div>
      <div class="modal-foot">${buttons.map((b, i) => `<button class="btn ${b.primary ? 'primary' : ''} ${b.danger ? 'danger solid' : ''}" data-i="${i}">${esc(b.label)}</button>`).join('')}</div></div>`;
    let done = false;
    const close = (v) => { if (done) return; done = true; root.remove(); document.removeEventListener('keydown', onKey, true); resolve(v); };
    const press = async (b) => {
      let v = b.value;
      if (typeof v === 'function') { v = await v(root); if (v === undefined) return; }
      close(v);
    };
    const onKey = (e) => {
      if (e.key === 'Escape') { e.stopPropagation(); close(null); }
      if (e.key === 'Enter' && e.target.tagName !== 'TEXTAREA') {
        const b = buttons.find((x) => x.primary);
        if (b) { e.preventDefault(); press(b); }
      }
    };
    document.addEventListener('keydown', onKey, true);
    root.addEventListener('mousedown', (e) => { if (e.target === root) close(null); });
    root.addEventListener('click', (e) => {
      if (e.target.closest('[data-close]')) return close(null);
      const b = e.target.closest('[data-i]');
      if (b) press(buttons[+b.dataset.i]);
    });
    $('#modalRoot').append(root);
    if (onOpen) onOpen(root, close);
    const f = root.querySelector('input:not([type=checkbox]), textarea, select');
    if (f) setTimeout(() => f.focus(), 20);
  });
}

function confirmDialog(title, message, { okLabel = 'Delete', danger = true } = {}) {
  return modal({ title, body: `<p>${esc(message)}</p>`, buttons: [{ label: 'Cancel', value: false }, { label: okLabel, value: true, primary: !danger, danger }] })
    .then((v) => v === true);
}

function promptDialog({ title, label = '', value = '', type = 'text', placeholder = '', okLabel = 'OK' }) {
  return modal({
    title,
    body: `<label class="field"><span>${esc(label)}</span><input type="${type}" value="${esc(value)}" placeholder="${esc(placeholder)}" autocomplete="off"></label>`,
    buttons: [{ label: 'Cancel', value: null }, { label: okLabel, primary: true, value: (r) => r.querySelector('input').value }],
  });
}

function hostKeyDialog(hk) {
  const changed = hk.changed;
  return modal({
    title: changed ? 'Host key has CHANGED' : 'Unknown host',
    body: `<p>${changed
      ? `The host key for <b>${esc(hk.host)}</b> differs from the one saved. This could mean someone is intercepting the connection.`
      : `The authenticity of <b>${esc(hk.host)}</b> can't be established. Verify the fingerprint before continuing.`}</p>
      ${changed ? `<div class="muted" style="font-size:12px">Saved fingerprint</div><pre class="out mono">${esc(hk.oldFingerprint)}</pre>` : ''}
      <div class="muted" style="font-size:12px">${esc(hk.keyType)} fingerprint</div><pre class="out mono">${esc(hk.fingerprint)}</pre>`,
    buttons: [{ label: 'Cancel', value: false }, { label: changed ? 'Replace and continue' : 'Trust and continue', value: true, primary: !changed, danger: changed }],
  }).then((v) => v === true);
}

function ctxMenu(x, y, items) {
  const m = $('#ctxMenu');
  m.innerHTML = items.map((it, i) => it === '-' ? '<hr>' : `<button data-i="${i}" class="${it.danger ? 'danger' : ''}">${it.icon ? ic(it.icon, 16) : ''}<span>${esc(it.label)}</span></button>`).join('');
  m.classList.remove('hidden');
  const r = m.getBoundingClientRect();
  m.style.left = Math.max(8, Math.min(x, innerWidth - r.width - 8)) + 'px';
  m.style.top = Math.max(8, Math.min(y, innerHeight - r.height - 8)) + 'px';
  m.onclick = (e) => {
    const b = e.target.closest('[data-i]');
    if (!b) return;
    m.classList.add('hidden');
    items[+b.dataset.i].action();
  };
}
document.addEventListener('mousedown', (e) => { if (!e.target.closest('#ctxMenu')) $('#ctxMenu').classList.add('hidden'); });
addEventListener('blur', () => $('#ctxMenu').classList.add('hidden'));

const isNarrow = () => matchMedia('(max-width: 900px)').matches;

/* Long-press (touch) opens the same menu a right-click does. iOS never fires contextmenu on touch and
   Android fires it unreliably, so a synthetic contextmenu is dispatched after 500 ms and native
   touch-originated ones are swallowed to avoid opening the menu twice. */
(function initLongPress() {
  const SEL = '.card.host, .card.group, .tab.session, .sftp-list';
  let timer = null; let fired = false; let sx = 0; let sy = 0; let lastTouch = 0;
  const cancel = () => { clearTimeout(timer); timer = null; };
  document.addEventListener('touchstart', (e) => {
    lastTouch = Date.now(); fired = false; cancel();
    if (e.touches.length !== 1) return;
    const t = e.touches[0];
    const target = e.target.closest ? e.target.closest(SEL) : null;
    if (!target || e.target.closest('[data-act="sftp-host"], [data-act="edit-host"], [data-act="edit-group"], .close')) return;
    sx = t.clientX; sy = t.clientY;
    timer = setTimeout(() => {
      timer = null; fired = true;
      if (navigator.vibrate) { try { navigator.vibrate(15); } catch { /* ignore */ } }
      const el = document.elementFromPoint(sx, sy) || target;
      el.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: sx, clientY: sy, button: 2 }));
    }, 500);
  }, { passive: true });
  document.addEventListener('touchmove', (e) => {
    if (!timer) return;
    const t = e.touches[0];
    if (Math.abs(t.clientX - sx) > 10 || Math.abs(t.clientY - sy) > 10) cancel();
  }, { passive: true });
  document.addEventListener('touchend', (e) => {
    cancel();
    if (fired) { fired = false; if (e.cancelable) e.preventDefault(); } // no click / mousedown after a long-press
  });
  document.addEventListener('touchcancel', cancel, { passive: true });
  document.addEventListener('contextmenu', (e) => {
    if (e.isTrusted && Date.now() - lastTouch < 1500 && e.target.closest && e.target.closest(SEL)) { e.preventDefault(); e.stopImmediatePropagation(); }
  }, true);
})();

function fmtSize(n) {
  if (n == null) return '';
  const u = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
  return (i ? n.toFixed(n < 10 ? 1 : 0) : n) + ' ' + u[i];
}
function fmtDate(s) {
  if (!s) return '';
  const d = new Date(s);
  return d.toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' }) + ', ' + d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });
}
function fmtAgo(s) {
  const sec = (Date.now() - new Date(s)) / 1000;
  if (sec < 60) return 'just now';
  if (sec < 3600) return Math.floor(sec / 60) + ' min ago';
  if (sec < 86400) return Math.floor(sec / 3600) + ' h ago';
  return fmtDate(s);
}
function fmtDuration(ms) {
  const s = Math.max(0, Math.round(ms / 1000));
  if (s < 60) return s + 's';
  if (s < 3600) return Math.floor(s / 60) + 'm ' + (s % 60) + 's';
  return Math.floor(s / 3600) + 'h ' + Math.floor((s % 3600) / 60) + 'm';
}
function copyText(t) {
  navigator.clipboard.writeText(t).then(() => toast('Copied to clipboard', 'ok'), () => toast('Clipboard unavailable', 'error'));
}
function readFileText(accept = '') {
  return new Promise((resolve) => {
    const inp = document.createElement('input');
    inp.type = 'file'; inp.accept = accept;
    inp.onchange = () => { const f = inp.files[0]; if (!f) return resolve(null); f.text().then(resolve); };
    inp.click();
  });
}
function hostColor(h) {
  if (h.color) return h.color;
  const g = byId(S.groups, h.groupId);
  if (g && g.color) return g.color;
  let x = 0;
  for (const c of h.id || h.label || '') x = (x * 31 + c.charCodeAt(0)) >>> 0;
  return COLORS[x % COLORS.length];
}
/* Username shown on host cards, resolved the same way the server does. */
function effectiveUser(h) {
  if (h.username) return h.username;
  const idn = byId(S.identities, h.identityId);
  if (idn && idn.username) return idn.username;
  let g = byId(S.groups, h.groupId);
  const seen = new Set();
  while (g && !seen.has(g.id)) {
    seen.add(g.id);
    if (g.username) return g.username;
    const gi = byId(S.identities, g.identityId);
    if (gi && gi.username) return gi.username;
    g = byId(S.groups, g.parentId);
  }
  return '';
}

/* ---------- passkey unlock (WebAuthn + PRF) ----------
   A passkey is a real WebAuthn credential. The server verifies the signed
   registration and every login assertion. The PRF output of the passkey is a
   32 byte secret the server wraps the master with, so a login needs both.
   Devices without PRF cannot use it and keep using the key. An RP ID must be a
   domain name, so passkeys do not work on IP addresses. */
const PASSKEY_NO_PRF = 'This device does not support passkey unlock. Keep using your key.';
const PASSKEY_NO_DOMAIN = 'Passkeys need a domain name over HTTPS. They do not work on an IP address. Use your key.';
const hostIsIP = () => /^\d{1,3}(\.\d{1,3}){3}$/.test(location.hostname) || location.hostname.includes(':') || location.hostname.includes('[');
/* The apps (server reports capabilities.passkeys === false) hide passkeys. */
let passkeysOff = false;
const setPasskeysOff = (caps) => { passkeysOff = !!caps && caps.passkeys === false; };
const passkeySupported = () => !passkeysOff && !!(window.PublicKeyCredential && window.isSecureContext && navigator.credentials) && !hostIsIP();
const b64uEnc = (buf) => btoa(String.fromCharCode(...new Uint8Array(buf))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
const b64uDec = (s) => Uint8Array.from(atob(s.replace(/-/g, '+').replace(/_/g, '/')), (c) => c.charCodeAt(0));
const hexOf = (buf) => [...new Uint8Array(buf)].map((b) => b.toString(16).padStart(2, '0')).join('');
async function passkeySalt() { return crypto.subtle.digest('SHA-256', new TextEncoder().encode('termiyou-passkey-v1')); }

/* Reads the PRF output of a credential, or null when the authenticator has none. */
async function passkeyPrf(idB64u) {
  const cred = await navigator.credentials.get({
    publicKey: {
      challenge: crypto.getRandomValues(new Uint8Array(32)),
      rpId: location.hostname,
      allowCredentials: [{ type: 'public-key', id: b64uDec(idB64u) }],
      userVerification: 'required',
      timeout: 60000,
      extensions: { prf: { eval: { first: await passkeySalt() } } },
    },
  });
  const r = cred && cred.getClientExtensionResults().prf;
  return r && r.results && r.results.first ? hexOf(r.results.first) : null;
}

/* Creates a platform passkey. Returns the id, the PRF secret and the signed
   registration response; throws PASSKEY_NO_PRF without PRF. */
async function createPasskey(email) {
  if (hostIsIP()) throw new Error(PASSKEY_NO_DOMAIN);
  if (!passkeySupported()) throw new Error(PASSKEY_NO_PRF);
  const o = await api('POST', '/api/account/passkeys/options', {});
  const cred = await navigator.credentials.create({
    publicKey: {
      rp: { name: 'Termiyou', id: location.hostname },
      user: { id: b64uDec(o.user.id), name: o.user.name || email, displayName: o.user.name || email },
      challenge: b64uDec(o.challenge),
      pubKeyCredParams: [{ type: 'public-key', alg: -7 }, { type: 'public-key', alg: -257 }],
      excludeCredentials: ((o && o.exclude) || []).map((c) => ({ type: 'public-key', id: b64uDec(c.id) })),
      authenticatorSelection: { authenticatorAttachment: 'platform', userVerification: 'required', residentKey: 'preferred' },
      attestation: 'none',
      timeout: 60000,
      extensions: { prf: { eval: { first: await passkeySalt() } } },
    },
  });
  if (!cred) throw new Error('Passkey creation was cancelled');
  const prf = cred.getClientExtensionResults().prf;
  if (!prf || !prf.enabled) throw new Error(PASSKEY_NO_PRF);
  const id = b64uEnc(cred.rawId);
  const secret = prf.results && prf.results.first ? hexOf(prf.results.first) : await passkeyPrf(id);
  if (!secret) throw new Error(PASSKEY_NO_PRF);
  return {
    id, secret, challenge: o.challenge,
    clientDataJSON: b64uEnc(cred.response.clientDataJSON),
    attestationObject: b64uEnc(cred.response.attestationObject),
  };
}

/* Asks the device for a passkey of the account and returns the id, the PRF
   secret and the signed assertion. */
async function passkeyAssert(email) {
  if (hostIsIP()) throw new Error(PASSKEY_NO_DOMAIN);
  const o = await api('POST', '/api/auth/passkey/options', { email });
  const creds = (o && o.credentials) || [];
  if (!creds.length) throw new Error('No passkey for this email on this server. Use your key.');
  const cred = await navigator.credentials.get({
    publicKey: {
      challenge: b64uDec(o.challenge),
      rpId: location.hostname,
      allowCredentials: creds.map((c) => ({ type: 'public-key', id: b64uDec(c.id) })),
      userVerification: 'required',
      timeout: 60000,
      extensions: { prf: { eval: { first: await passkeySalt() } } },
    },
  });
  const r = cred && cred.getClientExtensionResults().prf;
  if (!r || !r.results || !r.results.first) throw new Error(PASSKEY_NO_PRF);
  return {
    id: b64uEnc(cred.rawId), secret: hexOf(r.results.first), challenge: o.challenge,
    clientDataJSON: b64uEnc(cred.response.clientDataJSON),
    authenticatorData: b64uEnc(cred.response.authenticatorData),
    signature: b64uEnc(cred.response.signature),
  };
}

async function passkeyLogin(email) {
  const a = await passkeyAssert(email);
  await api('POST', '/api/auth/passkey/login', { email, ...a });
}
async function enrollPasskey(email, name, key) {
  const c = await createPasskey(email);
  await api('POST', '/api/account/passkeys', { key, name, ...c });
  try { localStorage.setItem('termiyou_passkey_email', email); } catch (e) { /* storage may be blocked */ }
}
