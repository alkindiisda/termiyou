'use strict';
/* Sync with an S3-compatible bucket (apps with the built-in server):
   Settings section, status badge, add a device (QR, link, file) and join.
   Server side: internal/app/syncconfig.go. The server never returns the access
   keys. Turning sync on, off or joining signs everyone out (relogin: true). */

S.sync = null;
const SYNC_POLL_MS = 30000;
let syncTimer = null;

/* Storage services the setup form can prefill. */
const SYNC_PROVIDERS = {
  aws: { label: 'AWS S3', endpoint: '', region: 'us-east-1', pathStyle: false, hint: 'Leave the endpoint empty.' },
  r2: { label: 'Cloudflare R2', endpoint: 'https://<account-id>.r2.cloudflarestorage.com', region: 'auto', pathStyle: true, hint: 'Replace <account-id> with your Cloudflare account ID.' },
  b2: { label: 'Backblaze B2', endpoint: 'https://s3.us-west-004.backblazeb2.com', region: 'us-west-004', pathStyle: true, hint: 'Use the S3 endpoint and region shown for your bucket.' },
  minio: { label: 'MinIO or other', endpoint: 'http://localhost:9000', region: 'us-east-1', pathStyle: true, hint: 'Use the address of your S3-compatible server.' },
};

const syncAvailable = () => isAdmin() && !!(S.info && S.info.capabilities && S.info.capabilities.syncAvailable);
const syncOn = () => !!(S.sync && S.sync.enabled);

async function loadSyncState() {
  if (!syncAvailable()) { S.sync = null; renderSyncBadges(); return; }
  try { S.sync = await api('GET', '/api/sync'); } catch (e) { return; }
  renderSyncBadges();
  if (S.section === 'settings' && !$('#modalRoot').children.length) renderList();
}

document.addEventListener('click', (e) => {
  if (e.target.closest('[data-sync-open]')) { if (S.tab !== 'vault') switchTab('vault'); setSection('settings'); }
});

function startSyncStatus() {
  if (syncTimer) return;
  loadSyncState();
  syncTimer = setInterval(() => { if (!document.hidden) loadSyncState(); }, SYNC_POLL_MS);
}

/* "Last sync 12 seconds ago". */
function syncAgo(iso) {
  if (!iso) return '';
  const s = Math.max(0, Math.round((Date.now() - new Date(iso)) / 1000));
  const n = (v, u) => `${v} ${u}${v === 1 ? '' : 's'} ago`;
  if (s < 60) return n(s, 'second');
  if (s < 3600) return n(Math.floor(s / 60), 'minute');
  if (s < 86400) return n(Math.floor(s / 3600), 'hour');
  return n(Math.floor(s / 86400), 'day');
}

/* Sidebar bottom on desktop, Settings header on phones. */
function renderSyncBadges() {
  const st = S.sync;
  const html = st && st.enabled
    ? (() => {
      const kind = st.error ? 'err' : st.syncing ? 'busy' : 'ok';
      const word = st.error ? 'Sync error' : st.syncing ? 'Syncing' : 'Synced';
      const mark = st.error ? '!' : st.syncing ? '…' : '✓';
      return `<button type="button" class="sync-badge ${kind}" data-sync-open title="${esc(st.error || `${word} via ${st.bucket}`)}"><span class="sync-mark">${mark}</span><span class="sync-text">${esc(word)} · ${esc(st.bucket)}</span></button>`;
    })()
    : '';
  $$('[data-sync-badge]').forEach((el) => { el.innerHTML = html; });
}

/* Accounts other than the administrator can still add their own devices. */
const canAddDevice = () => !!(S.info && S.info.capabilities && S.info.capabilities.addDevice);

