'use strict';
// Run with: node tools/autocomplete_test.js
const assert = require('assert');
const { acFeed, acSuggest, acIsSecretPrompt } = require('../web/js/autocomplete.js');

// Line buffer
let r = acFeed('', 'l'); assert.strictEqual(r.buf, 'l');
r = acFeed('ls', '\x7f'); assert.strictEqual(r.buf, 'l');
r = acFeed('ls -la', '\r'); assert.deepStrictEqual(r, { buf: '', commit: 'ls -la' });
r = acFeed('', '\r'); assert.strictEqual(r.commit, null);
r = acFeed('ls', '\x03'); assert.deepStrictEqual(r, { buf: '', commit: null });
r = acFeed('ls', '\x1b[A'); assert.strictEqual(r.buf, null);
r = acFeed(null, 'x'); assert.strictEqual(r.buf, null);
r = acFeed(null, '\r'); assert.strictEqual(r.commit, null);
r = acFeed('ls', 'a\rb'); assert.strictEqual(r.buf, null, 'multi-line paste is not recorded');
r = acFeed('git st', '\t'); assert.strictEqual(r.buf, null);
r = acFeed('git status', '\x17'); assert.strictEqual(r.buf, 'git ');

// Prompt heuristic
assert(acIsSecretPrompt('[sudo] Password for bob: '));
assert(acIsSecretPrompt('Enter passphrase for key:'));
assert(acIsSecretPrompt('Verification code: '));
assert(!acIsSecretPrompt('user@host:~$ '));

// Ranking
const commands = [
  { command: 'ls -la', hostId: 'a', count: 2, lastUsed: '2024-01-01T00:00:00Z' },
  { command: 'ls /var', hostId: 'b', count: 9, lastUsed: '2024-01-01T00:00:00Z' },
  { command: 'ls /tmp', hostId: 'a', count: 1, lastUsed: '2024-02-01T00:00:00Z' },
  { command: 'cat x', hostId: 'a', count: 1, lastUsed: '2024-02-01T00:00:00Z' },
];
const snippets = [{ label: 'List all', script: 'ls -lah\nfree -m' }, { label: 'lsof', script: 'lsof -i' }];
let out = acSuggest('ls', { commands, snippets, hostId: 'a' });
assert.deepStrictEqual(out.slice(0, 3).map((x) => x.text), ['ls -la', 'ls /tmp', 'ls /var']);
assert(out.some((x) => x.kind === 'snippet' && x.text === 'ls -lah'));
assert(!out.some((x) => x.text === 'cat x'));
out = acSuggest('ls', { commands, snippets, hostId: 'b' });
assert.strictEqual(out[0].text, 'ls /var');
out = acSuggest('List', { commands, snippets });
assert.strictEqual(out[0].replace, true);
assert.strictEqual(out[0].text, 'ls -lah');
assert.deepStrictEqual(acSuggest('', { commands }), []);
assert.deepStrictEqual(acSuggest('ls -la', { commands: [commands[0]] }), [], 'exact match is not suggested');
assert(acSuggest('l', { commands: Array.from({ length: 20 }, (_, i) => ({ command: 'l' + i, count: 1 })) }).length <= 6);

console.log('autocomplete ok');
