'use strict';
/* Dual-pane SFTP browser: local (server machine) and remote hosts, transfers, editor. */

const newPane = (i) => ({ i, sid: null, hostId: null, label: '', path: '', parent: '', sep: '/', entries: [], sel: new Set(), anchor: -1,
  sort: { k: 'name', dir: 1 }, hidden: false, loading: false, error: '' });
const SFTP = { panes: [newPane(0), newPane(1)], transfers: [], uploads: [], refreshOn: {}, poll: null, built: false, mp: 0 };
const BINARY_EXT = /\.(png|jpe?g|gif|webp|ico|bmp|pdf|zip|gz|tgz|bz2|xz|7z|rar|tar|iso|img|bin|exe|dll|so|dylib|o|a|class|jar|war|mp[34]|mov|avi|mkv|wav|flac|ogg|woff2?|ttf|otf|db|sqlite|pyc)$/i;

/* The guest page sets window.GUEST ({ sftp: 'ro' | 'rw' }): same browser, one pane, the /api/guest/sftp API,
   no local filesystem, no host picker, no host-to-host transfer, and no write controls for read-only shares. */
const sftpApi = () => (window.GUEST ? '/api/guest/sftp' : '/api/sftp');
const sftpGuest = () => !!window.GUEST;
const sftpReadOnly = () => !!window.GUEST && window.GUEST.sftp !== 'rw';

function initSFTPView() {
  const v = $('#view-sftp');
  if (!SFTP.built) {
    SFTP.built = true;
    v.innerHTML = `<div class="sftp-switch" id="sftpSwitch"></div><div class="sftp" data-mp="${SFTP.mp}"><div class="sftp-pane" data-pane="0" tabindex="-1"></div><div class="sftp-pane" data-pane="1" tabindex="-1"></div></div><div class="transfers hidden" id="xfers"></div>`;
    $('#sftpSwitch').onclick = (e) => { const b = e.target.closest('[data-mp]'); if (b) setSFTPMobilePane(+b.dataset.mp); };
    $$('.sftp-pane', v).forEach((el) => wirePane(el, +el.dataset.pane));
    $('#xfers').onclick = async (e) => {
      const c = e.target.closest('[data-cancel]');
      if (c) { await api('POST', `${sftpApi()}/transfers/${c.dataset.cancel}/cancel`, {}).catch(toastErr); pollTransfers(); }
      if (e.target.closest('[data-clear]')) {
        if (!sftpGuest()) SFTP.transfers = await api('POST', '/api/sftp/transfers/clear', {}).catch(() => SFTP.transfers);
        SFTP.uploads = SFTP.uploads.filter((u) => u.state === 'running');
        renderTransfers();
      }
    };
    renderPane(0); renderPane(1);
    if (sftpGuest()) { connectPane(0, 'guest'); return; }
    const saved = SFTP.saved || [];
    SFTP.saved = null;
    saved.slice(0, 2).forEach((sp, i) => {
      if (sp && sp.hostId && ((sp.hostId === 'local' && localSFTP()) || byId(S.hosts, sp.hostId))) restorePane(i, sp);
    });
    if (localSFTP() && !SFTP.panes[0].sid && !SFTP.panes[0].loading) connectPane(0, 'local');
  }
}

/* The "Local" pane (server file system) is off unless the server sets TERMIYOU_LOCAL_PEERS. */
function localSFTP() { return !!(S.info && S.info.user && S.info.user.localSftp); }

function setSFTPSaved(list) { SFTP.saved = list; }
function sftpWorkspace() {
  if (!SFTP.built && SFTP.saved) return SFTP.saved;
  return SFTP.panes.map((p) => ({ hostId: p.sid ? p.hostId : '', path: p.sid ? p.path : '' }));
}
async function restorePane(i, sp) {
  await connectPane(i, sp.hostId);
  if (sp.path && SFTP.panes[i].sid && sp.path !== SFTP.panes[i].path) await listPane(i, sp.path);
}

