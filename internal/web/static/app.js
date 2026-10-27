"use strict";
// Butaca works without JavaScript. This script installs the service worker
// and tells the server the device's time zone (in the "tz" cookie), so
// "today" is the date where the user is, not where the server is.
(function () {
  var tz;
  try {
    tz = Intl.DateTimeFormat().resolvedOptions().timeZone;
  } catch (e) {}
  if (tz) {
    var m = document.cookie.match(/(?:^|; )tz=([^;]*)/);
    if (!m || decodeURIComponent(m[1]) !== tz) {
      document.cookie = "tz=" + encodeURIComponent(tz) + "; Path=/; Max-Age=31536000; SameSite=Strict" +
        (location.protocol === "https:" ? "; Secure" : "");
      // The zone just changed (first visit, or after a flight): a page
      // drawn with the old one may show the wrong "today", so draw it
      // again, once. Only GET pages carry data-tz.
      var drawn = document.documentElement.dataset.tz;
      if (drawn !== undefined && drawn !== tz && /(?:^|; )tz=/.test(document.cookie)) {
        location.reload();
      }
    }
  }
  if ("serviceWorker" in navigator) {
    navigator.serviceWorker.register("/sw.js");
  }
})();