function renderSyncSection() {
  if (!syncAvailable()) {
    if (!canAddDevice()) return '';
    return `<div class="section-title">Sync</div><div class="card-s">`
      + settingRow('Devices', 'This app syncs your account through a shared bucket. Show a code here to connect another device of yours.',
        `<button class="btn sm" data-act="sync-device">${ic('plus', 14)}Add a device</button>`) + '</div>';
  }
  const st = S.sync;
  const wrap = (rows) => `<div class="section-title">Sync</div><div class="card-s" id="syncCard">${rows}</div>`;
  if (!st) return wrap(settingRow('Sync', 'Loading...', ''));
  const row = settingRow;
  if (!st.enabled) {
    return wrap(
      row('Sync between devices', 'Keep one vault on all your devices through your own bucket (AWS S3, Cloudflare R2, Backblaze B2, MinIO). Everything stays encrypted with your key before it leaves this device.',
        `<button class="btn sm" data-act="sync-setup">${ic('upload', 14)}Set up sync</button>`)
      + row('Connect to a synced vault', 'Already sync another device? Join it with a code, link or file from that device.',
        `<button class="btn sm" data-act="sync-join">${ic('link', 14)}Connect a device</button>`));
  }
  const where = `${st.service || 'S3'} · folder ${st.prefix || ''}`;
  const last = st.lastSync ? `Last sync ${syncAgo(st.lastSync)}` : '';
  const sub = [where, st.error ? '' : last].filter(Boolean).join('. ');
  let out = row(`Synced via ${st.bucket}`, sub,
    `<span class="sync-pill ${st.error ? 'err' : st.syncing ? 'busy' : 'ok'}">${st.error ? 'Error' : st.syncing ? 'Syncing' : 'Up to date'}</span>`);
  if (st.error) out += row('Sync problem', st.error, `<button class="btn sm" data-act="sync-now">${ic('refresh', 14)}Try again</button>`);
  out += `<div class="srow"><div class="lbl">Devices<small>Show a code on this device to connect another one. Stopping keeps this device's copy.</small></div>
    <div class="ctl" style="flex-wrap:wrap;justify-content:flex-end">
      <button class="btn sm" data-act="sync-device">${ic('plus', 14)}Add a device</button>
      <button class="btn sm" data-act="sync-now">${ic('refresh', 14)}Sync now</button>
      <button class="btn sm danger" data-act="sync-stop">Stop syncing</button></div></div>`;
  if (st.account) {
    out += row('Your folder', `This device's key opens only your account folder, users/${esc(st.account)}/.`, '');
  } else {
    out += row('Invite people', 'Give someone an account in this bucket, like on a server. Their app gets the bucket settings from the invite, and their data is encrypted with their own key.',
      `<button class="btn sm" data-act="sync-invite">${ic('user', 14)}Invite</button>`);
  }
  return wrap(out);
}

async function syncAction(act) {
  switch (act) {
    case 'sync-setup': return syncSetupDialog();
    case 'sync-join': return joinDialog();
    case 'sync-device': return addDeviceDialog();
    case 'sync-stop': return stopSyncDialog();
    case 'sync-invite': return inviteDialog();
    case 'sync-now':
      try {
        const r = await api('POST', '/api/sync/now', {});
        S.sync = r.sync || S.sync;
        toast('Synced', 'ok');
      } catch (e) { toastErr(e); await loadSyncState(); }
      renderSyncBadges();
      if (S.section === 'settings') renderList();
  }
}

/* Sync turned on, off or joined: the server ended every session. */
async function syncSignedOut(title, message) {
  stopVaultSync();
  await modal({ title, body: `<p>${esc(message)}</p>`, buttons: [{ label: 'Log in', value: true, primary: true }] });
  location.reload();
}

/* ---------- set up ---------- */
function syncSetupBody() {
  const p = SYNC_PROVIDERS.aws;
  return `<p class="muted" style="font-size:13px;margin-top:0">Create a private bucket first, with an access key that can read, write and delete objects in it. Your vault is encrypted on this device before it is uploaded.</p>
    ${fld('Service', selInp('provider', 'aws', Object.entries(SYNC_PROVIDERS).map(([k, v]) => [k, v.label])))}
    ${fld('Bucket', inp('bucket', '', { placeholder: 'my-termiyou-bucket' }))}
    ${fld('Folder', inp('prefix', 'termiyou/'), 'Use an empty folder. Keep this folder for Termiyou only.')}
    ${fld('Region', inp('region', p.region))}
    ${fld('Endpoint', inp('endpoint', p.endpoint, { placeholder: 'https://...' }), `<span data-provider-hint>${esc(p.hint)}</span>`)}
    ${checkInp('pathStyle', p.pathStyle, 'Use path-style addresses (needed by MinIO and some others)')}
    ${fld('Access key', inp('accessKey', ''))}
    ${fld('Secret key', inp('secretKey', '', { type: 'password' }))}
    <div class="sync-result" data-res role="status"></div>
    <div class="login-err" data-err style="text-align:left"></div>
    <div class="hint">Turning sync on uploads this device's data and signs you out once. Log in again with the same key. If the bucket already has accounts, yours is added to them, as on a server. A key that only opens your own folder (users/&lt;your email&gt;/) is detected and used.</div>`;
}

