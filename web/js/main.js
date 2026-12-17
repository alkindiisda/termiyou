'use strict';
/* Boot, login, tabs, global shortcuts. */

/* Site password gate . */
function showLogin() {
  $('#app').classList.add('hidden');
  $('#authScreen').classList.add('hidden');
  $('#login').classList.remove('hidden');
  setTimeout(() => $('#loginForm input').focus(), 20);
}

/* Account screen: log in, sign up (email, verification code, key), recover with a recovery code. */
const authState = { setupRequired: false, signupOpen: true, legacyVault: false, emailVerify: false, tab: 'login' };
const signup = { step: 'email', email: '', token: '', resendAt: 0, timer: 0 };

function authHint(text) { $('#authHint').textContent = text || ''; }

function authTab(tab) {
  authState.tab = tab;
  $$('#authTabs [data-auth-tab]').forEach((b) => {
    const on = b.dataset.authTab === tab;
    b.classList.toggle('active', on);
    b.setAttribute('aria-selected', on ? 'true' : 'false');
  });
  $('#authLogin').classList.toggle('hidden', tab !== 'login');
  $('#authSignup').classList.toggle('hidden', tab !== 'signup');
  $('#authRecover').classList.toggle('hidden', tab !== 'recover');
  $('#authErr').textContent = '';
  $('#authJoin').classList.toggle('hidden', !(authState.joinFresh && authState.setupRequired));
  if (tab === 'login') {
    authHint(authState.setupRequired ? 'No accounts yet. Use Sign up to create the first account (the administrator).' : '');
  } else if (tab === 'signup') {
    const blocked = !authState.setupRequired && !authState.signupOpen;
    $('#authSignup').classList.toggle('hidden', blocked);
    if (blocked) authHint('Sign-up is closed. Ask the administrator for an account.');
    else signupStep(signup.step);
    return;
  } else {
    authHint('Enter the recovery code you saved at sign-up and choose a new key. You get a new recovery code afterwards.');
  }
  focusAuth();
}

function focusAuth() {
  if ($('#authScreen').classList.contains('hidden')) return;
  const form = $$('#authScreen form').find((f) => !f.classList.contains('hidden') && !f.closest('.hidden'));
  const f = form && [...form.querySelectorAll('input')].find((i) => !i.value) || (form && form.querySelector('input'));
  if (f) setTimeout(() => f.focus(), 20);
}

/* Shows one sign-up step. Without email verification the code step is skipped. */
function signupStep(step) {
  if (step === 'key' && authState.emailVerify && !signup.token) step = 'email';
  signup.step = step;
  const order = authState.emailVerify ? ['email', 'code', 'key'] : ['email', 'key'];
  $('#signupSteps').classList.toggle('two', !authState.emailVerify);
  $$('#signupSteps li').forEach((li) => {
    const i = order.indexOf(li.dataset.step), cur = order.indexOf(step);
    li.classList.toggle('active', i === cur);
    li.classList.toggle('done', i >= 0 && i < cur);
    const b = li.querySelector('b');
    if (i >= 0 && i < cur) b.innerHTML = '<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" stroke-linejoin="round"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg>';
    else b.textContent = i >= 0 ? String(i + 1) : '';
  });
  $('#signupEmail').classList.toggle('hidden', step !== 'email');
  $('#signupCode').classList.toggle('hidden', step !== 'code');
  $('#signupKey').classList.toggle('hidden', step !== 'key');
  $$('[data-signup-email]').forEach((el) => { el.textContent = signup.email; });
  const send = $('#signupEmail button[type=submit]');
  send.textContent = authState.emailVerify ? send.dataset.labelVerify : send.dataset.labelPlain;
  if (step === 'email') {
    authHint(authState.setupRequired
      ? (authState.legacyVault ? 'An existing vault was found. The first account takes it over with its old key.' : 'This first account becomes the administrator.')
      : (authState.emailVerify ? 'We will send a code to confirm your email address.' : 'Create an account with your email address.'));
  } else if (step === 'code') {
    authHint('Check your inbox (and spam folder). The code is valid for 10 minutes.');
  } else {
    authHint(authState.setupRequired && authState.legacyVault
      ? 'Enter the key of the existing vault to move it into this account.'
      : 'The key encrypts your data and is never stored on the server. If you lose both the key and the recovery code, the data cannot be recovered.');
  }
  $('#authErr').textContent = '';
  resendTick();
  focusAuth();
}

