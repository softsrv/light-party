(() => {
  const root = document.documentElement;
  const storageKey = 'light-party-theme';
  const isTheme = (value) => ['light', 'dark', 'dracula'].includes(value);
  let readFailed = false;

  // This runs in the head before the stylesheet. The HTML supplies the default.
  try {
    const saved = localStorage.getItem(storageKey);
    if (isTheme(saved)) root.dataset.theme = saved;
  } catch {
    readFailed = true;
  }

  document.addEventListener('DOMContentLoaded', () => {
    const select = document.getElementById('site-theme');
    const status = document.getElementById('site-theme-status');
    select.value = root.dataset.theme;
    if (readFailed) status.textContent = 'Could not read your saved theme.';
  });
})();
