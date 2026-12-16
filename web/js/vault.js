'use strict';
/* Vault views: hosts, groups, keychain, forwarding, snippets, known hosts, logs, settings. */

const COLLECTIONS = ['hosts', 'groups', 'keys', 'identities', 'snippets', 'forwards', 'knownhosts', 'history', 'shares'];

async function loadAll() {
  const [lists, settings, info, fwd, cmds] = await Promise.all([
    Promise.all(COLLECTIONS.map((c) => api('GET', '/api/' + c))),
    api('GET', '/api/settings'), api('GET', '/api/info'), api('GET', '/api/forwards/status'),
    api('GET', '/api/commands').catch(() => []),
  ]);
  COLLECTIONS.forEach((c, i) => { S[c] = lists[i] || []; });
  S.commands = cmds || [];
  S.settings = settings; S.info = info; setPasskeysOff(info && info.capabilities); S.fwdStatus = fwd || {};
  applyAppTheme();
  applyCapabilities();
}
async function refresh(...kinds) {
  await Promise.all(kinds.map(async (k) => { S[k] = await api('GET', '/api/' + k); }));
}

/* ---------- form helpers ---------- */
const fld = (label, inner, hint = '') => `<label class="field"><span>${esc(label)}</span>${inner}</label>${hint ? `<div class="hint">${hint}</div>` : ''}`;
const inp = (name, value, { type = 'text', placeholder = '', min, max } = {}) =>
  `<input type="${type}" name="${name}" value="${esc(value ?? '')}" placeholder="${esc(placeholder)}" ${min != null ? `min="${min}"` : ''} ${max != null ? `max="${max}"` : ''} autocomplete="off" spellcheck="false">`;
const pwInp = (name, value, placeholder = '') =>
  `<div class="pw-wrap"><input type="password" name="${name}" value="${esc(value || '')}" placeholder="${esc(placeholder)}" autocomplete="new-password"><button type="button" class="icon-btn" data-toggle-pw title="Show">${ic('eye', 16)}</button></div>`;
const selInp = (name, value, options) =>
  `<select name="${name}">${options.map(([v, l]) => `<option value="${esc(v)}" ${String(v) === String(value ?? '') ? 'selected' : ''}>${esc(l)}</option>`).join('')}</select>`;
const swatchInp = (value) =>
  `<input type="hidden" name="color" value="${esc(value || '')}"><div class="swatches">${['', ...COLORS].map((c) => `<button type="button" data-color="${c}" class="${c === (value || '') ? 'active' : ''}" style="background:${c || 'var(--bg-4)'}" title="${c || 'Automatic'}"></button>`).join('')}</div>`;
const checkInp = (name, checked, label) => `<label class="check"><input type="checkbox" name="${name}" ${checked ? 'checked' : ''}><span>${esc(label)}</span></label>`;

function readForm(root) {
  const o = {};
  $$('[name]', root).forEach((el) => {
    if (el.type === 'checkbox') o[el.name] = el.checked;
    else if (el.type === 'number') o[el.name] = el.value === '' ? 0 : +el.value;
    else o[el.name] = el.value;
  });
  return o;
}
function groupPath(g) {
  const parts = []; const seen = new Set();
  while (g && !seen.has(g.id)) { seen.add(g.id); parts.unshift(g.label); g = byId(S.groups, g.parentId); }
  return parts.join(' / ');
}
function isDescendant(gid, ancestorId) {
  const seen = new Set();
  for (let g = byId(S.groups, gid); g && !seen.has(g.id); g = byId(S.groups, g.parentId)) {
    if (g.id === ancestorId) return true;
    seen.add(g.id);
  }
  return false;
}
const groupOptions = (excludeId) => [['', 'None'], ...S.groups.filter((g) => !excludeId || !isDescendant(g.id, excludeId))
  .map((g) => [g.id, groupPath(g)]).sort((a, b) => a[1].localeCompare(b[1]))];
const keyOptions = () => [['', 'None'], ...S.keys.map((k) => [k.id, `${k.label} (${(k.type || '').replace('ssh-', '')})`])];
const identityOptions = () => [['', 'None'], ...S.identities.map((i) => [i.id, `${i.label}${i.username ? ' · ' + i.username : ''}`])];
const snippetOptions = () => [['', 'None'], ...S.snippets.map((s) => [s.id, s.label])];
const hostOptions = (excludeId, none = 'None') => [['', none], ...S.hosts.filter((h) => h.id !== excludeId).map((h) => [h.id, h.label])];

/* ---------- side panel ---------- */
function openPanel({ title, body, foot = '', onMount }) {
  const p = $('#panel');
  p.innerHTML = `<div class="panel-head"><h2>${esc(title)}</h2><button class="icon-btn" data-panel-close>${ic('x')}</button></div>
    <form class="panel-body" autocomplete="off" onsubmit="return false">${body}</form><div class="panel-foot">${foot}</div>`;
  p.classList.add('open');
  p.onclick = (e) => {
    if (e.target.closest('[data-panel-close]')) return closePanel();
    const t = e.target.closest('[data-toggle-pw]');
    if (t) { const i = t.parentElement.querySelector('input'); i.type = i.type === 'password' ? 'text' : 'password'; return; }
    const c = e.target.closest('[data-color]');
    if (c) {
      $$('[data-color]', p).forEach((b) => b.classList.toggle('active', b === c));
      $('input[name=color]', p).value = c.dataset.color;
    }
  };
  if (onMount) onMount(p);
  setTimeout(() => { const f = $('.panel-body input:not([type=hidden]), .panel-body textarea', p); if (f) f.focus(); }, 200);
  return p;
}
function closePanel() { const p = $('#panel'); p.classList.remove('open'); $$('.card.selected').forEach((c) => c.classList.remove('selected')); }

/* ---------- vault rendering ---------- */
const SECTION_TITLES = { hosts: 'Hosts', keychain: 'Keychain', forwards: 'Port Forwarding', snippets: 'Snippets', knownhosts: 'Known Hosts', shares: 'Shares', logs: 'Logs', settings: 'Settings' };

function setSection(sec) {
  if (S.section !== sec) { S.search = ''; closePanel(); }
  S.section = sec;
  $$('#view-vault .nav button').forEach((b) => b.classList.toggle('active', b.dataset.section === sec));
  revealActiveNav();
  renderVault();
}

/* On phones the sidebar is a horizontal strip: keep the active item visible and show edge fades. */
function updateNavFade() {
  const sb = $('.sidebar');
  if (!sb) return;
  const max = sb.scrollWidth - sb.clientWidth;
  sb.classList.toggle('fade-l', max > 1 && sb.scrollLeft > 1);
  sb.classList.toggle('fade-r', max > 1 && sb.scrollLeft < max - 1);
}
function revealActiveNav() {
  const sb = $('.sidebar');
  const b = sb && sb.querySelector('button.active');
  if (b && sb.scrollWidth > sb.clientWidth) {
    const r = b.getBoundingClientRect(), sr = sb.getBoundingClientRect();
    const left = sb.scrollLeft + (r.left - sr.left) - (sb.clientWidth - r.width) / 2;
    sb.scrollLeft = Math.max(0, left);
  }
  updateNavFade();
}

