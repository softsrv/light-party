// Draft sync for the design editor: the live run estimates, the shopping list
// and Save. design-editor.js builds one with createSync and hands it the page's
// elements and its state; this file never draws marks or handles gestures.
//
// The server owns validation, rounding and every estimate; this script only
// sends the draft on screen and shows what comes back. It needs
// design-session.js loaded first. Published as window.LightPartyEditor.createSync.
// CSP script-src 'self' requires this external script.
window.LightPartyEditor = window.LightPartyEditor || {};
window.LightPartyEditor.createSync = function (ctx) {
  'use strict';

  var root = ctx.root;
  var state = ctx.state;
  var saveButton = ctx.saveButton;
  var lengthInput = ctx.lengthInput;
  var unitInput = ctx.unitInput;
  var estimatesStatus = ctx.estimatesStatus;
  var estimatesList = ctx.estimatesList;
  var saveUrl = ctx.saveUrl;
  var previewUrl = ctx.previewUrl;
  var shoppingUrl = ctx.shoppingUrl;
  var showStatus = ctx.showStatus;
  var sessionFetch = window.LightPartyEditor.session.fetch;
  var SAVE_TIMEOUT_MS = window.LightPartyEditor.session.timeoutMs;

  var previewTimer, activePreview, activeShopping;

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
      item.textContent = length + ' ' + m.unit + ' \u00b7 ' + m.strands + (m.strands === 1 ? ' strand' : ' strands');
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
      showEstimates([], 'Updating estimates\u2026');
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
    showStatus('Saving\u2026', true);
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

  return { queuePreview: queuePreview, save: save };
};
