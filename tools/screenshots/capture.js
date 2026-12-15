'use strict';
/* Takes the README screenshots of the real web UI with sample data.

     node tools/screenshots/capture.js [--chrome PATH] [--out docs/assets]

   It starts server.js, opens headless Chrome or Edge through the DevTools
   protocol (no npm packages needed, Node 22 or newer), and writes PNG files.
   Set CHROME to the browser path if it is not found automatically. */
const { spawn } = require('child_process');
const fs = require('fs');
const os = require('os');
const path = require('path');

const arg = (n, d) => { const i = process.argv.indexOf(n); return i > 0 ? process.argv[i + 1] : d; };
const OUT = path.resolve(arg('--out', path.join(__dirname, '..', '..', 'docs', 'assets')));
const PORT = 8099;
const BASE = `http://127.0.0.1:${PORT}`;

function findChrome() {
  const c = [arg('--chrome'), process.env.CHROME,
    'C:/Program Files/Google/Chrome/Application/chrome.exe', 'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'];
  const hit = c.find((p) => p && fs.existsSync(p));
  if (!hit) throw new Error('Chrome or Edge not found: pass --chrome PATH or set CHROME');
  return hit;
}
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function main() {
  fs.mkdirSync(OUT, { recursive: true });
  const server = spawn(process.execPath, [path.join(__dirname, 'server.js'), String(PORT)], { stdio: 'inherit' });
  const profile = fs.mkdtempSync(path.join(os.tmpdir(), 'termiyou-shot-'));
  const chrome = spawn(findChrome(), ['--headless=new', '--remote-debugging-port=0', `--user-data-dir=${profile}`,
    '--no-first-run', '--no-default-browser-check', '--hide-scrollbars', '--force-color-profile=srgb', 'about:blank'], { stdio: 'ignore' });
  try {
    let portFile = path.join(profile, 'DevToolsActivePort');
    for (let i = 0; i < 100 && !fs.existsSync(portFile); i++) await sleep(100);
    const devPort = fs.readFileSync(portFile, 'utf8').split('\n')[0].trim();
    const targets = await (await fetch(`http://127.0.0.1:${devPort}/json/list`)).json();
    const page = targets.find((t) => t.type === 'page');
    const ws = new WebSocket(page.webSocketDebuggerUrl);
    await new Promise((r, j) => { ws.onopen = r; ws.onerror = j; });
    let seq = 0; const waiting = {};
    ws.onmessage = (m) => { const d = JSON.parse(m.data); if (d.id && waiting[d.id]) { waiting[d.id](d); delete waiting[d.id]; } };
    const cdp = (method, params = {}) => new Promise((res, rej) => {
      const id = ++seq; waiting[id] = (d) => (d.error ? rej(new Error(`${method}: ${d.error.message}`)) : res(d.result));
      ws.send(JSON.stringify({ id, method, params }));
    });
    const evaluate = async (expr) => {
      const r = await cdp('Runtime.evaluate', { expression: expr, awaitPromise: true, returnByValue: true });
      if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception ? r.exceptionDetails.exception.description : r.exceptionDetails.text);
      return r.result.value;
    };
    const setWorkspace = (w) => fetch(`${BASE}/demo/workspace`, { method: 'POST', body: JSON.stringify(w) });
    const shoot = async (name, { width, height, scale = 2, mobile = false }) => {
      await cdp('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: scale, mobile });
      await sleep(600);
      const { data } = await cdp('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false });
      fs.writeFileSync(path.join(OUT, name), Buffer.from(data, 'base64'));
      console.log('wrote', path.join(OUT, name));
    };
    const load = async (w, h, mobile = false) => {
      await cdp('Emulation.setDeviceMetricsOverride', { width: w, height: h, deviceScaleFactor: 2, mobile });
      await cdp('Page.navigate', { url: BASE + '/' });
      for (let i = 0; i < 100; i++) {
        await sleep(100);
        if (await evaluate("!!document.querySelector('#app') && !document.querySelector('#app').classList.contains('hidden')").catch(() => false)) break;
      }
      await sleep(800);
    };
    await cdp('Page.enable');
    await cdp('Runtime.enable');
    for (let i = 0; i < 50; i++) { try { await fetch(BASE + '/'); break; } catch { await sleep(100); } }

    // 1. Hosts view.
    await setWorkspace({ tabs: [], active: 0, sftp: [] });
    await load(1440, 900);
    await shoot('screenshot-hosts.png', { width: 1440, height: 900 });

    // 2. Terminal tab with the autocomplete popup.
    await setWorkspace({ tabs: [{ hostId: 'h-web1', label: 'web-01' }], active: 0, sftp: [] });
    await load(1440, 900);
    await sleep(1500); // scripted session output
    await evaluate(`(async () => {
      const ta = document.querySelector('.xterm-helper-textarea');
      ta.focus();
      for (const ch of 'sudo sys') {
        ta.dispatchEvent(new KeyboardEvent('keydown', { key: ch, bubbles: true }));
        ta.dispatchEvent(new KeyboardEvent('keypress', { key: ch, charCode: ch.charCodeAt(0), keyCode: ch.charCodeAt(0), bubbles: true }));
        await new Promise((r) => setTimeout(r, 60));
      }
    })()`);
    await sleep(900);
    await shoot('screenshot-terminal.png', { width: 1440, height: 900 });

    // 3. Phone layout (the same UI as in the Android and iOS apps).
    await setWorkspace({ tabs: [], active: 0, sftp: [] });
    await load(390, 844, true);
    await shoot('screenshot-mobile.png', { width: 390, height: 844, scale: 3, mobile: true });

    ws.close();
  } finally {
    chrome.kill();
    server.kill();
    await sleep(300);
    fs.rmSync(profile, { recursive: true, force: true });
  }
}

main().catch((e) => { console.error(e); process.exitCode = 1; });