function resendTick() {
  clearTimeout(signup.timer);
  const btn = $('#signupCode [data-signup-resend]');
  const left = Math.ceil((signup.resendAt - Date.now()) / 1000);
  btn.disabled = left > 0;
  btn.textContent = left > 0 ? `Resend code in ${left}s` : 'Resend code';
  if (left > 0 && signup.step === 'code') signup.timer = setTimeout(resendTick, 1000);
}

function showAuth(opts) {
  Object.assign(authState, opts || {});
  $('#app').classList.add('hidden');
  $('#login').classList.add('hidden');
  $('#authScreen').classList.remove('hidden');
  // After opening an invite, start at sign-up with the invited address.
  const invited = sessionStorage.getItem('termiyou_invite_email');
  if (invited) {
    sessionStorage.removeItem('termiyou_invite_email');
    const el = $('#signupEmail input[name=email]');
    if (el && !el.value) el.value = invited;
    if (authState.signupOpen || authState.setupRequired) authState.tab = 'signup';
  }
  authTab(authState.setupRequired ? 'signup' : authState.tab);
}

/* Shows a recovery code once. Cannot be dismissed until the user confirms they saved it. */
async function showRecoveryCode(code, { title = 'Save your recovery code' } = {}) {
  const body = `<p>This code is shown <b>only once</b>. If you forget your encryption key, it lets you set a new one. Anyone with this code can take over the account, so keep it private.</p>
    <pre class="out mono" data-rc style="user-select:all;word-break:break-all;white-space:pre-wrap">${esc(code)}</pre>
    <div style="display:flex;gap:8px;margin:8px 0 12px"><button type="button" class="btn sm" data-rc-copy>Copy</button><button type="button" class="btn sm" data-rc-dl>Download .txt</button></div>
    <label style="display:flex;gap:8px;align-items:center"><input type="checkbox" data-rc-ok style="width:auto;margin:0"><span>I saved it</span></label>
    <div class="login-err" data-rc-err style="text-align:left"></div>`;
  for (;;) {
    const ok = await modal({
      title, body, width: 460,
      buttons: [{
        label: 'Continue', primary: true,
        value: (root) => {
          if (root.querySelector('[data-rc-ok]').checked) return true;
          root.querySelector('[data-rc-err]').textContent = 'Confirm that you saved the code to continue.';
          return undefined;
        },
      }],
      onOpen: (root) => {
        root.querySelector('[data-rc-copy]').onclick = () => copyText(code);
        root.querySelector('[data-rc-dl]').onclick = () => {
          const blob = new Blob([`Termiyou recovery code\n\n${code}\n\nKeep this file private. It lets you set a new encryption key.\n`], { type: 'text/plain' });
          saveBlob(blob, 'termiyou-recovery-code.txt');
        };
      },
    });
    if (ok === true) return;
  }
}

/* Mobile keyboards shrink the visible area: keep the focused field of the
   login / sign-up screens in view so users can see what they type. */
function keepFieldVisible(e) {
  const el = e.target;
  if (!(el instanceof HTMLInputElement) || !el.closest('.login')) return;
  const go = () => el.scrollIntoView({ block: 'center', behavior: 'smooth' });
  setTimeout(go, 50);
  setTimeout(go, 350); // after the keyboard animation has resized the viewport
}
document.addEventListener('focusin', keepFieldVisible);
if (window.visualViewport) {
  visualViewport.addEventListener('resize', () => {
    const el = document.activeElement;
    if (el instanceof HTMLInputElement && el.closest('.login')) el.scrollIntoView({ block: 'center' });
  });
}

async function boot() {
  hydrateIcons();
  const auth = await api('GET', '/api/auth').catch(() => ({ required: false, authenticated: true }));
  setPasskeysOff(auth.capabilities);
  if (auth.required && !auth.authenticated) return showLogin();
  if (!auth.user) {
    passkeyButtonSync();
    return showAuth({
      setupRequired: !!auth.setupRequired,
      emailVerify: auth.capabilities ? !!auth.capabilities.emailVerification : !!auth.emailVerify,
      signupOpen: !!auth.signupOpen, legacyVault: !!auth.legacyVault, tab: 'login',
      joinFresh: !!(auth.capabilities && auth.capabilities.joinFresh),
    });
  }
  try { await loadAll(); } catch (e) { if (e.status === 401) return; toast('Failed to load vault: ' + e.message, 'error'); }
  $('#login').classList.add('hidden');
  $('#authScreen').classList.add('hidden');
  $('#app').classList.remove('hidden');
  initVault();
  setSection('hosts');
  startVaultSync();
  startSyncStatus();
  await restoreWorkspace();
}

