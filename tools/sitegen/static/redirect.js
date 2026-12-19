"use strict";
// Served by 404.html: an n/NAME/ link for a name without a page (not
// claimed, or claimed after the last rebuild) opens the search page for it.
(function () {
  const base = document.currentScript.dataset.base || "/";
  if (!location.pathname.startsWith(base)) return;
  const m = location.pathname.slice(base.length).match(/^n\/([^/]+)\/?$/);
  if (m) location.replace(base + "?name=" + encodeURIComponent(decodeURIComponent(m[1])));
})();