function renderVault() {
  const c = $('#vaultContent');
  const sec = S.section;
  let actions = '';
  const placeholders = {
    hosts: 'Find a host or ssh user@hostname -p port', keychain: 'Search keys and identities', forwards: 'Search rules',
    snippets: 'Search snippets', knownhosts: 'Search known hosts', shares: 'Search shares', logs: 'Search history',
  };
  if (sec === 'hosts') actions = `
      <div class="btn-group"><button class="btn primary" data-act="new-host">${ic('plus', 16)}New Host</button><button class="btn primary" data-act="new-menu">${ic('chevDown', 16)}</button></div>
      <button class="icon-btn ${S.layout === 'grid' ? 'active' : ''}" data-act="layout" data-v="grid" title="Grid">${ic('grid')}</button>
      <button class="icon-btn ${S.layout === 'list' ? 'active' : ''}" data-act="layout" data-v="list" title="List">${ic('list')}</button>`;
  if (sec === 'keychain') actions = `
      <div class="btn-group"><button class="btn primary" data-act="gen-key">${ic('key', 16)}Generate Key</button><button class="btn primary" data-act="key-menu">${ic('chevDown', 16)}</button></div>
      <button class="btn" data-act="new-identity">${ic('user', 16)}New Identity</button>`;
  if (sec === 'forwards') actions = `<button class="btn primary" data-act="new-forward">${ic('plus', 16)}New Rule</button>`;
  if (sec === 'snippets') actions = `<button class="btn primary" data-act="new-snippet">${ic('plus', 16)}New Snippet</button>`;
  if (sec === 'shares') actions = `<button class="btn" data-act="refresh-shares">${ic('refresh', 16)}Refresh</button>`;
  if (sec === 'logs') actions = `<button class="btn" data-act="clear-logs">${ic('trash', 16)}Clear</button>`;

  c.innerHTML = sec === 'settings'
    ? `<div class="toolbar"><h2 style="margin:4px 0;font-size:17px">Settings</h2><div class="sync-head" data-sync-badge></div></div><div class="scroll" id="vaultList"></div>`
    : `<div class="toolbar">
        <div class="search">${ic('search', 16)}<input id="vaultSearch" type="search" placeholder="${esc(placeholders[sec])}" value="${esc(S.search)}" spellcheck="false">
          <span class="connect-hint hidden" id="connectHint">CONNECT ↵</span></div>
        ${actions}
      </div><div class="scroll" id="vaultList"></div>`;
  const s = $('#vaultSearch');
  if (s) {
    s.oninput = () => { S.search = s.value; updateConnectHint(); renderList(); };
    s.onkeydown = (e) => {
      if (e.key === 'Enter' && sec === 'hosts') {
        if (looksLikeQuick(s.value)) quickConnect(s.value);
        else { const m = filteredHosts(); if (m.length === 1) openSession({ hostId: m[0].id }); }
      }
      if (e.key === 'Escape') { s.value = ''; S.search = ''; renderList(); updateConnectHint(); }
    };
    updateConnectHint();
  }
  renderList();
  if (sec === 'settings' && isAdmin()) loadUsers();
  if (sec === 'settings') { loadPasskeys(); loadBio(); renderSyncBadges(); loadSyncState(); }
}
const isAdmin = () => !!(S.info && S.info.user && S.info.user.role === 'admin');
/* What this server can do (from /api/info). Guest sharing needs email, a public address and a site password. */
const sharingOn = () => !!(S.info && S.info.capabilities && S.info.capabilities.guestSharing);
function applyCapabilities() {
  const on = sharingOn();
  const nav = document.querySelector('#nav [data-section="shares"]');
  if (nav) nav.classList.toggle('hidden', !on);
  if (!on && S.section === 'shares') setSection('hosts');
}
const MISSING_LABELS = { email: 'email delivery', publicUrl: 'a public address', sitePassword: 'a site password' };
/* Only administrators get this line. Everyone else just does not see sharing. */
function renderSharingRow() {
  if (sharingOn() || !isAdmin()) return '';
  const miss = ((S.info.capabilities || {}).missing || []).map((m) => MISSING_LABELS[m] || m);
  return settingRow('Guest sharing is off', miss.length ? `Needs ${miss.join(', ')}. Set them up on the server to share hosts with guests.` : 'Set up the server to share hosts with guests.', '');
}
async function loadUsers() {
  try { S.users = await api('GET', '/api/admin/users'); } catch (e) { toastErr(e); return; }
  if (S.section === 'settings' && !$('#modalRoot').children.length) renderList();
}
function renderUsers() {
  const me = S.info.user || {};
  const rows = (S.users || []).map((u) => {
    const status = u.disabled ? 'Disabled' : (u.online ? 'Online' : 'Active');
    const sub = `${u.role}, ${status}${u.createdAt ? ', created ' + fmtDate(u.createdAt) : ''}`;
    const self = u.id === me.id;
    const ctl = self ? '<span class="muted">You</span>'
      : `<button class="btn sm" data-act="user-toggle" data-id="${esc(u.id)}" data-disabled="${u.disabled ? '1' : ''}">${u.disabled ? 'Enable' : 'Disable'}</button><button class="btn sm danger" data-act="user-delete" data-id="${esc(u.id)}">${ic('trash', 14)}Delete</button>`;
    return `<div class="srow"><div class="lbl">${esc(u.email)}<small>${esc(sub)}</small></div><div class="ctl" style="flex-wrap:wrap;justify-content:flex-end">${ctl}</div></div>`;
  }).join('');
  return `<div class="section-title">Users</div><div class="card-s">${rows || '<div class="srow"><div class="lbl muted">Loading...</div></div>'}
    <div class="srow"><div class="lbl">Administrator limits<small>Disabling stops a user from logging in and ends their sessions. Deleting removes their vault and recordings permanently. An administrator cannot read user data or reset a key.</small></div><div class="ctl"><button class="btn sm" data-act="users-refresh">${ic('refresh', 14)}Refresh</button></div></div></div>`;
}
async function changeKeyDialog() {
  const r = await modal({
    title: 'Change encryption key',
    body: `<p class="muted" style="font-size:13px">The key is used to log in and protects your data master secret. Your existing data stays readable. Use at least 12 characters.</p>
      ${fld('Current key', inp('current', '', { type: 'password' }))}
      ${fld('New key (12+ characters)', inp('next', '', { type: 'password' }))}
      ${fld('Confirm new key', inp('confirm', '', { type: 'password' }))}
      <div class="login-err" data-err style="text-align:left"></div>`,
    buttons: [{ label: 'Cancel', value: null }, {
      label: 'Change key', primary: true,
      value: async (root) => {
        const v = (n) => root.querySelector(`[name=${n}]`).value;
        const err = root.querySelector('[data-err]');
        err.textContent = '';
        if ([...v('next')].length < 12) { err.textContent = 'Use at least 12 characters'; return undefined; }
        if (v('next') !== v('confirm')) { err.textContent = 'Keys do not match'; return undefined; }
        try { await api('POST', '/api/account/key', { current: v('current'), new: v('next') }); return true; } catch (e) { err.textContent = e.message; return undefined; }
      },
    }],
  });
  if (r === true) { toast('Key changed', 'ok'); }
}
/* Biometric unlock row (Android, iOS and Windows apps only). */
async function loadBio() {
  const email = S.info && S.info.user ? S.info.user.email : '';
  let next = { available: false, has: false };
  try { next = { available: await nativeBio.available(), has: email ? await nativeBio.has(email) : false }; } catch (e) { /* hidden */ }
  const changed = !S.bio || S.bio.available !== next.available || S.bio.has !== next.has;
  S.bio = next;
  if (changed && S.section === 'settings' && !$('#modalRoot').children.length) renderList();
}
function renderBioRow() {
  if (!S.bio || !S.bio.available) return '';
  const sub = 'Log in with your fingerprint or face. Your key is kept in this device\'s secure storage and released only after the check.';
  return settingRow('Fingerprint or face unlock', sub, S.bio.has
    ? `<button class="btn sm danger" data-act="bio-remove">${ic('trash', 14)}Remove</button>`
    : `<button class="btn sm" data-act="bio-add">${ic('key', 14)}Enable</button>`);
}
async function addBioDialog() {
  const email = S.info.user.email;
  const r = await modal({
    title: 'Enable fingerprint or face unlock',
    body: `<p class="muted" style="font-size:13px">Enter your key to confirm, then approve with your fingerprint or face.</p>
      ${fld('Encryption key', inp('key', '', { type: 'password' }))}
      <div class="login-err" data-err style="text-align:left"></div>`,
    buttons: [{ label: 'Cancel', value: null }, {
      label: 'Enable', primary: true,
      value: async (root) => {
        const err = root.querySelector('[data-err]');
        err.textContent = '';
        const key = root.querySelector('[name=key]').value;
        if (!key) { err.textContent = 'Enter your key'; return undefined; }
        try {
          await api('POST', '/api/auth/login', { email, key }); // checks the key
          await nativeBio.save(email, key);
          return true;
        } catch (e) { err.textContent = e.message; return undefined; }
      },
    }],
  });
  if (r === true) {
    try { localStorage.setItem('termiyou_bio_email', email); localStorage.removeItem('termiyou_bio_declined'); } catch (e) { /* ignore */ }
    toast('Fingerprint or face unlock enabled', 'ok');
    loadBio();
  }
}
async function loadPasskeys() {
  try { S.passkeys = (await api('GET', '/api/account/passkeys')).passkeys || []; } catch (e) { return; }
  if (S.section === 'settings' && !$('#modalRoot').children.length) renderList();
}
const settingRow = (lbl, sub, ctl) => `<div class="srow"><div class="lbl">${esc(lbl)}${sub ? `<small>${esc(sub)}</small>` : ''}</div><div class="ctl">${ctl}</div></div>`;
function renderPasskeysRow() {
  if (passkeysOff) return '';
  if (!passkeySupported()) return settingRow('Passkeys', 'This browser cannot use passkeys here. They need a domain name over HTTPS (not an IP address) and WebAuthn. Keep using your key.', '');
  const list = (S.passkeys || []).map((p) => `<div class="srow"><div class="lbl">${esc(p.name || 'Passkey')}<small>Added ${esc(fmtDate(p.createdAt))}</small></div><div class="ctl"><button class="btn sm danger" data-act="passkey-remove" data-id="${esc(p.id)}">${ic('trash', 14)}Remove</button></div></div>`).join('');
  return settingRow('Passkeys', 'Unlock with fingerprint, face or screen lock instead of typing the key. The server verifies the passkey. Needs a domain name over HTTPS (not an IP address) and a device with passkey PRF support; others keep using the key.', `<button class="btn sm" data-act="passkey-add">${ic('key', 14)}Add this device</button>`) + list;
}
async function addPasskeyDialog() {
  const r = await modal({
    title: 'Add passkey',
    body: `<p class="muted" style="font-size:13px">Enter your key to confirm, then approve with your device.</p>
      ${fld('Encryption key', inp('key', '', { type: 'password' }))}
      ${fld('Device name', inp('name', (navigator.platform || 'This device'), {}))}
      <div class="login-err" data-err style="text-align:left"></div>`,
    buttons: [{ label: 'Cancel', value: null }, {
      label: 'Add passkey', primary: true,
      value: async (root) => {
        const err = root.querySelector('[data-err]');
        err.textContent = '';
        const key = root.querySelector('[name=key]').value;
        if (!key) { err.textContent = 'Enter your key'; return undefined; }
        try { await enrollPasskey(S.info.user.email, root.querySelector('[name=name]').value.trim() || 'Passkey', key); return true; } catch (e) { err.textContent = e.message; return undefined; }
      },
    }],
  });
  if (r === true) { toast('Passkey added', 'ok'); loadPasskeys(); }
}
async function regenRecoveryDialog() {
  let code = null;
  const r = await modal({
    title: 'New recovery code',
    body: `<p class="muted" style="font-size:13px">Enter your key to create a new recovery code. The old code stops working.</p>
      ${fld('Encryption key', inp('key', '', { type: 'password' }))}
      <div class="login-err" data-err style="text-align:left"></div>`,
    buttons: [{ label: 'Cancel', value: null }, {
      label: 'Generate', primary: true,
      value: async (root) => {
        const err = root.querySelector('[data-err]');
        err.textContent = '';
        try { const d = await api('POST', '/api/account/recovery', { key: root.querySelector('[name=key]').value }); code = d.recoveryCode; return true; } catch (e) { err.textContent = e.message; return undefined; }
      },
    }],
  });
  if (r === true && code) await showRecoveryCode(code, { title: 'Save your new recovery code' });
}
const looksLikeQuick = (v) => /^\s*(ssh\s+\S|[^\s@]+@[^\s@]+)/.test(v);
function updateConnectHint() {
  const h = $('#connectHint');
  if (h) h.classList.toggle('hidden', !(S.section === 'hosts' && looksLikeQuick(S.search)));
}

