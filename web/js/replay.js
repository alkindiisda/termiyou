'use strict';
/* Session recording replay: plays an asciicast v2 file in a modal with xterm.js. */

function parseCast(text) {
  const lines = text.split('\n').filter((l) => l.trim());
  if (!lines.length) throw new Error('Recording is empty');
  const header = JSON.parse(lines[0]);
  const events = [];
  for (const l of lines.slice(1)) {
    try {
      const e = JSON.parse(l);
      if (Array.isArray(e) && typeof e[0] === 'number') events.push(e);
    } catch { /* skip a damaged line */ }
  }
  return { header, events };
}

/* Each event as the bytes to write to xterm (output, or a window resize escape). */
function castChunk(e) {
  if (e[1] === 'o') return String(e[2]);
  if (e[1] === 'r') {
    const m = /^(\d+)x(\d+)$/.exec(String(e[2]));
    if (m) return `\x1b[8;${m[2]};${m[1]}t`;
  }
  return '';
}

async function openReplay(h) {
  let cast;
  try {
    const res = await fetch('/api/recordings/' + encodeURIComponent(h.id));
    const text = await res.text();
    if (!res.ok) {
      let msg = res.statusText;
      try { msg = JSON.parse(text).error || msg; } catch { /* keep status text */ }
      throw new Error(msg);
    }
    cast = parseCast(text);
  } catch (e) { toastErr(e); return; }

  const { header, events } = cast;
  const cols = header.width || 80;
  const rows = header.height || 24;
  const total = events.length ? events[events.length - 1][0] : 0;
  let term = null;
  let timer = null;
  let playing = false;
  let idx = 0;
  let cur = 0;
  let speed = 1;
  let last = 0;

  const body = `<div class="replay">
    <div class="replay-screen"><div class="replay-term"></div></div>
    <div class="replay-bar">
      <button class="icon-btn" data-r="toggle" title="Play / pause (space)">${ic('play', 18)}</button>
      <button class="icon-btn" data-r="restart" title="Restart">${ic('refresh', 16)}</button>
      <input type="range" class="replay-seek" min="0" max="${Math.max(1, Math.round(total * 1000))}" value="0">
      <span class="replay-time mono muted">0:00 / ${replayTime(total)}</span>
      <select class="replay-speed" title="Speed">${[1, 2, 4, 8].map((s) => `<option value="${s}">${s}x</option>`).join('')}</select>
    </div></div>`;

  const stop = () => {
    playing = false;
    if (timer) { clearInterval(timer); timer = null; }
  };

  modal({
    title: `Replay: ${h.label}`, width: Math.min(innerWidth - 40, 1000), body,
    buttons: [{ label: 'Close', value: true, primary: true }],
    onOpen(root, close) {
      const $r = (s) => root.querySelector(s);
      const toggle = $r('[data-r=toggle]');
      const seek = $r('.replay-seek');
      const clock = $r('.replay-time');
      const opts = termOptions(null);
      term = new Terminal({
        ...opts, cols, rows, cursorBlink: false, disableStdin: true, scrollback: opts.scrollback,
        windowOptions: { setWinSizeChars: true },
      });
      term.open($r('.replay-term'));

      const paint = () => {
        seek.value = String(Math.round(cur * 1000));
        clock.textContent = `${replayTime(cur)} / ${replayTime(total)}`;
        toggle.innerHTML = ic(playing ? 'stop' : 'play', 18);
      };
      const jump = (t) => {
        term.reset();
        term.resize(cols, rows);
        let s = '';
        idx = 0;
        while (idx < events.length && events[idx][0] <= t) s += castChunk(events[idx++]);
        if (s) term.write(s);
        cur = t;
        paint();
      };
      const tick = () => {
        const now = performance.now();
        cur = Math.min(total, cur + ((now - last) / 1000) * speed);
        last = now;
        let s = '';
        while (idx < events.length && events[idx][0] <= cur) s += castChunk(events[idx++]);
        if (s) term.write(s);
        if (cur >= total && idx >= events.length) stop();
        paint();
      };
      const play = () => {
        if (cur >= total) jump(0);
        playing = true;
        last = performance.now();
        timer = setInterval(tick, 30);
        paint();
      };
      const pause = () => { stop(); paint(); };

      toggle.onclick = () => (playing ? pause() : play());
      $r('[data-r=restart]').onclick = () => { stop(); jump(0); play(); };
      seek.oninput = () => { const was = playing; stop(); jump(+seek.value / 1000); if (was) play(); };
      $r('.replay-speed').onchange = (e) => { speed = +e.target.value; };
      root.addEventListener('keydown', (e) => {
        if (e.key === ' ' && e.target.tagName !== 'SELECT') { e.preventDefault(); toggle.click(); }
      });
      new MutationObserver((_, obs) => {
        if (!root.isConnected) { stop(); term.dispose(); obs.disconnect(); }
      }).observe($('#modalRoot'), { childList: true });
      play();
    },
  });
}

function replayTime(sec) {
  const s = Math.floor(sec);
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`;
}
