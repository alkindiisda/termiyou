'use strict';
// Run with: node tools/qr_test.js  (checks web/vendor/qrcode.js by reading its matrix back)
const assert = require('assert');
const qrcode = require('../web/vendor/qrcode.js');
const { ECC_PER_BLOCK, NUM_BLOCKS, dataCodewords, rawModules } = qrcode.tables;

// Known data codeword counts of the QR standard (levels L and M).
const L = { 1: 19, 2: 34, 3: 55, 4: 80, 5: 108, 6: 136, 7: 156, 8: 194, 9: 232, 10: 274, 11: 324, 12: 370, 13: 428, 14: 461, 15: 523, 16: 589, 17: 647, 18: 721, 19: 795, 20: 861,
  21: 932, 22: 1006, 23: 1094, 24: 1174, 25: 1276, 26: 1370, 27: 1468, 28: 1531, 29: 1631, 30: 1735, 31: 1843, 32: 1955, 33: 2071, 34: 2191, 35: 2306, 36: 2434, 37: 2566, 38: 2702, 39: 2812, 40: 2956 };
const M = { 1: 16, 2: 28, 3: 44, 4: 64, 5: 86, 6: 108, 7: 124, 8: 154, 9: 182, 10: 216, 11: 254, 12: 290, 13: 334, 14: 365, 15: 415, 16: 453, 17: 507, 18: 563, 19: 627, 20: 669,
  21: 714, 22: 782, 23: 860, 24: 914, 25: 1000, 26: 1062, 27: 1128, 28: 1193, 29: 1267, 30: 1373, 31: 1455, 32: 1541, 33: 1631, 34: 1725, 35: 1812, 36: 1914, 37: 1992, 38: 2102, 39: 2216, 40: 2334 };
for (const v of Object.keys(L)) assert.strictEqual(dataCodewords(+v, 0), L[v], `L v${v}`);
for (const v of Object.keys(M)) assert.strictEqual(dataCodewords(+v, 1), M[v], `M v${v}`);
assert.strictEqual(rawModules(1), 208);
assert.strictEqual(rawModules(40), 29648);
for (let v = 1; v <= 40; v++) for (const l of [0, 1]) assert.ok(dataCodewords(v, l) > 0 && dataCodewords(v, l) < Math.floor(rawModules(v) / 8));

// GF(256) arithmetic for the syndrome check.
const EXP = new Array(512), LOG = new Array(256);
for (let i = 0, x = 1; i < 255; i++) { EXP[i] = x; LOG[x] = i; x <<= 1; if (x & 0x100) x ^= 0x11d; }
for (let i = 255; i < 512; i++) EXP[i] = EXP[i - 255];
const mul = (a, b) => (a && b ? EXP[LOG[a] + LOG[b]] : 0);