function setSFTPMobilePane(i) {
  SFTP.mp = i;
  const el = $('#view-sftp .sftp');
  if (el) el.dataset.mp = i;
  renderSFTPSwitch();
}
function renderSFTPSwitch() {
  const el = $('#sftpSwitch');
  if (!el) return;
  el.innerHTML = SFTP.panes.map((p, i) => `<button class="${SFTP.mp === i ? 'active' : ''}" data-mp="${i}">${esc(p.label || (p.sid || p.loading ? '…' : 'Pane ' + (i + 1)))}</button>`).join('');
}

function openSFTPForHost(hostId) {
  switchTab('sftp');
  const p = SFTP.panes;
  const target = p[1].hostId === hostId ? 1 : p[0].hostId === hostId ? 0 : 1;
  setSFTPMobilePane(target);
  if (p[target].hostId !== hostId) connectPane(target, hostId);
}

async function connectPane(i, hostId) {
  const p = SFTP.panes[i];
  if (p.sid) { api('POST', sftpApi() + '/close', { id: p.sid }).catch(() => {}); }
  Object.assign(p, newPane(i), { hostId, loading: true, label: hostId === 'local' ? 'Local' : (byId(S.hosts, hostId) || {}).label });
  renderPane(i);
  try {
    const r = await withSSH((x) => api('POST', sftpApi() + '/open', { hostId, ...x }));
    Object.assign(p, { sid: r.id, label: r.label, sep: r.sep });
    await listPane(i, r.home);
  } catch (e) {
    Object.assign(p, newPane(i));
    renderPane(i);
    toastErr(e);
  }
}

async function listPane(i, path) {
  const p = SFTP.panes[i];
  if (!p.sid) return;
  p.loading = true; renderPane(i);
  try {
    const r = await api('GET', `${sftpApi()}/list?id=${encodeURIComponent(p.sid)}&path=${encodeURIComponent(path)}`);
    Object.assign(p, { path: r.path, parent: r.parent, sep: r.sep, entries: r.entries, sel: new Set(), anchor: -1, error: '' });
  } catch (e) {
    if (e.status === 410) { const hid = p.hostId; await connectPane(i, hid); return listPane(i, path); }
    toastErr(e);
  }
  p.loading = false;
  renderPane(i);
  saveWorkspace();
}

function sortedEntries(p) {
  const { k, dir } = p.sort;
  const kind = (e) => e.isDir ? 'folder' : (e.name.includes('.') ? e.name.split('.').pop().toLowerCase() : '');
  return p.entries.filter((e) => p.hidden || !e.name.startsWith('.')).sort((a, b) => {
    if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
    let x, y;
    if (k === 'size') { x = a.size; y = b.size; } else if (k === 'modTime') { x = a.modTime; y = b.modTime; } else if (k === 'kind') { x = kind(a); y = kind(b); } else { x = a.name.toLowerCase(); y = b.name.toLowerCase(); }
    return (x < y ? -1 : x > y ? 1 : 0) * dir;
  });
}

function paneAvatar(p) {
  if (p.hostId === 'local') return `<div class="avatar" style="background:var(--bg-4);color:var(--text)">${ic('terminal', 14)}</div>`;
  const h = byId(S.hosts, p.hostId);
  return `<div class="avatar" style="background:${h ? hostColor(h) : COLORS[0]}">${ic('server', 14)}</div>`;
}

