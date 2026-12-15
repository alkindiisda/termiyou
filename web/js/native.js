/* ---------- native biometric unlock (Android, iOS and Windows apps) ----------
The apps expose a bridge that keeps the encryption key in the system keystore,
released only after a fingerprint, face or Windows Hello check. In a normal browser
there is no bridge and every call reports "not available". Calls return
promises. A failed or cancelled prompt rejects with an Error. */
const nativeBio = (() => {
  const android = window.TermiyouAndroid;
  const ios = window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.termiyou;
  const desktop = typeof window.termiyouNative === 'function' ? window.termiyouNative : null; // Windows app
  if (!android && !ios && !desktop) {
    const none = () => Promise.resolve(false);
    return { available: none, has: none, save: none, unlock: () => Promise.reject(new Error('Biometric unlock is not available here')), remove: none, canSaveFile: false, saveFile: () => Promise.reject(new Error('Not available')), scan: null };
  }
  const pending = {};
  let seq = 0;
  /* Android and Windows call this back from native code with the result of a request. */
  window.__termiyouNativeDone = (id, ok, value) => {
    const p = pending[id];
    if (!p) return;
    delete pending[id];
    if (ok) p.resolve(value); else p.reject(new Error(value || 'Cancelled'));
  };
  function call(op, email, key) {
    if (ios) return ios.postMessage({ op, email: email || '', key: key || '' }).catch((e) => { throw new Error(String(e && e.message || e)); });
    return new Promise((resolve, reject) => {
      const id = String(++seq);
      pending[id] = { resolve, reject };
      try {
        const r = desktop ? desktop(id, op, email || '', key || '') : android[op](id, email || '', key || '');
        if (r && typeof r.catch === 'function') r.catch((e) => { if (pending[id]) { delete pending[id]; reject(new Error(String(e))); } });
      } catch (e) { delete pending[id]; reject(e); }
    });
  }
  return {
    available: () => call('available').then(Boolean, () => false),
    has: (email) => call('has', email).then(Boolean, () => false),
    save: (email, key) => call('save', email, key),
    unlock: (email) => call('unlock', email),
    remove: (email) => call('remove', email),
    // Android and iOS web views cannot download blob: URLs, so the mobile apps
    // take the bytes (a data: URL) and save or share them natively.
    canSaveFile: !!(android || ios),
    saveFile: (name, dataUrl) => call('saveFile', name, dataUrl),
    // Camera QR scanner in the Android and iOS apps (nothing on desktop).
    scan: (android || ios) ? () => call('scan').then((v) => v || null) : null,
  };
})();

/* Scans a QR code with the camera (Android and iOS apps). Resolves to the text,
   or null when cancelled. Rejects when the camera is not allowed. Where there
   is no camera (browsers, desktop apps) nativeScan.available is false and the
   page offers Paste link and Open file instead. */
function nativeScan() {
  return nativeBio.scan ? nativeBio.scan() : Promise.reject(new Error('Scanning is not available here'));
}
nativeScan.available = !!nativeBio.scan;


/* ---------- file downloads in the apps ----------
Android and iOS: server downloads are plain links that the apps catch
natively, and files made in the page (blobs) go through nativeBio.saveFile.
macOS and Linux: the web views there have no download handling, so the page
fetches the file and streams it in chunks to termiyouFile* (bound by
cmd/termiyou-desktop), which writes it to the Downloads folder.
Browsers and the Windows app: normal download links. */
const desktopFiles = typeof window.termiyouFileBegin === 'function';

function linkDownload(href, name) {
  const a = document.createElement('a');
  a.href = href;
  a.download = name || '';
  document.body.append(a); a.click(); a.remove();
}

/* Name from a Content-Disposition header (filename*= first, then filename=). */
function dispositionName(cd, fallback) {
  if (cd) {
    const star = /filename\*\s*=\s*(?:UTF-8|utf-8)''([^;]+)/.exec(cd);
    if (star) { try { return decodeURIComponent(star[1].trim()); } catch (e) { /* use the plain name */ } }
    const plain = /filename\s*=\s*"([^"]*)"|filename\s*=\s*([^;]+)/.exec(cd);
    if (plain) return (plain[1] || plain[2] || '').trim() || fallback;
  }
  return fallback;
}

/* Streams a ReadableStream to the desktop Downloads folder. */
async function desktopSave(stream, name) {
  const id = await window.termiyouFileBegin(name);
  const reader = stream.getReader();
  try {
    let buf = new Uint8Array(0);
    const flush = async (bytes) => {
      let bin = '';
      for (let i = 0; i < bytes.length; i += 0x8000) bin += String.fromCharCode.apply(null, bytes.subarray(i, i + 0x8000));
      await window.termiyouFileChunk(id, btoa(bin));
    };
    for (;;) {
      const { done, value } = await reader.read();
      if (value && value.length) {
        const next = new Uint8Array(buf.length + value.length);
        next.set(buf); next.set(value, buf.length); buf = next;
        if (buf.length >= 512 * 1024) { await flush(buf); buf = new Uint8Array(0); }
      }
      if (done) break;
    }
    if (buf.length) await flush(buf);
    return await window.termiyouFileEnd(id);
  } catch (e) {
    window.termiyouFileAbort(id);
    throw e;
  }
}

/* Downloads a file served by Termiyou (vault export, SFTP). */
async function downloadUrl(href, name) {
  if (!desktopFiles) return linkDownload(href, name);
  try {
    toast(`Downloading ${name || 'file'}…`);
    const r = await fetch(href, { credentials: 'same-origin' });
    if (!r.ok) {
      let msg = `${r.status}`;
      try { const j = await r.json(); if (j && j.error) msg = j.error; } catch (e) { /* not JSON */ }
      throw new Error(msg);
    }
    const file = dispositionName(r.headers.get('Content-Disposition'), name || 'download');
    const path = await desktopSave(r.body, file);
    toast(`Saved to ${path}`, 'ok');
  } catch (e) {
    toast(`Download failed: ${e.message || e}`, 'error');
  }
}

/* Saves a Blob made in the page as a file named name. */
function saveBlob(blob, name) {
  if (nativeBio.canSaveFile) {
    const r = new FileReader();
    r.onload = () => nativeBio.saveFile(name, String(r.result)).catch((e) => toast(`Could not save ${name}: ${e.message}`, 'error'));
    r.onerror = () => toast(`Could not read ${name}`, 'error');
    r.readAsDataURL(blob);
    return;
  }
  if (desktopFiles) {
    desktopSave(blob.stream(), name).then((p) => toast(`Saved to ${p}`, 'ok'), (e) => toast(`Could not save ${name}: ${e.message || e}`, 'error'));
    return;
  }
  const url = URL.createObjectURL(blob);
  linkDownload(url, name);
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}