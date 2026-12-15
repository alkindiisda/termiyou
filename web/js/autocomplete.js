'use strict';
/* Terminal autocomplete: line tracking, suggestion ranking and the popup.
   The pure functions (acFeed, acSuggest, acIsSecretPrompt) have no DOM dependency
   and are covered by tools/autocomplete_test.js. */

const AC_MAX = 6;
const AC_MAX_CMD = 1000;
const AC_SECRET_RE = /password|passphrase|verification code/i;

/* True when the terminal line looks like a password prompt. */
function acIsSecretPrompt(line) { return AC_SECRET_RE.test(line || ''); }

/* Advance the typed-line buffer with one chunk of terminal input.
   buf is the current line, or null when it can no longer be trusted (arrow keys,
   Tab completion, cursor movement, multi-line paste). Returns the new buffer and,
   when Enter ended a valid non-empty line, the committed command. */
function acFeed(buf, d) {
  if (d === '\r') {
    const line = buf == null ? '' : buf.trim();
    return { buf: '', commit: line || null };
  }
  if (d === '\x7f' || d === '\b') return { buf: buf == null ? null : buf.slice(0, -1), commit: null };
  if (d === '\x03' || d === '\x15' || d === '\x04') return { buf: '', commit: null };
  if (d === '\x17') return { buf: buf == null ? null : buf.replace(/\S+\s*$/, ''), commit: null };
  // Printable text, possibly pasted. Anything with a control character (newline,
  // escape sequence, Tab) makes the buffer untrustworthy until the next Enter.
  if (/^[^\x00-\x1f\x7f]+$/.test(d)) return { buf: buf == null ? null : buf + d, commit: null };
  return { buf: null, commit: null };
}

/* Rank suggestions for the typed prefix. commands: [{command, hostId, count, lastUsed}],
   snippets: [{label, script}]. Returns up to `limit` items {text, display, kind, replace}. */
function acSuggest(prefix, { commands = [], snippets = [], hostId = '', limit = AC_MAX } = {}) {
  if (!prefix || !prefix.trim()) return [];
  const cmds = commands
    .filter((c) => c.command.length > prefix.length && c.command.startsWith(prefix))
    .sort((a, b) =>
      ((b.hostId === hostId && !!hostId) - (a.hostId === hostId && !!hostId)) ||
      ((b.count || 0) - (a.count || 0)) ||
      (new Date(b.lastUsed || 0) - new Date(a.lastUsed || 0)))
    .map((c) => ({ text: c.command, display: c.command, kind: 'cmd', replace: false }));
  const lp = prefix.toLowerCase();
  const seen = new Set(cmds.map((c) => c.text));
  const snips = [];
  for (const s of snippets) {
    const first = String(s.script || '').split(/\r?\n/).find((l) => l.trim()) || '';
    const line = first.trim();
    if (!line || seen.has(line) || line.length > AC_MAX_CMD) continue;
    if (line.length > prefix.length && line.startsWith(prefix)) {
      snips.push({ text: line, display: line, kind: 'snippet', replace: false, label: s.label });
      seen.add(line);
    } else if ((s.label || '').toLowerCase().startsWith(lp) && (s.label || '').length >= prefix.length) {
      snips.push({ text: line, display: s.label, kind: 'snippet', replace: true, label: s.label });
      seen.add(line);
    }
  }
  const room = snips.length ? limit - 1 : limit;
  const out = cmds.slice(0, Math.max(room, 0));
  return out.concat(snips.slice(0, limit - out.length));
}

/* Popup and per-session state. */
class Autocomplete {
  constructor(session) {
    this.s = session;
    this.buf = '';
    this.items = [];
    this.sel = 0;
    this.pending = [];
    this.flushTimer = null;
    this.uiTimer = null;
    const wrap = session.pane.querySelector('.term-wrap');
    this.wrap = wrap;
    this.el = document.createElement('div');
    this.el.className = 'ac-popup hidden';
    this.el.onmousedown = (e) => e.preventDefault();
    this.el.onclick = (e) => {
      const it = e.target.closest('[data-i]');
      if (it) { this.sel = +it.dataset.i; this.accept(); session.term.focus(); }
    };
    wrap.append(this.el);
    session.term.textarea.addEventListener('blur', () => this.hide());
  }

  get enabled() { return S.settings.autocomplete !== false; }
  get visible() { return !this.el.classList.contains('hidden'); }

  altScreen() { return this.s.term.buffer.active.type === 'alternate'; }

  cursorLine() {
    const b = this.s.term.buffer.active;
    const l = b.getLine(b.baseY + b.cursorY);
    return l ? l.translateToString(true) : '';
  }

  /* The text of the cursor line before whatever the user typed, i.e. the prompt. */
  promptText(typed) {
    const line = this.cursorLine();
    return typed && line.trimEnd().endsWith(typed.trimEnd()) ? line.trimEnd().slice(0, line.trimEnd().length - typed.trimEnd().length) : line;
  }

