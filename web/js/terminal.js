'use strict';
/* Terminal sessions: tabs, xterm.js, WebSocket protocol, in-terminal prompts. */

const SESSIONS = [];
let sessSeq = 0;
const enc = new TextEncoder();
const SEARCH_DECO = { matchBackground: '#5a4a00', activeMatchBackground: '#d29922', matchOverviewRuler: '#d29922', activeMatchColorOverviewRuler: '#ffffff' };

function linkPair(a, b) {
  a.partner = b; b.partner = a;
  a.pane.classList.remove('focused'); b.pane.classList.remove('focused');
  a.tab.classList.add('paired'); b.tab.classList.add('paired');
}
function unlinkPair(s, closing) {
  const p = s.partner;
  s.partner = null;
  if (p) p.partner = null;
  for (const x of [s, p]) if (x) { x.tab.classList.remove('paired'); x.pane.classList.remove('focused'); }
  if (!closing) switchTab(S.tab);
}
function fitVisible() {
  const s = SESSIONS.find((x) => x.id === S.tab);
  if (s) { s.fit(); if (s.partner) s.partner.fit(); }
}

function termOptions(themeKey) {
  const st = S.settings;
  const t = TERM_THEMES[themeKey || st.termTheme] || TERM_THEMES.termiyou;
  return {
    theme: t, fontSize: st.fontSize || 14, fontFamily: st.fontFamily, cursorStyle: st.cursorStyle || 'block',
    cursorBlink: !!st.cursorBlink, scrollback: st.scrollback || 10000, allowProposedApi: true, macOptionIsMeta: true,
  };
}

/* Copy text with the async clipboard API, falling back to a hidden textarea where it is unavailable (some WebViews). */
function copyText(text) {
  if (navigator.clipboard && navigator.clipboard.writeText) {
    return navigator.clipboard.writeText(text).catch(() => legacyCopy(text));
  }
  return legacyCopy(text);
}
function legacyCopy(text) {
  return new Promise((resolve, reject) => {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.style.cssText = 'position:fixed;top:0;left:0;opacity:0;';
    document.body.append(ta);
    ta.select();
    let ok = false;
    try { ok = document.execCommand('copy'); } catch { /* ignore */ }
    ta.remove();
    if (ok) resolve(); else reject(new Error('copy failed'));
  });
}

class Session {
  constructor({ hostId, quick, label, wsPath }) {
    this.id = 's' + ++sessSeq;
    this.hostId = hostId || '';
    this.quick = quick || '';
    this.wsPath = wsPath || '/ws/terminal'; // guests use /ws/guest/terminal, where the host is fixed by the server
    const h = hostId ? byId(S.hosts, hostId) : null;
    this.label = label || (h ? h.label : quick);
    this.color = h ? hostColor(h) : COLORS[0];
    this.state = 'idle';
    this.ws = null;
    this.startedAt = null;
    this.partner = null; // session shown beside this one in a split view
    SESSIONS.push(this);
    this.build();
    this.connect();
  }

  get host() { return this.hostId ? byId(S.hosts, this.hostId) : null; }