function renderList() {
  const el = $('#vaultList');
  if (!el) return;
  const r = { hosts: renderHosts, keychain: renderKeychain, forwards: renderForwards, snippets: renderSnippets, knownhosts: renderKnownHosts, shares: renderShares, logs: renderLogs, settings: renderSettings }[S.section];
  el.innerHTML = r();
  if (S.section === 'hosts') {
    const age = Date.now() - S.statusAt;
    // Re-check when stale, or soon after a host appears that has no status yet (new or edited host).
    if (age > 30000 || (age > 2000 && S.hosts.some((h) => !S.hostStatus[h.id]))) checkHostStatus();
  }
}

/* Reachability dots: a TCP check per host, never blocks rendering. */
function statusDot(id) {
  const st = S.hostStatus[id];
  const cls = !st ? 'pending' : st.up === true ? 'up' : st.up === false ? 'down' : 'unknown';
  const tip = !st ? 'Checking...' : st.up === true ? `Reachable, ${st.ms} ms` : st.up === false ? `Unreachable: ${st.error || 'down'}` : (st.error || 'Unknown');
  return `<span class="sdot ${cls}" data-sid="${id}" title="${esc(tip)}"></span>`;
}
let statusBusy = false;
async function checkHostStatus() {
  if (statusBusy) return;
  statusBusy = true; S.statusAt = Date.now();
  $$('.sdot').forEach((d) => { d.className = 'sdot pending'; d.title = 'Checking...'; });
  try {
    const res = await api('POST', '/api/hoststatus', {});
    S.hostStatus = {};
    (res || []).forEach((r) => { S.hostStatus[r.id] = r; });
    $$('.sdot[data-sid]').forEach((d) => { d.outerHTML = statusDot(d.dataset.sid); });
  } catch { /* status is best effort */ } finally { statusBusy = false; }
}
const matches = (q, ...fields) => !q || fields.some((f) => String(f || '').toLowerCase().includes(q));

/* ---------- hosts ---------- */
function filteredHosts() {
  const q = S.search.trim().toLowerCase();
  return S.hosts.filter((h) => (!S.tag || (h.tags || []).includes(S.tag)) &&
    (q || S.tag ? true : (h.groupId || '') === S.groupId) &&
    matches(q, h.label, h.address, effectiveUser(h), (h.tags || []).join(' ')));
}
function hostCard(h) {
  const user = effectiveUser(h);
  const sub = ['ssh', user].filter(Boolean).join(', ');
  const tags = (h.tags || []).slice(0, 3).map((t) => `<span class="tag">${esc(t)}</span>`).join('');
  return `<div class="card host" data-act="connect" data-id="${h.id}" title="${esc(h.address)}">
    <div class="avatar" style="background:${hostColor(h)}">${ic('server', S.layout === 'list' ? 16 : 20)}</div>
    <div class="meta"><div class="title">${statusDot(h.id)}${esc(h.label)}</div><div class="sub">${S.layout === 'list' ? esc(h.address) + ' · ' : ''}${esc(sub)} ${tags}</div></div>
    <div class="actions">
      <button class="icon-btn" data-act="sftp-host" data-id="${h.id}" title="Open SFTP">${ic('folder', 16)}</button>
      ${sharingOn() ? `<button class="icon-btn" data-act="share-host" data-id="${h.id}" title="Share with a guest">${ic('link', 16)}</button>` : ''}
      <button class="icon-btn" data-act="edit-host" data-id="${h.id}" title="Edit">${ic('edit', 16)}</button>
      <button class="icon-btn touch-only" data-act="host-menu" data-id="${h.id}" title="More">${ic('more', 16)}</button>
    </div></div>`;
}
function groupCard(g) {
  const n = S.hosts.filter((h) => h.groupId === g.id).length;
  const sub = S.groups.filter((x) => x.parentId === g.id).length;
  return `<div class="card group" data-act="open-group" data-id="${g.id}">
    <div class="avatar group" ${g.color ? `style="background:${g.color};color:#fff"` : ''}>${ic('folder', 20)}</div>
    <div class="meta"><div class="title">${esc(g.label)}</div><div class="sub">${n} host${n === 1 ? '' : 's'}${sub ? `, ${sub} group${sub === 1 ? '' : 's'}` : ''}</div></div>
    <div class="actions"><button class="icon-btn" data-act="edit-group" data-id="${g.id}" title="Edit">${ic('edit', 16)}</button></div></div>`;
}
function renderHosts() {
  const q = S.search.trim().toLowerCase();
  const hosts = filteredHosts();
  const groups = q || S.tag ? S.groups.filter((g) => matches(q, g.label) && !S.tag) : S.groups.filter((g) => (g.parentId || '') === S.groupId);
  const allTags = [...new Set(S.hosts.flatMap((h) => h.tags || []))].sort();
  let crumbs = '';
  if (S.groupId && !q) {
    const chain = []; const seen = new Set();
    for (let g = byId(S.groups, S.groupId); g && !seen.has(g.id); g = byId(S.groups, g.parentId)) { seen.add(g.id); chain.unshift(g); }
    crumbs = `<div class="crumbs"><button data-act="open-group" data-id="">All hosts</button>${chain.map((g, i) => `${ic('chevron', 14)}${i === chain.length - 1 ? `<span class="cur">${esc(g.label)}</span>` : `<button data-act="open-group" data-id="${g.id}">${esc(g.label)}</button>`}`).join('')}</div>`;
  }
  const chips = allTags.length ? `<div class="chips">${allTags.map((t) => `<span class="chip ${S.tag === t ? 'active' : ''}" data-act="tag" data-v="${esc(t)}">${ic('tag', 12)} ${esc(t)}</span>`).join('')}</div>` : '';
  if (!S.hosts.length && !S.groups.length) {
    return `<div class="empty"><div class="big-ic">${ic('server', 30)}</div><h3>Create your first host</h3>
      <div>Save hosts to connect in one click, or type <span class="mono">user@hostname</span> above for a quick connection.</div>
      <button class="btn primary" data-act="new-host">${ic('plus', 16)}New Host</button></div>`;
  }
  const lay = S.layout === 'list' ? 'list' : '';
  return `${crumbs}${chips}
    ${groups.length ? `<div class="section-title">Groups <span class="count">${groups.length}</span></div><div class="grid ${lay}">${groups.map(groupCard).join('')}</div>` : ''}
    <div class="section-title">Hosts <span class="count">${hosts.length}</span><button class="icon-btn" data-act="refresh-status" title="Check host status" style="margin-left:6px">${ic('refresh', 14)}</button></div>
    ${hosts.length ? `<div class="grid ${lay}">${hosts.map(hostCard).join('')}</div>` : `<div class="muted" style="padding:10px 0 20px">${q ? 'No matching hosts.' : 'No hosts in this group.'}</div>`}`;
}

