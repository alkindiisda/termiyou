'use strict';
// Host import parsers (ssh_config, PuTTY .reg, JSON, generic CSV) and the Settings import dialog.
// Passwords and key contents are never read. Parsers return { label, address, port, username, jumpAlias, tags }.

function impHost(o) {
  const port = parseInt(o.port, 10);
  return {
    label: String(o.label || o.address || '').trim(),
    address: String(o.address || '').trim(),
    port: port > 0 && port < 65536 ? port : 22,
    username: String(o.username || '').trim(),
    jumpAlias: String(o.jumpAlias || '').trim(),
    tags: (o.tags || []).filter(Boolean),
  };
}

function parseSSHConfig(text) {
  const out = [];
  let cur = null;
  const flush = () => { if (cur) cur.forEach((h) => out.push(h)); cur = null; };
  for (let line of String(text).split(/\r?\n/)) {
    line = line.trim();
    if (!line || line[0] === '#') continue;
    const m = line.match(/^(\S+?)\s*(?:=\s*|\s+)(.*)$/);
    if (!m) continue;
    const key = m[1].toLowerCase();
    const val = m[2].trim().replace(/^"(.*)"$/, '$1');
    if (key === 'host') {
      flush();
      cur = val.split(/\s+/).filter((p) => p && !/[*?!]/.test(p)).map((p) => ({ label: p, address: p, port: 22, username: '', jumpAlias: '' }));
      continue;
    }
    if (key === 'match') { flush(); continue; }
    if (!cur) continue;
    for (const h of cur) {
      if (key === 'hostname') h.address = val;
      else if (key === 'user') h.username = val;
      else if (key === 'port') h.port = val;
      else if (key === 'proxyjump' && val.toLowerCase() !== 'none') {
        // First hop only; strip user@ and :port to get an alias.
        h.jumpAlias = val.split(',')[0].trim().replace(/^[^@]*@/, '').replace(/:\d+$/, '');
      }
    }
  }
  flush();
  return out.map(impHost);
}

function parseCSVRows(text) {
  const rows = [];
  let row = [], f = '', q = false;
  const s = String(text).replace(/^\uFEFF/, '');
  for (let i = 0; i < s.length; i++) {
    const c = s[i];
    if (q) {
      if (c === '"') { if (s[i + 1] === '"') { f += '"'; i++; } else q = false; } else f += c;
    } else if (c === '"') q = true;
    else if (c === ',') { row.push(f); f = ''; }
    else if (c === '\n' || c === '\r') {
      if (c === '\r' && s[i + 1] === '\n') i++;
      row.push(f); f = '';
      if (row.some((x) => x.trim())) rows.push(row);
      row = [];
    } else f += c;
  }
  row.push(f);
  if (row.some((x) => x.trim())) rows.push(row);
  return rows;
}

const IMP_COLS = {
  label: ['name', 'label', 'alias', 'title'],
  address: ['host', 'hostname', 'hostname/ip', 'address', 'ip', 'hostnameorip', 'host name'],
  port: ['port'],
  username: ['user', 'username', 'login'],
  group: ['group', 'groups'],
  tags: ['tags', 'tag'],
  protocol: ['protocol'],
};

function parseCSV(text) {
  const rows = parseCSVRows(text);
  if (!rows.length) return [];
  const head = rows[0].map((h) => h.trim().toLowerCase());
  const idx = {};
  for (const k of Object.keys(IMP_COLS)) idx[k] = head.findIndex((h) => IMP_COLS[k].includes(h));
  if (idx.address < 0) return [];
  const out = [];
  for (const r of rows.slice(1)) {
    const get = (k) => (idx[k] >= 0 ? (r[idx[k]] || '').trim() : '');
    if (get('protocol') && !/^ssh/i.test(get('protocol'))) continue;
    const tags = get('tags').split(/[,;|]/).map((t) => t.trim());
    if (get('group')) tags.push(get('group').split('/').pop().trim());
    out.push(impHost({ label: get('label'), address: get('address'), port: get('port'), username: get('username'), tags }));
  }
  return out.filter((h) => h.address);
}