  build() {
    const tab = document.createElement('div');
    tab.className = 'tab session';
    tab.dataset.tab = this.id;
    tab.title = this.label;
    tab.innerHTML = `<span class="dot"></span><span class="label">${esc(this.label)}</span><button class="close" title="Close">${ic('x', 14)}</button>`;
    $('#sessionTabs').append(tab);
    this.tab = tab;
    tab.querySelector('.close').onclick = (e) => { e.stopPropagation(); this.close(); };
    tab.onmousedown = (e) => { if (e.button === 1) { e.preventDefault(); this.close(); } };
    tab.oncontextmenu = (e) => {
      e.preventDefault();
      ctxMenu(e.clientX, e.clientY, [
        { label: 'Reconnect', icon: 'refresh', action: () => this.reconnect() },
        { label: 'Duplicate', icon: 'copy', action: () => openSession({ hostId: this.hostId, quick: this.quick, label: this.label }) },
        { label: 'Open SFTP', icon: 'folder', action: () => this.hostId ? openSFTPForHost(this.hostId) : toast('SFTP needs a saved host', 'error'), },
        '-',
        { label: 'Close', icon: 'x', action: () => this.close() },
        { label: 'Close other tabs', icon: 'x', action: () => SESSIONS.filter((s) => s !== this).forEach((s) => s.close()) },
      ]);
    };

    const pane = document.createElement('div');
    pane.className = 'term-pane hidden';
    pane.dataset.sid = this.id;
    pane.innerHTML = `<div class="term-main">
        <div class="term-bar"><span class="title"></span>
          <button class="icon-btn" data-a="search" title="Search output (Ctrl+F)">${ic('search', 16)}</button>
          <button class="icon-btn" data-a="split" title="Split pane">${ic('columns', 16)}</button>
          <button class="icon-btn" data-a="snippets" title="Snippets">${ic('code', 16)}</button>
          <button class="icon-btn" data-a="stats" title="Server stats">${ic('server', 16)}</button>
          <button class="icon-btn" data-a="sftp" title="Open SFTP">${ic('folder', 16)}</button>
          <button class="icon-btn" data-a="reconnect" title="Reconnect">${ic('refresh', 16)}</button>
          <button class="icon-btn" data-a="close" title="Close">${ic('x', 16)}</button></div>
        <div class="term-wrap"><div class="term"></div>
          <div class="term-search hidden"><input type="search" placeholder="Find in output" autocomplete="off" data-sq>
            <span class="cnt" data-scnt></span>
            <button type="button" class="icon-btn" data-s="prev" title="Previous (Shift+Enter)">${ic('up', 16)}</button>
            <button type="button" class="icon-btn" data-s="next" title="Next (Enter)">${ic('chevDown', 16)}</button>
            <button type="button" class="icon-btn" data-s="case" title="Match case">Aa</button>
            <button type="button" class="icon-btn" data-s="close" title="Close (Esc)">${ic('x', 16)}</button></div>
          <div class="term-overlay hidden"></div></div>
        <div class="xkeys">
          <button type="button" data-k="esc">Esc</button><button type="button" data-k="tab">Tab</button><button type="button" data-k="ctrl">Ctrl</button>
          <button type="button" data-k="left">${ic('left', 16)}</button><button type="button" data-k="down">${ic('chevDown', 16)}</button>
          <button type="button" data-k="up">${ic('up', 16)}</button><button type="button" data-k="right">${ic('right', 16)}</button>
          <button type="button" data-k="|">|</button><button type="button" data-k="~">~</button><button type="button" data-k="/">/</button><button type="button" data-k="-">-</button>
        </div></div>
      <aside class="term-side hidden"><div class="head">${ic('code', 16)}<span>Snippets</span><button class="icon-btn" data-a="snippets">${ic('x', 16)}</button></div>
        <div style="padding:8px 8px 0"><input type="search" placeholder="Search snippets" data-snip-q></div><div class="list"></div></aside>`;
    $('#view-terms').append(pane);
    this.pane = pane;
    this.overlayEl = pane.querySelector('.term-overlay');
    this.updateTitle();

    pane.querySelector('.term-bar').onclick = (e) => {
      const a = e.target.closest('[data-a]'); if (!a) return;
      ({ search: () => this.toggleSearch(), split: (ev) => this.split(ev), snippets: () => this.toggleSnippets(), stats: () => this.showStats(), sftp: () => this.hostId ? openSFTPForHost(this.hostId) : toast('SFTP needs a saved host', 'error'),
        reconnect: () => this.reconnect(), close: () => this.close() })[a.dataset.a](e);
    };
    pane.addEventListener('focusin', () => this.focusPane());
    pane.addEventListener('pointerdown', () => this.focusPane());
    const side = pane.querySelector('.term-side');
    side.querySelector('.head').onclick = (e) => { if (e.target.closest('[data-a]')) this.toggleSnippets(); };
    side.querySelector('[data-snip-q]').oninput = () => this.renderSnippets();
    side.querySelector('.list').onclick = (e) => {
      const it = e.target.closest('[data-snip]'); if (!it) return;
      const sn = byId(S.snippets, it.dataset.snip);
      if (sn) { this.paste(sn.script, !e.shiftKey); this.term.focus(); }
    };

    switchTab(this.id);
    const host = this.host;
    this.term = new Terminal(termOptions(host && host.termTheme));
    this.fitAddon = new FitAddon.FitAddon();
    this.term.loadAddon(this.fitAddon);
    this.term.loadAddon(new WebLinksAddon.WebLinksAddon((ev, uri) => window.open(uri, '_blank', 'noopener')));
    this.searchAddon = new SearchAddon.SearchAddon();
    this.term.loadAddon(this.searchAddon);
    this.searchOpts = { caseSensitive: false, decorations: SEARCH_DECO };
    this.term.open(pane.querySelector('.term'));
    this.initSearch();
    this.initTouchSelect();
    this.fit();
    new ResizeObserver(() => this.fit()).observe(pane.querySelector('.term-wrap'));

    this.ac = new Autocomplete(this);
    this.ctrlArmed = false;
    const xk = pane.querySelector('.xkeys');
    xk.addEventListener('pointerdown', (e) => e.preventDefault()); // keep focus (and the soft keyboard) in the terminal
    xk.addEventListener('mousedown', (e) => e.preventDefault());
    // Arrow keys repeat while held, like a hardware keyboard: one key on press,
    // then after REPEAT_DELAY one every REPEAT_RATE until the finger lifts.
    const REPEAT = new Set(['left', 'right', 'up', 'down']);
    const REPEAT_DELAY = 400, REPEAT_RATE = 60;
    let hold = null;
    const stopHold = () => {
      if (!hold) return;
      clearTimeout(hold.t); clearInterval(hold.i);
      hold.btn.classList.remove('held');
      hold = null;
    };
    xk.addEventListener('pointerdown', (e) => {
      const b = e.target.closest('[data-k]');
      if (!b || !REPEAT.has(b.dataset.k) || e.button > 0) return;
      stopHold();
      const k = b.dataset.k;
      this.extraKey(k);
      b.classList.add('held');
      try { b.setPointerCapture(e.pointerId); } catch { /* not supported */ }
      hold = { btn: b, t: setTimeout(() => { if (hold) hold.i = setInterval(() => this.extraKey(k), REPEAT_RATE); }, REPEAT_DELAY) };
    });
    for (const ev of ['pointerup', 'pointercancel', 'lostpointercapture']) xk.addEventListener(ev, stopHold);
    window.addEventListener('blur', stopHold);
    xk.addEventListener('contextmenu', (e) => e.preventDefault()); // long press must not open a menu
    xk.addEventListener('click', (e) => {
      const b = e.target.closest('[data-k]');
      if (!b) return;
      if (REPEAT.has(b.dataset.k) && e.detail !== 0) return; // already sent on pointerdown
      this.extraKey(b.dataset.k);
    });
    this.term.onData((d) => { this.hideSelBar(); d = this.applyCtrl(d); this.ac.onInput(d); this.send(enc.encode(d)); });
    this.term.onBinary((d) => this.send(Uint8Array.from(d, (c) => c.charCodeAt(0) & 255)));
    this.term.onResize(({ cols, rows }) => { this.ac.hide(); this.ctrl({ type: 'resize', cols, rows }); });
    this.term.onSelectionChange(() => {
      if (S.settings.copyOnSelect && !this.tsActive() && this.term.hasSelection()) navigator.clipboard.writeText(this.term.getSelection()).catch(() => {});
    });
    this.term.attachCustomKeyEventHandler((e) => {
      if (e.type !== 'keydown') return true;
      if ((e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey && e.code === 'KeyF') { e.preventDefault(); this.toggleSearch(true); return false; }
      if (this.ac && this.ac.handleKey(e) === false) return false;
      if (e.ctrlKey && e.shiftKey && e.code === 'KeyC') { if (this.term.hasSelection()) navigator.clipboard.writeText(this.term.getSelection()); return false; }
      if (e.ctrlKey && e.shiftKey && e.code === 'KeyV') { navigator.clipboard.readText().then((t) => this.term.paste(t)).catch(() => {}); return false; }
      return true;
    });
    pane.querySelector('.term').addEventListener('contextmenu', (e) => {
      if (!S.settings.rightClickPaste) return;
      e.preventDefault();
      if (this.term.hasSelection()) { navigator.clipboard.writeText(this.term.getSelection()); this.term.clearSelection(); return; }
      navigator.clipboard.readText().then((t) => this.term.paste(t)).catch(() => toast('Clipboard access denied', 'error'));
    });
  }

  /* ---------- touch text selection ---------- */
  /* Long-press selects the word under the finger, dragging extends it, and a floating bubble offers
     Copy, Select line and Clear. A plain tap or scroll behaves as before. */
  initTouchSelect() {
    const el = this.pane.querySelector('.term');
    const wrap = this.pane.querySelector('.term-wrap');
    const term = this.term;
    const screen = () => el.querySelector('.xterm-screen');
    let timer = null, auto = null, selecting = false, moved = false;
    let x0 = 0, y0 = 0, lx = 0, ly = 0, aS = 0, aE = 0, lastTouch = 0;
    let bar = null;

    const hideBar = () => { if (bar) bar.classList.add('hidden'); };
    const cellAt = (x, y) => {
      const r = screen().getBoundingClientRect();
      const b = term.buffer.active;
      return tsPointToCell(x, y, r, term.cols, term.rows, b.viewportY, b.length);
    };
    const stopAuto = () => { if (auto) { clearInterval(auto); auto = null; } };
    const extend = () => {
      const c = cellAt(lx, ly);
      const s = tsExtend(aS, aE, tsIndex(c.row, c.col, term.cols), term.cols);
      term.select(s.col, s.row, s.length);
      this.tsRange = [s.row, Math.floor(s.end / term.cols)];
    };
    const showBar = () => {
      if (!term.hasSelection()) return;
      if (!bar) {
        bar = document.createElement('div');
        bar.className = 'term-selbar hidden';
        bar.innerHTML = '<button type="button" data-b="copy">Copy</button><button type="button" data-b="line">Select line</button><button type="button" data-b="clear">Clear</button>';
        bar.addEventListener('mousedown', (e) => e.preventDefault());
        bar.addEventListener('pointerdown', (e) => e.preventDefault());
        bar.addEventListener('click', (e) => {
          const b = e.target.closest('[data-b]'); if (!b) return;
          if (b.dataset.b === 'copy') {
            const text = term.getSelection();
            copyText(text).then(() => toast('Copied')).catch(() => toast('Copy failed', 'error'));
            term.clearSelection();
          } else if (b.dataset.b === 'line') {
            const [r0, r1] = this.tsRange || [term.getSelectionPosition().start.y, term.getSelectionPosition().end.y];
            term.selectLines(r0, r1);
            showBar();
          } else term.clearSelection();
        });
        wrap.append(bar);
      }
      const pos = term.getSelectionPosition();
      if (!pos) return;
      const sr = screen().getBoundingClientRect(), wr = wrap.getBoundingClientRect();
      const ch = sr.height / term.rows, cw = sr.width / term.cols;
      const vy = term.buffer.active.viewportY;
      const top = sr.top - wr.top + (pos.start.y - vy) * ch;
      const bottom = sr.top - wr.top + (pos.end.y - vy + 1) * ch;
      bar.classList.remove('hidden');
      const p = tsBubblePos(sr.left - wr.left + pos.start.x * cw, top, bottom, bar.offsetWidth, bar.offsetHeight, wr.width, wr.height);
      bar.style.left = p.x + 'px';
      bar.style.top = p.y + 'px';
    };
    const cancel = () => { clearTimeout(timer); timer = null; stopAuto(); selecting = false; };
    this.hideSelBar = hideBar;
    this.tsDispose = () => { cancel(); if (bar) bar.remove(); bar = null; };
    this.tsActive = () => selecting;
    term.onSelectionChange(() => { if (!term.hasSelection()) hideBar(); });

    el.addEventListener('touchstart', (e) => {
      lastTouch = Date.now();
      cancel();
      if (e.touches.length !== 1 || term.modes.mouseTrackingMode !== 'none') return;
      const t = e.touches[0];
      x0 = lx = t.clientX; y0 = ly = t.clientY; moved = false;
      timer = setTimeout(() => {
        timer = null;
        if (moved) return;
        const c = cellAt(lx, ly);
        const line = term.buffer.active.getLine(c.row);
        const [ws, we] = tsWordRange(line ? line.translateToString(false) : '', c.col);
        aS = tsIndex(c.row, ws, term.cols); aE = tsIndex(c.row, we, term.cols);
        selecting = true;
        hideBar();
        extend();
        if (navigator.vibrate) { try { navigator.vibrate(15); } catch { /* ignore */ } }
      }, TS_LONG_PRESS_MS);
    }, { passive: true });

    el.addEventListener('touchmove', (e) => {
      lastTouch = Date.now();
      if (e.touches.length !== 1) { cancel(); return; }
      const t = e.touches[0];
      lx = t.clientX; ly = t.clientY;
      if (!selecting) {
        if (Math.hypot(lx - x0, ly - y0) > TS_MOVE_SLOP) { moved = true; clearTimeout(timer); timer = null; }
        return;
      }
      e.preventDefault(); // the page and scrollback must not scroll while selecting
      extend();
      const r = screen().getBoundingClientRect();
      const dir = ly < r.top + TS_EDGE_PX ? -1 : ly > r.bottom - TS_EDGE_PX ? 1 : 0;
      if (!dir) stopAuto();
      else if (!auto) auto = setInterval(() => {
        const d = ly < r.top + TS_EDGE_PX ? -1 : ly > r.bottom - TS_EDGE_PX ? 1 : 0;
        if (!d) { stopAuto(); return; }
        term.scrollLines(d);
        extend();
      }, 60);
    }, { passive: false });

    const end = (e) => {
      lastTouch = Date.now();
      const was = selecting, tap = !moved && !was && timer !== null;
      cancel();
      if (was) {
        if (e.cancelable) e.preventDefault(); // no synthesized click, so the keyboard stays as it is
        showBar();
      } else if (tap && term.hasSelection()) { term.clearSelection(); hideBar(); }
    };
    el.addEventListener('touchend', end, { passive: false });
    el.addEventListener('touchcancel', (e) => { const was = selecting; cancel(); if (was) showBar(); }, { passive: true });

    // a long press must not open the native menu or select text in the WebView
    el.addEventListener('contextmenu', (e) => {
      if (Date.now() - lastTouch < 1500 || selecting) { e.preventDefault(); e.stopImmediatePropagation(); }
    }, true);
  }

  /* ---------- search ---------- */
  initSearch() {
    const bar = this.pane.querySelector('.term-search');
    const q = bar.querySelector('[data-sq]');
    const cnt = bar.querySelector('[data-scnt]');
    this.searchAddon.onDidChangeResults(({ resultIndex, resultCount }) => {
      cnt.textContent = !q.value ? '' : resultCount > 0 ? `${resultIndex + 1}/${resultCount}` : resultIndex === -1 && resultCount === 0 ? '0' : `${resultCount}+`;
    });
    const find = (back, inc) => {
      if (!q.value) { this.searchAddon.clearDecorations(); cnt.textContent = ''; return; }
      const o = { ...this.searchOpts, incremental: !!inc };
      if (back) this.searchAddon.findPrevious(q.value, o); else this.searchAddon.findNext(q.value, o);
    };
    q.oninput = () => find(false, true);
    q.onkeydown = (e) => {
      if (e.key === 'Enter') { e.preventDefault(); find(e.shiftKey, false); }
      if (e.key === 'Escape') { e.preventDefault(); this.toggleSearch(false); }
    };
    bar.onclick = (e) => {
      const b = e.target.closest('[data-s]'); if (!b) return;
      if (b.dataset.s === 'next') find(false, false);
      if (b.dataset.s === 'prev') find(true, false);
      if (b.dataset.s === 'case') {
        this.searchOpts.caseSensitive = !this.searchOpts.caseSensitive;
        b.classList.toggle('on', this.searchOpts.caseSensitive);
        find(false, true);
      }
      if (b.dataset.s === 'close') this.toggleSearch(false);
    };
  }

  toggleSearch(on) {
    const bar = this.pane.querySelector('.term-search');
    const open = on === undefined ? bar.classList.contains('hidden') : on;
    bar.classList.toggle('hidden', !open);
    const q = bar.querySelector('[data-sq]');
    if (open) {
      const sel = this.term.hasSelection() ? this.term.getSelection() : '';
      if (sel && !sel.includes('\n') && sel.length < 200) { q.value = sel; q.dispatchEvent(new Event('input')); }
      q.focus(); q.select();
    } else {
      this.searchAddon.clearDecorations();
      this.term.clearSelection();
      bar.querySelector('[data-scnt]').textContent = '';
      this.term.focus();
    }
  }

  /* ---------- split panes ---------- */
  focusPane() {
    if (!this.partner) return;
    for (const s of [this, this.partner]) if (s) s.pane.classList.toggle('focused', s === this);
  }

  split(ev) {
    if (this.partner) return unlinkPair(this);
    const others = SESSIONS.filter((s) => s !== this && !s.partner);
    const open = () => {
      const n = openSession({ hostId: this.hostId, quick: this.quick, label: this.label });
      if (n) { linkPair(this, n); switchTab(n.id); }
    };
    if (!others.length) return open();
    const r = ev && ev.target.closest('button').getBoundingClientRect();
    ctxMenu(r ? r.left : 40, r ? r.bottom : 40, [
      { label: 'New session, same host', icon: 'plus', action: open },
      '-',
      ...others.map((o) => ({ label: 'Show ' + o.label, icon: 'terminal', action: () => { linkPair(this, o); switchTab(o.id); } })),
    ]);
  }

  setCtrl(on) {
    this.ctrlArmed = on;
    const b = this.pane.querySelector('[data-k="ctrl"]');
    if (b) b.classList.toggle('on', on);
  }

  /* Ctrl armed from the on-screen bar: turn the next typed character into its control code. */
  applyCtrl(d) {
    if (!this.ctrlArmed) return d;
    this.setCtrl(false);
    if (d.length !== 1) return d;
    const c = d.toUpperCase().charCodeAt(0);
    if (c >= 64 && c <= 95) return String.fromCharCode(c - 64);
    if (d === '?') return '\x7f';
    return d;
  }

  extraKey(k) {
    if (k === 'ctrl') { this.setCtrl(!this.ctrlArmed); this.term.focus(); return; }
    const app = !!(this.term.modes && this.term.modes.applicationCursorKeysMode);
    const arrow = (c) => (app ? '\x1bO' : '\x1b[') + c;
    const map = { esc: '\x1b', tab: '\t', up: arrow('A'), down: arrow('B'), right: arrow('C'), left: arrow('D') };
    const seq = map[k] || k;
    if (this.state !== 'connected') return;
    // Typed characters go through onData so a pending Ctrl applies; special keys bypass it.
    if (map[k]) { this.setCtrl(false); this.ac.hide(); this.send(enc.encode(seq)); } else this.term.input(seq, true);
    this.term.focus();
  }

  updateTitle() {
    const h = this.host;
    const sub = h ? `${effectiveUser(h) ? effectiveUser(h) + '@' : ''}${h.address}${h.port && h.port !== 22 ? ':' + h.port : ''}` : this.quick;
    this.pane.querySelector('.term-bar .title').textContent = sub ? `${this.label}  ·  ${sub}` : this.label;
  }

  fit() {
    if (this.pane.classList.contains('hidden') || !this.fitAddon) return;
    try { this.fitAddon.fit(); } catch { /* not visible yet */ }
  }

  applySettings() {
    const o = termOptions(this.host && this.host.termTheme);
    for (const k of ['theme', 'fontSize', 'fontFamily', 'cursorStyle', 'cursorBlink', 'scrollback']) this.term.options[k] = o[k];
    this.fit();
  }

  setState(st) {
    this.state = st;
    this.tab.querySelector('.dot').className = 'dot ' + st;
  }

  connect() {
    this.fit();
    const q = new URLSearchParams({ cols: this.term.cols, rows: this.term.rows });
    if (this.wsPath === '/ws/terminal') { if (this.hostId) q.set('host', this.hostId); else q.set('quick', this.quick); }
    const proto = location.protocol === 'https:' ? 'wss' : 'ws';
    const ws = new WebSocket(`${proto}://${location.host}${this.wsPath}?${q}`);
    ws.binaryType = 'arraybuffer';
    this.ws = ws;
    this.setState('connecting');
    this.showConnecting(`Connecting to ${this.label}…`);
    ws.onmessage = (ev) => {
      if (ws !== this.ws) return;
      if (typeof ev.data === 'string') this.onCtrl(JSON.parse(ev.data));
      else this.term.write(new Uint8Array(ev.data));
    };
    ws.onclose = () => {
      if (ws !== this.ws) return;
      if (this.state === 'connected' || this.state === 'connecting') this.onClosed('Connection closed');
    };
  }

  reconnect() {
    if (this.ws) { const old = this.ws; this.ws = null; old.close(); }
    this.ac.hide(); this.ac.buf = '';
    this.term.reset();
    this.connect();
  }

  send(bytes) {
    if (this.state === 'connected' && this.ws && this.ws.readyState === 1) this.ws.send(bytes);
  }
  ctrl(m) { if (this.ws && this.ws.readyState === 1) this.ws.send(JSON.stringify(m)); }
  paste(text, run) {
    if (this.state !== 'connected') return toast('Terminal is not connected', 'error');
    let t = text.replace(/\r?\n/g, '\r');
    if (run && !t.endsWith('\r')) t += '\r';
    if (!run) t = t.replace(/\r$/, '');
    this.send(enc.encode(t));
  }

  onCtrl(m) {
    switch (m.type) {
      case 'status':
        if (m.state === 'connecting') this.showConnecting(m.message);
        if (m.state === 'connected') {
          this.setState('connected'); this.hideOverlay(); this.startedAt = Date.now();
          this.fit(); this.ctrl({ type: 'resize', cols: this.term.cols, rows: this.term.rows });
          if (S.tab === this.id) this.term.focus();
          refresh('history', 'knownhosts').catch(() => {});
        }
        if (m.state === 'closed') this.onClosed(m.message);
        break;
      case 'error':
        this.setState('error');
        this.showError(m.message);
        refresh('history').catch(() => {});
        break;
      case 'hostkey': this.showHostKey(m.hostkey); break;
      case 'password': this.showPassword(m.prompt); break;
    }
  }

  onClosed(msg) {
    if (this.state === 'error') return;
    this.setState('closed');
    this.term.write(`\r\n\x1b[90m[${msg || 'Disconnected'}]\x1b[0m\r\n`);
    this.overlay(`<div class="term-dialog">${ic('terminal', 28)}<h3>Disconnected</h3><p>${esc(msg || 'The session ended.')}</p>
      <div class="btns"><button class="btn" data-o="close">Close tab</button><button class="btn primary" data-o="reconnect">${ic('refresh', 16)}Reconnect</button></div></div>`,
    { close: () => this.close(), reconnect: () => this.reconnect() });
    refresh('history').catch(() => {});
  }

  overlay(html, handlers = {}) {
    const o = this.overlayEl;
    o.innerHTML = html;
    o.classList.remove('hidden');
    o.onclick = (e) => { const b = e.target.closest('[data-o]'); if (b && handlers[b.dataset.o]) handlers[b.dataset.o](); };
    const i = o.querySelector('input');
    if (i) {
      setTimeout(() => i.focus(), 20);
      i.onkeydown = (e) => { if (e.key === 'Enter' && handlers.submit) handlers.submit(); if (e.key === 'Escape' && handlers.cancel) handlers.cancel(); };
    }
  }
  hideOverlay() { this.overlayEl.classList.add('hidden'); this.overlayEl.innerHTML = ''; }

  showConnecting(msg) {
    this.overlay(`<div class="term-dialog"><div class="spinner"></div><h3>${esc(msg || 'Connecting…')}</h3><p>${esc(this.host ? this.host.address : this.quick)}</p>
      <div class="btns"><button class="btn" data-o="cancel">Cancel</button></div></div>`, { cancel: () => this.close() });
  }
  showError(msg) {
    this.overlay(`<div class="term-dialog"><div style="color:var(--danger)">${ic('x', 30)}</div><h3>Connection failed</h3><p>${esc(msg)}</p>
      <div class="btns"><button class="btn" data-o="close">Close</button>${this.host ? `<button class="btn" data-o="edit">${ic('edit', 16)}Edit host</button>` : ''}<button class="btn primary" data-o="retry">${ic('refresh', 16)}Retry</button></div></div>`,
    { close: () => this.close(), retry: () => this.reconnect(), edit: () => { switchTab('vault'); setSection('hosts'); editHost(this.host); } });
  }
  showHostKey(hk) {
    const answer = (accept) => { this.ctrl({ type: 'hostkey', accept }); this.showConnecting(accept ? 'Authenticating…' : 'Host key rejected'); };
    this.overlay(`<div class="term-dialog" style="text-align:left">
      <h3 style="color:${hk.changed ? 'var(--danger)' : 'inherit'}">${hk.changed ? '⚠ Host key has changed' : 'Verify host identity'}</h3>
      <p>${hk.changed ? `The key for <b>${esc(hk.host)}</b> does not match the saved one. Someone may be intercepting this connection.` : `First connection to <b>${esc(hk.host)}</b>. Check that the fingerprint matches the server.`}</p>
      ${hk.changed ? `<div class="muted" style="font-size:12px">Saved</div><div class="fp">${esc(hk.oldFingerprint)}</div>` : ''}
      <div class="muted" style="font-size:12px">${esc(hk.keyType)}</div><div class="fp">${esc(hk.fingerprint)}</div>
      <div class="btns" style="justify-content:flex-end"><button class="btn" data-o="no">Cancel</button>
      <button class="btn ${hk.changed ? 'danger solid' : 'primary'}" data-o="yes">${hk.changed ? 'Replace key & connect' : 'Trust & connect'}</button></div></div>`,
    { yes: () => answer(true), no: () => answer(false) });
  }
  showPassword(prompt) {
    const submit = () => { const v = this.overlayEl.querySelector('input').value; this.ctrl({ type: 'password', value: v }); this.showConnecting('Authenticating…'); };
    const cancel = () => { this.ctrl({ type: 'password', cancel: true }); };
    this.overlay(`<div class="term-dialog">${ic('lock', 28)}<h3>Authentication</h3><p>${esc(prompt)}</p>
      <input type="password" autocomplete="off" placeholder="Password">
      <div class="btns"><button class="btn" data-o="cancel">Cancel</button><button class="btn primary" data-o="submit">Continue</button></div></div>`,
    { submit, cancel });
  }

  async showStats() {
    if (!this.hostId) return toast('Stats need a saved host', 'error');
    let st;
    try { st = await withSSH((x) => api('POST', '/api/hoststats', { hostId: this.hostId, ...x })); } catch (err) { return toastErr(err); }
    const bar = (used, total) => total > 0 ? `<div class="stat-bar"><i style="width:${Math.min(100, Math.round(used * 100 / total))}%"></i></div>` : '';
    const row = (k, v, extra = '') => `<div class="stat-row"><span>${k}</span><b>${v}</b>${extra}</div>`;
    const d = Math.floor(st.uptime / 86400), hr = Math.floor(st.uptime % 86400 / 3600), mn = Math.floor(st.uptime % 3600 / 60);
    const up = st.uptime > 0 ? `${d ? d + 'd ' : ''}${hr}h ${mn}m` : 'n/a';
    const load = st.load1 || st.load5 || st.load15 ? `${st.load1.toFixed(2)} ${st.load5.toFixed(2)} ${st.load15.toFixed(2)}${st.cpus ? ` (${st.cpus} CPU)` : ''}` : 'n/a';
    const mem = st.memTotal ? `${fmtSize(st.memUsed)} / ${fmtSize(st.memTotal)}` : 'n/a';
    const disk = st.diskTotal ? `${fmtSize(st.diskUsed)} / ${fmtSize(st.diskTotal)} (${st.diskPct}%)` : 'n/a';
    modal({ title: `Stats: ${this.label}`, width: 420, buttons: [{ label: 'Close', value: true, primary: true }],
      body: `<div class="stats">${row('Uptime', up)}${row('Load', load)}${row('Memory', mem, bar(st.memUsed, st.memTotal))}${row('Disk /', disk, bar(st.diskUsed, st.diskTotal))}</div>` });
  }
  toggleSnippets() {
    const side = this.pane.querySelector('.term-side');
    side.classList.toggle('hidden');
    if (!side.classList.contains('hidden')) { this.renderSnippets(); side.querySelector('input').focus(); }
    setTimeout(() => this.fit(), 10);
  }
  renderSnippets() {
    const side = this.pane.querySelector('.term-side');
    const q = side.querySelector('[data-snip-q]').value.toLowerCase();
    const list = S.snippets.filter((s) => matches(q, s.label, s.script));
    side.querySelector('.list').innerHTML = list.length
      ? list.map((s) => `<div class="snip-item" data-snip="${s.id}" title="Click to run · Shift+click to paste only"><div class="t">${esc(s.label)}</div><pre>${esc(s.script)}</pre></div>`).join('')
      : `<div class="muted" style="padding:12px">No snippets. Create them in Vault → Snippets.</div>`;
  }

  close() {
    if (this.ws) { const w = this.ws; this.ws = null; w.close(); }
    const partner = this.partner;
    if (partner) unlinkPair(this, true);
    this.ac.dispose();
    if (this.tsDispose) this.tsDispose();
    this.term.dispose();
    this.tab.remove(); this.pane.remove();
    const i = SESSIONS.indexOf(this);
    SESSIONS.splice(i, 1);
    saveWorkspace();
    if (S.tab === this.id) {
      const next = partner || SESSIONS[Math.min(i, SESSIONS.length - 1)];
      switchTab(next ? next.id : 'vault');
    } else if (partner) {
      switchTab(S.tab); // the surviving pane must drop its split layout
    }
  }
}

function openSession(opts) {
  if (opts.hostId && !byId(S.hosts, opts.hostId)) return toast('Host not found', 'error');
  return new Session(opts);
}

function switchTab(id) {
  S.tab = id;
  $$('.tabbar .tab').forEach((t) => t.classList.toggle('active', t.dataset.tab === id));
  $('#view-vault').classList.toggle('hidden', id !== 'vault');
  $('#view-sftp').classList.toggle('hidden', id !== 'sftp');
  const isTerm = id !== 'vault' && id !== 'sftp';
  $('#view-terms').classList.toggle('hidden', !isTerm);
  const cur = SESSIONS.find((x) => x.id === id);
  const pair = cur && cur.partner ? [cur, cur.partner].sort((a, b) => SESSIONS.indexOf(a) - SESSIONS.indexOf(b)) : null;
  const shown = pair ? pair.map((x) => x.id) : [id];
  $('#view-terms').classList.toggle('split', !!pair);
  $$('#view-terms .term-pane').forEach((p) => {
    p.classList.toggle('hidden', !shown.includes(p.dataset.sid));
    p.classList.toggle('pane-a', !!pair && p.dataset.sid === pair[0].id);
    p.classList.toggle('pane-b', !!pair && p.dataset.sid === pair[1].id);
    if (!pair) p.classList.remove('focused');
  });
  if (pair) cur.focusPane();
  if (id === 'sftp') initSFTPView();
  if (id === 'vault') renderList();
  const s = SESSIONS.find((x) => x.id === id);
  if (s) {
    requestAnimationFrame(() => { fitVisible(); if (s.state === 'connected') s.term.focus(); });
    s.tab.scrollIntoView({ block: 'nearest', inline: 'nearest' });
  }
  saveWorkspace();
}

/* ---------- workspace persistence ---------- */
// ready stays false until restoreWorkspace() has run, so boot never overwrites the saved state.
const WS = { ready: false, restoring: false, active: 0, timer: null };

function currentWorkspace() {
  const i = SESSIONS.findIndex((s) => s.id === S.tab);
  if (i >= 0) WS.active = i;
  return {
    tabs: SESSIONS.map((s) => ({ hostId: s.hostId, quick: s.quick, label: s.label })),
    active: Math.min(WS.active, Math.max(SESSIONS.length - 1, 0)),
    sftp: typeof sftpWorkspace === 'function' ? sftpWorkspace() : [],
  };
}

function saveWorkspace() {
  if (!WS.ready || WS.restoring) return;
  clearTimeout(WS.timer);
  WS.timer = setTimeout(() => api('PUT', '/api/workspace', currentWorkspace()).catch(() => {}), 500);
}

async function restoreWorkspace() {
  // Only a successful restore may write the workspace back. When the setting is off or the
  // load failed, the saved state stays untouched until the first real tab change.
  let restored = false;
  try {
    if (S.settings.restoreWorkspace === false) return;
    const ws = await api('GET', '/api/workspace');
    restored = true;
    if (typeof setSFTPSaved === 'function') setSFTPSaved(ws.sftp || []);
    WS.restoring = true;
    const opened = [];
    for (const t of ws.tabs || []) {
      if (t.hostId && !byId(S.hosts, t.hostId)) continue;
      if (!t.hostId && !t.quick) continue;
      opened.push(openSession({ hostId: t.hostId, quick: t.quick, label: t.label }));
    }
    const target = opened[ws.active] || opened[0];
    if (target) switchTab(target.id);
    WS.active = Math.max(opened.indexOf(target), 0);
  } catch { /* a failed restore must not block the app */ } finally {
    WS.restoring = false;
    WS.ready = true;
    if (restored) saveWorkspace();
  }
}

function newConnectionDialog() {
  let hl = 0;
  modal({
    title: 'New connection', width: 520,
    body: `<div class="search" style="max-width:none;margin-bottom:10px">${ic('search', 16)}<input type="search" placeholder="Search hosts or type user@hostname -p port" data-q></div>
      <div data-list style="max-height:360px;overflow:auto"></div>`,
    buttons: [{ label: 'Close', value: null }],
    onOpen(root, close) {
      const q = $('[data-q]', root);
      const list = $('[data-list]', root);
      let items = [];
      const draw = () => {
        const v = q.value.trim().toLowerCase();
        items = S.hosts.filter((h) => matches(v, h.label, h.address, effectiveUser(h)));
        const quick = looksLikeQuick(q.value);
        list.innerHTML = (quick ? `<div class="pick-item ${hl === -1 ? 'hl' : ''}" data-quick><div class="avatar">${ic('zap', 16)}</div><div><b>Connect to ${esc(q.value.trim())}</b><div class="muted" style="font-size:12px">Quick connect</div></div></div>` : '') +
          (items.map((h, i) => `<div class="pick-item ${i === hl ? 'hl' : ''}" data-id="${h.id}"><div class="avatar" style="background:${hostColor(h)}">${ic('server', 16)}</div>
            <div style="min-width:0"><b>${esc(h.label)}</b><div class="muted" style="font-size:12px">${esc(effectiveUser(h))}${effectiveUser(h) ? '@' : ''}${esc(h.address)}</div></div></div>`).join('') ||
          (quick ? '' : '<div class="muted" style="padding:14px">No hosts match.</div>'));
      };
      q.oninput = () => { hl = looksLikeQuick(q.value) ? -1 : 0; draw(); };
      q.onkeydown = (e) => {
        if (e.key === 'ArrowDown') { hl = Math.min(hl + 1, items.length - 1); draw(); e.preventDefault(); }
        if (e.key === 'ArrowUp') { hl = Math.max(hl - 1, looksLikeQuick(q.value) ? -1 : 0); draw(); e.preventDefault(); }
        if (e.key === 'Enter') {
          e.preventDefault(); e.stopPropagation();
          if (hl === -1 && looksLikeQuick(q.value)) { close(null); quickConnect(q.value); } else if (items[hl]) { close(null); openSession({ hostId: items[hl].id }); }
        }
      };
      list.onclick = (e) => {
        const it = e.target.closest('.pick-item'); if (!it) return;
        close(null);
        if (it.dataset.quick !== undefined) quickConnect(q.value); else openSession({ hostId: it.dataset.id });
      };
      draw();
    },
  });
}

addEventListener('resize', fitVisible);
// Soft keyboard: track the visual viewport so the app (and terminal) shrink instead of being covered.
if (window.visualViewport) {
  const syncViewport = () => {
    document.documentElement.style.setProperty('--vvh', visualViewport.height + 'px');
    if (visualViewport.offsetTop) scrollTo(0, 0);
    requestAnimationFrame(fitVisible);
  };
  visualViewport.addEventListener('resize', syncViewport);
  visualViewport.addEventListener('scroll', syncViewport);
  syncViewport();
}
addEventListener('beforeunload', (e) => { if (SESSIONS.some((s) => s.state === 'connected')) { e.preventDefault(); e.returnValue = ''; } });