  /* Called for every chunk of user input before it is sent. */
  onInput(d) {
    if (!this.enabled || this.altScreen()) { this.buf = null; this.hide(); return; }
    const r = acFeed(this.buf, d);
    this.buf = r.buf;
    if (r.commit) this.record(r.commit);
    if (d === '\r' || d === '\x03') this.hide();
    clearTimeout(this.uiTimer);
    // Wait for the shell echo so the cursor is where the text ended.
    this.uiTimer = setTimeout(() => this.update(), 40);
  }

  record(cmd) {
    if (new TextEncoder().encode(cmd).length > AC_MAX_CMD || acIsSecretPrompt(this.promptText(cmd))) return;
    const now = new Date().toISOString();
    const e = S.commands.find((c) => c.command === cmd);
    if (e) { e.count = (e.count || 0) + 1; e.lastUsed = now; if (this.s.hostId) e.hostId = this.s.hostId; }
    else S.commands.push({ command: cmd, hostId: this.s.hostId, count: 1, lastUsed: now });
    this.pending.push({ command: cmd, hostId: this.s.hostId });
    if (this.pending.length >= 20) this.flush();
    else if (!this.flushTimer) this.flushTimer = setTimeout(() => this.flush(), 3000);
  }

  async flush() {
    clearTimeout(this.flushTimer); this.flushTimer = null;
    if (!this.pending.length) return;
    const batch = this.pending.splice(0, 200);
    try { S.commands = await api('POST', '/api/commands', { commands: batch }); } catch { /* history is best effort */ }
    if (this.pending.length) this.flush();
  }

  update() {
    if (!this.enabled || this.buf == null || !this.buf || this.altScreen() || this.s.state !== 'connected' ||
        acIsSecretPrompt(this.promptText(this.buf))) return this.hide();
    this.items = acSuggest(this.buf, { commands: S.commands, snippets: S.snippets, hostId: this.s.hostId });
    if (!this.items.length) return this.hide();
    if (this.sel >= this.items.length) this.sel = 0;
    this.render();
    this.place();
  }

  render() {
    const n = this.buf.length;
    this.el.innerHTML = this.items.map((it, i) => {
      const hl = `<b>${esc(it.display.slice(0, n))}</b>${esc(it.display.slice(n))}`;
      return `<div class="ac-item${i === this.sel ? ' active' : ''}" data-i="${i}"><span class="ac-text">${hl}</span>${it.kind === 'snippet' ? '<span class="ac-badge">snippet</span>' : ''}</div>`;
    }).join('');
    this.el.classList.remove('hidden');
  }

  place() {
    const t = this.s.term;
    const screen = t.element && t.element.querySelector('.xterm-screen');
    if (!screen || !t.cols || !t.rows) return;
    const cw = screen.clientWidth / t.cols;
    const ch = screen.clientHeight / t.rows;
    const wr = this.wrap.getBoundingClientRect();
    const sr = screen.getBoundingClientRect();
    const b = t.buffer.active;
    const pw = this.el.offsetWidth;
    const ph = this.el.offsetHeight;
    let left = sr.left - wr.left + (b.cursorX - this.buf.length) * cw;
    let top = sr.top - wr.top + (b.cursorY + 1) * ch + 2;
    if (top + ph > this.wrap.clientHeight) top = sr.top - wr.top + b.cursorY * ch - ph - 2;
    left = Math.max(4, Math.min(left, this.wrap.clientWidth - pw - 4));
    this.el.style.left = left + 'px';
    this.el.style.top = Math.max(0, top) + 'px';
  }

  hide() {
    this.items = []; this.sel = 0;
    this.el.classList.add('hidden');
  }

  accept() {
    const it = this.items[this.sel];
    if (!it || this.buf == null) return this.hide();
    let out;
    if (it.replace) out = '\x7f'.repeat(this.buf.length) + it.text;
    else out = it.text.slice(this.buf.length);
    this.buf = it.text;
    this.hide();
    this.s.send(enc.encode(out));
  }

  /* Key handler hook. Returns false when the key was consumed by the popup. */
  handleKey(e) {
    if (!this.visible || e.ctrlKey || e.altKey || e.metaKey) return true;
    const consume = () => { e.preventDefault(); return false; };
    switch (e.key) {
      case 'ArrowDown': this.sel = (this.sel + 1) % this.items.length; this.render(); return consume();
      case 'ArrowUp': this.sel = (this.sel - 1 + this.items.length) % this.items.length; this.render(); return consume();
      case 'Tab': case 'ArrowRight': if (e.shiftKey) return true; this.accept(); return consume();
      case 'Escape': this.hide(); return consume();
    }
    return true;
  }

  dispose() {
    clearTimeout(this.uiTimer);
    this.hide();
    this.flush();
    this.el.remove();
  }
}

if (typeof module !== 'undefined' && module.exports) module.exports = { acFeed, acSuggest, acIsSecretPrompt };
