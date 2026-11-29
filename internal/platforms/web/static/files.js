"use strict";

/* =====================================================================
   Standalone viewer for artifacts. It mirrors the image viewer: clicking an
   attachment in chat opens a small popup with the file's name and size and a
   Download / Close button row. The download URL itself carries name and size
   as display metadata; the server only needs the token to stream the bytes.
   Depends on util.js (el helpers, icons, formatFileSize, escapeHtml) and on
   render.js for showError.
   ===================================================================== */

function openFileViewer(file, url) {
  const filename = String(file.filename || file.token || "file");
  const size = formatFileSize(file.size);
  const icon = FILE_ICON_SVG;

  openViewer(escapeHtml(filename), `
  body{display:flex;flex-direction:column;align-items:center;justify-content:center;gap:18px;padding:24px;box-sizing:border-box}
  .card{display:flex;flex-direction:column;align-items:center;gap:10px;max-width:100%}
  .icon{width:96px;height:96px;color:#b8963a;display:flex;align-items:center;justify-content:center}
  .icon svg{width:100%;height:100%}
  .name{font-size:18px;font-weight:600;overflow-wrap:anywhere;text-align:center}
  .size{font-size:13px;color:#7e7d7e}`, `
  <div class="card">
    <div class="icon">${icon}</div>
    <div class="name">${escapeHtml(filename)}</div>
    <div class="size">${escapeHtml(size)}</div>
  </div>
  <div class="bar"><a href="${escapeHtml(url)}" download="${escapeHtml(filename)}">Download</a><button onclick="window.close()">Close</button></div>`);
}
