// Mark builder for the design editor: what each placed light draws as, and
// where. design-editor.js draws only what layout() returns, and hit-tests
// with deleteOffset, so a saved light and one dropped or dragged this session
// are built by the same code.
//
// The server draws the first render (markGeometry and placementMarks in
// internal/http/handlers/designs.go). TestDesignEditorScriptMarksMatchServer
// runs this file over the page's own data-layout and data-mark-geometry and
// requires every node it builds (tag, attributes, style, text, order) to equal
// the server's markup, so the two cannot drift. Nothing here holds a size:
// every size comes from geom, which is the server's.
var LightPartyMarks = (function () {
  'use strict';

  var SIZES = ['dot_r', 'run_stroke', 'ring_r', 'ring_stroke', 'control_r', 'delete_offset'];

  // readGeometry parses data-mark-geometry; null when it is not usable.
  function readGeometry(text) {
    var g;
    try { g = JSON.parse(text || ''); } catch (_) { return null; }
    if (!g || typeof g !== 'object') return null;
    for (var n = 0; n < SIZES.length; n++) {
      var v = g[SIZES[n]];
      if (!(typeof v === 'number' && v > 0 && isFinite(v))) return null;
    }
    if (Math.abs(g.delete_tie_x) !== 1 || Math.abs(g.delete_tie_y) !== 1) return null;
    return g;
  }

  function pct(f) { return f * 100 + '%'; }

  // isDot: a placement whose ends coincide is drawn as a dot.
  function isDot(p) { return p.x1 === p.x2 && p.y1 === p.y2; }

  // awaySide: +1 when b is past a, -1 when before, the tie side when equal.
  function awaySide(a, b, tie) { return b > a ? 1 : b < a ? -1 : tie; }

  // deleteOffset is the delete control's pixel offset from end 2, on the side
  // away from end 1 on each axis.
  function deleteOffset(p, geom) {
    return {
      dx: awaySide(p.x1, p.x2, geom.delete_tie_x) * geom.delete_offset,
      dy: awaySide(p.y1, p.y2, geom.delete_tie_y) * geom.delete_offset
    };
  }

  function colour(p, hexByLight) {
    var hex = Object.prototype.hasOwnProperty.call(hexByLight, p.light_id) ? hexByLight[p.light_id] : '';
    return hex ? { color: hex } : {};
  }

  function node(name, attrs, style, children, text) {
    return { name: name, attrs: attrs, style: style, children: children || [], text: text || '' };
  }

  // run: one placement's line or dot. Only runs carry data-placement, which
  // is what the saved-layout readback counts.
  function run(p, i, geom, hexByLight) {
    var dot = isDot(p);
    var attrs = dot
      ? { 'data-placement': '', cx: pct(p.x1), cy: pct(p.y1), r: String(geom.dot_r), fill: 'currentColor', 'pointer-events': 'all' }
      : { 'data-placement': '', x1: pct(p.x1), y1: pct(p.y1), x2: pct(p.x2), y2: pct(p.y2), stroke: 'currentColor', 'stroke-width': String(geom.run_stroke), 'stroke-linecap': 'round', 'pointer-events': 'stroke' };
    attrs['class'] = 'text-primary cursor-move touch-none';
    attrs['data-light'] = p.light_id;
    attrs['data-index'] = String(i);
    attrs['data-x1'] = String(p.x1);
    attrs['data-y1'] = String(p.y1);
    attrs['data-x2'] = String(p.x2);
    attrs['data-y2'] = String(p.y2);
    return node(dot ? 'circle' : 'line', attrs, colour(p, hexByLight));
  }

  // handle: a ring at one end with no fill, hit on its stroke band only.
  function handle(p, i, end, geom, hexByLight) {
    return node('circle', {
      'data-handle': '', 'data-index': String(i), 'data-end': String(end),
      cx: pct(end === 1 ? p.x1 : p.x2), cy: pct(end === 1 ? p.y1 : p.y2),
      r: String(geom.ring_r), fill: 'none', stroke: 'currentColor', 'stroke-width': String(geom.ring_stroke), 'stroke-opacity': '0.35',
      'pointer-events': 'stroke', 'class': 'text-primary cursor-pointer touch-none'
    }, colour(p, hexByLight));
  }

  function deleteControl(p, i, geom) {
    var off = deleteOffset(p, geom);
    return node('g',
      { 'data-delete': '', 'data-index': String(i), role: 'button', tabindex: '0', 'aria-label': 'Delete light', 'class': 'text-error cursor-pointer' },
      { transform: 'translate(' + off.dx + 'px, ' + off.dy + 'px)' },
      [
        node('circle', { cx: pct(p.x2), cy: pct(p.y2), r: String(geom.control_r), fill: 'currentColor', 'pointer-events': 'all' }, {}),
        node('text', { x: pct(p.x2), y: pct(p.y2), 'text-anchor': 'middle', 'dominant-baseline': 'central', 'pointer-events': 'none', 'class': 'fill-base-100 select-none' }, {}, [], '\u00d7')
      ]);
  }

  // layout returns every mark's nodes in three layers: every run, then every
  // handle, then every delete control, so no run covers a handle.
  function layout(placements, geom, hexByLight) {
    var nodes = [];
    placements.forEach(function (p, i) { nodes.push(run(p, i, geom, hexByLight)); });
    placements.forEach(function (p, i) {
      nodes.push(handle(p, i, 1, geom, hexByLight));
      nodes.push(handle(p, i, 2, geom, hexByLight));
    });
    placements.forEach(function (p, i) { nodes.push(deleteControl(p, i, geom)); });
    return nodes;
  }

  return { readGeometry: readGeometry, isDot: isDot, deleteOffset: deleteOffset, layout: layout };
})();
