// Design editor: place catalog lights on the photo, move, stretch and delete
// them, draw a reference line, and preview and save the draft.
//
// The server owns validation, placement rounding and all estimates. This
// script turns pointer positions into fractions of the photo and sends the draft.
// CSP script-src 'self' requires this external script.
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
  var previewUrl = root.getAttribute('data-preview-url');
  var shoppingUrl = root.getAttribute('data-shopping-url');
  var image = photo.querySelector('img');
  var referenceLine = root.querySelector('[data-reference-line]');
  var drawButton = root.querySelector('[data-draw-reference]');
  var clearButton = root.querySelector('[data-clear-reference]');
  var lengthInput = root.querySelector('[data-reference-length]');
  var unitInput = root.querySelector('[data-reference-unit]');
  var referenceStatus = root.querySelector('[data-reference-status]');
  var estimatesStatus = root.querySelector('[data-estimates-status]');
  var estimatesList = root.querySelector('[data-run-estimates]');
  var previewTimer, activePreview, activeShopping;
  var drawing = false, referenceGesture = null;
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
    state.reference = JSON.parse(root.getAttribute('data-reference'));
    state.referenceChanged = false;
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

  // Every mark is built by LightPartyMarks (design-marks.js, loaded before
  // this file): the sizes are the server's (data-mark-geometry, markGeometry
  // in designs.go) and the node list it returns is checked node for node
  // against the server's markup by a Go test, so there is no second copy of
  // any mark rule here. A page without a valid geometry leaves Save off.
  var marks = window.LightPartyMarks;
  var geom = marks ? marks.readGeometry(root.getAttribute('data-mark-geometry')) : null;
  if (!geom) {
    saveButton.disabled = true;
    showStatus('Could not read the editor layout sizes. Reload the page.', false);
    return;
  }

  function deleteOffset(p) { return marks.deleteOffset(p, geom); }
  var isDot = marks.isDot;

  function svgNode(n) {
    var el = document.createElementNS(SVG_NS, n.name);
    Object.keys(n.attrs).forEach(function (k) { el.setAttribute(k, n.attrs[k]); });
    Object.keys(n.style).forEach(function (k) { el.style[k] = n.style[k]; });
    n.children.forEach(function (c) { el.appendChild(svgNode(c)); });
    if (n.text) el.textContent = n.text;
    return el;
  }

  // render clears the overlay and draws state.placements as LightPartyMarks
  // lays them out: every run, then every handle, then every delete control.
  // It is the only code that creates marks, so a saved light and a
  // just-dropped one cannot differ.
  function render() {
    while (overlay.firstChild) overlay.removeChild(overlay.firstChild);
    marks.layout(state.placements, geom, hexByLight).forEach(function (n) { overlay.appendChild(svgNode(n)); });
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
    queuePreview();
  }

  function paintReference(line) {
    referenceLine.style.display = line ? '' : 'none';
    if (!line) return;
    ['x1', 'y1', 'x2', 'y2'].forEach(function (key) {
      referenceLine.setAttribute(key, (line[key] * 100) + '%');
    });
  }

  function setDrawing(on) {
    drawing = on;
    drawButton.setAttribute('aria-pressed', String(on));
    drawButton.textContent = on ? 'Cancel drawing' : state.reference ? 'Replace reference line' : 'Draw reference line';
    photo.style.touchAction = on ? 'none' : '';
    photo.style.cursor = on ? 'crosshair' : '';
  }

  function cancelDrawing() {
    referenceGesture = null;
    setDrawing(false);
    paintReference(state.reference);
    referenceStatus.textContent = '';
  }

  function referencePoint(evt) {
    var rect = photo.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return null;
    return { x: clamp01((evt.clientX - rect.left) / rect.width), y: clamp01((evt.clientY - rect.top) / rect.height) };
  }

  function referenceSegment(start, end) {
    return { x1: start.x, y1: start.y, x2: end.x, y2: end.y, photo_w: image.naturalWidth, photo_h: image.naturalHeight };
  }

  drawButton.addEventListener('click', function () {
    if (drawing) { cancelDrawing(); return; }
    if (!image.naturalWidth || !image.naturalHeight) {
      referenceStatus.textContent = 'The photo is not available to draw on.';
      return;
    }
    if (gesture) return;
    setDrawing(true);
    referenceStatus.textContent = 'Drag across a known measurement on the photo.';
  });
  clearButton.addEventListener('click', function () {
    state.reference = null;
    state.referenceChanged = true;
    lengthInput.value = '';
    clearButton.disabled = true;
    cancelDrawing();
    markChanged();
  });
  [lengthInput, unitInput].forEach(function (input) {
    input.addEventListener('input', function () {
      if (!state.reference) return;
      state.referenceChanged = true;
      markChanged();
    });
  });
  root.addEventListener('keydown', function (evt) {
    if (evt.key === 'Escape' && drawing) cancelDrawing();
  });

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
    if (!drawing) place(id, evt.clientX, evt.clientY);
  });

  // Editing a placed light. A press is resolved by hitAt from the pointer's
  // position and every mark's geometry, not by which element lies on top. A
  // gesture holds the placement object itself, never its array index, so a
  // delete while it is open cannot redirect it to another run. The pointer is
  // captured on the photo, which render never removes.
  var gesture = null;
  var gestureOnMark = false;
  // A press on a delete control with a run, dot or ring beneath it that moves
  // further than this drags what lies beneath and deletes nothing; otherwise
  // it is a click, and deletes when released on the control.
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
  function onDelete(p, px, py, w, h) {
    var off = deleteOffset(p);
    return Math.hypot(px - p.x2 * w - off.dx, py - p.y2 * h - off.dy) <= geom.control_r;
  }

  function hitAt(px, py, w, h) {
    var inner = geom.ring_r - geom.ring_stroke / 2;
    var outer = geom.ring_r + geom.ring_stroke / 2;
    var del = null, centre = null, ring = null, body = null;
    state.placements.forEach(function (p) {
      var x1 = p.x1 * w, y1 = p.y1 * h, x2 = p.x2 * w, y2 = p.y2 * h;
      if (onDelete(p, px, py, w, h)) del = p;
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
    if (evt.button !== 0 || gesture || referenceGesture) return;
    if (drawing) {
      var start = referencePoint(evt);
      if (!start || !image.naturalWidth || !image.naturalHeight) return;
      gestureOnMark = true; // the click following pointerup must not place a light
      evt.preventDefault();
      try { photo.setPointerCapture(evt.pointerId); } catch (_) { cancelDrawing(); return; }
      referenceGesture = { id: evt.pointerId, start: start };
      paintReference(referenceSegment(start, start));
      return;
    }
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
    // waits until the pointer moves past CLICK_SLOP_PX over a drag target.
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
    if (referenceGesture && evt.pointerId === referenceGesture.id) {
      var end = referencePoint(evt);
      if (end) paintReference(referenceSegment(referenceGesture.start, end));
      return;
    }
    var rect = photo.getBoundingClientRect();
    if (!gesture || evt.pointerId !== gesture.id || rect.width <= 0 || rect.height <= 0) return;
    if (!gesture.kind) {
      // A press on a delete control stays a click unless there is something
      // beneath it to drag and the pointer moves past the slop; only then
      // does it stop being a delete.
      if (!gesture.grab || Math.hypot(evt.clientX - gesture.startX, evt.clientY - gesture.startY) < CLICK_SLOP_PX) return;
      gesture.del = null;
      startGesture(gesture);
    }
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
    if (referenceGesture && evt.pointerId === referenceGesture.id) {
      var end = referencePoint(evt);
      var start = referenceGesture.start;
      referenceGesture = null;
      gestureOnMark = true;
      if (!end || !image.naturalWidth || !image.naturalHeight || (start.x === end.x && start.y === end.y)) {
        paintReference(state.reference);
        referenceStatus.textContent = 'Drag to draw a reference line.';
        return;
      }
      state.reference = referenceSegment(start, end);
      state.referenceChanged = true;
      clearButton.disabled = false;
      cancelDrawing();
      lengthInput.focus();
      markChanged();
      return;
    }
    if (!gesture || evt.pointerId !== gesture.id) return;
    var del = gesture.del;
    gesture = null;
    // A press on a delete control that never became a drag deletes when it is
    // also released on that control, as a button does.
    var rect = photo.getBoundingClientRect();
    if (del && onDelete(del, evt.clientX - rect.left, evt.clientY - rect.top, rect.width, rect.height)) deletePlacement(del);
  });
  photo.addEventListener('pointercancel', function (evt) {
    // No click follows a cancelled press, and a cancelled press deletes nothing.
    if (gesture && evt.pointerId === gesture.id) gesture = null;
    if (referenceGesture && evt.pointerId === referenceGesture.id) cancelDrawing();
    gestureOnMark = false;
  });
  photo.addEventListener('lostpointercapture', function (evt) {
    if (referenceGesture && evt.pointerId === referenceGesture.id) cancelDrawing();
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
    if (drawing || gestureOnMark) {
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

  function placementsOnScreen() {
    return state.placements.map(function (p) {
      return { light_id: p.light_id, x1: p.x1, y1: p.y1, x2: p.x2, y2: p.y2 };
    });
  }

  // The reference line, length and unit the editor shows; null when none.
  function referenceOnScreen() {
    return state.reference ? Object.assign({}, state.reference, { length: lengthInput.valueAsNumber, unit: unitInput.value }) : null;
  }

  // Save omits an untouched calibration, so the stored one is preserved; null
  // is sent only for an explicit clear.
  function saveBody() {
    var draft = { placements: placementsOnScreen() };
    if (state.referenceChanged) draft.reference = referenceOnScreen();
    return JSON.stringify(draft);
  }

  // Every request that measures the draft (run estimates and the shopping
  // list) sends the complete draft on screen: the reference is always present,
  // null when the editor shows none, so a reference saved from another tab is
  // never measured against in place of the one on screen.
  function previewBody() {
    return JSON.stringify({ placements: placementsOnScreen(), reference: referenceOnScreen() });
  }

  // sessionFetch is the one way this editor calls the server. The access
  // cookie lives 15 minutes; once it expires the auth middleware answers 303
  // to /login, which redirect: 'manual' shows here as an opaqueredirect.
  // sessionFetch then renews the session once through POST /auth/refresh (the
  // endpoint app.js uses for HTMX requests) and retries the request once. It
  // hands back the opaqueredirect only when the refresh itself fails, so the
  // caller says the session ended. Concurrent callers share one refresh.
  var refreshing = null;
  function refreshSession() {
    if (!refreshing) {
      var controller = new AbortController();
      var timer = setTimeout(function () { controller.abort(); }, SAVE_TIMEOUT_MS);
      refreshing = fetch('/auth/refresh', {
        method: 'POST', redirect: 'manual', credentials: 'same-origin', signal: controller.signal
      }).then(function (res) { return res.ok; }, function () { return false; })
        .then(function (ok) { clearTimeout(timer); refreshing = null; return ok; });
    }
    return refreshing;
  }

  async function sessionFetch(url, opts) {
    var res = await fetch(url, opts);
    if (res.type !== 'opaqueredirect') return res;
    if (!(await refreshSession())) return res;
    return fetch(url, opts);
  }

  // The layout lives only on this page until a Save returns 204. Signing in
  // again in this tab would navigate away and drop it, so the session-ended
  // messages send the user to another tab, and leaving with unsaved edits asks
  // first.
  var savedRevision = 0;
  window.addEventListener('beforeunload', function (evt) {
    if (state.revision === savedRevision) return;
    evt.preventDefault();
    evt.returnValue = '';
  });

  function showEstimates(estimates, message) {
    estimatesList.replaceChildren();
    estimatesStatus.textContent = message;
    estimates.forEach(function (m) {
      var item = document.createElement('li');
      item.className = 'list-decimal list-inside';
      var length = Number(m.length.toPrecision(6));
      item.textContent = length + ' ' + m.unit + ' · ' + m.strands + (m.strands === 1 ? ' strand' : ' strands');
      estimatesList.appendChild(item);
    });
  }

  // The shopping list is the server's fragment for the draft on screen: this
  // script only swaps it in. It counts no strands and sums no lengths.
  // markShoppingStale is the one way the list is left unrefreshed: it drops the
  // rows, which no longer match the draft, and says so. The status element is
  // looked up each time because every swap replaces the section.
  function markShoppingStale(message) {
    var section = root.querySelector('[data-shopping-list]');
    if (!section) return;
    var rows = section.querySelector('[data-shopping-rows]');
    if (rows) rows.remove();
    var note = section.querySelector('[data-shopping-status]');
    if (!note) {
      note = document.createElement('p');
      note.setAttribute('data-shopping-status', '');
      note.setAttribute('role', 'status');
      note.className = 'text-sm';
      section.appendChild(note);
    }
    note.textContent = message;
  }

  async function refreshShopping() {
    if (activeShopping) activeShopping.abort();
    var controller = new AbortController();
    activeShopping = controller;
    var revision = state.revision;
    var timer = setTimeout(function () { controller.abort(); }, SAVE_TIMEOUT_MS);
    var fragment = '', message = '';
    try {
      var res = await sessionFetch(shoppingUrl, {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: previewBody(),
        redirect: 'manual', credentials: 'same-origin', signal: controller.signal
      });
      if (res.type === 'opaqueredirect') {
        message = 'The shopping list is out of date. Your session ended; sign in again in another tab.';
      } else if (res.ok) {
        fragment = await res.text();
      } else {
        message = 'The shopping list is out of date. It could not be refreshed.';
      }
    } catch (_) {
      message = 'The shopping list is out of date. Check your connection and try again.';
    } finally {
      clearTimeout(timer);
    }
    // A newer edit aborted this request and owns the list now.
    if (activeShopping !== controller) return;
    activeShopping = null;
    // A slow reply must never replace the list for a newer draft.
    if (revision !== state.revision) return;
    var section = root.querySelector('[data-shopping-list]');
    var holder = document.createElement('template');
    holder.innerHTML = fragment;
    var fresh = holder.content.querySelector('[data-shopping-list]');
    if (section && fresh) {
      section.replaceWith(fresh);
    } else {
      markShoppingStale(message || 'The shopping list is out of date. It could not be refreshed.');
    }
  }

  function queuePreview() {
    clearTimeout(previewTimer);
    if (activePreview) activePreview.abort();
    if (activeShopping) { activeShopping.abort(); activeShopping = null; }
    if (!state.reference) {
      showEstimates([], 'Set one reference measurement to see lengths and strand counts.');
      previewTimer = setTimeout(refreshShopping, 250);
    } else if (!Number.isFinite(lengthInput.valueAsNumber)) {
      showEstimates([], 'Enter the real length of the reference line.');
      markShoppingStale('The shopping list is out of date. Enter the real length of the reference line.');
    } else {
      showEstimates([], 'Updating estimates…');
      previewTimer = setTimeout(preview, 250);
    }
  }

  async function preview() {
    var controller = new AbortController();
    activePreview = controller;
    var revision = state.revision;
    var timer = setTimeout(function () { controller.abort(); }, SAVE_TIMEOUT_MS);
    var results = [], message = '';
    refreshShopping();
    try {
      var res = await sessionFetch(previewUrl, {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: previewBody(),
        redirect: 'manual', credentials: 'same-origin', signal: controller.signal
      });
      if (res.type === 'opaqueredirect') {
        message = 'Your session ended. Sign in again in another tab to preview estimates.';
      } else if (res.ok) {
        results = await res.json();
        if (!results.length) message = 'Place lights to see run estimates.';
      } else {
        message = (await res.text()).trim() || 'Could not preview estimates.';
      }
    } catch (_) {
      message = 'Could not preview estimates. Check your connection and try again.';
    } finally {
      clearTimeout(timer);
      if (activePreview === controller) activePreview = null;
    }
    // A slow reply must never replace the estimate for a newer draft.
    if (revision === state.revision) showEstimates(results, message);
  }

  // save counts as saved only on 204. A redirect (an ended sign-in answers
  // 303 to /login or /verify-email) is not followed: sessionFetch renews an
  // expired session and retries once, and every other outcome
  // keeps the layout on screen and shows a failure message.
  async function save() {
    if (state.referenceChanged && state.reference && !Number.isFinite(lengthInput.valueAsNumber)) {
      showStatus('Enter the real length of the reference line before saving.', false);
      lengthInput.focus();
      return;
    }
    var controller = new AbortController();
    var timer = setTimeout(function () { controller.abort(); }, SAVE_TIMEOUT_MS);
    // The revision this request carries: a 204 counts as saved only if the
    // layout on screen is still that one.
    var sentRevision = state.revision;
    saveButton.disabled = true;
    showStatus('Saving…', true);
    try {
      var res = await sessionFetch(saveUrl, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: saveBody(),
        redirect: 'manual',
        credentials: 'same-origin',
        signal: controller.signal
      });
      if (res.type === 'opaqueredirect') {
        showStatus('Your session ended. Sign in again in another tab, then press Save here; this layout stays on screen.', false);
      } else if (res.status === 204) {
        savedRevision = sentRevision;
        if (state.revision === sentRevision) {
          state.referenceChanged = false;
          showStatus('Saved.', true);
        } else {
          showStatus('Changes made while saving are not saved yet. Press Save again.', false);
        }
        refreshShopping();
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