function editHost(h, defaults = {}) {
  const isNew = !h;
  h = h || { port: 22, groupId: S.groupId, tags: [], ...defaults };
  $$('.card.selected').forEach((c) => c.classList.remove('selected'));
  if (!isNew) { const card = $(`.card.host[data-id="${h.id}"]`); if (card) card.classList.add('selected'); }
  openPanel({
    title: isNew ? 'New Host' : 'Edit Host',
    body: `
      <div class="fieldset"><div class="legend">${ic('server', 14)} Address</div>
        ${fld('Hostname or IP', inp('address', h.address, { placeholder: 'e.g. 192.168.1.10 or server.example.com' }))}
      </div>
      <div class="fieldset"><div class="legend">General</div>
        ${fld('Label', inp('label', h.label, { placeholder: 'Name shown in the vault' }))}
        ${fld('Parent group', selInp('groupId', h.groupId, groupOptions()))}
        ${fld('Tags', inp('tags', (h.tags || []).join(', '), { placeholder: 'prod, web, eu-west' }))}
        <span style="font-size:12px;color:var(--muted)">Color</span>${swatchInp(h.color)}
      </div>
      <div class="fieldset"><div class="legend">${ic('terminal', 14)} SSH</div>
        <div class="row">${fld('Username', inp('username', h.username, { placeholder: effectiveUser({ ...h, username: '' }) || 'root' }))}<div class="narrow">${fld('Port', inp('port', h.port || 22, { type: 'number', min: 1, max: 65535 }))}</div></div>
        ${fld('Password', pwInp('password', h.password, 'Ask when connecting'))}
        ${fld('Key', selInp('keyId', h.keyId, keyOptions()))}
        ${fld('Identity', selInp('identityId', h.identityId, identityOptions()), 'An identity overrides username, password and key.')}
      </div>
      <div class="fieldset"><div class="legend">${ic('link', 14)} Advanced</div>
        ${fld('Jump host (host chaining)', selInp('jumpHostId', h.jumpHostId, hostOptions(h.id, 'Direct connection')))}
        ${fld('Startup snippet', selInp('startupSnippetId', h.startupSnippetId, snippetOptions()))}
        <div class="row">${fld('Keep-alive (sec)', inp('keepAlive', h.keepAlive || '', { type: 'number', min: 0, placeholder: String(S.settings.keepAlive || 0) }))}
          ${fld('Terminal theme', selInp('termTheme', h.termTheme, [['', 'Default'], ...Object.entries(TERM_THEMES).map(([k, t]) => [k, t.name])]))}</div>
        ${fld('Notes', `<textarea name="notes" rows="3">${esc(h.notes)}</textarea>`)}
      </div>`,
    foot: `${isNew ? '' : `<button class="btn danger" data-pact="delete">${ic('trash', 16)}</button><button class="btn" data-pact="sftp" title="Open SFTP">${ic('folder', 16)}</button>${sharingOn() ? `<button class="btn" data-pact="share" title="Share with a guest">${ic('link', 16)}Share</button>` : ''}`}<div class="grow"></div>
      <button class="btn" data-pact="save">Save</button><button class="btn primary" data-pact="connect">${ic('terminal', 16)}Save & Connect</button>`,
    onMount(p) {
      $('.panel-foot', p).onclick = async (e) => {
        const a = e.target.closest('[data-pact]'); if (!a) return;
        if (a.dataset.pact === 'delete') return deleteHost(h);
        if (a.dataset.pact === 'sftp') return openSFTPForHost(h.id);
        if (a.dataset.pact === 'share') return shareDialog(h);
        const f = readForm(p);
        const body = { ...h, ...f, tags: f.tags.split(',').map((t) => t.trim()).filter(Boolean) };
        try {
          const saved = isNew ? await api('POST', '/api/hosts', body) : await api('PUT', '/api/hosts/' + h.id, body);
          await refresh('hosts', 'forwards');
          closePanel(); renderList();
          toast(isNew ? 'Host created' : 'Host saved', 'ok');
          if (a.dataset.pact === 'connect') openSession({ hostId: saved.id });
        } catch (err) { toastErr(err); }
      };
    },
  });
}
async function deleteHost(h) {
  if (!(await confirmDialog('Delete host', `Delete "${h.label}"? Port forwarding rules that use it are removed too.`))) return;
  try { await api('DELETE', '/api/hosts/' + h.id); await refresh('hosts', 'forwards'); closePanel(); renderList(); } catch (e) { toastErr(e); }
}
async function duplicateHost(h) {
  try { await api('POST', '/api/hosts', { ...h, label: h.label + ' (copy)' }); await refresh('hosts'); renderList(); } catch (e) { toastErr(e); }
}
function editGroup(g) {
  const isNew = !g;
  g = g || { parentId: S.groupId };
  openPanel({
    title: isNew ? 'New Group' : 'Edit Group',
    body: `
      <div class="fieldset"><div class="legend">${ic('folder', 14)} General</div>
        ${fld('Label', inp('label', g.label, { placeholder: 'e.g. Production' }))}
        ${fld('Parent group', selInp('parentId', g.parentId, groupOptions(g.id)))}
        <span style="font-size:12px;color:var(--muted)">Color</span>${swatchInp(g.color)}
      </div>
      <div class="fieldset"><div class="legend">Shared defaults</div>
        <div class="hint" style="margin:0 0 12px">Hosts in this group use these values when their own fields are empty.</div>
        <div class="row">${fld('Username', inp('username', g.username))}<div class="narrow">${fld('Port', inp('port', g.port || '', { type: 'number', placeholder: '22' }))}</div></div>
        ${fld('Password', pwInp('password', g.password))}
        ${fld('Key', selInp('keyId', g.keyId, keyOptions()))}
        ${fld('Identity', selInp('identityId', g.identityId, identityOptions()))}
      </div>`,
    foot: `${isNew ? '' : `<button class="btn danger" data-pact="delete">${ic('trash', 16)} Delete</button>`}<div class="grow"></div><button class="btn primary" data-pact="save">Save</button>`,
    onMount(p) {
      $('.panel-foot', p).onclick = async (e) => {
        const a = e.target.closest('[data-pact]'); if (!a) return;
        try {
          if (a.dataset.pact === 'delete') {
            if (!(await confirmDialog('Delete group', `Delete "${g.label}"? Its hosts and subgroups move to the parent group.`))) return;
            await api('DELETE', '/api/groups/' + g.id);
            if (S.groupId === g.id) S.groupId = g.parentId || '';
          } else {
            const body = { ...g, ...readForm(p) };
            if (isNew) await api('POST', '/api/groups', body); else await api('PUT', '/api/groups/' + g.id, body);
          }
          await refresh('groups', 'hosts'); closePanel(); renderList();
        } catch (err) { toastErr(err); }
      };
    },
  });
}
function hostMenu(h, x, y) {
  ctxMenu(x, y, [
    { label: 'Connect', icon: 'terminal', action: () => openSession({ hostId: h.id }) },
    { label: 'Open in SFTP', icon: 'folder', action: () => openSFTPForHost(h.id) },
    ...(sharingOn() ? [{ label: 'Share with a guest…', icon: 'link', action: () => shareDialog(h) }] : []),
    '-',
    { label: 'Edit', icon: 'edit', action: () => editHost(h) },
    { label: 'Duplicate', icon: 'copy', action: () => duplicateHost(h) },
    { label: 'Copy address', icon: 'copy', action: () => copyText(h.address) },
    { label: 'Copy SSH command', icon: 'code', action: () => copyText(`ssh ${effectiveUser(h) ? effectiveUser(h) + '@' : ''}${h.address}${h.port && h.port !== 22 ? ' -p ' + h.port : ''}`) },
    '-',
    { label: 'Delete', icon: 'trash', danger: true, action: () => deleteHost(h) },
  ]);
}
function quickConnect(value) {
  const v = value.trim();
  if (!v) return;
  openSession({ quick: v, label: v.replace(/^ssh\s+/, '') });
}