/* Picks up vault changes made by another instance sharing the same S3 bucket:
   poll the vault version while the page is visible and reload the lists when it
   changes. Open terminals are not touched, and nothing is reloaded while a
   dialog or the edit panel is open (it retries on the next tick). */
const VAULT_POLL_MS = 20000;
let vaultVersion = null;
let vaultPollTimer = null;
async function pollVaultVersion() {
  if (document.hidden) return;
  try {
    const { version } = await api('GET', '/api/vault/version');
    if (vaultVersion === null) { vaultVersion = version; return; }
    if (version === vaultVersion) return;
    if ($('#modalRoot').children.length || $('#panel').classList.contains('open')) return;
    await loadAll();
    vaultVersion = version;
    if (S.tab === 'vault') renderVault();
  } catch (e) {
    if (e.status === 401) stopVaultSync();
  }
}
function startVaultSync() {
  if (vaultPollTimer) return;
  pollVaultVersion();
  vaultPollTimer = setInterval(pollVaultVersion, VAULT_POLL_MS);
}
function stopVaultSync() {
  if (vaultPollTimer) clearInterval(vaultPollTimer);
  vaultPollTimer = null;
}
document.addEventListener('visibilitychange', () => { if (!document.hidden && vaultPollTimer) pollVaultVersion(); });

$('#authScreen').addEventListener('click', (e) => {
  const t = e.target.closest('[data-auth-tab]');
  if (t) { authTab(t.dataset.authTab); return; }
  const pw = e.target.closest('[data-pw-toggle]');
  if (pw) {
    const inp = pw.parentElement.querySelector('input');
    const show = inp.type === 'password';
    inp.type = show ? 'text' : 'password';
    pw.classList.toggle('on', show);
    pw.setAttribute('aria-label', show ? 'Hide key' : 'Show key');
    pw.innerHTML = ic(show ? 'hidden' : 'eye', 16);
    inp.focus();
    return;
  }
  if (e.target.closest('[data-auth-join]')) { joinDialog(); return; }
  if (e.target.closest('[data-signup-back]')) { signup.token = ''; signupStep('email'); return; }
  if (e.target.closest('[data-signup-resend]')) requestSignupCode(e.target.closest('button'));
});

async function authSubmit(e, fn) {
  e.preventDefault();
  const err = $('#authErr');
  err.textContent = '';
  const btn = e.target.querySelector('button[type=submit]');
  btn.disabled = true;
  try { await fn(e.target); } catch (ex) { err.textContent = ex.message; } finally { btn.disabled = false; }
}

const EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
function checkEmail(input) {
  const v = input.value.trim().toLowerCase();
  if (!EMAIL_RE.test(v)) { input.focus(); throw new Error('Enter a valid email address, for example you@example.com'); }
  return v;
}

function checkNewKey(f) {
  if ([...f.key.value].length < 12 && !(authState.setupRequired && authState.legacyVault && f.id === 'signupKey')) throw new Error('Use at least 12 characters');
  if (f.key.value !== f.confirm.value) { f.confirm.focus(); throw new Error('Keys do not match'); }
}

/* Rough strength bar: length plus character variety. */
function keyStrength(v) {
  const kinds = [/[a-z]/, /[A-Z]/, /\d/, /[^A-Za-z0-9]/].filter((r) => r.test(v)).length;
  const len = [...v].length;
  if (!len) return 0;
  if (len < 12) return 1;
  return Math.min(4, 1 + (len >= 16) + (len >= 20) + (kinds >= 3));
}
$('#signupKey input[name=key]').addEventListener('input', (e) => {
  const n = keyStrength(e.target.value);
  const bar = $('[data-key-meter] i');
  bar.style.width = (n * 25) + '%';
  bar.style.background = ['var(--danger)', 'var(--danger)', 'var(--warn)', 'var(--ok)', 'var(--ok)'][n];
});

$('#authLogin').addEventListener('submit', (e) => authSubmit(e, async (f) => {
  const email = checkEmail(f.email);
  if (!f.key.value) { f.key.focus(); throw new Error('Enter your encryption key'); }
  const key = f.key.value;
  await api('POST', '/api/auth/login', { email, key });
  f.key.value = '';
  await offerBioUnlock(email, key);
  location.reload();
}));

