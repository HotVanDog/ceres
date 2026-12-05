"use strict";

/* =====================================================================
   In-page file viewer (glass popup). One window for every file type:

     image      large image, zoom / fit / rotate, arrows between the images
                of one message
     pdf        the browser's own PDF viewer inside the popup
     markdown   Preview | Source | Split
     code/text  syntax highlighted source with line numbers
     other      type icon with name and size

   The header always carries the file name, a meta line, Download and Close
   (copy for text files). Esc, the backdrop and the X close it.
   Depends on util.js (el, icons, formatFileSize, escapeHtml) and render.js
   (renderMarkdownInto, showError).
   ===================================================================== */

const VIEWER_TEXT_LIMIT = 2 << 20; // 2 MiB of text is plenty to read

const VIEWER_ICONS = {
  download: '<path d="M12 4v11M7.5 11L12 15.5 16.5 11M5 20h14"/>',
  close: '<path d="M6 6l12 12M18 6L6 18"/>',
  copy: '<rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15V5a2 2 0 012-2h8"/>',
  prev: '<path d="M14 6l-6 6 6 6"/>',
  next: '<path d="M10 6l6 6-6 6"/>',
  minus: '<path d="M5 12h14"/>',
  plus: '<path d="M12 5v14M5 12h14"/>',
  fit: '<path d="M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5"/>',
  rotate: '<path d="M4 12a8 8 0 018-8 8 8 0 016 2.7L20 9M20 4v5h-5"/>',
};
const VIEWER_LANGS = {
  go: "go", js: "javascript", mjs: "javascript", ts: "typescript", tsx: "typescript", jsx: "javascript",
  py: "python", rb: "ruby", rs: "rust", java: "java", kt: "kotlin", c: "c", cc: "cpp", cpp: "cpp", h: "c", hpp: "cpp",
  cs: "csharp", php: "php", sh: "bash", bash: "bash", zsh: "bash", ps1: "powershell", json: "json", yaml: "yaml", yml: "yaml",
  toml: "ini", ini: "ini", html: "xml", htm: "xml", xml: "xml", css: "css", scss: "scss", sql: "sql", lua: "lua", swift: "swift",
  md: "markdown", markdown: "markdown", dockerfile: "dockerfile",
};

let viewerState = null;

function viewerIcon(name, size = 18, width = 1.8) {
  return `<svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="${width}" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${VIEWER_ICONS[name]}</svg>`;
}

function viewerButton(icon, label, className, onClick) {
  const b = el("button", "viewer-btn glow" + (className ? " " + className : ""));
  b.type = "button";
  b.title = label;
  b.setAttribute("aria-label", label);
  b.innerHTML = viewerIcon(icon);
  b.addEventListener("click", onClick);
  return b;
}

function closeViewer() {
  const state = viewerState;
  if (!state) return;
  viewerState = null;
  document.removeEventListener("keydown", state.onKey, true);
  for (const url of state.blobUrls) URL.revokeObjectURL(url);
  const overlay = state.overlay;
  overlay.classList.add("closing");
  window.setTimeout(() => overlay.remove(), 160);
  if (state.opener && state.opener.focus) state.opener.focus({ preventScroll: true });
}

function viewerMeta(opts, extra) {
  const parts = [];
  if (opts.size) parts.push(formatFileSize(opts.size));
  if (extra) parts.push(extra);
  return parts.join("  ·  ");
}

function downloadViewerFile(opts, state) {
  const link = el("a");
  link.href = state.src || opts.url;
  link.download = opts.name;
  link.style.display = "none";
  document.body.appendChild(link);
  link.click();
  window.setTimeout(() => link.remove(), 1000);
}

async function fetchViewerBlob(url) {
  const response = await fetch(url, { credentials: "same-origin" });
  if (!response.ok) throw new Error(`HTTP ${response.status}`);
  return response.blob();
}

async function fetchViewerText(url) {
  const blob = await fetchViewerBlob(url);
  const slice = blob.size > VIEWER_TEXT_LIMIT ? blob.slice(0, VIEWER_TEXT_LIMIT) : blob;
  return { text: await slice.text(), truncated: blob.size > VIEWER_TEXT_LIMIT };
}

function viewerMessage(body, text) {
  body.replaceChildren(el("div", "viewer-message", text));
}

/* ---------- renderers ---------- */