/* ---------- keychain ---------- */
function renderKeychain() {
  const q = S.search.trim().toLowerCase();
  const keys = S.keys.filter((k) => matches(q, k.label, k.type, k.fingerprint));
  const ids = S.identities.filter((i) => matches(q, i.label, i.username));
  const lay = S.layout === 'list' ? 'list' : '';
  if (!S.keys.length && !S.identities.length) {
    return `<div class="empty"><div class="big-ic">${ic('key', 30)}</div><h3>Your keychain is empty</h3>
      <div>Generate or import SSH keys, and save identities (username + credentials) to reuse across hosts.</div>
      <button class="btn primary" data-act="gen-key">${ic('key', 16)}Generate Key</button> <button class="btn" data-act="import-key">Import Key</button></div>`;
  }
  return `<div class="section-title">Keys <span class="count">${keys.length}</span></div>
    <div class="grid ${lay}">${keys.map((k) => `<div class="card" data-act="edit-key" data-id="${k.id}">
      <div class="avatar" style="background:#28b5d6">${ic('key', 20)}</div>
      <div class="meta"><div class="title">${esc(k.label)}</div><div class="sub">${esc((k.type || '').replace('ssh-', ''))} · ${esc((k.fingerprint || '').slice(7, 23))}…</div></div>
      <div class="actions"><button class="icon-btn" data-act="copy-pub" data-id="${k.id}" title="Copy public key">${ic('copy', 16)}</button></div></div>`).join('') || '<div class="muted">No keys.</div>'}</div>
    <div class="section-title">Identities <span class="count">${ids.length}</span></div>
    <div class="grid ${lay}">${ids.map((i) => `<div class="card" data-act="edit-identity" data-id="${i.id}">
      <div class="avatar" style="background:#b464e8">${ic('user', 20)}</div>
      <div class="meta"><div class="title">${esc(i.label)}</div><div class="sub">${esc(i.username)}${i.keyId ? ' · key' : ''}${i.password ? ' · password' : ''}</div></div></div>`).join('') || '<div class="muted">No identities.</div>'}</div>`;
}
function editKey(k) {
  const isNew = !k;
  k = k || {};
  openPanel({
    title: isNew ? 'Import Key' : 'Edit Key',
    body: `
      ${fld('Label', inp('label', k.label, { placeholder: 'e.g. Work laptop' }))}
      <label class="field"><span style="display:flex;align-items:center">Private key <span style="flex:1"></span><button type="button" class="btn ghost sm" data-load-file>${ic('upload', 14)}From file</button></span>
        <textarea class="code" name="privateKey" placeholder="-----BEGIN OPENSSH PRIVATE KEY-----">${esc(k.privateKey)}</textarea></label>
      ${fld('Passphrase', pwInp('passphrase', k.passphrase, 'Only for encrypted keys'))}
      ${!isNew ? `
        <label class="field"><span style="display:flex;align-items:center">Public key <span style="flex:1"></span><button type="button" class="btn ghost sm" data-copy-pub>${ic('copy', 14)}Copy</button></span>
          <textarea class="code" readonly style="min-height:90px;white-space:pre-wrap;word-break:break-all">${esc(k.publicKey)}</textarea></label>
        ${fld('Fingerprint', `<input type="text" readonly value="${esc(k.fingerprint)}" class="mono">`)}
        <div class="fieldset"><div class="legend">${ic('upload', 14)} Export to host</div>
          <div class="hint" style="margin:0 0 10px">Appends the public key to <span class="mono">~/.ssh/authorized_keys</span> on the selected host.</div>
          <div class="row" style="margin-bottom:12px"><select data-export-host>${hostOptions('', 'Select host…').map(([v, l]) => `<option value="${v}">${esc(l)}</option>`).join('')}</select>
          <button type="button" class="btn" style="flex:0 0 auto" data-export>Export</button></div></div>` : ''}`,
    foot: `${isNew ? '' : `<button class="btn danger" data-pact="delete">${ic('trash', 16)} Delete</button>`}<div class="grow"></div><button class="btn primary" data-pact="save">Save</button>`,
    onMount(p) {
      p.addEventListener('click', async (e) => {
        if (e.target.closest('[data-load-file]')) { const t = await readFileText(); if (t != null) $('textarea[name=privateKey]', p).value = t; }
        if (e.target.closest('[data-copy-pub]')) copyText(k.publicKey);
        if (e.target.closest('[data-export]')) {
          const hostId = $('[data-export-host]', p).value;
          if (!hostId) return toast('Choose a host first', 'error');
          try { await withSSH((x) => api('POST', `/api/keys/${k.id}/export`, { hostId, ...x })); toast('Public key exported', 'ok'); } catch (err) { toastErr(err); }
        }
      });
      $('.panel-foot', p).onclick = async (e) => {
        const a = e.target.closest('[data-pact]'); if (!a) return;
        try {
          if (a.dataset.pact === 'delete') {
            if (!(await confirmDialog('Delete key', `Delete "${k.label}"? Hosts using it will lose this credential.`))) return;
            await api('DELETE', '/api/keys/' + k.id);
          } else {
            const body = { ...k, ...readForm(p) };
            if (isNew) await api('POST', '/api/keys', body); else await api('PUT', '/api/keys/' + k.id, body);
          }
          await refresh('keys'); closePanel(); renderList();
        } catch (err) { toastErr(err); }
      };
    },
  });
}
async function generateKeyDialog() {
  const res = await modal({
    title: 'Generate SSH key',
    body: `${fld('Label', '<input type="text" name="label" placeholder="e.g. My key" autocomplete="off">')}
      ${fld('Type', `<select name="type">
        <option value="ed25519|0">ED25519 (recommended)</option><option value="rsa|4096">RSA 4096</option><option value="rsa|3072">RSA 3072</option>
        <option value="rsa|2048">RSA 2048</option><option value="ecdsa|256">ECDSA 256</option><option value="ecdsa|384">ECDSA 384</option><option value="ecdsa|521">ECDSA 521</option></select>`)}
      ${fld('Passphrase (optional)', '<input type="password" name="passphrase" autocomplete="new-password">')}`,
    buttons: [{ label: 'Cancel', value: null }, { label: 'Generate', primary: true, value: (r) => readForm(r) }],
  });
  if (!res) return;
  const [type, bits] = res.type.split('|');
  try {
    const k = await api('POST', '/api/keys/generate', { label: res.label || type + ' key', type, bits: +bits, passphrase: res.passphrase });
    await refresh('keys'); renderList(); toast('Key generated', 'ok'); editKey(k);
  } catch (e) { toastErr(e); }
}
function editIdentity(i) {
  const isNew = !i;
  i = i || {};
  openPanel({
    title: isNew ? 'New Identity' : 'Edit Identity',
    body: `${fld('Label', inp('label', i.label, { placeholder: 'e.g. Deploy user' }))}
      ${fld('Username', inp('username', i.username))}
      ${fld('Password', pwInp('password', i.password))}
      ${fld('Key', selInp('keyId', i.keyId, keyOptions()))}`,
    foot: `${isNew ? '' : `<button class="btn danger" data-pact="delete">${ic('trash', 16)} Delete</button>`}<div class="grow"></div><button class="btn primary" data-pact="save">Save</button>`,
    onMount(p) {
      $('.panel-foot', p).onclick = async (e) => {
        const a = e.target.closest('[data-pact]'); if (!a) return;
        try {
          if (a.dataset.pact === 'delete') {
            if (!(await confirmDialog('Delete identity', `Delete "${i.label}"?`))) return;
            await api('DELETE', '/api/identities/' + i.id);
          } else {
            const body = { ...i, ...readForm(p) };
            if (!body.label) body.label = body.username || 'Identity';
            if (isNew) await api('POST', '/api/identities', body); else await api('PUT', '/api/identities/' + i.id, body);
          }
          await refresh('identities'); closePanel(); renderList();
        } catch (err) { toastErr(err); }
      };
    },
  });
}

/* ---------- port forwarding ---------- */
const FWD_LETTER = { local: 'L', remote: 'R', dynamic: 'D' };
function fwdDescription(f) {
  const h = byId(S.hosts, f.hostId);
  const bind = `${f.bindAddress || '127.0.0.1'}:${f.bindPort}`;
  const via = h ? h.label : 'missing host';
  if (f.type === 'dynamic') return `SOCKS5 on ${bind} via ${via}`;
  if (f.type === 'remote') return `${via} ${bind} → ${f.destHost}:${f.destPort} (this machine)`;
  return `${bind} → ${f.destHost}:${f.destPort} via ${via}`;
}
function renderForwards() {
  const q = S.search.trim().toLowerCase();
  const list = S.forwards.filter((f) => matches(q, f.label, f.destHost, String(f.bindPort)));
  if (!S.forwards.length) {
    return `<div class="empty"><div class="big-ic">${ic('forward', 30)}</div><h3>Set up port forwarding</h3>
      <div>Local (-L), remote (-R) and dynamic SOCKS (-D) tunnels run on the Termiyou server.</div>
      <button class="btn primary" data-act="new-forward">${ic('plus', 16)}New Rule</button></div>`;
  }
  return `<div class="section-title">Rules <span class="count">${list.length}</span></div>
    <div class="grid list">${list.map((f) => {
      const st = S.fwdStatus[f.id] || { state: 'stopped' };
      const on = st.state === 'running' || st.state === 'starting';
      const stTxt = st.state === 'running' ? `<span class="status-dot ok"></span>Active · ${st.conns} conn` : st.state === 'starting' ? '<span class="status-dot warn"></span>Starting…' : st.state === 'error' ? `<span class="status-dot err"></span>${esc(st.error)}` : '<span class="status-dot"></span>Stopped';
      return `<div class="card" data-act="edit-forward" data-id="${f.id}">
        <span class="badge ${f.type}">${FWD_LETTER[f.type]}</span>
        <div class="meta"><div class="title">${esc(f.label)}</div><div class="sub">${esc(fwdDescription(f))}</div></div>
        <div class="sub muted" style="font-size:12px;max-width:280px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${stTxt}</div>
        <label class="switch" data-act="toggle-forward" data-id="${f.id}" title="${on ? 'Stop' : 'Start'}"><input type="checkbox" ${on ? 'checked' : ''}><span></span></label></div>`;
    }).join('')}</div>`;
}
function editForward(f) {
  const isNew = !f;
  f = f || { type: 'local', bindAddress: '127.0.0.1' };
  openPanel({
    title: isNew ? 'New Port Forwarding Rule' : 'Edit Rule',
    body: `
      ${fld('Label', inp('label', f.label, { placeholder: 'e.g. Postgres on prod' }))}
      ${fld('Type', selInp('type', f.type, [['local', 'Local — listen here, connect from the remote host'], ['remote', 'Remote — listen on the remote host, connect from here'], ['dynamic', 'Dynamic — SOCKS5 proxy through the host']]))}
      ${fld('Host', selInp('hostId', f.hostId, hostOptions('', 'Select host…')))}
      <div class="fieldset"><div class="legend" data-bind-legend>Listen on</div>
        <div class="row">${fld('Bind address', inp('bindAddress', f.bindAddress, { placeholder: '127.0.0.1' }))}<div class="narrow">${fld('Port', inp('bindPort', f.bindPort || '', { type: 'number', min: 1, max: 65535 }))}</div></div></div>
      <div class="fieldset" data-dest><div class="legend">Destination</div>
        <div class="row">${fld('Host', inp('destHost', f.destHost, { placeholder: 'localhost' }))}<div class="narrow">${fld('Port', inp('destPort', f.destPort || '', { type: 'number', min: 1, max: 65535 }))}</div></div></div>
      ${checkInp('autoStart', f.autoStart, 'Start automatically when Termiyou starts')}`,
    foot: `${isNew ? '' : `<button class="btn danger" data-pact="delete">${ic('trash', 16)} Delete</button>`}<div class="grow"></div><button class="btn primary" data-pact="save">Save</button>`,
    onMount(p) {
      const sync = () => {
        const t = $('[name=type]', p).value;
        $('[data-dest]', p).classList.toggle('hidden', t === 'dynamic');
        $('[data-bind-legend]', p).textContent = t === 'remote' ? 'Listen on (remote host)' : 'Listen on (this machine)';
      };
      $('[name=type]', p).onchange = sync; sync();
      $('.panel-foot', p).onclick = async (e) => {
        const a = e.target.closest('[data-pact]'); if (!a) return;
        try {
          if (a.dataset.pact === 'delete') {
            if (!(await confirmDialog('Delete rule', `Delete "${f.label}"?`))) return;
            await api('DELETE', '/api/forwards/' + f.id);
          } else {
            const body = { ...f, ...readForm(p) };
            if (isNew) await api('POST', '/api/forwards', body); else await api('PUT', '/api/forwards/' + f.id, body);
          }
          await refresh('forwards'); closePanel(); renderList();
        } catch (err) { toastErr(err); }
      };
    },
  });
}
async function toggleForward(id) {
  const st = S.fwdStatus[id];
  const running = st && (st.state === 'running' || st.state === 'starting');
  try {
    if (running) S.fwdStatus = await api('POST', `/api/forwards/${id}/stop`, {});
    else {
      S.fwdStatus[id] = { state: 'starting' }; renderList();
      S.fwdStatus = await withSSH((x) => api('POST', `/api/forwards/${id}/start`, x));
    }
  } catch (e) { toastErr(e); S.fwdStatus = await api('GET', '/api/forwards/status').catch(() => S.fwdStatus); }
  renderList();
}

