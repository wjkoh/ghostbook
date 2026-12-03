(function() {
  var pref = 'system';
  try {
    pref = localStorage.getItem('ghostbook_theme') || 'system';
  } catch (_) {}
  var resolved = pref === 'system'
    ? (window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light')
    : pref;
  document.documentElement.setAttribute('data-theme', resolved);
})();