function syncSettingsFrom(root) {
  const f = readForm(root);
  return {
    bucket: f.bucket.trim(), prefix: f.prefix.trim(), region: f.region.trim(), endpoint: f.endpoint.trim(),
    pathStyle: !!f.pathStyle, accessKey: f.accessKey.trim(), secretKey: f.secretKey.trim(),
  };
}

async function syncSetupDialog() {
  let done = null;
  const r = await modal({
    title: 'Set up sync', width: 480, body: syncSetupBody(),
    buttons: [
      { label: 'Cancel', value: null },
      {
        label: 'Test connection',
        value: async (root) => {
          const res = $('[data-res]', root), err = $('[data-err]', root);
          res.textContent = ''; err.textContent = '';
          res.className = 'sync-result';
          res.textContent = 'Testing...';
          try {
            const t = await api('POST', '/api/sync/test', syncSettingsFrom(root));
            res.textContent = t.account
              ? `Connected to ${t.bucket}. This key opens only your account folder, users/${t.account}/, which this device will use.`
              : `Connected to ${t.bucket} (${t.service}, folder ${t.folder}). Reading and writing work.`;
            res.className = 'sync-result ok';
          } catch (e) { res.textContent = ''; err.textContent = e.message; }
          return undefined;
        },
      },
      {
        label: 'Turn on sync', primary: true,
        value: async (root) => {
          const res = $('[data-res]', root), err = $('[data-err]', root);
          res.textContent = ''; err.textContent = '';
          try { done = await api('POST', '/api/sync/enable', syncSettingsFrom(root)); } catch (e) {
            err.textContent = e.message;
            return undefined;
          }
          return true;
        },
      },
    ],
    onOpen(root) {
      const sel = $('[name=provider]', root);
      let last = SYNC_PROVIDERS.aws;
      sel.onchange = () => {
        const p = SYNC_PROVIDERS[sel.value];
        const ep = $('[name=endpoint]', root), rg = $('[name=region]', root);
        if (!ep.value || ep.value === last.endpoint) ep.value = p.endpoint;
        if (!rg.value || rg.value === last.region) rg.value = p.region;
        $('[name=pathStyle]', root).checked = p.pathStyle;
        $('[data-provider-hint]', root).textContent = p.hint;
        last = p;
      };
    },
  });
  if (r === true && done) {
    await syncSignedOut('Sync is on', done.joined
      ? 'This bucket already had accounts. Your account was added to them, as on a server. You were signed out. Log in again with the same key.'
      : 'This device now syncs with your bucket. You were signed out. Log in again with the same key.');
  }
}

/* ---------- stop ---------- */
async function stopSyncDialog() {
  const st = S.sync;
  if (!syncOn()) return;
  if (!(await confirmDialog(`Stop syncing with ${st.bucket}?`, 'This device keeps its copy. You will be signed out once, and the data in the bucket stays where it is.', { okLabel: 'Stop syncing' }))) return;
  try { await api('POST', '/api/sync/stop', {}); } catch (e) { toastErr(e); return; }
  await syncSignedOut('Sync is off', 'This device keeps its copy of your data. You were signed out. Log in again to continue.');
}