/* Biometric unlock (Android, iOS and Windows apps only): after a successful key login,
   offer to keep the key in the system keystore behind a fingerprint or face
   check. Declining is remembered per email. */
async function offerBioUnlock(email, key) {
  try {
    if (!(await nativeBio.available()) || (await nativeBio.has(email))) return;
    if (localStorage.getItem('termiyou_bio_declined') === email) return;
    const ok = await confirmDialog('Unlock with fingerprint or face?',
      'Next time you can log in with a fingerprint or face check instead of typing your key. The key stays in this device\'s secure storage.',
      { okLabel: 'Enable', danger: false });
    if (!ok) { localStorage.setItem('termiyou_bio_declined', email); return; }
    await nativeBio.save(email, key);
    localStorage.setItem('termiyou_bio_email', email);
  } catch (e) { /* cancelled or storage blocked: the key login already worked */ }
}

/* Biometric button: shown in the apps when this email has a stored key. */
async function bioButtonSync() {
  const email = $('#authLogin input[name=email]');
  let remembered = '';
  try { remembered = localStorage.getItem('termiyou_bio_email') || ''; } catch (e) { /* ignore */ }
  if (remembered && !email.value) email.value = remembered;
  const v = email.value.trim().toLowerCase();
  let show = false;
  try { show = !!v && await nativeBio.available() && await nativeBio.has(v); } catch (e) { /* hidden */ }
  $('#bioLogin').classList.toggle('hidden', !show);
}
$('#authLogin input[name=email]').addEventListener('input', bioButtonSync);
bioButtonSync();
$('#bioLogin').addEventListener('click', async (e) => {
  const err = $('#authErr');
  err.textContent = '';
  const btn = e.currentTarget;
  btn.disabled = true;
  try {
    const email = checkEmail($('#authLogin input[name=email]'));
    const key = await nativeBio.unlock(email);
    try {
      await api('POST', '/api/auth/login', { email, key });
    } catch (loginErr) {
      // The stored key no longer works (for example it was changed): forget it.
      if (!/too many|wait/i.test(loginErr.message)) { await nativeBio.remove(email).catch(() => {}); bioButtonSync(); }
      throw loginErr;
    }
    location.reload();
  } catch (ex) {
    err.textContent = `${ex.message} You can still log in with your key.`;
  } finally { btn.disabled = false; }
});

/* Passkey button: shown when the browser supports it and an email is known. */
function passkeyButtonSync() {
  const email = $('#authLogin input[name=email]');
  let remembered = '';
  try { remembered = localStorage.getItem('termiyou_passkey_email') || ''; } catch (e) { /* ignore */ }
  if (remembered && !email.value) email.value = remembered;
  $('#passkeyLogin').classList.toggle('hidden', !(passkeySupported() && (remembered || email.value.trim())));
}
$('#authLogin input[name=email]').addEventListener('input', passkeyButtonSync);
passkeyButtonSync();
$('#passkeyLogin').addEventListener('click', async (e) => {
  const err = $('#authErr');
  err.textContent = '';
  const btn = e.currentTarget;
  btn.disabled = true;
  try {
    await passkeyLogin(checkEmail($('#authLogin input[name=email]')));
    location.reload();
  } catch (ex) {
    err.textContent = (ex && ex.name === 'NotAllowedError') ? 'Passkey was cancelled. Enter your key instead.' : `${ex.message} You can still log in with your key.`;
  } finally { btn.disabled = false; }
});

async function requestSignupCode(btn) {
  const err = $('#authErr');
  err.textContent = '';
  if (btn) btn.disabled = true;
  try {
    const r = await api('POST', '/api/auth/signup/code', { email: signup.email });
    signup.resendAt = Date.now() + ((r && r.resendIn) || 30) * 1000;
    toast(`Code sent to ${signup.email}`);
    return true;
  } catch (ex) {
    err.textContent = ex.message;
    if (ex.data && ex.data.code === 'exists') { $('#authLogin input[name=email]').value = signup.email; }
    return false;
  } finally {
    if (btn) btn.disabled = false;
    resendTick();
  }
}

$('#signupEmail').addEventListener('submit', (e) => authSubmit(e, async (f) => {
  const email = checkEmail(f.email);
  if (email !== signup.email) { signup.token = ''; signup.resendAt = 0; }
  signup.email = email;
  if (!authState.emailVerify) { signupStep('key'); return; }
  if (signup.token) { signupStep('key'); return; }
  if (signup.resendAt > Date.now()) { signupStep('code'); return; }
  if (await requestSignupCode()) { $('#signupCode').code.value = ''; signupStep('code'); }
}));