function renderPane(i) {
  renderSFTPSwitch();
  const el = $(`.sftp-pane[data-pane="${i}"]`);
  if (!el) return;
  const p = SFTP.panes[i];
  if (!p.sid && !p.loading && sftpGuest()) {
    el.innerHTML = `<div class="sftp-empty"><div class="empty" style="padding:0"><div class="big-ic">${ic('folder', 30)}</div>
      <h3>Files unavailable</h3><div>The connection to the host could not be opened.</div>
      <div style="margin-top:14px"><button class="btn primary" data-a="reconnect-guest">${ic('refresh', 16)}Try again</button></div></div></div>`;
    return;
  }
  if (!p.sid && !p.loading) {
    el.innerHTML = `<div class="sftp-empty"><div style="text-align:center"><div class="empty" style="padding:0"><div class="big-ic">${ic('folder', 30)}</div>
      <h3>Choose a host</h3><div>${localSFTP() ? 'Browse the local filesystem or connect to a saved host.' : 'Connect to a saved host to browse its files.'}</div></div>
      <div style="margin-top:14px"><input type="search" placeholder="Search hosts" data-pick-q style="width:320px"></div>
      <div class="pick-list" data-pick-list></div></div></div>`;
    const draw = () => {
      const q = $('[data-pick-q]', el).value.toLowerCase();
      $('[data-pick-list]', el).innerHTML = (localSFTP() ? `<div class="pick-item" data-pick="local"><div class="avatar" style="background:var(--bg-4);color:var(--text)">${ic('terminal', 16)}</div><div><b>Local</b><div class="muted" style="font-size:12px">Files on the Termiyou server</div></div></div>` : '') +
        S.hosts.filter((h) => matches(q, h.label, h.address)).map((h) => `<div class="pick-item" data-pick="${h.id}"><div class="avatar" style="background:${hostColor(h)}">${ic('server', 16)}</div><div style="min-width:0"><b>${esc(h.label)}</b><div class="muted" style="font-size:12px">${esc(h.address)}</div></div></div>`).join('');
    };
    $('[data-pick-q]', el).oninput = draw;
    draw();
    return;
  }
  const other = SFTP.panes[1 - i];
  const ents = sortedEntries(p);
  p.view = ents;
  const th = (k, l, style = '') => `<th data-sort="${k}" class="${p.sort.k === k ? 'sorted' : ''}" style="${style}">${l}${p.sort.k === k ? (p.sort.dir > 0 ? ' ↑' : ' ↓') : ''}</th>`;
  const kind = (e) => e.isDir ? 'Folder' : e.isLink ? 'Link' : (e.name.includes('.') ? e.name.split('.').pop().toUpperCase() + ' file' : 'File');
  const selSize = ents.filter((e) => p.sel.has(e.path) && !e.isDir).reduce((a, e) => a + e.size, 0);
  const G = sftpGuest(); const RO = sftpReadOnly();
  el.innerHTML = `
    <div class="sftp-head">
      ${G ? `<div class="host-pick static">${paneAvatar(p)}<span class="lbl">${esc(p.label || '…')}</span>${RO ? '<span class="tag">read only</span>' : ''}</div>`
    : `<button class="host-pick" data-a="pick">${paneAvatar(p)}<span class="lbl">${esc(p.label || '…')}</span>${ic('chevDown', 14)}</button>`}
      <div class="grow"></div>
      <button class="icon-btn ${p.hidden ? 'active' : ''}" data-a="hidden" title="Show hidden files">${ic('eye', 16)}</button>
      ${RO ? '' : `<button class="icon-btn" data-a="mkdir" title="New folder">${ic('folderPlus', 16)}</button>
      <button class="icon-btn" data-a="upload" title="Upload from this computer">${ic('upload', 16)}</button>`}
      <button class="icon-btn" data-a="download" title="Download selection">${ic('download', 16)}</button>
      ${G ? '' : `<button class="icon-btn" data-a="transfer" title="Copy selection to ${esc(other.label || 'other pane')}" ${other.sid ? '' : 'disabled'}>${ic(i === 0 ? 'right' : 'left', 16)}</button>
      <button class="icon-btn" data-a="disconnect" title="Disconnect">${ic('x', 16)}</button>`}
    </div>
    <div class="sftp-path">
      <button class="icon-btn" data-a="up" title="Parent folder">${ic('up', 16)}</button>
      <button class="icon-btn" data-a="refresh" title="Refresh">${ic('refresh', 16)}</button>
      <input type="text" value="${esc(p.path)}" data-path spellcheck="false">
    </div>
    <div class="sftp-list" tabindex="0">
      ${p.loading ? '<div style="padding:40px"><div class="spinner"></div></div>' : `
      <table class="table"><thead><tr>${th('name', 'Name')}${th('modTime', 'Date Modified', 'width:170px')}${th('size', 'Size', 'width:90px')}${th('kind', 'Kind', 'width:110px')}</tr></thead><tbody>
        ${p.parent && p.parent !== p.path ? `<tr data-parent><td class="name"><div class="nm"><span class="fi-dir">${ic('folder', 16)}</span><span>..</span></div></td><td></td><td></td><td></td></tr>` : ''}
        ${ents.map((e, idx) => `<tr data-idx="${idx}" draggable="true" class="${p.sel.has(e.path) ? 'sel' : ''}">
          <td class="name" title="${esc(e.name)}"><div class="nm"><span class="${e.isDir ? 'fi-dir' : 'fi-file'}">${ic(e.isDir ? 'folder' : 'file', 16)}</span><span>${esc(e.name)}</span></div></td>
          <td class="muted">${fmtDate(e.modTime)}</td><td class="muted">${e.isDir ? '--' : fmtSize(e.size)}</td><td class="muted">${kind(e)}</td></tr>`).join('')}
      </tbody></table>
      ${!ents.length ? '<div class="muted" style="padding:20px;text-align:center">Empty folder</div>' : ''}`}
    </div>
    <div class="sftp-foot"><span>${ents.length} items</span>${p.sel.size ? `<span>${p.sel.size} selected${selSize ? ' · ' + fmtSize(selSize) : ''}</span>` : ''}</div>`;
}

