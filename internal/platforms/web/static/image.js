"use strict";

/* =====================================================================
   Everything image-related: picking and staging files in the composer,
   rendering them in chat, and the full-size viewer.

   Images travel as raw base64 (like Discord attachments) and are stored in
   history.Image, so the browser can rebuild a data URL at any time without
   asking the server. Depends on util.js for el/state and on render.js for
   showError; sendMessage is resolved at call time from connection.js.
   ===================================================================== */

const MAX_IMAGE_BYTES = 20 << 20; // 20 MiB per image

/* ---------- composer: pick, stage, remove ---------- */

// Only opens the native file picker; the change handler below does the work.
function openFilePicker() {
  const input = document.getElementById("file-input");
  if (input) input.click();
}

// A FileReader data URL is "data:<mime>;base64,<payload>". Strip the prefix so
// the server receives the same raw base64 string Discord sends for attachments.
function readImage(file) {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => {
      const dataUrl = String(reader.result || "");
      const comma = dataUrl.indexOf(",");
      if (comma < 0) {
        reject(new Error("could not read image"));
        return;
      }
      const match = /^data:([^;]+);base64$/.exec(dataUrl.slice(0, comma));
      resolve({
        base64: dataUrl.slice(comma + 1),
        mime_type: match ? match[1] : file.type,
      });
    };
    reader.onerror = () => reject(new Error("could not read image"));
    reader.readAsDataURL(file);
  });
}

function makeRemoveButton(onClick, title) {
  const remove = el("button", "attachment-remove");
  remove.type = "button";
  remove.title = title;
  remove.innerHTML = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round"><path d="M6 6l12 12M18 6L6 18"/></svg>`;
  remove.addEventListener("click", (event) => {
    event.stopPropagation();
    if (sending) return;
    onClick();
  });
  return remove;
}

// Staged attachments are tiles: images show their thumbnail, other files a thin
// type icon. The row scrolls sideways when there are many.
function makeTile(kind, name, size, thumbSrc, onRemove, removeTitle, onOpen) {
  const tile = el("div", "file-tile glow");
  tile.title = onOpen ? name + " · Click to preview" : name;
  if (onOpen) {
    tile.classList.add("is-openable");
    tile.tabIndex = 0;
    tile.setAttribute("role", "button");
    tile.addEventListener("click", onOpen);
    tile.addEventListener("keydown", (event) => {
      if (event.target !== tile) return;
      if (event.key === "Enter" || event.key === " ") { event.preventDefault(); onOpen(); }
    });
  }
  const preview = el("div", "file-tile-preview");
  if (thumbSrc) {
    const thumb = el("img", "file-tile-thumb");
    thumb.alt = "";
    thumb.src = thumbSrc;
    preview.appendChild(thumb);
  } else {
    preview.innerHTML = fileTypeIcon(kind, 54);
  }
  tile.append(preview, el("div", "file-tile-name", name), el("div", "file-tile-size", size), makeRemoveButton(onRemove, removeTitle));
  return tile;
}

function updateTrayEdges(tray) {
  const max = tray.scrollWidth - tray.clientWidth;
  tray.classList.toggle("can-left", tray.scrollLeft > 2);
  tray.classList.toggle("can-right", max > 2 && tray.scrollLeft < max - 2);
}

function bindTray(tray) {
  if (tray._trayBound) return;
  tray._trayBound = true;
  tray.addEventListener("scroll", () => updateTrayEdges(tray), { passive: true });
  window.addEventListener("resize", () => updateTrayEdges(tray));
  // a vertical mouse wheel scrolls the row sideways while the pointer is over it
  tray.addEventListener("wheel", (event) => {
    if (tray.scrollWidth <= tray.clientWidth) return;
    if (Math.abs(event.deltaY) <= Math.abs(event.deltaX)) return;
    event.preventDefault();
    tray.scrollLeft += event.deltaY;
  }, { passive: false });
}

// Preview of a file that is still in the composer. The viewer reads it from a temporary
// blob URL, which it revokes when it closes.
function previewStagedFile(file) {
  const url = URL.createObjectURL(file);
  openViewerModal({ name: file.name, size: file.size, mime: file.type, url, src: url, ownedUrl: url });
}