const codeInput = $('#signupCode input[name=code]');
codeInput.addEventListener('input', () => {
  codeInput.value = codeInput.value.replace(/\D/g, '').slice(0, 6);
  if (codeInput.value.length === 6) $('#signupCode').requestSubmit();
});

$('#signupCode').addEventListener('submit', (e) => authSubmit(e, async (f) => {
  const code = f.code.value.replace(/\D/g, '');
  if (code.length !== 6) { f.code.focus(); throw new Error('Enter the 6-digit code from the email'); }
  try {
    const r = await api('POST', '/api/auth/signup/verify', { email: signup.email, code });
    signup.token = r.token;
  } catch (ex) { f.code.select(); throw ex; }
  f.code.value = '';
  signupStep('key');
}));

$('#signupKey').addEventListener('submit', (e) => authSubmit(e, async (f) => {
  checkNewKey(f);
  let r;
  try {
    r = await api('POST', '/api/auth/signup', { email: signup.email, key: f.key.value, token: signup.token });
  } catch (ex) {
    if (ex.data && ex.data.code === 'verify') { signup.token = ''; signupStep('email'); }
    throw ex;
  }
  f.key.value = ''; f.confirm.value = '';
  if (r && r.recoveryCode) await showRecoveryCode(r.recoveryCode);
  location.reload();
}));

$('#authRecover').addEventListener('submit', (e) => authSubmit(e, async (f) => {
  const email = checkEmail(f.email);
  if (!f.recoveryCode.value.trim()) { f.recoveryCode.focus(); throw new Error('Enter your recovery code'); }
  checkNewKey(f);
  const r = await api('POST', '/api/auth/recover', { email, recoveryCode: f.recoveryCode.value.trim(), newKey: f.key.value });
  f.key.value = ''; f.confirm.value = '';
  if (r && r.recoveryCode) await showRecoveryCode(r.recoveryCode, { title: 'Save your new recovery code' });
  location.reload();
}));

$('#loginForm').addEventListener('submit', async (e) => {
  e.preventDefault();
  const pw = e.target.password.value;
  $('#loginErr').textContent = '';
  try {
    await api('POST', '/api/auth/site', { password: pw });
    location.reload();
  } catch (err) { $('#loginErr').textContent = err.message; }
});

$('#logoutBtn').addEventListener('click', async () => {
  stopVaultSync();
  try { await api('POST', '/api/auth/logout', {}); } catch (err) { /* reload shows the login screen anyway */ }
  location.reload();
});

$('.tabs-fixed').addEventListener('click', (e) => { const t = e.target.closest('[data-tab]'); if (t) switchTab(t.dataset.tab); });
$('#sessionTabs').addEventListener('click', (e) => { const t = e.target.closest('[data-tab]'); if (t) switchTab(t.dataset.tab); });
$('#newTabBtn').addEventListener('click', () => newConnectionDialog());

document.addEventListener('keydown', (e) => {
  if ($('#modalRoot').children.length) return;
  // Alt+T: new connection, Alt+W: close tab, Alt+1..9: switch tab, Ctrl+K: focus vault search
  if (e.altKey && !e.ctrlKey && e.code === 'KeyT') { e.preventDefault(); newConnectionDialog(); }
  if (e.altKey && !e.ctrlKey && e.code === 'KeyW') { const s = SESSIONS.find((x) => x.id === S.tab); if (s) { e.preventDefault(); s.close(); } }
  if (e.altKey && !e.ctrlKey && /^Digit[1-9]$/.test(e.code)) {
    const n = +e.code.slice(5);
    const ids = ['vault', 'sftp', ...SESSIONS.map((s) => s.id)];
    if (ids[n - 1]) { e.preventDefault(); switchTab(ids[n - 1]); }
  }
  if ((e.ctrlKey || e.metaKey) && e.code === 'KeyK' && S.tab === 'vault') {
    const s = $('#vaultSearch'); if (s) { e.preventDefault(); s.focus(); s.select(); }
  }
  if (e.key === 'Escape' && $('#panel').classList.contains('open') && S.tab === 'vault' && !e.target.closest('.term')) closePanel();
});

boot();

// Service worker for the installable app shell. Needs https or localhost.
if ('serviceWorker' in navigator && (location.protocol === 'https:' || ['localhost', '127.0.0.1', '[::1]'].includes(location.hostname))) {
  navigator.serviceWorker.register('/sw.js').catch(() => {});
}