/* ---------- add a device ---------- */
async function addDeviceDialog() {
  const st = S.sync || { bucket: 'the shared bucket', service: 'S3', prefix: '' };
  if (!syncOn() && !canAddDevice()) return;
  const email = S.info.user.email;
  let bio = false;
  try { bio = (await nativeBio.available()) && (await nativeBio.has(email)); } catch (e) { bio = false; }
  let code = '';
  const ok = await modal({
    title: 'Add a device', width: 440,
    body: `<p class="muted" style="font-size:13px;margin-top:0">Enter your encryption key to show a code for ${esc(st.bucket)}. The code holds the bucket's access keys, encrypted with your key.</p>
      ${fld('Encryption key', inp('key', '', { type: 'password' }))}
      ${bio ? `<button type="button" class="btn block" data-bio>Use fingerprint or face</button>` : ''}
      <div class="login-err" data-err style="text-align:left"></div>`,
    buttons: [{ label: 'Cancel', value: null }, {
      label: 'Show code', primary: true,
      value: async (root) => {
        const err = $('[data-err]', root);
        err.textContent = '';
        const key = $('[name=key]', root).value;
        if (!key) { err.textContent = 'Enter your key'; return undefined; }
        try { code = (await api('POST', '/api/sync/join-code', { key })).code; } catch (e) { err.textContent = e.message; return undefined; }
        return true;
      },
    }],
    onOpen(root) {
      const b = $('[data-bio]', root);
      if (!b) return;
      b.onclick = async () => {
        const err = $('[data-err]', root);
        err.textContent = '';
        try {
          $('[name=key]', root).value = await nativeBio.unlock(email);
          $('[data-i="1"]', root).click();
        } catch (e) { err.textContent = `${e.message} You can still type your key.`; }
      };
    },
  });
  if (ok === true && code) await showJoinCode(code, st);
}

function showJoinCode(code, st) {
  let svg = '';
  try { svg = qrcode.svg(code, { ecl: 'L', border: 3 }); } catch (e) { svg = ''; }
  const caption = st.prefix ? `This code connects a device to ${st.bucket} (${st.service}, folder ${st.prefix}).` : 'This code connects another device of yours to the shared bucket.';
  return modal({
    title: 'Add a device', width: 440,
    body: `${svg ? `<div class="qr-box" aria-label="QR code to join ${esc(st.bucket)}">${svg}</div>` : '<p class="muted">The code is too long for a QR image. Use the link or the file.</p>'}
      <p class="qr-cap">${esc(caption)}</p>
      <p class="hint" style="margin:0 0 10px">On the other device choose Connect a device, then scan this code, paste the link or open the file. It only works with your encryption key.</p>
      <details class="qr-link"><summary>Show the link</summary><textarea readonly rows="4" class="mono" spellcheck="false">${esc(code)}</textarea></details>`,
    buttons: [
      { label: 'Copy link', value: () => { copyText(code); return undefined; } },
      { label: 'Save as file', value: () => { saveBlob(new Blob([code + '\n'], { type: 'text/plain' }), 'termiyou-sync-code.txt'); return undefined; } },
      { label: 'Done', value: true, primary: true },
    ],
  });
}

/* ---------- join ---------- */
const JOIN_RE = /termiyou-join:\d+:[A-Za-z0-9_-]+=*/;
const extractJoinCode = (text) => { const m = JOIN_RE.exec(String(text || '')); return m ? m[0] : ''; };
const canScanCode = () => typeof nativeScan === 'function' && nativeScan.available !== false;

async function joinDialog() {
  if (S.info && syncOn()) { toast('Stop syncing first, then connect to the other vault', 'error'); return; }
  const found = await modal({
    title: 'Connect to a synced vault', width: 460,
    body: `<p class="muted" style="font-size:13px;margin-top:0">On your other device open Settings, then Sync, then Add a device. Scan its code, paste the link or open the saved file here.</p>
      ${fld('Link', '<textarea name="code" rows="3" class="mono" placeholder="termiyou-join:1:..." spellcheck="false" autocomplete="off"></textarea>')}
      <div class="btn-row">${canScanCode() ? `<button type="button" class="btn sm" data-scan>${ic('search', 14)}Scan code</button>` : ''}<button type="button" class="btn sm" data-file>${ic('file', 14)}Open file</button></div>
      ${fld('Encryption key or invite password', inp('key', '', { type: 'password' }), 'The key of the vault you are connecting to, or the password that came with a friend\'s invite.')}
      <div class="login-err" data-err style="text-align:left"></div>`,
    buttons: [{ label: 'Cancel', value: null }, {
      label: 'Continue', primary: true,
      value: async (root) => {
        const err = $('[data-err]', root);
        err.textContent = '';
        const code = extractJoinCode($('[name=code]', root).value);
        const key = $('[name=key]', root).value;
        if (!code) { err.textContent = 'Paste the link, scan the code or open the file from your other device'; return undefined; }
        if (!key) { err.textContent = 'Enter your key'; return undefined; }
        try {
          const p = await api('POST', '/api/sync/join-preview', { code, key });
          return { code, key, bucket: p.bucket, service: p.service, folder: p.folder, invite: !!p.invite, email: p.email || '' };
        } catch (e) { err.textContent = e.message; return undefined; }
      },
    }],
    onOpen(root) {
      const box = $('[name=code]', root), err = $('[data-err]', root);
      const scan = $('[data-scan]', root);
      if (scan) scan.onclick = async () => {
        err.textContent = '';
        try {
          const t = await nativeScan();
          if (!t) return;
          const c = extractJoinCode(t);
          if (c) box.value = c; else err.textContent = 'That code is not a Termiyou sync code';
        } catch (e) { err.textContent = e.message; }
      };
      $('[data-file]', root).onclick = async () => {
        err.textContent = '';
        const t = await readFileText('.txt,text/plain');
        if (t == null) return;
        const c = extractJoinCode(t);
        if (c) box.value = c; else err.textContent = 'That file does not hold a Termiyou sync code';
      };
    },
  });
  if (!found) return;
  await joinConfirm(found);
}