function renderStagedAttachments() {
  const container = document.getElementById("attachment-previews");
  if (!container) return;
  const previousCount = container.children.length;
  container.replaceChildren();
  stagedImages.forEach((img, index) => {
    container.appendChild(makeTile("image", "image", "", `data:${img.mime_type || "image/png"};base64,${img.base64}`, () => {
      stagedImages.splice(index, 1);
      renderStagedAttachments();
    }, "Remove image", () => openImageViewer(img, stagedImages.slice(), index)));
  });
  stagedFiles.forEach((file, index) => {
    const kind = fileKind(file.name, file.type);
    const thumb = kind === "image" ? URL.createObjectURL(file) : "";
    container.appendChild(makeTile(kind, file.name, formatFileSize(file.size), thumb, () => {
      if (thumb) URL.revokeObjectURL(thumb);
      stagedFiles.splice(index, 1);
      renderStagedAttachments();
    }, "Remove file", () => previewStagedFile(file)));
  });
  container.classList.toggle("hidden", stagedImages.length === 0 && stagedFiles.length === 0);
  bindTray(container);
  // newly added files scroll into view
  if (container.children.length > previousCount) container.scrollLeft = container.scrollWidth;
  updateTrayEdges(container);
}

const fileInput = document.getElementById("file-input");
fileInput.addEventListener("change", async () => {
  const files = Array.from(fileInput.files || []);
  fileInput.value = ""; // allow picking the same file again
  if (files.length === 0 || sending) return;

  for (const file of files) {
    // With image mode off the agent stores images as artifacts, so stage them
    // as plain files here: no base64 round-trip and no image size limit.
    if (file.type.startsWith("image/") && imageMode) {
      if (file.size > MAX_IMAGE_BYTES) {
        showError(`${file.name} is too large (max ${MAX_IMAGE_BYTES / (1024 * 1024)} MB).`);
        continue;
      }
      try {
        stagedImages.push(await readImage(file));
      } catch (err) {
        showError(`Could not read ${file.name}: ${err.message}`);
      }
    } else {
      // Ordinary files keep their File handle; sendMessage streams them into
      // the artifact store instead of base64-buffering them in the browser.
      stagedFiles.push(file);
    }
  }
  renderStagedAttachments();
});

/* ---------- chat: thumbnails and full-size viewer ---------- */

function base64ToBlob(base64, mimeType) {
  const binary = window.atob(base64);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
  return new Blob([bytes], { type: mimeType || "image/png" });
}

function imageFilename(img) {
  const mimeType = img.mime_type || "image/png";
  const ext = (mimeType.split("/")[1] || "png").split(";")[0];
  return "image." + ext;
}

// Shift-click downloads straight away, like clicking a file link with a
// modifier key opens the download directly instead of its viewer popup.
function downloadImage(img) {
  const blob = base64ToBlob(img.base64, img.mime_type || "image/png");
  const url = URL.createObjectURL(blob);
  const link = el("a");
  link.href = url;
  link.download = imageFilename(img);
  link.style.display = "none";
  document.body.appendChild(link);
  link.click();
  // Keep the anchor mounted until the browser has picked up the download.
  window.setTimeout(() => {
    link.remove();
    URL.revokeObjectURL(url);
  }, 5000);
}

// Opens the in-page viewer (viewer.js). The data URL needs no blob bookkeeping.
function openImageViewer(img, items, index) {
  const mimeType = img.mime_type || "image/png";
  openViewerModal({
    kind: "image",
    name: imageFilename(img),
    size: Math.floor((img.base64.length * 3) / 4),
    src: `data:${mimeType};base64,${img.base64}`,
    mime: mimeType,
    items: items || null,
    index: index || 0,
  });
}

function makeImage(img, items, index) {
  const node = el("img", "chat-image");
  node.alt = "attachment";
  node.title = "Click to view · Shift-click to download";
  node.src = `data:${img.mime_type || "image/png"};base64,${img.base64}`;
  node.draggable = false;
  node.addEventListener("click", (event) => {
    if (event.shiftKey || event.ctrlKey || event.metaKey || event.altKey) {
      event.preventDefault();
      downloadImage(img);
      return;
    }
    openImageViewer(img, items, index);
  });
  return node;
}

// Images belong to a user prompt but must not sit inside the text
// bubble: put them first in the user column, before the text and the time.
function appendUserImages(row, images) {
  const bodyCol = row.querySelector(".msg-body");
  if (!bodyCol || images.length === 0) return;
  const anchor = bodyCol.querySelector(".msg-bubble");
  const wrap = el("div", "user-images");
  images.forEach((img, index) => {
    const holder = el("div", "user-image");
    holder.appendChild(makeImage(img, images, index));
    wrap.appendChild(holder);
  });
  if (anchor) bodyCol.insertBefore(wrap, anchor);
  else bodyCol.appendChild(wrap);
}
