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
  openViewerModal({
    kind: fileKind(filename, file.mime_type),
    name: filename,
    size: Number(file.size) || 0,
    url,
    mime: file.mime_type || "",
  });
}