function renderViewerImage(state, opts, body, head) {
  const items = opts.items && opts.items.length > 1 ? opts.items : null;
  let index = opts.index || 0;
  let zoom = 1, rotation = 0;
  const stage = el("div", "viewer-stage");
  const img = el("img", "viewer-image");
  img.alt = opts.name;
  img.draggable = false;
  stage.appendChild(img);
  body.appendChild(stage);

  const apply = () => {
    img.style.transform = rotation ? `rotate(${rotation}deg)` : "";
    if (zoom === 1) { img.style.maxWidth = ""; img.style.maxHeight = ""; img.style.width = ""; }
    else { img.style.maxWidth = "none"; img.style.maxHeight = "none"; img.style.width = Math.round(img.naturalWidth * zoom) + "px"; }
    zoomLabel.textContent = Math.round(zoom * 100) + " %";
  };
  const source = (i) => {
    const item = items ? items[i] : null;
    return item ? `data:${item.mime_type || "image/png"};base64,${item.base64}` : opts.src;
  };
  const show = (i) => {
    index = (i + (items ? items.length : 1)) % (items ? items.length : 1);
    zoom = 1; rotation = 0;
    img.src = source(index);
    state.src = img.src;
    counter.textContent = items ? `${index + 1} / ${items.length}` : "";
    counter.hidden = !items;
    stage.scrollTo(0, 0);
    apply();
  };

  const bar = el("div", "viewer-toolbar viewer-floating");
  const zoomLabel = el("span", "viewer-zoom", "100 %");
  const step = (f) => { zoom = Math.min(6, Math.max(0.25, zoom * f)); apply(); };
  bar.append(
    viewerButton("minus", "Zoom out", "", () => step(1 / 1.25)),
    zoomLabel,
    viewerButton("plus", "Zoom in", "", () => step(1.25)),
    el("span", "viewer-sep"),
    viewerButton("fit", "Fit to window", "", () => { zoom = 1; apply(); stage.scrollTo(0, 0); }),
    viewerButton("rotate", "Rotate", "", () => { rotation = (rotation + 90) % 360; apply(); }),
  );
  const counter = el("div", "viewer-counter viewer-floating");
  body.append(bar, counter);
  if (items) {
    const prev = viewerButton("prev", "Previous image", "viewer-arrow viewer-arrow-prev", () => show(index - 1));
    const next = viewerButton("next", "Next image", "viewer-arrow viewer-arrow-next", () => show(index + 1));
    body.append(prev, next);
    state.keys["ArrowLeft"] = () => show(index - 1);
    state.keys["ArrowRight"] = () => show(index + 1);
  }
  state.keys["+"] = () => step(1.25);
  state.keys["="] = () => step(1.25);
  state.keys["-"] = () => step(1 / 1.25);
  state.keys["0"] = () => { zoom = 1; apply(); };
  img.addEventListener("load", apply);
  stage.addEventListener("wheel", (event) => {
    if (!(event.ctrlKey || event.metaKey)) return;
    event.preventDefault();
    step(event.deltaY < 0 ? 1.1 : 1 / 1.1);
  }, { passive: false });
  show(index);
  head.meta.textContent = viewerMeta(opts, opts.mime ? opts.mime.replace("image/", "").toUpperCase() : "Image");
}

async function renderViewerPdf(state, opts, body, head) {
  viewerMessage(body, "Loading…");
  try {
    const blob = await fetchViewerBlob(opts.url);
    const url = URL.createObjectURL(new Blob([blob], { type: "application/pdf" }));
    state.blobUrls.push(url);
    state.src = url;
    const frame = el("iframe", "viewer-pdf");
    frame.src = url;
    frame.title = opts.name;
    body.replaceChildren(frame);
    head.meta.textContent = viewerMeta(opts, "PDF document");
  } catch (err) {
    viewerMessage(body, `Could not load the file (${err.message}).`);
  }
}

function highlightViewerText(text, ext) {
  const lang = VIEWER_LANGS[ext];
  try {
    if (window.hljs && lang && window.hljs.getLanguage(lang)) return window.hljs.highlight(text, { language: lang, ignoreIllegals: true }).value;
  } catch (err) { /* fall through to plain text */ }
  return escapeHtml(text);
}

function buildViewerCode(text, ext) {
  const lines = text.split("\n");
  if (lines.length > 1 && lines[lines.length - 1] === "") lines.pop();
  const wrap = el("div", "viewer-code");
  const gutter = el("div", "viewer-gutter", lines.map((_, i) => i + 1).join("\n"));
  const pre = el("pre", "viewer-pre");
  const code = el("code", "hljs");
  code.innerHTML = highlightViewerText(lines.join("\n"), ext);
  pre.appendChild(code);
  wrap.append(gutter, pre);
  return { node: wrap, lineCount: lines.length };
}

async function renderViewerCode(state, opts, body, head, ext) {
  viewerMessage(body, "Loading…");
  try {
    const { text, truncated } = await fetchViewerText(opts.url);
    state.text = text;
    const built = buildViewerCode(text, ext);
    const scroller = el("div", "viewer-scroll");
    scroller.appendChild(built.node);
    const status = el("div", "viewer-status");
    status.append(el("span", "", VIEWER_LANGS[ext] ? VIEWER_LANGS[ext][0].toUpperCase() + VIEWER_LANGS[ext].slice(1) : "Text"), el("span", "", "UTF-8"), el("span", "", `${built.lineCount} lines`));
    if (truncated) status.append(el("span", "", "truncated"));
    body.replaceChildren(scroller);
    body.parentElement.appendChild(status);
    head.meta.textContent = viewerMeta(opts, `${built.lineCount} lines`);
    head.addCopy();
  } catch (err) {
    viewerMessage(body, `Could not load the file (${err.message}).`);
  }
}