/* ---------- snippets ---------- */
function renderSnippets() {
  const q = S.search.trim().toLowerCase();
  const list = S.snippets.filter((s) => matches(q, s.label, s.script));
  if (!S.snippets.length) {
    return `<div class="empty"><div class="big-ic">${ic('code', 30)}</div><h3>Save your commands</h3>
      <div>Snippets can be pasted into any terminal, run on several hosts at once, or used as a host's startup command.</div>
      <button class="btn primary" data-act="new-snippet">${ic('plus', 16)}New Snippet</button></div>`;
  }
  return `<div class="section-title">Snippets <span class="count">${list.length}</span></div>
    <div class="grid ${S.layout === 'list' ? 'list' : ''}">${list.map((s) => `<div class="card" data-act="edit-snippet" data-id="${s.id}">
      <div class="avatar" style="background:#e08a3c">${ic('code', 20)}</div>
      <div class="meta"><div class="title">${esc(s.label)}</div><div class="sub mono">${esc(s.script.split('\n')[0])}</div></div>
      <div class="actions"><button class="icon-btn" data-act="run-snippet" data-id="${s.id}" title="Run on hosts">${ic('play', 16)}</button></div></div>`).join('')}</div>`;
}
function editSnippet(s) {
  const isNew = !s;
  s = s || {};
  const sessions = SESSIONS.filter((x) => x.state === 'connected');
  openPanel({
    title: isNew ? 'New Snippet' : 'Edit Snippet',
    body: `${fld('Label', inp('label', s.label, { placeholder: 'e.g. Disk usage' }))}
      ${fld('Script', `<textarea class="code" name="script" placeholder="df -h">${esc(s.script)}</textarea>`)}
      ${!isNew ? `<div class="fieldset"><div class="legend">${ic('play', 14)} Run</div>
        ${sessions.length ? `<div class="row" style="margin-bottom:10px"><select data-run-session>${sessions.map((x) => `<option value="${x.id}">${esc(x.label)}</option>`).join('')}</select><button type="button" class="btn" style="flex:0 0 auto" data-run-term>Paste in terminal</button></div>` : '<div class="hint" style="margin:0 0 10px">Open a terminal to paste this snippet into it.</div>'}
        <button type="button" class="btn block" data-run-hosts style="margin-bottom:12px">${ic('server', 16)}Execute on hosts…</button></div>` : ''}`,
    foot: `${isNew ? '' : `<button class="btn danger" data-pact="delete">${ic('trash', 16)} Delete</button>`}<div class="grow"></div><button class="btn primary" data-pact="save">Save</button>`,
    onMount(p) {
      p.addEventListener('click', (e) => {
        if (e.target.closest('[data-run-term]')) {
          const x = SESSIONS.find((y) => y.id === $('[data-run-session]', p).value);
          if (x) { x.paste($('[name=script]', p).value, true); switchTab(x.id); }
        }
        if (e.target.closest('[data-run-hosts]')) runSnippetOnHosts({ ...s, script: $('[name=script]', p).value });
      });
      $('.panel-foot', p).onclick = async (e) => {
        const a = e.target.closest('[data-pact]'); if (!a) return;
        try {
          if (a.dataset.pact === 'delete') {
            if (!(await confirmDialog('Delete snippet', `Delete "${s.label}"?`))) return;
            await api('DELETE', '/api/snippets/' + s.id);
          } else {
            const body = { ...s, ...readForm(p) };
            if (!body.label) body.label = body.script.split('\n')[0].slice(0, 40) || 'Snippet';
            if (isNew) await api('POST', '/api/snippets', body); else await api('PUT', '/api/snippets/' + s.id, body);
          }
          await refresh('snippets'); closePanel(); renderList();
        } catch (err) { toastErr(err); }
      };
    },
  });
}
async function runSnippetOnHosts(s) {
  if (!S.hosts.length) return toast('Add a host first', 'error');
  const ids = await modal({
    title: `Run "${s.label}"`,
    width: 480,
    body: `<p>Runs non-interactively on each selected host and shows the output.</p>
      <div style="max-height:300px;overflow:auto">${S.hosts.map((h) => `<label class="check"><input type="checkbox" value="${h.id}"><span>${esc(h.label)} <span class="muted">${esc(h.address)}</span></span></label>`).join('')}</div>`,
    buttons: [{ label: 'Cancel', value: null }, { label: 'Run', primary: true, value: (r) => $$('input:checked', r).map((i) => i.value) }],
  });
  if (!ids || !ids.length) return;
  const results = [];
  for (const id of ids) {
    const h = byId(S.hosts, id);
    try {
      const r = await withSSH((x) => api('POST', '/api/exec', { hostId: id, script: s.script, ...x }));
      results.push({ h, out: r.output, code: r.exitCode });
    } catch (e) { results.push({ h, out: e.message, code: 'error' }); }
  }
  modal({
    title: 'Snippet results', width: 720,
    body: results.map((r) => `<div style="display:flex;align-items:center;gap:8px;font-weight:600"><span class="status-dot ${r.code === 0 ? 'ok' : 'err'}"></span>${esc(r.h.label)}<span class="muted" style="font-weight:400">exit ${esc(r.code)}</span></div><pre class="out mono">${esc(r.out || '(no output)')}</pre>`).join(''),
    buttons: [{ label: 'Close', value: true, primary: true }],
  });
}

/* ---------- guest shares ---------- */
const SHARE_DURATIONS = [[1, '1 hour'], [8, '8 hours'], [24, '24 hours'], [72, '3 days'], [168, '7 days (maximum)']];

function shareDialog(h) {
  if (!h) return;
  modal({
    title: `Share "${h.label}" with a guest`, width: 480,
    body: `${fld('Guest email', '<input type="email" name="email" placeholder="guest@example.com" autocomplete="off" spellcheck="false">')}
      ${fld('Access lasts', selInp('durationHours', 24, SHARE_DURATIONS))}
      <div class="fieldset"><div class="legend">${ic('lock', 14)} Permissions</div>
        ${checkInp('terminal', true, 'Terminal')}
        ${checkInp('sftp', false, 'SFTP (files)')}
        <div data-sftp-level class="hidden" style="margin-top:8px">${fld('SFTP access', selInp('sftpLevel', 'ro', [['ro', 'Read only (browse and download; the guest can read anything the SSH account can read)'], ['rw', 'Read and write (upload, edit, delete)']]))}</div>
      </div>
      <div class="hint">The guest gets a link by email and must confirm a code sent to the same address. They never see the host address, username, password or keys. Their sessions are recorded and logged. Access ends at expiry or when you revoke the share. Sharing only works while you are logged in on the server.</div>
      <div class="login-err" data-share-err style="text-align:left"></div>`,
    buttons: [{ label: 'Cancel', value: null }, {
      label: 'Send invitation', primary: true,
      value: async (r) => {
        const f = readForm(r);
        const err = $('[data-share-err]', r);
        err.textContent = '';
        const email = f.email.trim();
        if (!/^[^\s@<>,;]+@[^\s@<>,;]+\.[^\s@<>,;]+$/.test(email)) { err.textContent = 'Enter a valid email address'; return undefined; }
        if (!f.terminal && !f.sftp) { err.textContent = 'Choose Terminal and/or SFTP'; return undefined; }
        try {
          await api('POST', '/api/shares', { hostId: h.id, email, durationHours: +f.durationHours, terminal: f.terminal, sftp: f.sftp ? f.sftpLevel : '' });
        } catch (e) { err.textContent = e.message; return undefined; }
        return true;
      },
    }],
    onOpen(r) {
      const sync = () => $('[data-sftp-level]', r).classList.toggle('hidden', !$('input[name=sftp]', r).checked);
      r.addEventListener('change', sync);
      sync();
    },
  }).then(async (ok) => {
    if (ok !== true) return;
    toast(`Invitation sent. Manage it under Shares.`, 'ok');
    await refresh('shares').catch(() => {});
    if (S.section === 'shares') renderList();
  });
}

function shareExpiryText(sh) {
  const left = new Date(sh.expiresAt) - Date.now();
  if (sh.status === 'revoked') return 'Revoked ' + fmtAgo(sh.revokedAt);
  if (left <= 0) return 'Expired ' + fmtAgo(sh.expiresAt);
  return 'Ends in ' + fmtDuration(left);
}
function renderShares() {
  const q = S.search.trim().toLowerCase();
  const list = S.shares.slice().sort((a, b) => (a.createdAt < b.createdAt ? 1 : -1)).filter((s) => matches(q, s.hostLabel, s.guestEmail, s.status));
  if (!S.shares.length) {
    return `<div class="empty"><div class="big-ic">${ic('link', 30)}</div><h3>No shares yet</h3>
      <div>Give a guest time-limited terminal or SFTP access to one host without sharing credentials. Open a host and choose Share.</div></div>`;
  }
  const perms = (s) => [s.terminal ? 'Terminal' : '', s.sftp ? (s.sftp === 'rw' ? 'SFTP read/write' : 'SFTP read only') : ''].filter(Boolean).join(', ');
  return `<div class="share-list">${list.map((s) => `<div class="share-row">
      <div class="avatar" style="background:#5b7cfa">${ic('link', 18)}</div>
      <div class="meta"><div class="title">${esc(s.hostLabel || 'Deleted host')} <span class="muted" style="font-weight:400">for</span> ${esc(s.guestEmail)}</div>
        <div class="sub">${esc(perms(s))} · ${esc(shareExpiryText(s))}${s.connected ? ' · connected now' : ''}</div></div>
      <span class="share-status ${esc(s.status)}">${esc(s.status)}</span>
      <div class="actions">
        ${s.status === 'pending' || s.status === 'active' ? `<button class="btn sm danger" data-act="revoke-share" data-id="${s.id}">Revoke</button>` : ''}
        <button class="icon-btn" data-act="del-share" data-id="${s.id}" title="Delete">${ic('trash', 16)}</button>
      </div></div>`).join('') || '<div class="muted">No matching shares.</div>'}</div>`;
}

