'use strict';
// Run with: node tools/split_test.js  (loads web/js/terminal.js in a vm with stubbed globals)
const assert = require('assert');
const fs = require('fs');
const vm = require('vm');
const cls = () => { const s = new Set(); return { add: (c) => s.add(c), remove: (c) => s.delete(c), has: (c) => s.has(c), toggle: (c, f) => (f ? s.add(c) : s.delete(c)) }; };
const ctx = vm.createContext({ addEventListener() {}, window: {}, TextEncoder, console, S: { tab: 'vault', settings: {} }, saveWorkspace() {}, TERM_THEMES: {} });
vm.runInContext(fs.readFileSync(__dirname + '/../web/js/terminal.js', 'utf8') + '\nthis.__t = { SESSIONS, linkPair, unlinkPair, Session };', ctx);
const { SESSIONS, linkPair, unlinkPair, Session } = ctx.__t;
const switched = [];
ctx.switchTab = (id) => { switched.push(id); ctx.S.tab = id; };
const mk = (id) => ({ id, partner: null, tab: { classList: cls(), remove() {} }, pane: { classList: cls(), remove() {} }, ac: { dispose() {} }, term: { dispose() {} }, ws: null });
const reset = () => { SESSIONS.length = 0; switched.length = 0; };

reset();
let a = mk('a'), b = mk('b'); SESSIONS.push(a, b);
linkPair(a, b);
assert.strictEqual(a.partner, b); assert.strictEqual(b.partner, a); assert.ok(a.tab.classList.has('paired'));
unlinkPair(a);
assert.strictEqual(a.partner, null); assert.strictEqual(b.partner, null); assert.ok(!b.tab.classList.has('paired'));
assert.deepStrictEqual([...switched], ['vault']);

// closing the inactive pane must re-render the layout for the active tab
reset(); a = mk('a'); b = mk('b'); SESSIONS.push(a, b); linkPair(a, b); ctx.S.tab = 'b';
Session.prototype.close.call(a);
assert.ok(SESSIONS.length === 1 && SESSIONS[0] === b); assert.strictEqual(b.partner, null);
assert.deepStrictEqual([...switched], ['b']);

// closing the active pane moves to the partner
reset(); a = mk('a'); b = mk('b'); SESSIONS.push(a, b); linkPair(a, b); ctx.S.tab = 'a';
Session.prototype.close.call(a);
assert.deepStrictEqual([...switched], ['b']);

// closing an unpaired inactive tab does not switch
reset(); a = mk('a'); b = mk('b'); SESSIONS.push(a, b); ctx.S.tab = 'b';
Session.prototype.close.call(a);
assert.deepStrictEqual([...switched], []);
console.log('split tests passed');