function decode(qr) {
  const { size, modules: m, isFunction: fn, version: ver } = qr;
  const l = qr.level === 'M' ? 1 : 0;
  // finder patterns, timing pattern and dark module
  for (const [ox, oy] of [[0, 0], [size - 7, 0], [0, size - 7]]) {
    for (let y = 0; y < 7; y++) for (let x = 0; x < 7; x++) {
      const ring = Math.max(Math.abs(x - 3), Math.abs(y - 3));
      assert.strictEqual(m[oy + y][ox + x], ring !== 2, 'finder');
    }
  }
  for (let i = 8; i < size - 8; i++) { assert.strictEqual(m[6][i], i % 2 === 0, 'timing row'); assert.strictEqual(m[i][6], i % 2 === 0, 'timing col'); }
  assert.strictEqual(m[size - 8][8], true, 'dark module');
  // format information: both copies agree and match a valid BCH word
  let f1 = 0, f2 = 0;
  const b1 = [[8, 0], [8, 1], [8, 2], [8, 3], [8, 4], [8, 5], [8, 7], [8, 8], [7, 8], [5, 8], [4, 8], [3, 8], [2, 8], [1, 8], [0, 8]];
  b1.forEach(([x, y], i) => { if (m[y][x]) f1 |= 1 << i; });
  for (let i = 0; i < 8; i++) if (m[8][size - 1 - i]) f2 |= 1 << i;
  for (let i = 8; i < 15; i++) if (m[size - 15 + i][8]) f2 |= 1 << i;
  assert.strictEqual(f1, f2, 'format copies');
  const data = (f1 ^ 0x5412) >>> 10;
  let rem = data;
  for (let i = 0; i < 10; i++) rem = (rem << 1) ^ ((rem >>> 9) * 0x537);
  assert.strictEqual(((data << 10) | rem) ^ 0x5412, f1, 'format BCH');
  assert.strictEqual(data >>> 3, l ? 0 : 1, 'format level');
  const mask = data & 7;
  assert.strictEqual(mask, qr.mask);
  // read the codewords back in zigzag order, undoing the mask
  const maskFn = [
    (x, y) => (x + y) % 2 === 0, (x, y) => y % 2 === 0, (x, y) => x % 3 === 0, (x, y) => (x + y) % 3 === 0,
    (x, y) => (Math.floor(x / 3) + Math.floor(y / 2)) % 2 === 0, (x, y) => ((x * y) % 2) + ((x * y) % 3) === 0,
    (x, y) => (((x * y) % 2) + ((x * y) % 3)) % 2 === 0, (x, y) => (((x + y) % 2) + ((x * y) % 3)) % 2 === 0][mask];
  const bits = [];
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5;
    for (let vert = 0; vert < size; vert++) for (let j = 0; j < 2; j++) {
      const x = right - j, y = ((right + 1) & 2) === 0 ? size - 1 - vert : vert;
      if (!fn[y][x]) bits.push(m[y][x] !== maskFn(x, y));
    }
  }
  const raw = Math.floor(rawModules(ver) / 8);
  const cw = [];
  for (let i = 0; i < raw; i++) { let b = 0; for (let k = 0; k < 8; k++) b = (b << 1) | (bits[i * 8 + k] ? 1 : 0); cw.push(b); }
  // de-interleave into blocks and check the Reed-Solomon syndromes
  const nb = NUM_BLOCKS[l][ver], ecc = ECC_PER_BLOCK[l][ver];
  const shortBlocks = nb - (raw % nb), shortLen = Math.floor(raw / nb);
  const blocks = Array.from({ length: nb }, () => []);
  let k = 0;
  for (let i = 0; i < shortLen + 1; i++) for (let j = 0; j < nb; j++) {
    if (i === shortLen - ecc && j < shortBlocks) continue; // short blocks have no byte here
    blocks[j].push(cw[k++]);
  }
  assert.strictEqual(k, raw, 'all codewords placed');
  const dataBytes = [];
  blocks.forEach((blk, j) => {
    assert.strictEqual(blk.length, shortLen + (j < shortBlocks ? 0 : 1));
    for (let s = 0; s < ecc; s++) {
      let acc = 0;
      for (const c of blk) acc = mul(acc, EXP[s]) ^ c;
      assert.strictEqual(acc, 0, `RS syndrome ${s} of block ${j}`);
    }
    dataBytes.push(...blk.slice(0, blk.length - ecc));
  });
  // parse the byte-mode segment
  const stream = dataBytes.map((b) => b.toString(2).padStart(8, '0')).join('');
  assert.strictEqual(stream.slice(0, 4), '0100', 'byte mode');
  const cb = ver < 10 ? 8 : 16;
  const n = parseInt(stream.slice(4, 4 + cb), 2);
  const out = [];
  for (let i = 0; i < n; i++) out.push(parseInt(stream.slice(4 + cb + i * 8, 12 + cb + i * 8), 2));
  return Buffer.from(out).toString('utf8');
}

const b64u = (n) => Buffer.from(Array.from({ length: n }, (_, i) => (i * 37 + 11) & 255)).toString('base64url');
const samples = [
  'hello',
  'termiyou-join:1:' + b64u(300),
  'termiyou-join:1:' + b64u(520), // about the size of a real join code
  'termiyou-join:1:' + b64u(1200),
  'ünïcödé ✓ ' + 'x'.repeat(200),
];
for (const text of samples) {
  for (const level of ['L', 'M']) {
    const qr = qrcode.encode(text, level);
    assert.strictEqual(qr.size, qr.version * 4 + 17);
    assert.strictEqual(decode(qr), text, `round trip (${level}, ${text.length} chars)`);
  }
}
// every version and level: a payload that fills the version round-trips (checks the block tables)
for (let v = 1; v <= 40; v++) {
  for (const [l, name] of [[0, 'L'], [1, 'M']]) {
    const room = Math.floor((dataCodewords(v, l) * 8 - 4 - (v < 10 ? 8 : 16)) / 8);
    const text = 'k'.repeat(room);
    const qr = qrcode.encode(text, name);
    assert.strictEqual(qr.version, v, `version ${v} ${name}`);
    assert.strictEqual(decode(qr), text);
  }
}
// a join code must fit with room to spare
assert.ok(qrcode.encode(samples[2], 'L').version <= 30);
// the longest payload of version 40 works, one more byte does not
assert.strictEqual(qrcode.encode('a'.repeat(2953), 'L').version, 40);
assert.throws(() => qrcode.encode('a'.repeat(2954), 'L'));
assert.ok(/^<svg[^>]+viewBox="0 0 \d+ \d+"/.test(qrcode.svg('hello')));
console.log('qr_test: ok');
