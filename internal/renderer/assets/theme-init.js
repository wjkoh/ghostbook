(function() {
  var pref = 'system';
  var annMeta = null;
  var annId = '';
  try {
    pref = localStorage.getItem('ghostbook_theme') || 'system';
  } catch (_) {}
  var resolved = pref === 'system'
    ? (window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light')
    : pref;
  document.documentElement.setAttribute('data-theme', resolved);

  try {
    annMeta = document.querySelector('meta[name="ghostbook-announcement-id"]');
    annId = annMeta ? annMeta.getAttribute('content') : '';
    if (annId && localStorage.getItem('ghostbook_announcement_dismissed') === annId) {
      document.documentElement.setAttribute('data-announcement-dismissed', 'true');
    }
  } catch (_) {}
})();