function parseJSONHosts(text) {
  let data;
  try { data = JSON.parse(text); } catch (e) { return []; }
  const list = Array.isArray(data) ? data : (data.hosts || data.items || []);
  const out = [];
  for (const x of list) {
    if (!x || typeof x !== 'object') continue;
    const address = x.address || x.hostname || x.host || x.ip;
    if (!address) continue;
    const tags = Array.isArray(x.tags) ? x.tags.map((t) => (typeof t === 'string' ? t : t && t.label)) : [];
    out.push(impHost({ label: x.label || x.name, address, port: x.port, username: x.username || x.user, tags }));
  }
  return out;
}

function parsePuTTYReg(text) {
  const out = [];
  let cur = null;
  const flush = () => { if (cur && cur.address && (!cur.protocol || cur.protocol === 'ssh')) out.push(impHost(cur)); cur = null; };
  const unq = (v) => v.replace(/^"(.*)"$/, '$1').replace(/\\\\/g, '\\').replace(/\\"/g, '"');
  for (let line of String(text).replace(/^\uFEFF/, '').split(/\r?\n/)) {
    line = line.trim();
    const sec = line.match(/^\[(.+)\]$/);
    if (sec) {
      flush();
      const m = sec[1].match(/\\PuTTY\\Sessions\\(.+)$/i);
      if (m) {
        let name = m[1];
        try { name = decodeURIComponent(name); } catch (e) { /* keep raw */ }
        cur = { label: name, address: '', port: 22, username: '', protocol: '' };
      }
      continue;
    }
    if (!cur) continue;
    const kv = line.match(/^"([^"]+)"=(.*)$/);
    if (!kv) continue;
    const k = kv[1].toLowerCase(), v = kv[2];
    if (k === 'hostname') cur.address = unq(v);
    else if (k === 'username') cur.username = unq(v);
    else if (k === 'protocol') cur.protocol = unq(v).toLowerCase();
    else if (k === 'portnumber') { const d = v.match(/^dword:([0-9a-f]+)$/i); if (d) cur.port = parseInt(d[1], 16); }
  }
  flush();
  return out;
}

function detectImportFormat(text) {
  const t = String(text).replace(/^\uFEFF/, '').trim();
  if (!t) return '';
  if (/^Windows Registry Editor/i.test(t) || /^\[HKEY_[^\]]*PuTTY/im.test(t)) return 'putty';
  if (t[0] === '[' || t[0] === '{') return 'json';
  const first = t.split(/\r?\n/)[0].toLowerCase();
  if (first.includes(',') && /(^|,)\s*"?(host|hostname|hostname\/ip|address|ip)"?\s*(,|$)/.test(first)) return 'csv';
  return 'sshconfig';
}

const IMP_PARSERS = { sshconfig: parseSSHConfig, putty: parsePuTTYReg, json: parseJSONHosts, csv: parseCSV };
const IMP_NAMES = { sshconfig: '~/.ssh/config', putty: 'PuTTY .reg', json: 'JSON', csv: 'CSV' };

function parseHostImport(text, format) {
  const f = format || detectImportFormat(text);
  return { format: f, hosts: f && IMP_PARSERS[f] ? IMP_PARSERS[f](text) : [] };
}

const impKey = (h) => `${String(h.address).toLowerCase()}|${h.port}|${h.username}`;

// Marks hosts already present (same address+port+username) or repeated within the batch.
function markDuplicates(hosts, existing) {
  const seen = new Set(existing.map((h) => impKey({ address: h.address || '', port: h.port || 22, username: h.username || '' })));
  return hosts.map((h) => {
    const k = impKey(h);
    const dup = seen.has(k);
    seen.add(k);
    return { ...h, dup };
  });
}

if (typeof module !== 'undefined' && module.exports) {
  module.exports = { parseSSHConfig, parseCSV, parseJSONHosts, parsePuTTYReg, detectImportFormat, parseHostImport, markDuplicates, saveImportedHosts };
}

/* Two-pass save: POST every host, then PUT jumpHostId by label. Returns counts instead of throwing so a
   mid-batch failure can report how many hosts were already created. */
