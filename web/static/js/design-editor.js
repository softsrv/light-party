// Design editor: place catalog lights on the photo and save the whole layout.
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

  // buildMark returns the overlay element for one placement. Every mark, saved
  // or just dropped, is built here, so they cannot differ.
  function buildMark(p) {
    var isDot = p.x1 === p.x2 && p.y1 === p.y2;
    var el = document.createElementNS(SVG_NS, isDot ? 'circle' : 'line');
    el.setAttribute('data-placement', '');
    if (isDot) {
      el.setAttribute('cx', p.x1 * 100 + '%');
      el.setAttribute('cy', p.y1 * 100 + '%');
      el.setAttribute('r', '3');
      el.setAttribute('fill', 'currentColor');
    } else {
      el.setAttribute('x1', p.x1 * 100 + '%');
      el.setAttribute('y1', p.y1 * 100 + '%');
      el.setAttribute('x2', p.x2 * 100 + '%');
      el.setAttribute('y2', p.y2 * 100 + '%');
      el.setAttribute('stroke', 'currentColor');
      el.setAttribute('stroke-width', '4');
      el.setAttribute('stroke-linecap', 'round');
    }
    el.setAttribute('class', 'text-primary');
    el.setAttribute('data-light', p.light_id);
    if (hexByLight[p.light_id]) el.style.color = hexByLight[p.light_id];
    return el;
  }

  // render clears the overlay and draws one mark per placement in state.
  function render() {
    while (overlay.firstChild) overlay.removeChild(overlay.firstChild);
    state.placements.forEach(function (p) {
      overlay.appendChild(buildMark(p));
    });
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
    state.revision++;
    showStatus('Unsaved changes.', true);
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
  photo.addEventListener('click', function (evt) {
    place(state.selected, evt.clientX, evt.clientY);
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
          showStatus('Lights added while saving are not saved yet. Press Save again.', false);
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
