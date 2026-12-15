// Session-aware fetch for the design editor: the save timeout and the one way
// the editor calls the server. design-sync.js uses it for every request, and
// design-editor.js loads after both.
//
// Published as window.LightPartyEditor.session; the namespace is shared with
// design-sync.js. CSP script-src 'self' requires this external script.
(function () {
  'use strict';

  var SAVE_TIMEOUT_MS = 10000;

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

  window.LightPartyEditor = window.LightPartyEditor || {};
  window.LightPartyEditor.session = { timeoutMs: SAVE_TIMEOUT_MS, fetch: sessionFetch };
})();