/* ---------- known hosts / logs ---------- */
function renderKnownHosts() {
  const q = S.search.trim().toLowerCase();
  const list = S.knownhosts.filter((k) => matches(q, k.host, k.keyType, k.fingerprint));
  if (!S.knownhosts.length) {
    return `<div class="empty"><div class="big-ic">${ic('shield', 30)}</div><h3>No known hosts yet</h3>
      <div>When you trust a server's host key on first connection it is saved here and checked on every later connection.</div></div>`;
  }
  return `<table class="table"><thead><tr><th>Host</th><th>Key type</th><th>Fingerprint</th><th>Added</th><th></th></tr></thead><tbody>
    ${list.map((k) => `<tr><td><b>${esc(k.host)}</b></td><td>${esc(k.keyType)}</td><td class="mono">${esc(k.fingerprint)}</td><td class="muted">${fmtDate(k.createdAt)}</td>
      <td style="text-align:right;white-space:nowrap"><button class="icon-btn" data-act="copy-text" data-v="${esc(k.publicKey)}" title="Copy key">${ic('copy', 16)}</button><button class="icon-btn" data-act="del-known" data-id="${k.id}" title="Remove">${ic('trash', 16)}</button></td></tr>`).join('')}
    </tbody></table>`;
}
function renderLogs() {
  const q = S.search.trim().toLowerCase();
  const list = S.history.slice().reverse().filter((h) => matches(q, h.label, h.address, h.username, h.status, h.guest));
  if (!S.history.length) {
    return `<div class="empty"><div class="big-ic">${ic('clock', 30)}</div><h3>No connection history</h3><div>Every SSH session you open is logged here.</div></div>`;
  }
  const dot = { connected: 'ok', closed: '', failed: 'err', connecting: 'warn' };
  return `<table class="table"><thead><tr><th>Host</th><th>User</th><th>Status</th><th>Started</th><th>Duration</th><th></th></tr></thead><tbody>
    ${list.map((h) => `<tr><td><b>${esc(h.label)}</b>${h.guest ? ` <span class="tag guest" title="Session opened by a guest through a share">Guest: ${esc(h.guest)}</span>` : ''}<div class="muted" style="font-size:12px">${esc(h.address)}</div></td><td>${esc(h.username)}</td>
      <td><span class="status-dot ${dot[h.status] || ''}"></span>${esc(h.status)}${h.error ? `<div class="muted" style="font-size:12px;max-width:340px">${esc(h.error)}</div>` : ''}</td>
      <td class="muted">${fmtAgo(h.startedAt)}</td><td class="muted">${h.endedAt ? fmtDuration(new Date(h.endedAt) - new Date(h.startedAt)) : h.status === 'connected' ? 'active' : ''}</td>
      <td style="text-align:right;white-space:nowrap">${h.recorded ? `<button class="btn sm" data-act="replay-log" data-id="${h.id}" title="Replay the recorded session (${esc(fmtSize(h.recordingBytes))})">${ic('play', 14)}Replay</button><button class="icon-btn" data-act="del-rec" data-id="${h.id}" title="Delete recording">${ic('x', 16)}</button>` : ''}
        ${byId(S.hosts, h.hostId) ? `<button class="btn sm" data-act="connect" data-id="${h.hostId}">Connect</button>` : ''}
        <button class="icon-btn" data-act="del-log" data-id="${h.id}" title="Remove">${ic('trash', 16)}</button></td></tr>`).join('')}
    </tbody></table>`;
}

/* ---------- settings ---------- */
function applyAppTheme() {
  document.documentElement.dataset.theme = S.settings.appTheme === 'light' ? 'light' : 'dark';
}
function renderSettings() {
  const st = S.settings;
  const t = TERM_THEMES[st.termTheme] || TERM_THEMES.termiyou;
  const row = settingRow;
  const sw = (k) => `<label class="switch"><input type="checkbox" data-setting="${k}" ${st[k] ? 'checked' : ''}><span></span></label>`;
  const sel = (k, opts) => `<select data-setting="${k}">${opts.map(([v, l]) => `<option value="${esc(v)}" ${String(st[k]) === String(v) ? 'selected' : ''}>${esc(l)}</option>`).join('')}</select>`;
  const pal = ['black', 'red', 'green', 'yellow', 'blue', 'magenta', 'cyan', 'white'];
  return `<div class="settings">
    <div class="section-title">Appearance</div>
    <div class="card-s">
      ${row('App theme', '', sel('appTheme', [['dark', 'Dark'], ['light', 'Light']]))}
      <div class="srow stack"><div class="srow-line"><div class="lbl">Terminal theme</div><div class="ctl">${sel('termTheme', Object.entries(TERM_THEMES).map(([k, v]) => [k, v.name]))}</div></div>
        <div class="theme-preview" style="background:${t.background};color:${t.foreground}"><span style="color:${t.green}">user@server</span>:<span style="color:${t.blue}">~/app</span>$ ls -la<br>
          ${pal.map((c) => `<span style="color:${t[c]}">■</span>`).join(' ')} &nbsp; ${pal.map((c) => `<span style="color:${t['bright' + c[0].toUpperCase() + c.slice(1)]}">■</span>`).join(' ')}</div></div>
    </div>
    <div class="section-title">Terminal</div>
    <div class="card-s">
      ${row('Font size', '', `<input type="number" min="8" max="32" data-setting="fontSize" value="${st.fontSize}" style="width:90px">`)}
      ${row('Font family', '', `<input type="text" data-setting="fontFamily" value="${esc(st.fontFamily)}">`)}
      ${row('Cursor style', '', sel('cursorStyle', [['block', 'Block'], ['bar', 'Bar'], ['underline', 'Underline']]))}
      ${row('Cursor blink', '', sw('cursorBlink'))}
      ${row('Scrollback lines', '', `<input type="number" min="100" max="200000" step="1000" data-setting="scrollback" value="${st.scrollback}" style="width:120px">`)}
      ${row('Copy on select', 'Selected text is copied to the clipboard', sw('copyOnSelect'))}
      ${row('Right-click pastes', 'Paste clipboard on right click', sw('rightClickPaste'))}
    </div>
    <div class="section-title">Connection</div>
    <div class="card-s">
      ${row('Keep-alive interval', 'Seconds between SSH keep-alive packets (0 = off). Hosts can override.', `<input type="number" min="0" max="3600" data-setting="keepAlive" value="${st.keepAlive}" style="width:90px">`)}
      ${row('Restore tabs on startup', 'Re-open the terminal tabs and SFTP panes from your last session', sw('restoreWorkspace'))}
    </div>
    <div class="section-title">Session recording</div>
    <div class="card-s">
      ${row('Record sessions', 'Save terminal output of each SSH session so it can be replayed from Logs. Keystrokes are not recorded. Files stay on the server, not in the vault.', sw('recordSessions'))}
      ${row('Keep recordings for', 'Days before recordings are deleted (0 = keep until the log entry is removed)', `<input type="number" min="0" max="3650" data-setting="recordingRetentionDays" value="${st.recordingRetentionDays || 0}" style="width:90px">`)}
    </div>
    <div class="section-title">Autocomplete</div>
    <div class="card-s">
      ${row('Autocomplete suggestions', 'Suggest commands from your typed history and snippets. Typed commands are stored in the vault; input at password prompts and in full-screen programs (vim, less) is never stored.', sw('autocomplete'))}
      ${row('Command history', `${(S.commands || []).length} saved commands`, `<button class="btn sm" data-act="clear-commands">${ic('trash', 14)}Clear command history</button>`)}
    </div>
    <div class="section-title">Vault storage</div>
    <div class="card-s">
      ${row('Backend', '', `<span class="mono">${esc(S.info.backend)}</span>`)}
      ${renderSharingRow()}
      ${row('Encryption at rest', 'AES-256-GCM, protected by your account key. Covers the vault, recordings and exports.', `<span><span class="status-dot ok"></span>Always on</span>`)}
      ${row('Reload from storage', 'Pull the latest copy (for example after editing on another machine)', `<button class="btn sm" data-act="vault-reload">${ic('refresh', 14)}Reload</button>`)}
      ${row('Import hosts', 'From ~/.ssh/config, PuTTY or CSV. Duplicates are skipped; passwords and keys are not imported.', `<button class="btn sm" data-act="import-hosts">${ic('upload', 14)}Import hosts</button>`)}
      ${row('Export / import', 'Encrypted backup, importing needs the same encryption key (older plaintext backups can still be imported)', `<button class="btn sm" data-act="vault-export">${ic('download', 14)}Export</button><button class="btn sm" data-act="vault-import">${ic('upload', 14)}Import</button>`)}
    </div>
    ${renderSyncSection()}
    <div class="section-title">Account</div><div class="card-s">
      ${row('Signed in as', S.info.user ? `Role: ${S.info.user.role}` : '', `<span class="mono">${esc(S.info.user ? S.info.user.email : '')}</span>`)}
      ${row('Change key', 'Choose a new encryption key. Your data stays readable.', `<button class="btn sm" data-act="change-key">${ic('key', 14)}Change key</button>`)}
      ${renderPasskeysRow()}
      ${renderBioRow()}
      ${row('Recovery code', 'Create a new recovery code. The old one stops working.', `<button class="btn sm" data-act="regen-recovery">${ic('refresh', 14)}New code</button>`)}
      ${row('Log out', 'Ends your session in this browser. Your key is asked again at the next login.', `<button class="btn sm danger" data-act="logout">${ic('logout', 14)}Log out</button>`)}</div>
    ${isAdmin() ? renderUsers() : ''}
    <div class="section-title">About</div><div class="card-s">
      ${row('Version', 'The Termiyou build running here.', `<span class="mono">${esc(S.info.version || 'dev')}</span>`)}</div>
  </div>`;
}
async function saveSetting(el) {
  const k = el.dataset.setting;
  let v = el.type === 'checkbox' ? el.checked : el.type === 'number' ? +el.value : el.value;
  S.settings = { ...S.settings, [k]: v };
  try { S.settings = await api('PUT', '/api/settings', S.settings); } catch (e) { toastErr(e); }
  applyAppTheme();
  SESSIONS.forEach((s) => s.applySettings());
  if (k === 'termTheme') renderList();
}

