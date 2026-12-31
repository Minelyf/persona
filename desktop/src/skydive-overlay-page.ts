// The Skydive overlay page: a local data URL with no external resources. It shows the co-pilot mode and an
// Emergency Stop action region; the preload exposes only those two fixed operations.

export const SKYDIVE_OVERLAY_HTML = `<!doctype html>
<html>
<head>
<meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'">
<title>Skydive</title>
<style>
  html, body { margin: 0; background: transparent; overflow: hidden; font-family: -apple-system, BlinkMacSystemFont, sans-serif; }
  .overlay { box-sizing: border-box; width: 320px; height: 72px; padding: 12px; display: flex; align-items: center; gap: 12px;
    border-radius: 12px; background: rgba(20, 20, 24, 0.86); color: #fff; box-shadow: 0 4px 16px rgba(0, 0, 0, 0.35); }
  .status { flex: 1; min-width: 0; }
  .title { font-size: 12px; font-weight: 600; opacity: 0.72; }
  .mode { font-size: 15px; font-weight: 600; margin-top: 2px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .phase { font-size: 12px; opacity: 0.8; margin-left: 6px; }
  button { border: 0; border-radius: 8px; padding: 10px 12px; font-size: 13px; font-weight: 700; color: #fff; background: #c62828; cursor: pointer; }
  button:active { background: #a61b1b; }
</style>
</head>
<body>
<div class="overlay" data-skydive-overlay="1">
  <div class="status">
    <div class="title" id="title">Skydive</div>
    <div class="mode"><span id="mode">Co-pilot</span><span class="phase" id="phase"></span></div>
  </div>
  <button id="emergency-stop" type="button" data-action="emergency-stop" aria-label="Emergency Stop">Emergency Stop</button>
</div>
<script>
  const stop = document.getElementById("emergency-stop");
  const region = document.querySelector(".overlay");
  const setInside = (inside) => {
    if (window.skydiveOverlayShell && typeof window.skydiveOverlayShell.actionRegion === "function") {
      window.skydiveOverlayShell.actionRegion(inside);
    }
  };
  stop.addEventListener("click", () => {
    if (window.skydiveOverlayShell && typeof window.skydiveOverlayShell.emergencyStop === "function") {
      window.skydiveOverlayShell.emergencyStop();
    }
  });
  region.addEventListener("mouseenter", () => setInside(true));
  region.addEventListener("mouseleave", () => setInside(false));
  if (window.skydiveOverlayShell && typeof window.skydiveOverlayShell.onView === "function") {
    window.skydiveOverlayShell.onView((view) => {
      if (!view) return;
      document.getElementById("title").textContent = String(view.title || "Skydive");
      document.getElementById("mode").textContent = String(view.modeLabel || "");
      document.getElementById("phase").textContent = String(view.phaseLabel || "");
      stop.textContent = String(view.emergencyStop || "Emergency Stop");
      stop.setAttribute("aria-label", String(view.emergencyStop || "Emergency Stop"));
    });
  }
</script>
</body>
</html>`;

export const SKYDIVE_OVERLAY_URL = `data:text/html;charset=utf-8,${encodeURIComponent(SKYDIVE_OVERLAY_HTML)}`;
