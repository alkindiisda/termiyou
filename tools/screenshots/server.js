'use strict';
/* Demo server for README screenshots. It serves the real web UI from web/
   and answers the API with fixed sample data (fake hosts on documentation
   address ranges, no real credentials). A terminal WebSocket replays a short
   scripted shell session. Nothing is stored. Not for production use.

     node tools/screenshots/server.js [port]       (default 8099)
*/
const http = require('http');
const fs = require('fs');
const path = require('path');
const crypto = require('crypto');

const WEB = path.join(__dirname, '..', '..', 'web');
const port = +process.argv[2] || 8099;
const now = Date.now();
const iso = (minAgo) => new Date(now - minAgo * 60000).toISOString();
const meta = (id, minAgo = 600) => ({ id, createdAt: iso(minAgo), updatedAt: iso(minAgo) });

const groups = [
  { ...meta('g-prod'), label: 'Production', parentId: '', username: 'deploy', port: 22, color: '#5b7cfa' },
  { ...meta('g-stage'), label: 'Staging', parentId: '', username: 'deploy', port: 22, color: '#f5b86b' },
  { ...meta('g-home'), label: 'Homelab', parentId: '', username: 'pi', port: 22, color: '#7ee2a8' },
];
const host = (id, label, address, groupId, extra = {}) => ({
  ...meta(id), label, address, port: 22, username: '', password: '', keyId: 'k-deploy', identityId: '',
  groupId, tags: [], jumpHostId: '', startupSnippetId: '', keepAlive: 0, color: '', termTheme: '', notes: '', ...extra,
});
const hosts = [
  host('h-web1', 'web-01', '203.0.113.10', 'g-prod', { tags: ['nginx', 'eu-west'] }),
  host('h-web2', 'web-02', '203.0.113.11', 'g-prod', { tags: ['nginx', 'eu-west'] }),
  host('h-db1', 'db-01', '10.0.1.20', 'g-prod', { tags: ['postgres'], jumpHostId: 'h-bastion' }),
  host('h-bastion', 'bastion', '203.0.113.1', '', { port: 2222, username: 'ops', tags: ['jump'] }),
  host('h-stage', 'stage-app', '198.51.100.40', 'g-stage', { tags: ['docker'] }),
  host('h-ci', 'ci-runner', '198.51.100.41', 'g-stage', { tags: ['ci'] }),
  host('h-nas', 'nas', '192.0.2.5', 'g-home', { tags: ['storage'] }),
  host('h-pihole', 'pi-hole', '192.0.2.6', 'g-home', { tags: ['dns'] }),
  host('h-dev', 'dev-vm', '192.0.2.50', '', { username: 'alex', keyId: '', tags: ['dev'] }),
];
const keys = [
  { ...meta('k-deploy'), label: 'deploy (ed25519)', type: 'ed25519', privateKey: '', passphrase: '', publicKey: 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIDemoKeyOnlyForScreenshots deploy@laptop', fingerprint: 'SHA256:Zm9vYmFyZGVtb2tleWZvcnNjcmVlbnNob3Rz' },
  { ...meta('k-ops'), label: 'ops (rsa 4096)', type: 'rsa', privateKey: '', passphrase: '', publicKey: 'ssh-rsa AAAAB3NzaC1yc2EAAAADAQABDemoOnly ops@laptop', fingerprint: 'SHA256:b3BzZGVtb2tleW5vdGFyZWFsa2V5YXRhbGw' },
];
const snippets = [
  { ...meta('s-1'), label: 'Disk usage', script: 'df -h' },
  { ...meta('s-2'), label: 'Tail nginx access log', script: 'tail -f /var/log/nginx/access.log' },
  { ...meta('s-3'), label: 'Restart app', script: 'sudo systemctl restart app && systemctl status app --no-pager' },
];
const forwards = [
  { ...meta('f-1'), label: 'Postgres via bastion', type: 'local', hostId: 'h-bastion', bindAddress: '127.0.0.1', bindPort: 5433, destHost: '10.0.1.20', destPort: 5432, autoStart: false },
  { ...meta('f-2'), label: 'SOCKS proxy', type: 'dynamic', hostId: 'h-web1', bindAddress: '127.0.0.1', bindPort: 1080, destHost: '', destPort: 0, autoStart: false },
];
const history = [
  { ...meta('l-1', 5), hostId: 'h-web1', label: 'web-01', address: '203.0.113.10', username: 'deploy', status: 'connected', startedAt: iso(5) },
  { ...meta('l-2', 90), hostId: 'h-db1', label: 'db-01', address: '10.0.1.20', username: 'deploy', status: 'closed', startedAt: iso(95), endedAt: iso(70), recorded: true, recordingBytes: 48213 },
];
const commands = [
  { command: 'sudo systemctl status nginx', hostId: 'h-web1', count: 14, lastUsed: iso(30) },
  { command: 'sudo systemctl reload nginx', hostId: 'h-web1', count: 9, lastUsed: iso(60) },
  { command: 'sudo journalctl -u nginx -n 50', hostId: 'h-web1', count: 4, lastUsed: iso(120) },
  { command: 'df -h', hostId: '', count: 20, lastUsed: iso(10) },
];
// SFTP listings used by the illustrations (fixed dates so the images do not change).
const file = (name, size, modTime, isDir = false) => ({ name, size, modTime, isDir });
const sftp = [
  { host: 'h-web1', path: '/var/www/app', entries: [
    file('releases', 0, '2026-11-28T14:02:00Z', true), file('shared', 0, '2026-10-02T09:40:00Z', true),
    file('static', 0, '2026-11-28T14:02:00Z', true), file('.env.production', 812, '2026-11-12T08:15:00Z'),
    file('app.service', 412, '2026-09-30T11:20:00Z'), file('deploy.sh', 2311, '2026-11-20T16:45:00Z'),
    file('nginx.conf', 3480, '2026-11-25T10:05:00Z'), file('release-2026-11-28.tar.gz', 18874368, '2026-11-28T14:01:00Z'),
  ], selected: 'release-2026-11-28.tar.gz' },
  { host: 'h-nas', path: '/srv/backups/web-01', entries: [
    file('2026-11', 0, '2026-11-30T02:00:00Z', true), file('2026-10', 0, '2026-10-31T02:00:00Z', true),
    file('db-01.sql.gz', 254803968, '2026-11-30T02:10:00Z'), file('release-2026-11-21.tar.gz', 18350080, '2026-11-21T13:30:00Z'),
    file('README.txt', 1204, '2026-06-14T18:22:00Z'),
  ] },
];const settings = {
  appTheme: 'dark', termTheme: 'termiyou', fontSize: 14, fontFamily: '', cursorStyle: 'block', cursorBlink: true,
  scrollback: 5000, copyOnSelect: true, rightClickPaste: true, keepAlive: 30, restoreWorkspace: true,
  recordSessions: true, recordingRetentionDays: 30, autocomplete: true,
};
const user = { id: 'u-demo', email: 'alex@example.com', role: 'admin', serverAccess: true, localSftp: false };
// Which tabs open on start: set by capture.js through /demo/workspace.
let workspace = { tabs: [], active: 0, sftp: [] };

const api = {
  'GET /api/auth': () => ({ required: false, authenticated: true, user, signupOpen: false }),
  'GET /api/info': () => ({ backend: 'file (data)', encrypted: true, loadedAt: iso(1), authRequired: false, user }),
  'GET /api/settings': () => settings,
  'GET /api/hosts': () => hosts, 'GET /api/groups': () => groups, 'GET /api/keys': () => keys,
  'GET /api/identities': () => [], 'GET /api/snippets': () => snippets, 'GET /api/forwards': () => forwards,
  'GET /api/knownhosts': () => [], 'GET /api/history': () => history, 'GET /api/shares': () => [],
  'GET /api/commands': () => commands, 'GET /api/forwards/status': () => ({}),
  'GET /api/vault/version': () => ({ version: 1 }), 'GET /api/workspace': () => workspace,
  'PUT /api/workspace': () => workspace, 'GET /api/account/passkeys': () => ({ passkeys: [] }),
  'GET /api/admin/users': () => ({ users: [{ ...user, createdAt: iso(5000) }] }),
  'GET /api/sftp/transfers': () => [],
  'POST /api/hoststatus': () => Object.fromEntries(hosts.map((h) => [h.id, h.id === 'h-ci' ? 'down' : 'up'])),
};

const TYPES = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.css': 'text/css; charset=utf-8', '.svg': 'image/svg+xml', '.json': 'application/json', '.webmanifest': 'application/manifest+json' };

const srv = http.createServer((req, res) => {
  const u = new URL(req.url, 'http://x');
  const key = `${req.method} ${u.pathname}`;
  if (u.pathname === '/demo/workspace' && req.method === 'POST') {
    let b = ''; req.on('data', (c) => { b += c; }); req.on('end', () => { workspace = JSON.parse(b); res.end('ok'); });
    return;
  }
  if (u.pathname.startsWith('/api/')) {
    const h = api[key];
    res.setHeader('Content-Type', 'application/json');
    if (!h) { res.end(req.method === 'GET' ? '[]' : '{}'); return; }
    res.end(JSON.stringify(h(u)));
    return;
  }
  let p = u.pathname === '/' ? '/index.html' : u.pathname;
  if (p === '/sw.js') { res.statusCode = 404; res.end(); return; } // no service worker in screenshots
  const file = path.join(WEB, path.normalize(p).replace(/^([/\\])+/, ''));
  if (!file.startsWith(WEB)) { res.statusCode = 403; res.end(); return; }
  fs.readFile(file, (err, data) => {
    if (err) { res.statusCode = 404; res.end('not found'); return; }
    res.setHeader('Content-Type', TYPES[path.extname(file)] || 'application/octet-stream');
    res.end(data);
  });
});

/* ---- minimal WebSocket server for /ws/terminal (RFC 6455, server side) ---- */
function frame(op, payload) {
  const len = payload.length;
  const head = len < 126 ? Buffer.from([0x80 | op, len])
    : len < 65536 ? Buffer.from([0x80 | op, 126, len >> 8, len & 255])
      : (() => { const b = Buffer.alloc(10); b[0] = 0x80 | op; b[1] = 127; b.writeBigUInt64BE(BigInt(len), 2); return b; })();
  return Buffer.concat([head, payload]);
}
const PROMPT = '\x1b[1;32mdeploy@web-01\x1b[0m:\x1b[1;34m~\x1b[0m$ ';
const SESSION = [
  [300, 'Welcome to Ubuntu 24.04.1 LTS (GNU/Linux 6.8.0-49-generic x86_64)\r\n\r\n'],
  [0, '  System load:  0.08              Processes:             131\r\n'],
  [0, '  Usage of /:   41.2% of 38.58GB   Users logged in:       1\r\n'],
  [0, '  Memory usage: 23%               IPv4 address for eth0: 203.0.113.10\r\n\r\n'],
  [0, 'Last login: Mon Nov 30 09:12:44 2026 from 198.51.100.7\r\n'],
  [100, PROMPT + 'uptime\r\n'],
  [0, ' 10:24:31 up 21 days,  3:02,  1 user,  load average: 0.08, 0.05, 0.01\r\n'],
  [100, PROMPT + 'systemctl is-active nginx app\r\n'],
  [0, '\x1b[32mactive\x1b[0m\r\n\x1b[32mactive\x1b[0m\r\n'],
  [100, PROMPT + 'df -h /\r\n'],
  [0, 'Filesystem      Size  Used Avail Use% Mounted on\r\n/dev/sda1        39G   16G   23G  41% /\r\n'],
  [100, PROMPT],
];
srv.on('upgrade', (req, sock) => {
  const k = req.headers['sec-websocket-key'];
  if (!k || !req.url.startsWith('/ws/')) { sock.destroy(); return; }
  const accept = crypto.createHash('sha1').update(k + '258EAFA5-E914-47DA-95CA-C5AB0DC85B11').digest('base64');
  sock.write(`HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: ${accept}\r\n\r\n`);
  const text = (o) => sock.write(frame(1, Buffer.from(JSON.stringify(o))));
  const bin = (s) => sock.write(frame(2, Buffer.from(s)));
  text({ type: 'status', state: 'connected' });
  let t = 0;
  for (const [delay, out] of SESSION) { t += delay; setTimeout(() => { if (!sock.destroyed) bin(out); }, t); }
  // Echo typed input so the autocomplete popup has something to match.
  let buf = Buffer.alloc(0);
  sock.on('data', (d) => {
    buf = Buffer.concat([buf, d]);
    while (buf.length >= 2) {
      const op = buf[0] & 15; let len = buf[1] & 127; let off = 2;
      if (len === 126) { len = buf.readUInt16BE(2); off = 4; } else if (len === 127) { len = Number(buf.readBigUInt64BE(2)); off = 10; }
      if (buf.length < off + 4 + len) return;
      const mask = buf.subarray(off, off + 4);
      const data = Buffer.from(buf.subarray(off + 4, off + 4 + len)).map((b, i) => b ^ mask[i % 4]);
      buf = buf.subarray(off + 4 + len);
      if (op === 8) { sock.end(); return; }
      if (op === 2) bin(Buffer.from(data).toString().replace(/\r/g, '\r\n'));
    }
  });
  sock.on('error', () => {});
});

module.exports = { hosts, groups, commands, sftp, SESSION, PROMPT };
if (require.main === module) srv.listen(port, '127.0.0.1', () => console.log(`demo UI on http://127.0.0.1:${port}`));