async function joinConfirm(p) {
  if (p.invite) return inviteConfirm(p);
  let res = null;
  const fresh = !(S.info && S.info.user);
  const ok = await modal({
    title: 'Join this vault?', width: 460,
    body: `<div class="kv"><span>Bucket</span><b>${esc(p.bucket)}</b><span>Service</span><b>${esc(p.service)}</b><span>Folder</span><b>${esc(p.folder)}</b></div>
      ${fresh ? '' : `<div class="fieldset"><div class="legend">${ic('refresh', 14)} What happens to this device's data</div>
        <label class="check"><input type="radio" name="mode" value="merge" checked><span>Merge both (recommended)<small>Adds what is on this device to the synced vault. Nothing is deleted.</small></span></label>
        <label class="check"><input type="radio" name="mode" value="remote"><span>Use only the synced vault<small>This device's own hosts and keys are not added.</small></span></label>
      </div>`}
      <p class="hint" style="margin:0 0 6px">${fresh ? 'You will log in with the synced vault\'s key.' : 'An encrypted backup of this device\'s data is saved to your Downloads folder first. You will be signed out and log in again with the synced vault\'s key.'}</p>
      <div class="login-err" data-err style="text-align:left"></div>`,
    buttons: [{ label: 'Cancel', value: null }, {
      label: 'Join', primary: true,
      value: async (root) => {
        const err = $('[data-err]', root);
        err.textContent = '';
        const mode = fresh ? 'remote' : $('input[name=mode]:checked', root).value;
        try { res = await api('POST', '/api/sync/join', { code: p.code, key: p.key, mode }); } catch (e) { err.textContent = e.message; return undefined; }
        return true;
      },
    }],
  });
  if (ok !== true || !res) return;
  if (res.backup) {
    const stamp = new Date().toISOString().slice(0, 10);
    saveBlob(new Blob([res.backup], { type: 'application/json' }), `termiyou-backup-before-join-${stamp}.encrypted.json`);
  }
  // The stored biometric key may belong to the old vault: ask again after the next login.
  try {
    const emails = new Set([S.info && S.info.user && S.info.user.email, res.email].filter(Boolean));
    for (const e of emails) await nativeBio.remove(e).catch(() => {});
    localStorage.removeItem('termiyou_bio_declined');
  } catch (e) { /* no biometric store here */ }
  await syncSignedOut('Connected', 'This device now syncs with the vault in the bucket. A backup of this device\'s data was saved to your Downloads folder. You were signed out. Log in with the synced vault\'s key.');
}

/* ---------- invite people (accounts of this bucket, like on a server) ---------- */
/* Server side: internal/app/invite.go. The invite holds the bucket settings,
   encrypted under a one-time password. */
