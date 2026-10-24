"use strict";
// The app works without JavaScript; this only installs the service worker.
if ("serviceWorker" in navigator) {
  navigator.serviceWorker.register("/sw.js");
}