const selectedEntries = (p) => (p.view || []).filter((e) => p.sel.has(e.path));

function wirePane(el, i) {
  const P = () => SFTP.panes[i];
  el.addEventListener('click', async (e) => {
    const pick = e.target.closest('[data-pick]');
    if (pick) return connectPane(i, pick.dataset.pick);
    const sortTh = e.target.closest('[data-sort]');
    if (sortTh) { const p = P(); p.sort = { k: sortTh.dataset.sort, dir: p.sort.k === sortTh.dataset.sort ? -p.sort.dir : 1 }; return renderPane(i); }
    const a = e.target.closest('[data-a]');
    if (a) return paneAction(i, a.dataset.a, a);
    const row = e.target.closest('tr[data-idx]');
    const p = P();
    // Touch / narrow layout: tap opens folders, toggles selection on files (long-press opens the menu).
    if (isNarrow() && !e.shiftKey && !e.ctrlKey && !e.metaKey) {
      if (e.target.closest('tr[data-parent]')) return listPane(i, p.parent);
      if (row) {
        const idx = +row.dataset.idx;
        const ent = p.view[idx];
        if (ent.isDir) return listPane(i, ent.path);
        p.sel.has(ent.path) ? p.sel.delete(ent.path) : p.sel.add(ent.path);
        p.anchor = idx;
        return renderPane(i);
      }
    }
    // Open on the second click: the first click re-renders the pane, so a native dblclick never lands on a row.
    if (e.detail === 2 && !e.shiftKey && !e.ctrlKey && !e.metaKey) {
      if (e.target.closest('tr[data-parent]')) return listPane(i, p.parent);
      if (row) {
        const ent = p.view[+row.dataset.idx];
        if (ent.isDir) listPane(i, ent.path);
        else if (ent.size <= (1 << 20) && !BINARY_EXT.test(ent.name)) editFile(i, ent);
        else downloadEntries(i, [ent]);
        return;
      }
    }
    if (row) {
      const idx = +row.dataset.idx;
      const ent = p.view[idx];
      if (e.shiftKey && p.anchor >= 0) {
        const [s, t] = [Math.min(p.anchor, idx), Math.max(p.anchor, idx)];
        if (!e.ctrlKey && !e.metaKey) p.sel.clear();
        for (let k = s; k <= t; k++) p.sel.add(p.view[k].path);
      } else if (e.ctrlKey || e.metaKey) {
        p.sel.has(ent.path) ? p.sel.delete(ent.path) : p.sel.add(ent.path); p.anchor = idx;
      } else { p.sel = new Set([ent.path]); p.anchor = idx; }
      renderPane(i);
      $('.sftp-list', el).focus();
    } else if (e.target.closest('.sftp-list') && !e.target.closest('tr')) { p.sel.clear(); renderPane(i); }
  });
  el.addEventListener('keydown', (e) => {
    if (e.target.matches('[data-path]')) { if (e.key === 'Enter') listPane(i, e.target.value); return; }
    if (e.target.tagName === 'INPUT') return;
    const p = P();
    if (!p.sid) return;
    const sel = selectedEntries(p);
    if (e.key === 'Backspace') { e.preventDefault(); listPane(i, p.parent); }
    if (e.key === 'Delete' && sel.length && !sftpReadOnly()) deleteEntries(i, sel);
    if (e.key === 'F2' && sel.length === 1 && !sftpReadOnly()) renameEntry(i, sel[0]);
    if (e.key === 'Enter' && sel.length === 1) { if (sel[0].isDir) listPane(i, sel[0].path); else editFile(i, sel[0]); }
    if ((e.ctrlKey || e.metaKey) && e.key === 'a') { e.preventDefault(); p.sel = new Set(p.view.map((x) => x.path)); renderPane(i); }
  });
  el.addEventListener('contextmenu', (e) => {
    const p = P();
    if (!p.sid) return;
    e.preventDefault();
    const row = e.target.closest('tr[data-idx]');
    if (row) {
      const ent = p.view[+row.dataset.idx];
      if (!p.sel.has(ent.path)) { p.sel = new Set([ent.path]); p.anchor = +row.dataset.idx; renderPane(i); }
    }
    const sel = row ? selectedEntries(p) : [];
    const other = SFTP.panes[1 - i];
    const items = [];
    const RO = sftpReadOnly();
    if (sel.length === 1 && sel[0].isDir) items.push({ label: 'Open', icon: 'folder', action: () => listPane(i, sel[0].path) });
    if (sel.length === 1 && !sel[0].isDir) items.push({ label: RO ? 'View' : 'Edit', icon: RO ? 'eye' : 'edit', action: () => editFile(i, sel[0]) });
    if (sel.length) {
      if (other.sid && !sftpGuest()) items.push({ label: `Copy to ${other.label}`, icon: i === 0 ? 'right' : 'left', action: () => transferEntries(i, sel) });
      items.push({ label: 'Download', icon: 'download', action: () => downloadEntries(i, sel) });
      if (sel.length === 1) {
        if (!RO) {
          items.push({ label: 'Rename', icon: 'edit', action: () => renameEntry(i, sel[0]) });
          items.push({ label: 'Permissions', icon: 'lock', action: () => chmodEntry(i, sel[0]) });
        }
        items.push({ label: 'Copy path', icon: 'copy', action: () => copyText(sel[0].path) });
      }
      if (!RO) items.push('-', { label: 'Delete', icon: 'trash', danger: true, action: () => deleteEntries(i, sel) });
    } else if (RO) {
      items.push({ label: 'Refresh', icon: 'refresh', action: () => listPane(i, p.path) });
    } else {
      items.push({ label: 'New folder', icon: 'folderPlus', action: () => paneAction(i, 'mkdir') },
        { label: 'New file', icon: 'file', action: () => newFile(i) },
        { label: 'Upload files', icon: 'upload', action: () => paneAction(i, 'upload') },
        { label: 'Refresh', icon: 'refresh', action: () => listPane(i, p.path) });
    }
    ctxMenu(e.clientX, e.clientY, items);
  });
  el.addEventListener('dragstart', (e) => {
    const row = e.target.closest('tr[data-idx]'); if (!row) return;
    const p = P();
    const ent = p.view[+row.dataset.idx];
    if (!p.sel.has(ent.path)) { p.sel = new Set([ent.path]); }
    e.dataTransfer.setData('application/x-termiyou', JSON.stringify({ pane: i }));
    e.dataTransfer.effectAllowed = 'copy';
  });
  el.addEventListener('dragover', (e) => {
    if (!P().sid || sftpReadOnly()) return;
    const t = e.dataTransfer.types;
    if (t.includes('Files') || (t.includes('application/x-termiyou') && !sftpGuest())) { e.preventDefault(); el.classList.add('drop'); }
  });
  el.addEventListener('dragleave', (e) => { if (!el.contains(e.relatedTarget)) el.classList.remove('drop'); });
  el.addEventListener('drop', (e) => {
    el.classList.remove('drop');
    if (!P().sid || sftpReadOnly()) return;
    e.preventDefault();
    const internal = e.dataTransfer.getData('application/x-termiyou');
    if (internal) {
      if (sftpGuest()) return;
      const { pane } = JSON.parse(internal);
      if (pane !== i) transferEntries(pane, selectedEntries(SFTP.panes[pane]));
      return;
    }
    if (e.dataTransfer.files.length) uploadFiles(i, [...e.dataTransfer.files]);
  });
}

