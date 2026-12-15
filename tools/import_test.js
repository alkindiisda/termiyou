'use strict';
// Run with: node tools/import_test.js
const assert = require('assert');
const { parseSSHConfig, parseCSV, parseJSONHosts, parsePuTTYReg, detectImportFormat, parseHostImport, markDuplicates } = require('../web/js/import.js');

const cfg = `Host *
  ServerAliveInterval 30
Host web db
  User deploy
Host bastion
  HostName bastion.example.com
  User admin
  Port 2222
  IdentityFile ~/.ssh/id_ed25519
Host app
  HostName=10.0.0.5
  ProxyJump ops@bastion:2222
Host wild-* ?x !neg
  User no
`;
let h = parseSSHConfig(cfg);
assert.deepStrictEqual(h.map((x) => x.label), ['web', 'db', 'bastion', 'app']);
assert.strictEqual(h[0].username, 'deploy');
assert.strictEqual(h[2].address, 'bastion.example.com'); assert.strictEqual(h[2].port, 2222);
assert.strictEqual(h[3].address, '10.0.0.5'); assert.strictEqual(h[3].jumpAlias, 'bastion');
assert(!JSON.stringify(h).includes('id_ed25519'));

const reg = `Windows Registry Editor Version 5.00\r\n\r\n[HKEY_CURRENT_USER\\Software\\SimonTatham\\PuTTY\\Sessions\\My%20Server]\r\n"HostName"="srv.example.com"\r\n"Protocol"="ssh"\r\n"PortNumber"=dword:00000016\r\n"UserName"="root"\r\n\r\n[HKEY_CURRENT_USER\\Software\\SimonTatham\\PuTTY\\Sessions\\serial]\r\n"HostName"="COM1"\r\n"Protocol"="serial"\r\n`;
h = parsePuTTYReg(reg);
assert.strictEqual(h.length, 1);
assert.deepStrictEqual([h[0].label, h[0].address, h[0].port, h[0].username], ['My Server', 'srv.example.com', 22, 'root']);

const csv = 'Groups,Label,Tags,Hostname/IP,Protocol,Port,Username,Password\n"Prod/EU","web, one",x;y,1.2.3.4,ssh,2200,bob,secret\n,tel,,5.6.7.8,telnet,23,bob,\n';
h = parseCSV(csv);
assert.strictEqual(h.length, 1);
assert.deepStrictEqual([h[0].label, h[0].address, h[0].port, h[0].username], ['web, one', '1.2.3.4', 2200, 'bob']);
assert.deepStrictEqual(h[0].tags, ['x', 'y', 'EU']);
assert(!JSON.stringify(h).includes('secret'));
h = parseCSV('name,host,port,user\na,a.example.com,,u\n');
assert.deepStrictEqual([h[0].label, h[0].port, h[0].username], ['a', 22, 'u']);

h = parseJSONHosts(JSON.stringify({ hosts: [{ label: 'j', address: 'j.example.com', port: 2022, username: 'u', password: 'p', tags: ['t'] }, { label: 'none' }] }));
assert.strictEqual(h.length, 1); assert.strictEqual(h[0].port, 2022); assert(!JSON.stringify(h).includes('"p"'));

assert.strictEqual(detectImportFormat(reg), 'putty');
assert.strictEqual(detectImportFormat('[{"a":1}]'), 'json');
assert.strictEqual(detectImportFormat(csv), 'csv');
assert.strictEqual(detectImportFormat(cfg), 'sshconfig');
assert.strictEqual(parseHostImport(cfg).hosts.length, 4);

const d = markDuplicates(parseSSHConfig('Host a\n HostName x.com\n User u\nHost b\n HostName x.com\n User u\nHost c\n HostName y.com\n'), [{ address: 'y.com', port: 22, username: '' }]);
assert.deepStrictEqual(d.map((x) => x.dup), [false, true, true]);
console.log('import tests ok');

// saveImportedHosts: two-pass save with a mocked api
(async () => {
  const { saveImportedHosts } = require('../web/js/import.js');
  const mk = (failAt) => {
    const calls = []; let n = 0;
    return { calls, api: async (m, u, b) => { calls.push([m, u, b]); if (m === 'POST') { if (++n === failAt) throw new Error('boom'); return { id: 'id' + n, ...b }; } return b; } };
  };
  let t = mk();
  let r = await saveImportedHosts([{ label: 'bastion', address: 'b' }, { label: 'app', address: 'a', jumpAlias: 'bastion' }], [], t.api);
  assert.deepStrictEqual([r.added, r.unlinked, r.error], [2, 0, undefined]);
  assert.deepStrictEqual(t.calls.map((c) => c[0]), ['POST', 'POST', 'PUT']);
  assert.strictEqual(t.calls[2][1], '/api/hosts/id2');
  assert.strictEqual(t.calls[2][2].jumpHostId, 'id1');
  t = mk();
  r = await saveImportedHosts([{ label: 'app', address: 'a', jumpAlias: 'dup' }], [{ label: 'dup', id: 'x' }, { label: 'dup', id: 'y' }], t.api);
  assert.deepStrictEqual([r.added, r.unlinked], [1, 1]);
  assert.strictEqual(t.calls.filter((c) => c[0] === 'PUT').length, 0);
  t = mk(2);
  r = await saveImportedHosts([{ label: 'a' }, { label: 'b' }, { label: 'c' }], [], t.api);
  assert.strictEqual(r.added, 1); assert.ok(r.error);
  console.log('saveImportedHosts tests passed');
})().catch((e) => { console.error(e); process.exit(1); });
