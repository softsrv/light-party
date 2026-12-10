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

  // Mark geometry, mirrored by placementMark and designs/editor.html: a run
  // (a line, or a dot for a single point), a ring handle at each end and a
  // delete control DELETE_OFFSET px from end 2, on the side away from end 1.
  var DELETE_OFFSET = 18;

  function svgEl(name, attrs) {
    var el = document.createElementNS(SVG_NS, name);
    Object.keys(attrs).forEach(function (k) { el.setAttribute(k, attrs[k]); });
    return el;
  }

  function pct(f) { return f * 100 + '%'; }

  function colourise(el, p) {
    if (hexByLight[p.light_id]) el.style.color = hexByLight[p.light_id];
    return el;
  }

  // buildRun draws one placement's run. Only runs carry data-placement, which
  // is what the saved-layout readback counts.
  function buildRun(p, i) {
    var isDot = p.x1 === p.x2 && p.y1 === p.y2;
    var attrs = isDot
      ? { 'data-placement': '', cx: pct(p.x1), cy: pct(p.y1), r: '3', fill: 'currentColor', 'pointer-events': 'all' }
      : { 'data-placement': '', x1: pct(p.x1), y1: pct(p.y1), x2: pct(p.x2), y2: pct(p.y2), stroke: 'currentColor', 'stroke-width': '4', 'stroke-linecap': 'round', 'pointer-events': 'stroke' };
    attrs['class'] = 'text-primary cursor-move touch-none';
    attrs['data-light'] = p.light_id;
    attrs['data-index'] = String(i);
    attrs['data-x1'] = String(p.x1);
    attrs['data-y1'] = String(p.y1);
    attrs['data-x2'] = String(p.x2);
    attrs['data-y2'] = String(p.y2);
    return colourise(svgEl(isDot ? 'circle' : 'line', attrs), p);
  }

  // buildHandle draws a ring at one end. It has no fill, so a press in its
  // centre falls through to the run, and only the ring (radius 3 to 9) is hit.
  function buildHandle(p, i, end) {
    return colourise(svgEl('circle', {
      'data-handle': '', 'data-index': String(i), 'data-end': String(end),
      cx: pct(end === 1 ? p.x1 : p.x2), cy: pct(end === 1 ? p.y1 : p.y2),
      r: '6', fill: 'none', stroke: 'currentColor', 'stroke-width': '6', 'stroke-opacity': '0.35',
      'pointer-events': 'stroke', 'class': 'text-primary cursor-pointer touch-none'
    }), p);
  }

  function buildDelete(p, i) {
    var dx = p.x2 >= p.x1 ? DELETE_OFFSET : -DELETE_OFFSET;
    var dy = p.y2 > p.y1 ? DELETE_OFFSET : -DELETE_OFFSET;
    var g = svgEl('g', { 'data-delete': '', 'data-index': String(i), role: 'button', tabindex: '0', 'aria-label': 'Delete light', 'class': 'text-error cursor-pointer' });
    g.style.transform = 'translate(' + dx + 'px, ' + dy + 'px)';
    g.appendChild(svgEl('circle', { cx: pct(p.x2), cy: pct(p.y2), r: '9', fill: 'currentColor', 'pointer-events': 'all' }));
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

  // Editing a placed light. A press on a run or a ring handle starts a gesture
  // (move or stretch); the pointer is captured on the photo, which render never
  // removes. A press on a delete control starts none: its click deletes.
  var gesture = null;
  var gestureOnMark = false;

  function closest(evt, selector) {
    return evt.target && evt.target.closest ? evt.target.closest(selector) : null;
  }

  // handleUnder returns a ring handle drawn beneath the point, other than the
  // delete control itself, or null. Delete controls are drawn above every
  // handle, so without this one light's delete would hide another light's ring.
  function handleUnder(evt) {
    var stack = document.elementsFromPoint ? document.elementsFromPoint(evt.clientX, evt.clientY) : [];
    for (var n = 0; n < stack.length; n++) {
      if (stack[n].hasAttribute && stack[n].hasAttribute('data-handle')) return stack[n];
    }
    return null;
  }

  photo.addEventListener('pointerdown', function (evt) {
    gestureOnMark = false;
    if (evt.button !== 0 || gesture) return;
    var target = closest(evt, '[data-handle], [data-placement]');
    if (closest(evt, '[data-delete]')) {
      // A press where a handle ring lies under the delete control grabs the ring.
      target = handleUnder(evt);
      if (!target) return;
    }
    if (!target) return;
    var index = parseInt(target.getAttribute('data-index'), 10);
    var p = state.placements[index];
    if (!p) return;
    gestureOnMark = true;
    evt.preventDefault();
    gesture = {
      id: evt.pointerId, index: index, startX: evt.clientX, startY: evt.clientY,
      kind: target.hasAttribute('data-handle') ? 'stretch' : 'move',
      end: parseInt(target.getAttribute('data-end') || '0', 10),
      orig: { x1: p.x1, y1: p.y1, x2: p.x2, y2: p.y2 }
    };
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
    var p = state.placements[gesture.index];
    var n = moved(gesture, evt, rect);
    if (n.x1 === p.x1 && n.y1 === p.y1 && n.x2 === p.x2 && n.y2 === p.y2) return;
    p.x1 = n.x1; p.y1 = n.y1; p.x2 = n.x2; p.y2 = n.y2;
    markChanged();
    render();
  });

  photo.addEventListener('pointerup', function (evt) {
    if (gesture && evt.pointerId === gesture.id) gesture = null;
  });
  photo.addEventListener('pointercancel', function (evt) {
    // No click follows a cancelled press.
    if (gesture && evt.pointerId === gesture.id) gesture = null;
    gestureOnMark = false;
  });

  // deletePlacement removes exactly the run at index; marks are redrawn, so
  // every remaining mark's index is its own run's.
  function deletePlacement(index) {
    if (!state.placements[index]) return;
    state.placements.splice(index, 1);
    markChanged();
    render();
  }

  photo.addEventListener('click', function (evt) {
    var del = closest(evt, '[data-delete]');
    if (del && !gestureOnMark) {
      deletePlacement(parseInt(del.getAttribute('data-index'), 10));
      return;
    }
    // A click that ends a gesture, or lands on a mark, never places a light.
    if (gestureOnMark || closest(evt, '[data-handle], [data-placement]')) {
      gestureOnMark = false;
      return;
    }
    place(state.selected, evt.clientX, evt.clientY);
  });
  photo.addEventListener('keydown', function (evt) {
    var del = closest(evt, '[data-delete]');
    if (del && (evt.key === 'Enter' || evt.key === ' ')) {
      evt.preventDefault();
      deletePlacement(parseInt(del.getAttribute('data-index'), 10));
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