/* ---------- event wiring ---------- */
function initVault() {
  $('.sidebar').addEventListener('scroll', updateNavFade, { passive: true });
  window.addEventListener('resize', revealActiveNav);
  $('#nav').onclick = (e) => { const b = e.target.closest('[data-section]'); if (b) setSection(b.dataset.section); };
  $('.nav-bottom').onclick = (e) => { const b = e.target.closest('[data-section]'); if (b) setSection(b.dataset.section); };
  const c = $('#vaultContent');
  c.addEventListener('change', (e) => { if (e.target.dataset.setting) saveSetting(e.target); });
  c.addEventListener('contextmenu', (e) => {
    const card = e.target.closest('.card.host');
    if (card) { e.preventDefault(); hostMenu(byId(S.hosts, card.dataset.id), e.clientX, e.clientY); return; }
    const g = e.target.closest('.card.group');
    if (g) {
      e.preventDefault();
      const grp = byId(S.groups, g.dataset.id);
      ctxMenu(e.clientX, e.clientY, [
        { label: 'Open', icon: 'folder', action: () => { S.groupId = grp.id; renderList(); } },
        { label: 'Edit', icon: 'edit', action: () => editGroup(grp) },
        { label: 'New host in group', icon: 'plus', action: () => editHost(null, { groupId: grp.id }) },
      ]);
    }
  });
  c.addEventListener('click', async (e) => {
    const el = e.target.closest('[data-act]');
    if (!el) return;
    const id = el.dataset.id;
    const act = el.dataset.act;
    if (act === 'toggle-forward') e.preventDefault();
    if (act.startsWith('sync-')) return syncAction(act);
    switch (act) {
      case 'connect': return openSession({ hostId: id });
      case 'edit-host': return editHost(byId(S.hosts, id));
      case 'sftp-host': return openSFTPForHost(id);
      case 'share-host': return shareDialog(byId(S.hosts, id));
      case 'refresh-shares': await refresh('shares').catch(toastErr); return renderList();
      case 'revoke-share':
        if (!(await confirmDialog('Revoke share', 'The guest is disconnected immediately and the link stops working.', { okLabel: 'Revoke' }))) return;
        await api('POST', `/api/shares/${id}/revoke`, {}).catch(toastErr); await refresh('shares'); return renderList();
      case 'del-share':
        if (!(await confirmDialog('Delete share', 'The share is revoked (guests are disconnected) and removed from this list.', { okLabel: 'Delete' }))) return;
        await api('DELETE', '/api/shares/' + id).catch(toastErr); await refresh('shares'); return renderList();
      case 'host-menu': { const r = el.getBoundingClientRect(); return hostMenu(byId(S.hosts, id), r.right, r.bottom + 4); }
      case 'new-host': return editHost(null);
      case 'refresh-status': return checkHostStatus();
      case 'new-menu': {
        const r = el.getBoundingClientRect();
        return ctxMenu(r.left - 120, r.bottom + 4, [
          { label: 'New Host', icon: 'server', action: () => editHost(null) },
          { label: 'New Group', icon: 'folder', action: () => editGroup(null) },
          { label: 'Quick connect…', icon: 'zap', action: () => newConnectionDialog() },
        ]);
      }
      case 'layout': S.layout = el.dataset.v; localStorage.setItem('termiyou.layout', S.layout); return renderVault();
      case 'open-group': S.groupId = id; S.search = ''; const s = $('#vaultSearch'); if (s) s.value = ''; return renderList();
      case 'edit-group': return editGroup(byId(S.groups, id));
      case 'tag': S.tag = S.tag === el.dataset.v ? '' : el.dataset.v; return renderList();
      case 'gen-key': return generateKeyDialog();
      case 'import-key': return editKey(null);
      case 'key-menu': {
        const r = el.getBoundingClientRect();
        return ctxMenu(r.left - 120, r.bottom + 4, [
          { label: 'Generate key', icon: 'key', action: generateKeyDialog },
          { label: 'Import / paste key', icon: 'upload', action: () => editKey(null) },
        ]);
      }
      case 'edit-key': return editKey(byId(S.keys, id));
      case 'copy-pub': return copyText(byId(S.keys, id).publicKey);
      case 'new-identity': return editIdentity(null);
      case 'edit-identity': return editIdentity(byId(S.identities, id));
      case 'new-forward': return editForward(null);
      case 'edit-forward': return editForward(byId(S.forwards, id));
      case 'toggle-forward': return toggleForward(id);
      case 'new-snippet': return editSnippet(null);
      case 'edit-snippet': return editSnippet(byId(S.snippets, id));
      case 'run-snippet': return runSnippetOnHosts(byId(S.snippets, id));
      case 'copy-text': return copyText(el.dataset.v);
      case 'del-known':
        if (!(await confirmDialog('Remove known host', 'You will be asked to verify this server again on the next connection.', { okLabel: 'Remove' }))) return;
        await api('DELETE', '/api/knownhosts/' + id).catch(toastErr); await refresh('knownhosts'); return renderList();
      case 'replay-log': return openReplay(byId(S.history, id));
      case 'del-rec':
        if (!(await confirmDialog('Delete recording', 'The recorded session is removed. The log entry stays.', { okLabel: 'Delete' }))) return;
        await api('DELETE', '/api/recordings/' + id).catch(toastErr); await refresh('history'); return renderList();
      case 'del-log': await api('DELETE', '/api/history/' + id).catch(toastErr); await refresh('history'); return renderList();
      case 'clear-logs':
        if (!(await confirmDialog('Clear history', 'Remove all connection logs?', { okLabel: 'Clear' }))) return;
        await api('DELETE', '/api/history').catch(toastErr); await refresh('history'); return renderList();
      case 'clear-commands':
        if (!(await confirmDialog('Clear command history', 'Remove all saved commands used for autocomplete?', { okLabel: 'Clear' }))) return;
        await api('DELETE', '/api/commands').catch(toastErr); S.commands = []; return renderList();
      case 'import-hosts': return importHostsDialog();
      case 'vault-export': downloadUrl('/api/vault/export', 'termiyou-vault.encrypted.json'); return;
      case 'vault-import': {
        const t = await readFileText('.json,application/json');
        if (t == null) return;
        if (!(await confirmDialog('Import vault', 'This replaces everything in the current vault.', { okLabel: 'Replace' }))) return;
        try { await api('POST', '/api/vault/import', t); await loadAll(); renderVault(); toast('Vault imported', 'ok'); } catch (err) { toastErr(err); }
        return;
      }
      case 'vault-reload':
        try { await api('POST', '/api/vault/reload', {}); await loadAll(); renderVault(); toast('Vault reloaded', 'ok'); } catch (err) { toastErr(err); }
        return;
      case 'change-key': return changeKeyDialog();
      case 'regen-recovery': return regenRecoveryDialog();
      case 'passkey-add': return addPasskeyDialog();
      case 'bio-add': return addBioDialog();
      case 'bio-remove':
        try { await nativeBio.remove(S.info.user.email); toast('Fingerprint or face unlock removed', 'ok'); } catch (err) { toastErr(err); }
        return loadBio();
      case 'passkey-remove':
        try { await api('DELETE', `/api/account/passkeys/${encodeURIComponent(id)}`); toast('Passkey removed', 'ok'); } catch (err) { toastErr(err); }
        return loadPasskeys();
      case 'users-refresh': return loadUsers();
      case 'user-toggle': {
        const dis = !!el.dataset.disabled;
        try { await api('POST', `/api/admin/users/${encodeURIComponent(id)}/${dis ? 'enable' : 'disable'}`, {}); } catch (err) { toastErr(err); }
        return loadUsers();
      }
      case 'user-delete': {
        const u = (S.users || []).find((x) => x.id === id);
        if (!(await confirmDialog('Delete user', `Permanently delete ${u ? u.email : 'this user'} with their vault and recordings? This cannot be undone.`, { okLabel: 'Delete' }))) return;
        try { await api('DELETE', '/api/admin/users/' + encodeURIComponent(id)); } catch (err) { toastErr(err); }
        return loadUsers();
      }
      case 'logout': await api('POST', '/api/auth/logout', {}); location.reload(); return;
    }
  });
  setInterval(async () => {
    if (S.tab !== 'vault' || S.section !== 'shares' || document.hidden || $('#modalRoot').children.length) return;
    try { await refresh('shares'); renderList(); } catch { /* ignore */ }
  }, 10000);
  // Poll forward status while that section is open.
  setInterval(async () => {
    if (S.tab !== 'vault' || S.section !== 'forwards' || document.hidden) return;
    try { S.fwdStatus = await api('GET', '/api/forwards/status'); renderList(); } catch { /* ignore */ }
  }, 3000);
}
