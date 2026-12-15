'use strict';
/* Guest page: invitation link -> emailed code -> terminal and/or files for exactly one host.
   Reuses Session (terminal.js) and the SFTP browser (sftp.js) in guest mode. Loads no vault, keychain,
   settings or port forwarding code. The invitation token only lives in memory. */

let guestToken = '';
let guestExpires = 0;
let guestTimer = null;
let guestPoll = null;
let guestEnded = false;

/* Guest mode switches: sftp.js reads window.GUEST (api base, single pane, read-only), and the terminal
   uses the guest WebSocket. Autocomplete is off so nothing a guest types is ever stored. */
window.GUEST = { sftp: '' };
S.settings = { autocomplete: false, fontSize: 14, fontFamily: 'Menlo, Consolas, "DejaVu Sans Mono", monospace', cursorStyle: 'block', cursorBlink: true, scrollback: 5000 };

/* Stubs for owner-app helpers that shared scripts call on some paths. */
async function refresh() { /* guests have no vault data */ }
function showLogin() { endAccess(); }
function showAuth() { endAccess(); }

function showScreen(id) {
  for (const x of ['gLoading', 'gCode', 'gEnded']) $('#' + x).classList.toggle('hidden', x !== id);
  $('#app').classList.toggle('hidden', id !== 'app');
}

function endAccess(msg) {
  if (guestEnded) return;
  guestEnded = true;
  clearInterval(guestTimer); clearInterval(guestPoll);
  SESSIONS.slice().forEach((s) => { try { s.close(); } catch { /* already gone */ } });
  if (msg) $('#gEndedMsg').textContent = msg;
  showScreen('gEnded');
}

/* Tab switching (replaces the owner version from terminal.js). */
function switchTab(id) {
  S.tab = id;
  const files = id === 'sftp';
  $('#gTabTerm').classList.toggle('active', !files);
  $('#gTabSftp').classList.toggle('active', files);
  $('#view-sftp').classList.toggle('hidden', !files);
  $('#view-terms').classList.toggle('hidden', files);
  $$('#view-terms .term-pane').forEach((p) => p.classList.toggle('hidden', p.dataset.sid !== id));
  if (files) initSFTPView();
  const s = SESSIONS.find((x) => x.id === id);
  if (s) requestAnimationFrame(() => { s.fit(); if (s.state === 'connected') s.term.focus(); });
}

function openGuestTerminal() {
  const s = SESSIONS[0];
  if (s) return switchTab(s.id);
  return new Session({ label: GUEST.hostLabel || 'Terminal', wsPath: '/ws/guest/terminal' });
}

function tickExpiry() {
  const left = guestExpires - Date.now();
  if (left <= 0) return endAccess('This share has expired.');
  $('#gExpiry').textContent = 'Ends in ' + fmtDuration(left);
}

async function enterApp() {
  const me = await api('GET', '/api/guest/me');
  Object.assign(GUEST, me);
  guestExpires = new Date(me.expiresAt).getTime();
  document.title = me.hostLabel ? `${me.hostLabel} - Termiyou guest access` : 'Termiyou guest access';
  $('#gHost').textContent = `${me.hostLabel || 'Host'} (${me.email})`;
  $('#gTabTerm').classList.toggle('hidden', !me.terminal);
  $('#gTabSftp').classList.toggle('hidden', !me.sftp);
  hydrateIcons();
  showScreen('app');
  tickExpiry();
  guestTimer = setInterval(tickExpiry, 1000);
  // The server re-checks revoke and expiry on every request; polling shows the end screen promptly.
  guestPoll = setInterval(() => { api('GET', '/api/guest/me').catch((e) => { if (e.status === 401 || e.status === 403) endAccess('The owner ended this share or it expired.'); }); }, 15000);
  if (me.terminal) openGuestTerminal(); else switchTab('sftp');
}

async function requestCode() {
  $('#gCodeErr').textContent = '';
  try {
    await api('POST', '/api/guest/start', { token: guestToken });
    $('#gCodeHint').textContent = 'We sent a 6-digit code to the email address this invitation was sent to. Enter it below. It is valid for 10 minutes.';
  } catch (e) { $('#gCodeErr').textContent = e.message; }
}

async function boot() {
  hydrateIcons();
  const m = location.pathname.match(/^\/g\/([^/]+)/);
  const t = m ? decodeURIComponent(m[1]) : '';
  guestToken = t && t !== 'session' ? t : '';
  // Keep the secret out of the address bar, history and any later screenshot or copy.
  if (m) history.replaceState(null, '', '/g/session');

  if (!guestToken) {
    // Reload of an already verified session.
    try { await enterApp(); } catch { endAccess('This guest session is not active. Use the invitation link from your email.'); }
    return;
  }
  showScreen('gCode');
  setTimeout(() => $('#gCodeInput').focus(), 20);
  await requestCode();
}

$('#gCodeForm').addEventListener('submit', async (e) => {
  e.preventDefault();
  const code = e.target.code.value.trim();
  $('#gCodeErr').textContent = '';
  if (!/^\d{6}$/.test(code)) { $('#gCodeErr').textContent = 'Enter the 6-digit code'; return; }
  $('#gVerifyBtn').disabled = true;
  try {
    await api('POST', '/api/guest/verify', { token: guestToken, code });
    guestToken = '';
    e.target.code.value = '';
    await enterApp();
  } catch (ex) { $('#gCodeErr').textContent = ex.message; } finally { $('#gVerifyBtn').disabled = false; }
});

$('#gResendBtn').addEventListener('click', async () => {
  $('#gResendBtn').disabled = true;
  await requestCode();
  setTimeout(() => { $('#gResendBtn').disabled = false; }, 15000);
});

$('#gTabTerm').addEventListener('click', openGuestTerminal);
$('#gTabSftp').addEventListener('click', () => switchTab('sftp'));

boot();
