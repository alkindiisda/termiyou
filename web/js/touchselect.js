'use strict';
/* Pure helpers for touch text selection in the terminal (see Session.initTouchSelect in terminal.js). */

const TS_LONG_PRESS_MS = 350;
const TS_MOVE_SLOP = 8;
const TS_EDGE_PX = 24;

function tsClamp(n, lo, hi) { return Math.max(lo, Math.min(hi, n)); }

/* Map a screen point to a buffer cell. rect is the .xterm-screen rect, viewportY the first visible
   buffer row and bufLen the number of buffer rows. Returns absolute row and column, clamped. */
function tsPointToCell(x, y, rect, cols, rows, viewportY, bufLen) {
  const cw = rect.width / cols, ch = rect.height / rows;
  const col = tsClamp(Math.floor((x - rect.left) / cw), 0, cols - 1);
  const vrow = tsClamp(Math.floor((y - rect.top) / ch), 0, rows - 1);
  const row = tsClamp(viewportY + vrow, 0, Math.max(0, bufLen - 1));
  return { col, row };
}

/* Word under a column: the run of non-space characters. A blank cell gives that single cell.
   Returns [start, end] columns, both inclusive. */
function tsWordRange(text, col) {
  const isSp = (i) => i >= text.length || /\s/.test(text[i]);
  if (col < 0) col = 0;
  if (isSp(col)) return [col, col];
  let s = col, e = col;
  while (s > 0 && !isSp(s - 1)) s--;
  while (e + 1 < text.length && !isSp(e + 1)) e++;
  return [s, e];
}

function tsIndex(row, col, cols) { return row * cols + col; }

/* Selection after dragging: the anchor range [aStart, aEnd] (cell indexes) grown to include cur. */
function tsExtend(aStart, aEnd, cur, cols) {
  const start = Math.min(aStart, cur), end = Math.max(aEnd, cur);
  return { col: start % cols, row: Math.floor(start / cols), length: end - start + 1, start, end };
}

/* Where to put the bubble inside a w x h pane: above the selection top (top = y of its first row,
   bottom = y of its last row end), below if there is no room, always clamped inside. */
function tsBubblePos(selLeft, selTop, selBottom, bw, bh, w, h) {
  let y = selTop - bh - 6;
  if (y < 4) y = selBottom + 6;
  y = tsClamp(y, 4, Math.max(4, h - bh - 4));
  const x = tsClamp(selLeft, 4, Math.max(4, w - bw - 4));
  return { x, y };
}

if (typeof module !== 'undefined' && module.exports) {
  module.exports = { tsPointToCell, tsWordRange, tsIndex, tsExtend, tsBubblePos, tsClamp, TS_LONG_PRESS_MS, TS_MOVE_SLOP, TS_EDGE_PX };
}
