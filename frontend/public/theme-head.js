// The panels' theme before the first paint: the choice kept, else the
// device's, kept as the choice from then on (the theme switch changes it).
// Each panel serves a copy of this file and loads it in its <head>, before
// its styles, as a plain script (not a module: it must run before the page
// is drawn). The key is lib/theme.ts's themeKey.
(function () {
  var key = 'overfin-panel-theme';
  var t = null;
  try { t = localStorage.getItem(key); } catch (e) { /* storage refused */ }
  if (t !== 'dark' && t !== 'light') {
    t = matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark';
    try { localStorage.setItem(key, t); } catch (e) { /* storage refused */ }
  }
  document.documentElement.dataset.theme = t;
})();