async function paneAction(i, a, btn) {
  const p = SFTP.panes[i];
  switch (a) {
    case 'pick': {
      const r = (btn || $(`.sftp-pane[data-pane="${i}"] .host-pick`)).getBoundingClientRect();
      return ctxMenu(r.left, r.bottom + 4, [
        ...(localSFTP() ? [{ label: 'Local', icon: 'terminal', action: () => connectPane(i, 'local') }, ...(S.hosts.length ? ['-'] : [])] : []),
        ...S.hosts.map((h) => ({ label: h.label, icon: 'server', action: () => connectPane(i, h.id) })),
      ]);
    }
    case 'hidden': p.hidden = !p.hidden; return renderPane(i);
    case 'reconnect-guest': return connectPane(i, 'guest');
    case 'up': return listPane(i, p.parent);
    case 'refresh': return listPane(i, p.path);
    case 'disconnect': api('POST', sftpApi() + '/close', { id: p.sid }).catch(() => {}); Object.assign(p, newPane(i)); renderPane(i); saveWorkspace(); return renderPane(1 - i);
    case 'mkdir': {
      const name = await promptDialog({ title: 'New folder', label: 'Folder name', okLabel: 'Create' });
      if (!name) return;
      try { await api('POST', sftpApi() + '/mkdir', { id: p.sid, dir: p.path, name }); listPane(i, p.path); } catch (e) { toastErr(e); }
      return;
    }
    case 'upload': {
      const inp = document.createElement('input');
      inp.type = 'file'; inp.multiple = true;
      inp.onchange = () => uploadFiles(i, [...inp.files]);
      return inp.click();
    }
    case 'download': { const sel = selectedEntries(p); if (!sel.length) return toast('Select files first', 'error'); return downloadEntries(i, sel); }
    case 'transfer': { const sel = selectedEntries(p); if (!sel.length) return toast('Select files first', 'error'); return transferEntries(i, sel); }
  }
}