async function saveImportedHosts(picked, existing, api) {
  const counts = new Map();
  existing.forEach((h) => counts.set(h.label, (counts.get(h.label) || 0) + 1));
  picked.forEach((h) => counts.set(h.label, (counts.get(h.label) || 0) + 1));
  const ids = new Map(existing.map((h) => [h.label, h.id]));
  const created = [];
  let added = 0, unlinked = 0;
  try {
    for (const h of picked) {
      const saved = await api('POST', '/api/hosts', { label: h.label, address: h.address, port: h.port, username: h.username, tags: h.tags });
      ids.set(h.label, saved.id); created.push([h, saved]); added++;
    }
    for (const [h, saved] of created) {
      if (!h.jumpAlias) continue;
      const jid = counts.get(h.jumpAlias) === 1 ? ids.get(h.jumpAlias) : null;
      if (!jid) { unlinked++; continue; }
      if (jid !== saved.id) await api('PUT', '/api/hosts/' + saved.id, { ...saved, jumpHostId: jid });
    }
  } catch (error) { return { added, unlinked, error }; }
  return { added, unlinked };
}

async function importHostsDialog() {
  let items = [];
  const body = `<div class="field"><span>Paste text or choose a file</span>
    <textarea name="src" rows="7" class="mono" placeholder="~/.ssh/config, PuTTY .reg export, JSON, or CSV (name,host,port,user)"></textarea></div>
    <div class="row" style="gap:8px;align-items:center"><button type="button" class="btn sm" data-imp-file>${ic('upload', 14)}Choose file</button>
    <select name="fmt"><option value="">Auto-detect</option>${Object.keys(IMP_NAMES).map((k) => `<option value="${k}">${esc(IMP_NAMES[k])}</option>`).join('')}</select></div>
    <div class="hint">Passwords and key contents are never imported.</div>
    <div data-imp-list style="margin-top:10px;max-height:240px;overflow:auto"></div>`;
  const run = (root, close) => {
    const ta = root.querySelector('textarea[name=src]'), sel = root.querySelector('select[name=fmt]'), list = root.querySelector('[data-imp-list]');
    const render = () => {
      const r = parseHostImport(ta.value, sel.value);
      items = markDuplicates(r.hosts, S.hosts);
      if (!ta.value.trim()) { list.innerHTML = ''; return; }
      list.innerHTML = items.length
        ? `<div class="hint">Detected: ${esc(IMP_NAMES[r.format] || '?')}, ${items.length} host${items.length === 1 ? '' : 's'}</div>` +
          items.map((h, i) => `<label class="check"><input type="checkbox" data-imp="${i}" ${h.dup ? 'disabled' : 'checked'}><span>${esc(h.label)} <span class="mono">${esc((h.username ? h.username + '@' : '') + h.address + ':' + h.port)}</span>${h.dup ? ' (duplicate, skipped)' : ''}</span></label>`).join('')
        : '<div class="hint">No hosts found in this input.</div>';
    };
    ta.addEventListener('input', render); sel.addEventListener('change', render);
    root.querySelector('[data-imp-file]').onclick = async () => { const t = await readFileText(); if (t != null) { ta.value = t; render(); } };
  };
  const picked = await modal({
    title: 'Import hosts', body, width: 560, onOpen: run,
    buttons: [{ label: 'Cancel', value: null }, {
      label: 'Import', primary: true,
      value: (root) => {
        const sel = [...root.querySelectorAll('[data-imp]:checked')].map((c) => items[+c.dataset.imp]);
        if (!sel.length) { toast('Nothing selected to import', 'error'); return undefined; }
        return sel;
      },
    }],
  });
  if (!picked) return;
  const r = await saveImportedHosts(picked, S.hosts, api);
  if (r.error) { toastErr(r.error); toast(`Imported ${r.added} of ${picked.length} before the error`, 'error'); }
  else toast(`Imported ${r.added} host${r.added === 1 ? '' : 's'}` + (r.unlinked ? `, ${r.unlinked} jump host link${r.unlinked === 1 ? '' : 's'} skipped (ambiguous or missing label)` : ''), 'ok');
  await refresh('hosts'); renderList();
}