async function inviteDialog() {
  const st = S.sync;
  if (!syncOn()) return;
  const me = S.info.user.email;
  let bio = false;
  try { bio = (await nativeBio.available()) && (await nativeBio.has(me)); } catch (e) { bio = false; }
  let res = null;
  const ok = await modal({
    title: 'Invite someone', width: 460,
    body: `<p class="muted" style="font-size:13px;margin-top:0">They get an account in ${esc(st.bucket)}, like on a server, and choose their own encryption key, so you cannot read their data and they cannot read yours. The invite holds this bucket's access key: whoever has it can change or delete files in the bucket, so only invite people you trust.</p>
      ${fld('Their email', inp('email', '', { type: 'email', placeholder: 'friend@example.com' }))}
      ${fld('Your encryption key', inp('key', '', { type: 'password' }))}
      ${bio ? `<button type="button" class="btn block" data-bio>Use fingerprint or face</button>` : ''}
      <div class="login-err" data-err style="text-align:left"></div>`,
    buttons: [{ label: 'Cancel', value: null }, {
      label: 'Create invite', primary: true,
      value: async (root) => {
        const err = $('[data-err]', root);
        err.textContent = '';
        const email = $('[name=email]', root).value.trim();
        const key = $('[name=key]', root).value;
        if (!email) { err.textContent = 'Enter their email'; return undefined; }
        if (!key) { err.textContent = 'Enter your key'; return undefined; }
        try { res = await api('POST', '/api/sync/invite', { email, key }); } catch (e) { err.textContent = e.message; return undefined; }
        return true;
      },
    }],
    onOpen(root) {
      const b = $('[data-bio]', root);
      if (!b) return;
      b.onclick = async () => {
        const err = $('[data-err]', root);
        err.textContent = '';
        try {
          $('[name=key]', root).value = await nativeBio.unlock(me);
          $('[data-i="1"]', root).click();
        } catch (e) { err.textContent = `${e.message} You can still type your key.`; }
      };
    },
  });
  if (ok === true && res) await showInvite(res);
}

function showInvite(res) {
  let svg = '';
  try { svg = qrcode.svg(res.code, { ecl: 'L', border: 3 }); } catch (e) { svg = ''; }
  return modal({
    title: `Invite for ${res.email}`, width: 460,
    body: `${svg ? `<div class="qr-box" aria-label="Invite QR code">${svg}</div>` : '<p class="muted">The code is too long for a QR image. Use the link or the file.</p>'}
      <p class="qr-cap">Password: <b class="mono" style="user-select:all">${esc(res.password)}</b></p>
      <p class="hint" style="margin:0 0 10px">Send the invite and tell the password separately (for example by phone). They install Termiyou, choose Connect it, open the invite and type the password, then sign up with their email and their own encryption key. Their other devices join with Add a device on their side. The password is shown only now.</p>
      <details class="qr-link"><summary>Show the link</summary><textarea readonly rows="4" class="mono" spellcheck="false">${esc(res.code)}</textarea></details>`,
    buttons: [
      { label: 'Copy password', value: () => { copyText(res.password); return undefined; } },
      { label: 'Copy link', value: () => { copyText(res.code); return undefined; } },
      { label: 'Save as file', value: () => { saveBlob(new Blob([res.code + '\n'], { type: 'text/plain' }), 'termiyou-invite.txt'); return undefined; } },
      { label: 'Done', value: true, primary: true },
    ],
  });
}
/* Someone opens an invite: this device joins the bucket, then they sign up or log in. */
async function inviteConfirm(p) {
  let res = null;
  const fresh = !(S.info && S.info.user);
  const ok = await modal({
    title: 'Join this bucket?', width: 460,
    body: `<div class="kv"><span>Bucket</span><b>${esc(p.bucket)}</b><span>Service</span><b>${esc(p.service)}</b><span>Folder</span><b>${esc(p.folder)}</b></div>
      <p class="hint" style="margin:0 0 6px">${fresh
    ? `This invite is for ${esc(p.email)}. Next you sign up with your email and choose your own encryption key. Your data is kept in your own folder and only you can read it.`
    : 'The accounts on this device are added to the bucket and this device then syncs with it. You will be signed out once.'}</p>
      <div class="login-err" data-err style="text-align:left"></div>`,
    buttons: [{ label: 'Cancel', value: null }, {
      label: 'Continue', primary: true,
      value: async (root) => {
        const err = $('[data-err]', root);
        err.textContent = '';
        try { res = await api('POST', '/api/sync/join', { code: p.code, key: p.key, mode: 'remote' }); } catch (e) { err.textContent = e.message; return undefined; }
        return true;
      },
    }],
  });
  if (ok !== true || !res) return;
  if (res.fresh && res.email) sessionStorage.setItem('termiyou_invite_email', res.email);
  await syncSignedOut('Connected', res.fresh
    ? `Sign up as ${res.email} and choose your own encryption key.`
    : 'This device now syncs with the bucket. Log in with your key.');
}