async function transferEntries(i, entries) {
  const src = SFTP.panes[i]; const dst = SFTP.panes[1 - i];
  if (!dst.sid) return toast('Open a host in the other pane first', 'error');
  if (!entries.length) return;
  try {
    const r = await api('POST', '/api/sftp/transfer', { srcId: src.sid, paths: entries.map((e) => e.path), dstId: dst.sid, dstDir: dst.path });
    SFTP.refreshOn[r.id] = { pane: 1 - i, sid: dst.sid, path: dst.path };
    pollTransfers();
  } catch (e) { toastErr(e); }
}

function downloadEntries(i, entries) {
  const p = SFTP.panes[i];
  entries.forEach((e, k) => setTimeout(() => {
    const href = `${sftpApi()}/download?id=${encodeURIComponent(p.sid)}&path=${encodeURIComponent(e.path)}`;
    const name = e.isDir ? e.name + '.zip' : e.name;
    // downloadUrl (native.js) handles the desktop apps; the guest page has no native.js.
    if (typeof downloadUrl === 'function') { downloadUrl(href, name); return; }
    const a = document.createElement('a');
    a.href = href;
    a.download = name;
    document.body.append(a); a.click(); a.remove();
  }, k * 400));
}

function uploadFiles(i, files) {
  const p = SFTP.panes[i];
  if (!files.length || !p.sid) return;
  const total = files.reduce((a, f) => a + f.size, 0);
  const u = { id: 'u' + Date.now(), name: files.length > 1 ? `${files[0].name} and ${files.length - 1} more` : files[0].name, source: 'This computer', dest: p.label, total, done: 0, state: 'running' };
  SFTP.uploads.push(u);
  const fd = new FormData();
  files.forEach((f) => fd.append('file', f, f.name));
  const xhr = new XMLHttpRequest();
  xhr.open('POST', `${sftpApi()}/upload?id=${encodeURIComponent(p.sid)}&dir=${encodeURIComponent(p.path)}`);
  xhr.setRequestHeader('X-Termiyou', '1');
  xhr.upload.onprogress = (e) => { u.done = e.loaded; renderTransfers(); };
  xhr.onload = () => {
    u.done = u.total;
    if (xhr.status >= 200 && xhr.status < 300) u.state = 'done';
    else { u.state = 'error'; try { u.error = JSON.parse(xhr.responseText).error; } catch { u.error = xhr.statusText; } toast('Upload failed: ' + u.error, 'error'); }
    renderTransfers();
    if (SFTP.panes[i].sid === p.sid) listPane(i, SFTP.panes[i].path);
  };
  xhr.onerror = () => { u.state = 'error'; u.error = 'Network error'; renderTransfers(); };
  xhr.send(fd);
  renderTransfers();
}