async function renderViewerMarkdown(state, opts, body, head) {
  viewerMessage(body, "Loading…");
  try {
    const { text } = await fetchViewerText(opts.url);
    state.text = text;
    const sourcePane = el("div", "viewer-pane viewer-pane-source viewer-scroll");
    sourcePane.appendChild(buildViewerCode(text, "md").node);
    const previewPane = el("div", "viewer-pane viewer-pane-preview viewer-scroll");
    const rendered = el("div", "md-content viewer-md");
    renderMarkdownInto(rendered, text, true);
    previewPane.appendChild(rendered);
    const split = el("div", "viewer-split");
    split.append(sourcePane, previewPane);
    body.replaceChildren(split);

    const seg = el("div", "viewer-seg");
    const set = (mode) => {
      split.dataset.mode = mode;
      for (const b of seg.children) b.classList.toggle("on", b.dataset.mode === mode);
    };
    for (const [mode, label] of [["preview", "Preview"], ["source", "Source"], ["split", "Split"]]) {
      const b = el("button", "viewer-seg-btn", label);
      b.type = "button";
      b.dataset.mode = mode;
      b.addEventListener("click", () => set(mode));
      seg.appendChild(b);
    }
    head.center.appendChild(seg);
    set("split");
    head.meta.textContent = viewerMeta(opts, "Markdown");
    head.addCopy();
  } catch (err) {
    viewerMessage(body, `Could not load the file (${err.message}).`);
  }
}

function renderViewerGeneric(state, opts, body, head, kind) {
  const card = el("div", "viewer-generic");
  const icon = el("div", "viewer-generic-icon");
  icon.innerHTML = fileTypeIcon(kind, 112);
  card.append(icon, el("div", "viewer-generic-name", opts.name), el("div", "viewer-generic-size", formatFileSize(opts.size)));
  body.appendChild(card);
  head.meta.textContent = viewerMeta(opts, "");
}

/* ---------- entry point ---------- */

function openViewerModal(opts) {
  if (viewerState) closeViewer();
  const ext = fileExtension(opts.name);
  let kind = opts.kind || fileKind(opts.name, opts.mime);
  if (kind === "doc" && (ext === "md" || ext === "markdown")) kind = "markdown";
  else if (kind === "doc" && ["txt", "log"].includes(ext)) kind = "text";
  else if (kind === "doc") kind = "generic";

  const overlay = el("div", "viewer-overlay");
  const win = el("div", `viewer glass viewer-${kind}`);
  win.setAttribute("role", "dialog");
  win.setAttribute("aria-modal", "true");
  win.setAttribute("aria-label", opts.name);
  win.addEventListener("click", (e) => e.stopPropagation());

  const state = { overlay, blobUrls: [], keys: {}, src: opts.src || "", text: "", opener: document.activeElement };
  viewerState = state;

  const header = el("header", "viewer-head");
  const icon = el("span", "viewer-file-icon");
  icon.innerHTML = fileTypeIcon(kind === "markdown" || kind === "text" ? "doc" : kind, 24);
  const titles = el("div", "viewer-titles");
  const title = el("div", "viewer-title", opts.name);
  const meta = el("div", "viewer-meta", viewerMeta(opts, ""));
  titles.append(title, meta);
  const center = el("div", "viewer-center");
  const actions = el("div", "viewer-actions");
  const head = {
    meta, center,
    addCopy() {
      actions.prepend(viewerButton("copy", "Copy text", "", async () => {
        try { await navigator.clipboard.writeText(state.text); } catch (err) { copyToClipboard(state.text); }
        showToast("Copied");
      }));
    },
  };
  actions.append(
    viewerButton("download", "Download", "", () => downloadViewerFile(opts, state)),
    viewerButton("close", "Close", "viewer-close", closeViewer),
  );
  header.append(icon, titles, center, actions);

  const body = el("div", "viewer-body");
  win.append(header, body);
  overlay.appendChild(win);
  overlay.addEventListener("click", closeViewer);
  document.body.appendChild(overlay);

  state.onKey = (event) => {
    if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); closeViewer(); return; }
    const handler = state.keys[event.key];
    if (handler && !event.ctrlKey && !event.metaKey && !event.altKey) { event.preventDefault(); handler(); }
  };
  document.addEventListener("keydown", state.onKey, true);

  if (kind === "image") renderViewerImage(state, opts, body, head);
  else if (kind === "pdf") renderViewerPdf(state, opts, body, head);
  else if (kind === "markdown") renderViewerMarkdown(state, opts, body, head);
  else if (kind === "code" || kind === "text") renderViewerCode(state, opts, body, head, ext);
  else renderViewerGeneric(state, opts, body, head, kind);

  const closeBtn = header.querySelector(".viewer-close");
  if (closeBtn) closeBtn.focus({ preventScroll: true });
}
