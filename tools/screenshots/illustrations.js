'use strict';
/* Draws docs/assets/ui-overview.svg, terminal-demo.svg, sftp.svg and mobile.svg from
   the real UI: the same layout sizes and colours as web/app.css, the icon
   paths from web/js/core.js, and the sample data that server.js serves.
   Re-run after changing the UI:

     node tools/screenshots/illustrations.js

   For pixel-exact PNG screenshots of the running UI use capture.js. */
const fs = require('fs');
const path = require('path');
const demo = require('./server.js');

const ROOT = path.join(__dirname, '..', '..');
// --at SECONDS writes a static frame of the terminal animation to stdout instead.
const AT = process.argv.includes('--at') ? +process.argv[process.argv.indexOf('--at') + 1] : null;
const OUT = path.join(ROOT, 'docs', 'assets');
const core = fs.readFileSync(path.join(ROOT, 'web', 'js', 'core.js'), 'utf8');

// Theme "dark" from web/app.css and "Termiyou Dark" from web/js/core.js.
const C = {
  bg: '#1c1f26', bg2: '#232731', bg3: '#2b303c', bg4: '#343a48', sidebar: '#16181e', tabbar: '#121419',
  border: '#2e3340', text: '#e7e9ef', muted: '#8d93a5', faint: '#5f6577', accent: '#5b7cfa',
  accentSoft: 'rgba(91,124,250,.16)', ok: '#3ccf8e', input: '#1a1d23',
  term: { fg: '#e3e6ee', brightGreen: '#68e3ab', brightBlue: '#82b4ff', green: '#3ccf8e', cursor: '#5b7cfa' },
};
const COLORS = JSON.parse(/const COLORS = (\[[^\]]+\])/.exec(core)[1].replace(/'/g, '"'));
const ICONS = {};
for (const m of core.matchAll(/^\s+(\w+): '(<[^']+)',?$/gm)) ICONS[m[1]] = m[2];

const esc = (s) => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
const icon = (name, x, y, size, color) => `<g transform="translate(${x} ${y}) scale(${size / 24})" fill="none" stroke="${color}" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">${ICONS[name]}</g>`;
const text = (x, y, s, { size = 13, fill = C.text, weight = 400, anchor = 'start', mono = false, extra = '' } = {}) =>
  `<text x="${x}" y="${y}" font-size="${size}" fill="${fill}" font-weight="${weight}" text-anchor="${anchor}"${mono ? ' class="mono"' : ''}${extra}>${esc(s)}</text>`;
const brandMark = (x, y) => `<rect x="${x}" y="${y}" width="26" height="26" rx="7" fill="${C.accent}"/><path transform="translate(${x} ${y}) scale(${26 / 32})" d="M9 11l6 5-6 5M17 22h7" stroke="#fff" stroke-width="2.6" fill="none" stroke-linecap="round" stroke-linejoin="round"/>`;
const STYLE = `<style>text{font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Inter,Roboto,sans-serif}.mono{font-family:Menlo,Consolas,"DejaVu Sans Mono",monospace}</style>`;

const byId = (list, id) => list.find((x) => x.id === id);
function hostColor(h) {
  if (h.color) return h.color;
  const g = byId(demo.groups, h.groupId);
  if (g && g.color) return g.color;
  let x = 0;
  for (const c of h.id || h.label || '') x = (x * 31 + c.charCodeAt(0)) >>> 0;
  return COLORS[x % COLORS.length];
}
function effectiveUser(h) {
  if (h.username) return h.username;
  const g = byId(demo.groups, h.groupId);
  return (g && g.username) || '';
}

/* App chrome: tab bar with the fixed Vault and SFTP tabs and session tabs. */
function tabbar(W, active, sessions) {
  let s = `<rect x="0" y="0" width="${W}" height="40" fill="${C.tabbar}"/><rect x="0" y="39" width="${W}" height="1" fill="${C.border}"/>`;
  let x = 0;
  const tab = (label, ic, on, dot) => {
    const w = 30 + label.length * 7.4 + (ic ? 22 : 0) + (dot ? 36 : 0);
    if (on) s += `<rect x="${x}" y="0" width="${w}" height="39" fill="${C.bg}"/>`;
    let tx = x + 14;
    if (ic) { s += icon(ic, tx, 12, 16, on ? C.text : C.muted); tx += 24; }
    if (dot) { s += `<circle cx="${tx + 4}" cy="20" r="4" fill="${C.ok}"/>`; tx += 16; }
    s += text(tx, 25, label, { fill: on ? C.text : C.muted, weight: 500 });
    if (dot) s += icon('x', x + w - 23, 13, 14, C.muted);
    s += `<rect x="${x + w}" y="8" width="1" height="24" fill="${C.border}"/>`;
    x += w;
  };
  tab('Vault', 'grid', active === 'vault');
  tab('SFTP', 'folder', active === 'sftp');
  for (const [label, on] of sessions) tab(label, null, on, true); // session tabs: status dot, label, close
  s += icon('plus', x + 12, 12, 16, C.muted);
  return s;
}

/* ---------- ui-overview.svg: Vault, Hosts section ---------- */
function overview() {
  const W = 1280, H = 520, SB = 220;
  let s = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${W} ${H}" width="${W}" height="${H}" role="img" aria-label="Termiyou Hosts view drawn from the real UI with sample data: tab bar, sidebar, search, groups and host cards">${STYLE}`;
  s += `<clipPath id="r"><rect width="${W}" height="${H}" rx="12"/></clipPath><g clip-path="url(#r)">`;
  s += `<rect width="${W}" height="${H}" fill="${C.bg}"/>`;
  s += tabbar(W, 'vault', [['web-01', false], ['db-01', false]]);
  // Sidebar.
  s += `<rect x="0" y="40" width="${SB}" height="${H - 40}" fill="${C.sidebar}"/><rect x="${SB - 1}" y="40" width="1" height="${H - 40}" fill="${C.border}"/>`;
  s += brandMark(18, 56) + text(54, 75, 'Termiyou', { size: 15, weight: 700 });
  const nav = [['server', 'Hosts'], ['key', 'Keychain'], ['forward', 'Port Forwarding'], ['code', 'Snippets'], ['shield', 'Known Hosts'], ['link', 'Shares'], ['clock', 'Logs']];
  nav.forEach(([ic, label], i) => {
    const y = 100 + i * 38;
    if (i === 0) s += `<rect x="10" y="${y}" width="${SB - 20}" height="36" rx="8" fill="${C.accentSoft}"/>`;
    s += icon(ic, 20, y + 9, 18, i === 0 ? C.accent : C.muted) + text(49, y + 23, label, { fill: i === 0 ? C.text : C.muted, weight: 500 });
  });
  [['gear', 'Settings'], ['logout', 'Log out']].forEach(([ic, label], i) => {
    const y = H - 92 + i * 38;
    s += icon(ic, 20, y + 9, 18, C.muted) + text(49, y + 23, label, { fill: C.muted, weight: 500 });
  });
  // Toolbar.
  const X = SB + 22, CW = W - SB - 44;
  s += `<rect x="${SB}" y="104" width="${W - SB}" height="1" fill="${C.border}"/>`;
  s += `<rect x="${X}" y="54" width="720" height="36" rx="9" fill="${C.input}" stroke="${C.border}"/>` + icon('search', X + 12, 64, 16, C.muted);
  s += text(X + 36, 77, 'Find a host or ssh user@hostname -p port', { fill: C.faint });
  const bx = W - 22 - 60 - 4 - 150;
  s += `<rect x="${bx}" y="55" width="118" height="34" rx="8" fill="${C.accent}"/>` + icon('plus', bx + 14, 64, 16, '#fff') + text(bx + 37, 77, 'New Host', { fill: '#fff', weight: 600 });
  s += `<rect x="${bx + 118}" y="55" width="32" height="34" rx="0" fill="${C.accent}"/><rect x="${bx + 118}" y="55" width="1" height="34" fill="rgba(255,255,255,.18)"/>` + icon('chevDown', bx + 126, 64, 16, '#fff');
  s += `<rect x="${W - 86}" y="57" width="30" height="30" rx="7" fill="${C.accentSoft}"/>` + icon('grid', W - 78, 65, 14, C.accent) + icon('list', W - 46, 65, 14, C.muted);
  // Tag chips.
  let y = 123, cx = X;
  const tags = [...new Set(demo.hosts.flatMap((h) => h.tags || []))].sort();
  for (const t of tags) {
    const w = 34 + t.length * 6.6;
    s += `<rect x="${cx}" y="${y}" width="${w}" height="24" rx="12" fill="${C.bg3}"/>` + icon('tag', cx + 10, y + 6, 12, C.muted) + text(cx + 27, y + 16, t, { size: 12, fill: C.muted });
    cx += w + 6;
  }
  // Grid geometry: repeat(auto-fill, minmax(250px, 1fr)), gap 12.
  const cols = Math.floor((CW + 12) / 262), cardW = (CW - 12 * (cols - 1)) / cols, cardH = 64;
  const section = (label, n, refresh = false) => {
    y += 22;
    s += text(X, y, label.toUpperCase(), { size: 12, weight: 700, fill: C.muted, extra: ' letter-spacing="0.7"' }) + text(X + label.length * 9 + 8, y, String(n), { size: 12, weight: 600, fill: C.faint });
    if (refresh) s += icon('refresh', X + label.length * 9 + 26, y - 11, 14, C.muted); // "Check host status"
    y += 12;
  };
  const card = (i, avatarColor, ic, title, sub, dot, tagList = []) => {
    const x = X + (i % cols) * (cardW + 12), cy = y + Math.floor(i / cols) * (cardH + 12);
    s += `<rect x="${x}" y="${cy}" width="${cardW}" height="${cardH}" rx="11" fill="${C.bg2}" stroke="${C.border}"/>`;
    s += `<rect x="${x + 14}" y="${cy + 13}" width="38" height="38" rx="9" fill="${avatarColor}"/>` + icon(ic, x + 23, cy + 22, 20, '#fff');
    let tx = x + 64;
    if (dot) { s += `<circle cx="${tx + 4}" cy="${cy + 26}" r="4" fill="${C.ok}"/>`; tx += 15; }
    s += text(tx, cy + 30, title, { weight: 600 });
    s += text(x + 64, cy + 47, sub, { size: 12, fill: C.muted });
    let gx = x + 64 + sub.length * 5.9 + 6;
    for (const t of tagList.slice(0, 3)) { const w = 14 + t.length * 6; s += `<rect x="${gx}" y="${cy + 36}" width="${w}" height="15" rx="7.5" fill="${C.bg4}"/>` + text(gx + 7, cy + 47, t, { size: 11, fill: C.muted }); gx += w + 4; }
  };
  y += 24;
  section('Groups', demo.groups.length);
  demo.groups.forEach((g, i) => {
    const n = demo.hosts.filter((h) => h.groupId === g.id).length;
    card(i, g.color || C.bg4, 'folder', g.label, `${n} host${n === 1 ? '' : 's'}`, false);
  });
  y += Math.ceil(demo.groups.length / cols) * (cardH + 12) + 14;
  const top = demo.hosts.filter((h) => !h.groupId);
  section('Hosts', top.length, true);
  top.forEach((h, i) => card(i, hostColor(h), 'server', h.label, ['ssh', effectiveUser(h)].filter(Boolean).join(', '), true, h.tags));
  y += Math.ceil(top.length / cols) * (cardH + 12) + 14;
  s += text(W - 22, H - 16, 'Drawn from the real UI (Hosts view) with sample data: documentation addresses, no real hosts', { size: 11, fill: C.faint, anchor: 'end' });
  s += '</g></svg>\n';
  return s;
}

/* ---------- terminal-demo.svg: a terminal tab with autocomplete ---------- */
function terminal() {
  const W = 900, H = 520, LH = 19, CH = 8.4, X0 = 16, Y0 = 66, T = 12; // T: loop length in seconds
  const NBSP = '\u00a0';
  // Every line gets textLength = chars * CH, so columns line up the same in
  // Menlo, DejaVu Sans Mono and Consolas.
  const line = (spans, y, x = X0) => {
    const n = spans.reduce((k, sp) => k + [...sp.t].length, 0);
    if (!n) return '';
    const body = spans.map((sp) => `<tspan fill="${sp.color}"${sp.bold ? ' font-weight="700"' : ''}>${esc(sp.t).replace(/ /g, NBSP)}</tspan>`).join('');
    return `<text x="${x}" y="${y}" font-size="14" class="mono" textLength="${(n * CH).toFixed(1)}" lengthAdjust="spacing">${body}</text>`;
  };
  // Visibility windows on one shared timeline (seconds from the loop start).
  const kf = [];
  const timed = (from, to, inner) => {
    if (AT !== null) return from <= AT && AT <= to ? inner : ''; // static frame for previews
    const name = `v${kf.length}`;
    const a = (from / T) * 100, b = (to / T) * 100;
    kf.push(`@keyframes ${name}{0%,${Math.max(a - 0.01, 0).toFixed(2)}%{opacity:0}${a.toFixed(2)}%,${b.toFixed(2)}%{opacity:1}${Math.min(b + 0.01, 100).toFixed(2)}%,100%{opacity:0}}`);
    return `<g style="opacity:0;animation:${name} ${T}s infinite">${inner}</g>`;
  };

  // Turn the scripted session (ANSI) into coloured spans per line.
  const lines = [[]];
  let color = C.term.fg, bold = false;
  const raw = demo.SESSION.map(([, out]) => out).join('');
  for (const part of raw.split(/(\x1b\[[0-9;]*m)/)) {
    const m = /^\x1b\[([0-9;]*)m$/.exec(part);
    if (m) {
      const codes = m[1].split(';').map(Number);
      if (codes.includes(0) || m[1] === '') { color = C.term.fg; bold = false; }
      if (codes.includes(1)) bold = true;
      if (codes.includes(32)) color = bold ? C.term.brightGreen : C.term.green;
      if (codes.includes(34)) color = bold ? C.term.brightBlue : C.term.fg;
      continue;
    }
    part.replace(/\r/g, '').split('\n').forEach((c, i) => { if (i > 0) lines.push([]); if (c) lines[lines.length - 1].push({ t: c, color, bold }); });
  }
  const prompt = lines.pop(); // the last prompt, where the demo types
  const promptLen = prompt.reduce((k, sp) => k + sp.t.length, 0);
  const prefix = 'sudo sys';
  const suggestions = demo.commands.filter((c) => c.command.startsWith(prefix)).sort((a, b) => b.count - a.count).map((c) => c.command);
  const accepted = suggestions[0];
  const fg = (t) => ({ t, color: C.term.fg });
  const cursor = (y, col) => `<rect x="${(X0 + col * CH).toFixed(1)}" y="${y - 13}" width="${CH}" height="17" fill="${C.term.cursor}"/>`;

  let s = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${W} ${H}" width="${W}" height="${H}" role="img" aria-label="Terminal tab drawn from the real UI with sample data: a shell session on web-01 and the autocomplete popup suggesting earlier commands">${STYLE}`;
  let body = `<clipPath id="r"><rect width="${W}" height="${H}" rx="12"/></clipPath><g clip-path="url(#r)">`;
  body += `<rect width="${W}" height="${H}" fill="${C.bg}"/>`;
  body += tabbar(W, 'session', [['web-01', true], ['db-01', false]]);

  // Session output, a few lines at a time, visible until the loop restarts.
  const END = T - 0.4;
  let y = Y0, t = 0.2;
  lines.forEach((spans, i) => { body += timed(t, END, line(spans, y)); y += LH; if (i % 3 === 2) t += 0.3; });
  // Typing frames: prompt + the first k characters + cursor.
  const typeStart = t + 0.5, step = 0.18, popFrom = typeStart + prefix.length * step, popTo = popFrom + 2.6;
  for (let k = 0; k <= prefix.length; k++) {
    const from = k === 0 ? t : typeStart + (k - 1) * step;
    const to = k === prefix.length ? popTo : typeStart + k * step;
    body += timed(from, to, line([...prompt, fg(prefix.slice(0, k))], y) + cursor(y, promptLen + k));
  }
  // Autocomplete popup (.ac-popup / .ac-item in web/app.css) below the cursor.
  const px = X0 + promptLen * CH, py = y + 8;
  const pw = Math.max(...suggestions.map((c) => c.length)) * 7.3 + 30, ph = 8 + suggestions.length * 22;
  let pop = `<rect x="${px}" y="${py}" width="${pw}" height="${ph}" rx="8" fill="${C.bg2}" stroke="${C.border}"/>`;
  suggestions.forEach((cmd, i) => {
    const iy = py + 4 + i * 22;
    if (i === 0) pop += `<rect x="${px + 4}" y="${iy}" width="${pw - 8}" height="22" rx="5" fill="${C.accentSoft}"/>`;
    pop += `<text x="${px + 12}" y="${iy + 15}" font-size="12" class="mono" fill="${i === 0 ? C.text : C.muted}"><tspan font-weight="700">${esc(cmd.slice(0, prefix.length))}</tspan>${esc(cmd.slice(prefix.length)).replace(/ /g, NBSP)}</text>`;
  });
  body += timed(popFrom + 0.15, popTo, pop);
  // Tab accepts: the rest is typed in, then the command runs.
  body += timed(popTo, END, line([...prompt, fg(accepted)], y));
  const out = [
    [{ t: '● ', color: C.term.green }, fg('nginx.service - A high performance web server and a reverse proxy server')],
    [fg('     Active: '), { t: 'active (running)', color: C.term.brightGreen, bold: true }, fg(' since Mon 2026-11-09 07:22:15 UTC; 3 weeks ago')],
  ];
  out.forEach((spans, i) => { body += timed(popTo + 0.5, END, line(spans, y + LH * (i + 1))); });
  body += timed(popTo + 0.5, END, line(prompt, y + LH * 3) + cursor(y + LH * 3, promptLen));
  body += text(W - 16, H - 14, 'Drawn from the real UI with sample data: the session comes from tools/screenshots/server.js', { size: 11, fill: C.faint, anchor: 'end' });
  body += '</g></svg>\n';
  return s + `<style>${kf.join('')}</style>` + body;
}

/* ---------- sftp.svg: the dual-pane SFTP tab ---------- */
const fmtSize = (n) => { const u = ['B', 'KB', 'MB', 'GB', 'TB']; let i = 0; while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; } return (i ? n.toFixed(n < 10 ? 1 : 0) : n) + ' ' + u[i]; };
const fmtDate = (s) => { const d = new Date(s); return d.toLocaleDateString('en-US', { year: 'numeric', month: 'short', day: 'numeric', timeZone: 'UTC' }) + ', ' + d.toLocaleTimeString('en-US', { hour: '2-digit', minute: '2-digit', timeZone: 'UTC' }); };
const kindOf = (e) => (e.isDir ? 'Folder' : e.name.includes('.') ? e.name.split('.').pop().toUpperCase() + ' file' : 'File');
// Hidden files are off by default; folders first, then by name (as in sftp.js).
const visible = (entries) => entries.filter((e) => !e.name.startsWith('.')).sort((a, b) => (b.isDir - a.isDir) || a.name.localeCompare(b.name));

function sftpView() {
  const W = 1280, H = 600;
  let s = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${W} ${H}" width="${W}" height="${H}" role="img" aria-label="SFTP tab drawn from the real UI with sample data: web-01 on the left and nas on the right, with a selected release archive ready to copy across">${STYLE}`;
  s += `<clipPath id="r"><rect width="${W}" height="${H}" rx="12"/></clipPath><g clip-path="url(#r)"><rect width="${W}" height="${H}" fill="${C.bg}"/>`;
  s += tabbar(W, 'sftp', [['web-01', false]]);
  const PW = W / 2;
  demo.sftp.forEach((pane, i) => {
    const x0 = i * PW, h = byId(demo.hosts, pane.host);
    if (i === 0) s += `<rect x="${PW - 1}" y="40" width="1" height="${H - 40}" fill="${C.border}"/>`;
    // Head: host picker and actions.
    const lw = 56 + h.label.length * 7.6;
    s += `<rect x="${x0 + 10}" y="50" width="${lw}" height="34" rx="8" fill="${C.bg2}" stroke="${C.border}"/>`;
    s += `<rect x="${x0 + 16}" y="55" width="24" height="24" rx="6" fill="${hostColor(h)}"/>` + icon('server', x0 + 20, 59, 16, '#fff');
    s += text(x0 + 48, 72, h.label, { weight: 600 }) + icon('chevDown', x0 + lw - 10, 60, 14, C.muted);
    ['eye', 'folderPlus', 'upload', 'download', i === 0 ? 'right' : 'left', 'x'].forEach((ic, k, all) => {
      const bx = x0 + PW - 10 - (all.length - k) * 32;
      s += icon(ic, bx + 7, 59, 16, C.muted);
    });
    // Path row.
    s += icon('up', x0 + 17, 99, 16, C.muted) + icon('refresh', x0 + 49, 99, 16, C.muted);
    s += `<rect x="${x0 + 76}" y="92" width="${PW - 86}" height="30" rx="8" fill="${C.input}" stroke="${C.border}"/>` + text(x0 + 86, 111, pane.path, { size: 12, mono: true });
    // Table.
    const cols = [['NAME', 10], ['DATE MODIFIED', PW - 380], ['SIZE', PW - 210], ['KIND', PW - 120]];
    s += `<rect x="${x0}" y="164" width="${PW}" height="1" fill="${C.border}"/>`;
    cols.forEach(([l, cx], k) => { s += text(x0 + cx, 152, l, { size: 11, weight: 700, fill: k === 0 ? C.text : C.muted, extra: ' letter-spacing="0.55"' }); });
    s += text(x0 + 52, 152, '↑', { size: 11, weight: 700 });
    let y = 168;
    const rows = [{ name: '..', isDir: true, parent: true }, ...visible(pane.entries)];
    for (const e of rows) {
      if (pane.selected === e.name) s += `<rect x="${x0}" y="${y}" width="${PW - (i === 0 ? 1 : 0)}" height="28" fill="${C.accentSoft}"/>`;
      s += icon(e.isDir ? 'folder' : 'file', x0 + 10, y + 6, 16, e.isDir ? C.accent : C.muted) + text(x0 + 34, y + 19, e.name);
      if (!e.parent) {
        s += text(x0 + cols[1][1], y + 19, fmtDate(e.modTime), { fill: C.muted });
        s += text(x0 + cols[2][1], y + 19, e.isDir ? '--' : fmtSize(e.size), { fill: C.muted });
        s += text(x0 + cols[3][1], y + 19, kindOf(e), { fill: C.muted });
      }
      y += 28;
    }
    const n = visible(pane.entries).length, sel = pane.entries.find((e) => e.name === pane.selected);
    s += `<rect x="${x0}" y="${H - 30}" width="${PW}" height="1" fill="${C.border}"/>`;
    s += text(x0 + 12, H - 11, `${n} items`, { size: 12, fill: C.muted }) + (sel ? text(x0 + 70, H - 11, `1 selected · ${fmtSize(sel.size)}`, { size: 12, fill: C.muted }) : '');
  });
  s += text(W - 16, H - 40, 'Drawn from the real UI with sample data', { size: 11, fill: C.faint, anchor: 'end' });
  return s + '</g></svg>\n';
}

/* ---------- mobile.svg: the Hosts view at phone width (Android and iOS apps) ---------- */
function mobileView() {
  const PW = 390, PH = 844, M = 20, W = PW + M * 2, H = PH + M * 2;
  let s = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${W} ${H}" width="${W / 1.4}" height="${H / 1.4}" role="img" aria-label="The Hosts view at phone width, as in the Android and iOS apps, drawn from the real UI with sample data">${STYLE}`;
  s += `<rect x="4" y="4" width="${W - 8}" height="${H - 8}" rx="56" fill="#0b0c10" stroke="#3a3f4b" stroke-width="3"/>`;
  s += `<clipPath id="ph"><rect x="${M}" y="${M}" width="${PW}" height="${PH}" rx="44"/></clipPath><g clip-path="url(#ph)"><g transform="translate(${M} ${M})">`;
  s += `<rect width="${PW}" height="${PH}" fill="${C.bg}"/>`;
  // Status bar (the app's area starts below it).
  s += `<rect width="${PW}" height="47" fill="${C.tabbar}"/>` + text(46, 32, '9:41', { size: 15, weight: 600 }) + `<rect x="150" y="12" width="90" height="26" rx="13" fill="#000"/>`;
  s += `<g transform="translate(0 47)">`;
  // Tab bar at phone width: fixed tabs show icons only, height 44.
  s += `<rect width="${PW}" height="44" fill="${C.tabbar}"/><rect y="43" width="${PW}" height="1" fill="${C.border}"/>`;
  s += `<rect x="0" y="4" width="44" height="39" fill="${C.bg}"/>` + icon('grid', 14, 16, 16, C.text) + icon('folder', 58, 16, 16, C.muted);
  s += `<rect x="88" y="12" width="1" height="24" fill="${C.border}"/><circle cx="104" cy="24" r="4" fill="${C.ok}"/>` + text(116, 29, 'web-01', { fill: C.muted, weight: 500 }) + icon('x', 172, 17, 14, C.muted);
  s += icon('plus', 212, 16, 16, C.muted);
  // Sidebar becomes a horizontal strip.
  let y = 44;
  s += `<rect y="${y}" width="${PW}" height="53" fill="${C.sidebar}"/><rect y="${y + 52}" width="${PW}" height="1" fill="${C.border}"/>`;
  let nx = 8;
  [['server', 'Hosts'], ['key', 'Keychain'], ['forward', 'Port Forwarding']].forEach(([ic, l], k) => {
    const w = 46 + l.length * 7.2;
    if (k === 0) s += `<rect x="${nx}" y="${y + 6}" width="${w}" height="40" rx="8" fill="${C.accentSoft}"/>`;
    s += icon(ic, nx + 12, y + 17, 18, k === 0 ? C.accent : C.muted) + text(nx + 40, y + 31, l, { fill: k === 0 ? C.text : C.muted, weight: 500 });
    nx += w + 2;
  });
  s += `<defs><linearGradient id="fade" x1="0" x2="1"><stop offset="0" stop-color="${C.sidebar}" stop-opacity="0"/><stop offset="1" stop-color="${C.sidebar}"/></linearGradient></defs><rect x="${PW - 40}" y="${y}" width="40" height="52" fill="url(#fade)"/>`;
  // Toolbar: search on its own row, then the buttons.
  y += 53;
  s += `<rect x="12" y="${y + 10}" width="${PW - 24}" height="36" rx="9" fill="${C.input}" stroke="${C.border}"/>` + icon('search', 24, y + 20, 16, C.muted) + text(48, y + 33, 'Find a host or ssh user@hostname -p port', { fill: C.faint });
  s += `<rect x="12" y="${y + 56}" width="118" height="34" rx="8" fill="${C.accent}"/>` + icon('plus', 26, y + 65, 16, '#fff') + text(49, y + 78, 'New Host', { fill: '#fff', weight: 600 });
  s += `<rect x="130" y="${y + 56}" width="32" height="34" fill="${C.accent}"/><rect x="130" y="${y + 56}" width="1" height="34" fill="rgba(255,255,255,.18)"/>` + icon('chevDown', 138, y + 65, 16, '#fff');
  s += `<rect x="172" y="${y + 58}" width="30" height="30" rx="7" fill="${C.accentSoft}"/>` + icon('grid', 180, y + 66, 14, C.accent) + icon('list', 212, y + 66, 14, C.muted);
  y += 100;
  s += `<rect y="${y}" width="${PW}" height="1" fill="${C.border}"/>`;
  // Content.
  y += 12;
  let cx = 12, cy = y;
  for (const tg of [...new Set(demo.hosts.flatMap((h) => h.tags || []))].sort()) {
    const w = 34 + tg.length * 6.6;
    if (cx + w > PW - 12) { cx = 12; cy += 30; }
    s += `<rect x="${cx}" y="${cy}" width="${w}" height="24" rx="12" fill="${C.bg3}"/>` + icon('tag', cx + 10, cy + 6, 12, C.muted) + text(cx + 27, cy + 16, tg, { size: 12, fill: C.muted });
    cx += w + 6;
  }
  y = cy + 24 + 16;
  const section = (l, n) => { y += 14; s += text(12, y, l.toUpperCase(), { size: 12, weight: 700, fill: C.muted, extra: ' letter-spacing="0.7"' }) + text(12 + l.length * 9 + 8, y, String(n), { size: 12, weight: 600, fill: C.faint }); y += 12; };
  const card = (color, ic, title, sub, dot, tags, actions) => {
    s += `<rect x="12" y="${y}" width="${PW - 24}" height="62" rx="11" fill="${C.bg2}" stroke="${C.border}"/>`;
    s += `<rect x="24" y="${y + 12}" width="38" height="38" rx="9" fill="${color}"/>` + icon(ic, 33, y + 21, 20, '#fff');
    let tx = 74;
    if (dot) { s += `<circle cx="${tx + 4}" cy="${y + 25}" r="4" fill="${C.ok}"/>`; tx += 15; }
    s += text(tx, y + 29, title, { weight: 600 }) + text(74, y + 46, sub, { size: 12, fill: C.muted });
    let gx = 74 + sub.length * 5.9 + 6;
    for (const tg of (tags || []).slice(0, 1)) { const w = 14 + tg.length * 6; s += `<rect x="${gx}" y="${y + 35}" width="${w}" height="15" rx="7.5" fill="${C.bg4}"/>` + text(gx + 7, y + 46, tg, { size: 11, fill: C.muted }); }
    // Touch screens always show the card actions, plus a "More" button.
    actions.forEach((a, k) => { s += icon(a, PW - 24 - (actions.length - k) * 30 + 7, y + 23, 16, C.muted); });
    y += 74;
  };
  section('Groups', demo.groups.length);
  demo.groups.forEach((g) => { const n = demo.hosts.filter((h) => h.groupId === g.id).length; card(g.color, 'folder', g.label, `${n} host${n === 1 ? '' : 's'}`, false, [], ['edit']); });
  y += 10;
  const top = demo.hosts.filter((h) => !h.groupId);
  section('Hosts', top.length);
  top.forEach((h) => card(hostColor(h), 'server', h.label, ['ssh', effectiveUser(h)].filter(Boolean).join(', '), true, h.tags, ['folder', 'link', 'edit', 'more']));
  s += `</g></g></g>`;
  s += `<rect x="${W / 2 - 70}" y="${H - M - 14}" width="140" height="5" rx="2.5" fill="#e7e9ef" opacity=".6"/>`;
  return s + '</svg>\n';
}

if (AT !== null) { process.stdout.write(terminal()); process.exit(0); }
const outputs = { 'ui-overview.svg': overview(), 'terminal-demo.svg': terminal(), 'sftp.svg': sftpView(), 'mobile.svg': mobileView() };
for (const [name, svg] of Object.entries(outputs)) fs.writeFileSync(path.join(OUT, name), svg);
console.log('wrote', Object.keys(outputs).map((n) => 'docs/assets/' + n).join(', '));