async function deleteEntries(i, entries) {
  const p = SFTP.panes[i];
  const what = entries.length === 1 ? `"${entries[0].name}"` : `${entries.length} items`;
  if (!(await confirmDialog('Delete', `Permanently delete ${what}${entries.some((e) => e.isDir) ? ' including folder contents' : ''}?`))) return;
  try { await api('POST', sftpApi() + '/delete', { id: p.sid, paths: entries.map((e) => e.path) }); } catch (e) { toastErr(e); }
  listPane(i, p.path);
}

async function renameEntry(i, ent) {
  const p = SFTP.panes[i];
  const name = await promptDialog({ title: 'Rename', label: 'New name', value: ent.name, okLabel: 'Rename' });
  if (!name || name === ent.name) return;
  try { await api('POST', sftpApi() + '/rename', { id: p.sid, path: ent.path, name }); listPane(i, p.path); } catch (e) { toastErr(e); }
}

async function newFile(i) {
  const p = SFTP.panes[i];
  const name = await promptDialog({ title: 'New file', label: 'File name', okLabel: 'Create' });
  if (!name) return;
  const path = p.path.replace(/[\\/]+$/, '') + p.sep + name;
  try { await api('POST', sftpApi() + '/write', { id: p.sid, path, content: '' }); await listPane(i, p.path); editFile(i, { name, path, size: 0 }); } catch (e) { toastErr(e); }
}

async function chmodEntry(i, ent) {
  const p = SFTP.panes[i];
  const who = ['Owner', 'Group', 'Others'];
  const bits = [['Read', 4], ['Write', 2], ['Execute', 1]];
  const res = await modal({
    title: `Permissions · ${ent.name}`,
    body: `<div class="perm-grid"><div></div>${bits.map(([l]) => `<div class="h">${l}</div>`).join('')}
      ${who.map((w, wi) => `<div>${w}</div>${bits.map(([, b]) => `<label><input type="checkbox" data-bit="${b << ((2 - wi) * 3)}" ${ent.perm & (b << ((2 - wi) * 3)) ? 'checked' : ''}></label>`).join('')}`).join('')}</div>
      ${fld('Octal', `<input type="text" data-octal value="${(ent.perm & 0o777).toString(8).padStart(3, '0')}" class="mono">`)}`,
    buttons: [{ label: 'Cancel', value: null }, { label: 'Apply', primary: true, value: (r) => parseInt($('[data-octal]', r).value, 8) }],
    onOpen(r) {
      const oct = $('[data-octal]', r);
      r.addEventListener('change', (e) => {
        if (e.target.dataset.bit) oct.value = $$('[data-bit]', r).reduce((a, c) => a | (c.checked ? +c.dataset.bit : 0), 0).toString(8).padStart(3, '0');
      });
      oct.oninput = () => { const v = parseInt(oct.value, 8) || 0; $$('[data-bit]', r).forEach((c) => { c.checked = !!(v & +c.dataset.bit); }); };
    },
  });
  if (res == null || Number.isNaN(res)) return;
  try { await api('POST', sftpApi() + '/chmod', { id: p.sid, path: ent.path, perm: res }); listPane(i, p.path); } catch (e) { toastErr(e); }
}

