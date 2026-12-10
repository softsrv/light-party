// Design editor: place catalog lights on the photo, move, stretch and delete
// them, and save the whole layout.
//
// The server owns every rule (catalog ids, the 0..1 range, rounding, the cap);
// this script only turns pointer positions into fractions of the photo and
// sends the layout. The page is served with CSP script-src 'self', so this
// file is loaded with <script src defer> and nothing here is inline.
(function () {
  'use strict';

  var SVG_NS = 'http://www.w3.org/2000/svg';
  var SAVE_TIMEOUT_MS = 10000;

  var root = document.getElementById('design-editor');
  if (!root) return;

  var photo = root.querySelector('[data-photo]');
  var overlay = root.querySelector('[data-overlay]');
  var saveButton = root.querySelector('[data-save]');
  var status = root.querySelector('[data-save-status]');
  var saveUrl = root.getAttribute('data-save-url');
  var pickerItems = Array.prototype.slice.call(root.querySelectorAll('[data-picker-item]'));

  // The cap is the server's (data-max-placements); there is no copy of it
  // here. A page without a valid cap leaves Save off and says so.
  var capText = root.getAttribute('data-max-placements') || '';
  var maxPlacements = /^[1-9][0-9]*$/.test(capText) ? parseInt(capText, 10) : 0;
  if (!maxPlacements) {
    saveButton.disabled = true;
    showStatus('Could not read the light limit. Reload the page.', false);
    return;
  }

  // The saved layout is the one source the script starts from: marks the
  // server drew are discarded by the first render and redrawn from it.
  // revision counts layout edits, so a save is acknowledged only for the
  // layout it sent.
  var state = { placements: [], selected: '', revision: 0 };
  try {
    state.placements = JSON.parse(root.getAttribute('data-layout') || '[]');
  } catch (_) {
    // Never start from an empty layout we invented: a Save would wipe the
    // stored one. Leave Save off and say so.
    saveButton.disabled = true;
    showStatus('Could not read the saved layout. Reload the page.', false);
    return;
  }

  var hexByLight = {};
  pickerItems.forEach(function (item) {
    hexByLight[item.getAttribute('data-light-id')] = item.getAttribute('data-hex');
  });

  // Mark geometry is the server's (data-mark-geometry, from markGeometry in
  // designs.go, the same value the template drew its marks with); there is no
  // copy of it here. Each mark is a run (a line, or a dot for a single point),
  // a ring handle at each end and a delete control delete_offset px from end
  // 2, on the side away from end 1. A page without a valid geometry leaves
  // Save off and says so.
  var geom = readGeometry(root.getAttribute('data-mark-geometry'));
  if (!geom) {
    saveButton.disabled = true;
    showStatus('Could not read the editor layout sizes. Reload the page.', false);
    return;
  }

  function readGeometry(text) {
    var g;
    try { g = JSON.parse(text || ''); } catch (_) { return null; }
    if (!g || typeof g !== 'object') return null;
    var sizes = ['dot_r', 'run_stroke', 'ring_r', 'ring_stroke', 'control_r', 'delete_offset'];
    for (var n = 0; n < sizes.length; n++) {
      if (!(typeof g[sizes[n]] === 'number' && g[sizes[n]] > 0 && isFinite(g[sizes[n]]))) return null;
    }
    if (Math.abs(g.delete_tie_x) !== 1 || Math.abs(g.delete_tie_y) !== 1) return null;
    return g;
  }

  // awaySide mirrors awaySide in designs.go: +1 when b is past a, -1 when
  // before, the server's tie side when equal.
  function awaySide(a, b, tie) { return b > a ? 1 : b < a ? -1 : tie; }

  function deleteOffset(p) {
    return {
      dx: awaySide(p.x1, p.x2, geom.delete_tie_x) * geom.delete_offset,
      dy: awaySide(p.y1, p.y2, geom.delete_tie_y) * geom.delete_offset
    };
  }

  function svgEl(name, attrs) {
    var el = document.createElementNS(SVG_NS, name);
    Object.keys(attrs).forEach(function (k) { el.setAttribute(k, attrs[k]); });
    return el;
  }

  function pct(f) { return f * 100 + '%'; }

  function isDot(p) { return p.x1 === p.x2 && p.y1 === p.y2; }

  function colourise(el, p) {
    if (hexByLight[p.light_id]) el.style.color = hexByLight[p.light_id];
    return el;
  }

  // buildRun draws one placement's run. Only runs carry data-placement, which
  // is what the saved-layout readback counts.
  function buildRun(p, i) {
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
    return colourise(svgEl(dot ? 'circle' : 'line', attrs), p);
  }

  // buildHandle draws a ring at one end. It has no fill and only its stroke
  // band is drawn as a target; which gesture a press starts is decided by
  // hitAt, never by which element lies on top.
  function buildHandle(p, i, end) {
    return colourise(svgEl('circle', {
      'data-handle': '', 'data-index': String(i), 'data-end': String(end),
      cx: pct(end === 1 ? p.x1 : p.x2), cy: pct(end === 1 ? p.y1 : p.y2),
      r: String(geom.ring_r), fill: 'none', stroke: 'currentColor', 'stroke-width': String(geom.ring_stroke), 'stroke-opacity': '0.35',
      'pointer-events': 'stroke', 'class': 'text-primary cursor-pointer touch-none'
    }), p);
  }

  function buildDelete(p, i) {
    var off = deleteOffset(p);
    var g = svgEl('g', { 'data-delete': '', 'data-index': String(i), role: 'button', tabindex: '0', 'aria-label': 'Delete light', 'class': 'text-error cursor-pointer' });
    g.style.transform = 'translate(' + off.dx + 'px, ' + off.dy + 'px)';
    g.appendChild(svgEl('circle', { cx: pct(p.x2), cy: pct(p.y2), r: String(geom.control_r), fill: 'currentColor', 'pointer-events': 'all' }));
    var cross = svgEl('text', { x: pct(p.x2), y: pct(p.y2), 'text-anchor': 'middle', 'dominant-baseline': 'central', 'pointer-events': 'none', 'class': 'fill-base-100 select-none' });
    cross.textContent = '\u00d7';
    g.appendChild(cross);
    return g;
  }

  // render clears the overlay and draws state.placements in three layers: every
  // run, then every handle, then every delete control, so no run covers a
  // handle and no handle is covered by a run. It is the only code that creates
  // marks, so a saved light and a just-dropped one cannot differ.
  function render() {
    while (overlay.firstChild) overlay.removeChild(overlay.firstChild);
    state.placements.forEach(function (p, i) { overlay.appendChild(buildRun(p, i)); });
    state.placements.forEach(function (p, i) {
      overlay.appendChild(buildHandle(p, i, 1));
      overlay.appendChild(buildHandle(p, i, 2));
    });
    state.placements.forEach(function (p, i) { overlay.appendChild(buildDelete(p, i)); });
    pickerItems.forEach(function (item) {
      item.setAttribute('aria-pressed', item.getAttribute('data-light-id') === state.selected ? 'true' : 'false');
    });
  }

  function showStatus(text, ok) {
    if (!status) return;
    status.textContent = text;
    // The class names live in the template, the only place the production CSS build scans.
    status.classList.toggle(status.getAttribute('data-class-ok'), ok);
    status.classList.toggle(status.getAttribute('data-class-error'), !ok);
  }

  // markChanged is the one place an edit is recorded: it raises the revision a
  // save is checked against and tells the coach the layout is not saved.
  function markChanged() {
    state.revision++;
    showStatus('Unsaved changes.', true);
  }

  // place sends the raw fractions of the photo: no rounding or clamping here.
  // The server alone checks the 0..1 range and rounds what it stores.
  function place(lightId, clientX, clientY) {
    var rect = photo.getBoundingClientRect();
    if (!lightId || rect.width <= 0 || rect.height <= 0) return;
    var x = (clientX - rect.left) / rect.width;
    var y = (clientY - rect.top) / rect.height;
    if (state.placements.length >= maxPlacements) {
      showStatus('A design holds at most ' + maxPlacements + ' lights.', false);
      return;
    }
    state.placements.push({ light_id: lightId, x1: x, y1: y, x2: x, y2: y });
    markChanged();
    render();
  }

  // Selecting: click a picker item to select it, click it again to clear.
  var dragging = '';
  pickerItems.forEach(function (item) {
    var id = item.getAttribute('data-light-id');
    item.addEventListener('click', function () {
      state.selected = state.selected === id ? '' : id;
      render();
    });
    item.addEventListener('dragstart', function (evt) {
      dragging = id;
      evt.dataTransfer.effectAllowed = 'copy';
      evt.dataTransfer.setData('text/plain', id);
    });
    item.addEventListener('dragend', function () {
      dragging = '';
    });
  });

  photo.addEventListener('dragover', function (evt) {
    if (dragging) {
      evt.preventDefault();
      evt.dataTransfer.dropEffect = 'copy';
    }
  });
  photo.addEventListener('drop', function (evt) {
    if (!dragging) return;
    evt.preventDefault();
    var id = dragging;
    dragging = '';
    place(id, evt.clientX, evt.clientY);
  });

  // Editing a placed light. A press is resolved by hitAt from the pointer's
  // position and every mark's geometry, not by which element lies on top. A
  // gesture holds the placement object itself, never its array index, so a
  // delete while it is open cannot redirect it to another run. The pointer is
  // captured on the photo, which render never removes.
  var gesture = null;
  var gestureOnMark = false;
  // A press on a delete control that moves less than this is a click (delete);
  // further, it is a drag of whatever lies under the control.
  var CLICK_SLOP_PX = 4;

  function closest(evt, selector) {
    return evt.target && evt.target.closest ? evt.target.closest(selector) : null;
  }

  function distToSegment(px, py, x1, y1, x2, y2) {
    var dx = x2 - x1, dy = y2 - y1;
    var len2 = dx * dx + dy * dy;
    var t = len2 === 0 ? 0 : Math.max(0, Math.min(1, ((px - x1) * dx + (py - y1) * dy) / len2));
    return Math.hypot(px - (x1 + t * dx), py - (y1 + t * dy));
  }

  // hitAt resolves a press at (px, py), in pixels from the photo's top-left,
  // to what it grabs. In order of precedence:
  //   1. the centre of either end (inside the ring's hole) moves that run,
  //      even where another ring crosses it;
  //   2. a ring stretches its end (end 2 before end 1 of the same run);
  //   3. the run's line or dot moves it.
  // Within a tier the run drawn last (the highest index) wins. A delete
  // control under the press is returned beside it as del: a click deletes
  // that run, a drag starts the gesture beneath.
  function hitAt(px, py, w, h) {
    var inner = geom.ring_r - geom.ring_stroke / 2;
    var outer = geom.ring_r + geom.ring_stroke / 2;
    var del = null, centre = null, ring = null, body = null;
    state.placements.forEach(function (p) {
      var x1 = p.x1 * w, y1 = p.y1 * h, x2 = p.x2 * w, y2 = p.y2 * h;
      var off = deleteOffset(p);
      if (Math.hypot(px - x2 - off.dx, py - y2 - off.dy) <= geom.control_r) del = p;
      var d1 = Math.hypot(px - x1, py - y1);
      var d2 = Math.hypot(px - x2, py - y2);
      if (d1 < inner || d2 < inner) centre = p;
      if (d2 >= inner && d2 <= outer) ring = { p: p, end: 2 };
      else if (d1 >= inner && d1 <= outer) ring = { p: p, end: 1 };
      var onRun = isDot(p) ? d1 <= geom.dot_r : distToSegment(px, py, x1, y1, x2, y2) <= geom.run_stroke / 2;
      if (onRun) body = p;
    });
    var grab = centre ? { p: centre, kind: 'move', end: 0 }
      : ring ? { p: ring.p, kind: 'stretch', end: ring.end }
      : body ? { p: body, kind: 'move', end: 0 }
      : null;
    if (!grab && !del) return null;
    return { del: del, grab: grab };
  }

  function startGesture(g) {
    var p = g.grab.p;
    g.kind = g.grab.kind;
    g.end = g.grab.end;
    g.orig = { x1: p.x1, y1: p.y1, x2: p.x2, y2: p.y2 };
  }

  photo.addEventListener('pointerdown', function (evt) {
    gestureOnMark = false;
    if (evt.button !== 0 || gesture) return;
    var rect = photo.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return;
    var hit = hitAt(evt.clientX - rect.left, evt.clientY - rect.top, rect.width, rect.height);
    if (!hit) return;
    gestureOnMark = true;
    evt.preventDefault();
    gesture = {
      id: evt.pointerId, startX: evt.clientX, startY: evt.clientY,
      del: hit.del, grab: hit.grab, kind: '', end: 0, orig: null
    };
    // Without a delete control in play the gesture starts at once; with one it
    // waits until the pointer moves past CLICK_SLOP_PX.
    if (!gesture.del) startGesture(gesture);
    try { photo.setPointerCapture(evt.pointerId); } catch (_) { /* a synthetic pointer cannot be captured */ }
  });

  function clamp01(v) { return Math.min(1, Math.max(0, v)); }

  // moved returns the placement fields the gesture gives at the pointer.
  function moved(g, evt, rect) {
    var dx = (evt.clientX - g.startX) / rect.width;
    var dy = (evt.clientY - g.startY) / rect.height;
    var o = g.orig;
    if (g.kind === 'move') {
      // Keep the whole run on the photo: the server refuses a point outside it.
      dx = Math.min(1 - Math.max(o.x1, o.x2), Math.max(-Math.min(o.x1, o.x2), dx));
      dy = Math.min(1 - Math.max(o.y1, o.y2), Math.max(-Math.min(o.y1, o.y2), dy));
      return { x1: o.x1 + dx, y1: o.y1 + dy, x2: o.x2 + dx, y2: o.y2 + dy };
    }
    var n = { x1: o.x1, y1: o.y1, x2: o.x2, y2: o.y2 };
    var ex = g.end === 1 ? 'x1' : 'x2';
    var ey = g.end === 1 ? 'y1' : 'y2';
    n[ex] = clamp01(o[ex] + dx);
    n[ey] = clamp01(o[ey] + dy);
    return n;
  }

  photo.addEventListener('pointermove', function (evt) {
    var rect = photo.getBoundingClientRect();
    if (!gesture || evt.pointerId !== gesture.id || rect.width <= 0 || rect.height <= 0) return;
    if (!gesture.kind) {
      // A press on a delete control: still a click until it moves past the slop.
      if (Math.hypot(evt.clientX - gesture.startX, evt.clientY - gesture.startY) < CLICK_SLOP_PX) return;
      gesture.del = null;
      if (!gesture.grab) return;
      startGesture(gesture);
    }
    if (!gesture.grab) return;
    var p = gesture.grab.p;
    // The run was deleted while the gesture was open: drop the gesture.
    if (state.placements.indexOf(p) < 0) { gesture = null; return; }
    var n = moved(gesture, evt, rect);
    if (n.x1 === p.x1 && n.y1 === p.y1 && n.x2 === p.x2 && n.y2 === p.y2) return;
    p.x1 = n.x1; p.y1 = n.y1; p.x2 = n.x2; p.y2 = n.y2;
    markChanged();
    render();
  });

  photo.addEventListener('pointerup', function (evt) {
    if (!gesture || evt.pointerId !== gesture.id) return;
    var del = gesture.del;
    gesture = null;
    // A press on a delete control that never became a drag is its click.
    if (del) deletePlacement(del);
  });
  photo.addEventListener('pointercancel', function (evt) {
    // No click follows a cancelled press, and a cancelled press deletes nothing.
    if (gesture && evt.pointerId === gesture.id) gesture = null;
    gestureOnMark = false;
  });

  // deletePlacement removes exactly the placement p, found by identity; marks
  // are redrawn, so every remaining mark's index is its own run's. A gesture
  // open on p ends with it.
  function deletePlacement(p) {
    var index = state.placements.indexOf(p);
    if (index < 0) return;
    state.placements.splice(index, 1);
    if (gesture && gesture.grab && gesture.grab.p === p) gesture = null;
    markChanged();
    render();
  }

  photo.addEventListener('click', function (evt) {
    // A click that ends a press on a mark, a handle or a delete control never
    // places a light; the press itself already did its edit.
    if (gestureOnMark) {
      gestureOnMark = false;
      return;
    }
    place(state.selected, evt.clientX, evt.clientY);
  });
  photo.addEventListener('keydown', function (evt) {
    var del = closest(evt, '[data-delete]');
    if (del && (evt.key === 'Enter' || evt.key === ' ')) {
      evt.preventDefault();
      // The control's index is its run's in the latest render; delete by the
      // placement it names, so an open gesture keeps its own run.
      var p = state.placements[parseInt(del.getAttribute('data-index'), 10)];
      if (p) deletePlacement(p);
    }
  });

  // The body carries exactly the five keys the route accepts per placement.
  function saveBody() {
    return JSON.stringify({
      placements: state.placements.map(function (p) {
        return { light_id: p.light_id, x1: p.x1, y1: p.y1, x2: p.x2, y2: p.y2 };
      })
    });
  }

  // save counts as saved only on 204. A redirect (an ended sign-in answers
  // 303 to /login or /verify-email) is not followed, and every other outcome
  // keeps the layout on screen and shows a failure message.
  async function save() {
    var controller = new AbortController();
    var timer = setTimeout(function () { controller.abort(); }, SAVE_TIMEOUT_MS);
    // The revision this request carries: a 204 counts as saved only if the
    // layout on screen is still that one.
    var sentRevision = state.revision;
    saveButton.disabled = true;
    showStatus('Saving…', true);
    try {
      var res = await fetch(saveUrl, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: saveBody(),
        redirect: 'manual',
        credentials: 'same-origin',
        signal: controller.signal
      });
      if (res.type === 'opaqueredirect') {
        showStatus('Your session ended. Sign in again, then press Save.', false);
      } else if (res.status === 204) {
        if (state.revision === sentRevision) {
          showStatus('Saved.', true);
        } else {
          showStatus('Changes made while saving are not saved yet. Press Save again.', false);
        }
      } else {
        var text = '';
        try { text = (await res.text()).trim(); } catch (_) { /* fall through to the generic text */ }
        showStatus(text || 'Could not save (status ' + res.status + ').', false);
      }
    } catch (_) {
      showStatus('Could not save. Check your connection and try again.', false);
    } finally {
      clearTimeout(timer);
      saveButton.disabled = false;
    }
  }

  saveButton.addEventListener('click', save);
  render();
})();
