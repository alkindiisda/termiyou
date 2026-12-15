'use strict';
// Run with: node tools/touchselect_test.js
const assert = require('assert');
const { tsPointToCell, tsWordRange, tsIndex, tsExtend, tsBubblePos } = require('../web/js/touchselect.js');

// cell mapping: 80x24 grid on an 800x480 rect at (10, 20): cells are 10x20
const rect = { left: 10, top: 20, width: 800, height: 480 };
assert.deepStrictEqual(tsPointToCell(15, 25, rect, 80, 24, 100, 200), { col: 0, row: 100 });
assert.deepStrictEqual(tsPointToCell(125, 65, rect, 80, 24, 100, 200), { col: 11, row: 102 });
assert.deepStrictEqual(tsPointToCell(-50, -50, rect, 80, 24, 0, 24), { col: 0, row: 0 });
assert.deepStrictEqual(tsPointToCell(5000, 5000, rect, 80, 24, 0, 24), { col: 79, row: 23 });
assert.deepStrictEqual(tsPointToCell(5000, 5000, rect, 80, 24, 5, 10), { col: 79, row: 9 });

// word range
assert.deepStrictEqual(tsWordRange('hello world', 0), [0, 4]);
assert.deepStrictEqual(tsWordRange('hello world', 4), [0, 4]);
assert.deepStrictEqual(tsWordRange('hello world', 6), [6, 10]);
assert.deepStrictEqual(tsWordRange('hello world', 10), [6, 10]);
assert.deepStrictEqual(tsWordRange('hello world', 5), [5, 5]); // space
assert.deepStrictEqual(tsWordRange('hello', 30), [30, 30]); // blank cell past the text
assert.deepStrictEqual(tsWordRange('/usr/bin/x-y', 3), [0, 11]);

// extend: multi-row length and direction
const cols = 80;
const a0 = tsIndex(5, 10, cols), a1 = tsIndex(5, 14, cols);
let r = tsExtend(a0, a1, a1, cols);
assert.deepStrictEqual([r.col, r.row, r.length], [10, 5, 5]);
r = tsExtend(a0, a1, tsIndex(7, 2, cols), cols); // drag down two rows
assert.deepStrictEqual([r.col, r.row, r.length], [10, 5, 2 * 80 + 2 - 10 + 1]);
r = tsExtend(a0, a1, tsIndex(4, 70, cols), cols); // drag up
assert.deepStrictEqual([r.col, r.row, r.length], [70, 4, a1 - tsIndex(4, 70, cols) + 1]);

// bubble placement
assert.deepStrictEqual(tsBubblePos(50, 100, 120, 200, 40, 400, 300), { x: 50, y: 54 }); // above
assert.deepStrictEqual(tsBubblePos(50, 10, 30, 200, 40, 400, 300), { x: 50, y: 36 }); // below
assert.deepStrictEqual(tsBubblePos(380, 100, 120, 200, 40, 400, 300), { x: 196, y: 54 }); // clamped right
assert.deepStrictEqual(tsBubblePos(0, 280, 298, 200, 40, 400, 300), { x: 4, y: 234 }); // below clamped to pane
console.log('touchselect ok');