async function editFile(i, ent) {
  const p = SFTP.panes[i];
  let content;
  try { content = (await api('GET', `${sftpApi()}/read?id=${encodeURIComponent(p.sid)}&path=${encodeURIComponent(ent.path)}`)).content; } catch (e) { return toastErr(e); }
  const ro = sftpReadOnly();
  modal({
    title: `${ent.name} - ${p.label}`, width: 960,
    body: `<div class="muted mono" style="margin-bottom:8px">${esc(ent.path)}</div><textarea class="code" data-editor ${ro ? 'readonly' : ''} style="height:60vh;white-space:pre;tab-size:4" spellcheck="false">${esc(content)}</textarea>`,
    buttons: [{ label: 'Close', value: null }, ...(ro ? [] : [{
      label: 'Save', primary: false,
      value: async (r) => {
        try { await api('POST', sftpApi() + '/write', { id: p.sid, path: ent.path, content: $('[data-editor]', r).value }); toast('Saved', 'ok'); listPane(i, p.path); return true; } catch (e) { toastErr(e); return undefined; }
      },
    }])],
    onOpen(r) {
      const ta = $('[data-editor]', r);
      ta.addEventListener('keydown', (e) => {
        if (ro) return;
        if (e.key === 'Tab') { e.preventDefault(); const s = ta.selectionStart; ta.setRangeText('\t', s, ta.selectionEnd, 'end'); }
        if ((e.ctrlKey || e.metaKey) && e.key === 's') { e.preventDefault(); r.querySelector('[data-i="1"]').click(); }
      });
    },
  });
}

/* ---------- transfers ---------- */
async function pollTransfers() {
  try { SFTP.transfers = await api('GET', '/api/sftp/transfers'); } catch { return; }
  for (const t of SFTP.transfers) {
    const r = SFTP.refreshOn[t.id];
    if (r && t.state !== 'running') {
      delete SFTP.refreshOn[t.id];
      const p = SFTP.panes[r.pane];
      if (p.sid === r.sid && p.path === r.path) listPane(r.pane, p.path);
      if (t.state === 'error') toast(`Transfer failed: ${t.error}`, 'error');
    }
  }
  renderTransfers();
  clearTimeout(SFTP.poll);
  if (SFTP.transfers.some((t) => t.state === 'running')) SFTP.poll = setTimeout(pollTransfers, 700);
}

function renderTransfers() {
  const el = $('#xfers');
  if (!el) return;
  const all = [...SFTP.transfers, ...SFTP.uploads].sort((a, b) => (a.startedAt || 0) < (b.startedAt || 0) ? 1 : -1);
  el.classList.toggle('hidden', !all.length);
  el.innerHTML = `<div class="thead"><span>Transfers</span><button class="btn ghost sm" data-clear>Clear finished</button></div>` +
    all.map((t) => {
      const pct = t.total ? Math.min(100, Math.round((t.done / t.total) * 100)) : t.state === 'done' ? 100 : 0;
      const st = t.state === 'running' ? `${fmtSize(t.done)} / ${fmtSize(t.total)} · ${pct}%` : t.state === 'done' ? `Done · ${fmtSize(t.total)}` : t.state === 'canceled' ? 'Canceled' : `Error`;
      return `<div class="xfer ${t.state}" title="${esc(t.error || '')}"><div class="nm">${ic('file', 14)} ${esc(t.name)}</div><div class="route">${esc(t.source)} → ${esc(t.dest)}</div>
        <div class="bar"><i style="width:${pct}%"></i></div><div class="st">${st}</div>
        ${t.state === 'running' && !String(t.id).startsWith('u') ? `<button class="icon-btn" data-cancel="${t.id}" title="Cancel">${ic('x', 14)}</button>` : '<span style="width:30px"></span>'}</div>`;
    }).join('');
}
