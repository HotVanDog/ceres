"use strict";

/* =====================================================================
   Markdown / math rendering and every DOM builder for chat messages.

   The browser renders raw history.Entry JSON itself; Go never builds HTML
   for messages. Depends on util.js (helpers, agent view) and AGENT_ICONS.
   ===================================================================== */

function escapeMathText(text) {
  return String(text).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
}

const mathExtensions = [
  {
    name: "mathBlock",
    level: "block",
    start(src) { return src.indexOf("$$"); },
    tokenizer(src) {
      const match = /^\$\$[ \t]*(?:\r?\n)?([\s\S]*?)\$\$[ \t]*(?:\r?\n|$)/.exec(src);
      if (!match) return;
      return { type: "mathBlock", raw: match[0], text: match[0] };
    },
    renderer(token) { return escapeMathText(token.text); },
  },
  {
    name: "mathInline",
    level: "inline",
    start(src) { return src.indexOf("$"); },
    tokenizer(src) {
      if (src.startsWith("$$")) return;
      const match = /^\$([^$\n]+?)\$/.exec(src);
      if (!match) return;
      return { type: "mathInline", raw: match[0], text: match[0] };
    },
    renderer(token) { return escapeMathText(token.text); },
  },
];

if (window.marked) window.marked.use({ extensions: mathExtensions });

const userMarked = (() => {
  if (!window.marked || !window.marked.Marked) return null;
  const m = new window.marked.Marked();
  m.use({ extensions: mathExtensions });
  m.use({ tokenizer: { code() { return undefined; } } });
  return m;
})();

function enhanceCodeBlocks(root) {
  for (const pre of Array.from(root.querySelectorAll("pre"))) {
    if (pre.parentElement && pre.parentElement.classList.contains("code-wrap")) continue;
    const wrap = el("div", "code-wrap");
    const head = el("div", "code-head");
    const code = pre.querySelector("code");
    const match = code && code.className.match(/language-([\w-]+)/);
    const lang = el("span", "code-lang", match ? match[1] : "code");
    const copy = el("button", "code-copy");
    copy.type = "button";
    copy.textContent = "Copy";
    copy.dataset.code = pre.textContent;
    copy.addEventListener("click", () => copyCodeBlock(copy));
    head.append(lang, copy);
    pre.replaceWith(wrap);
    wrap.append(head, pre);
  }
}

function renderMarkdownInto(node, text, highlight = true, userMessage = false) {
  const parser = userMessage && userMarked ? userMarked : window.marked;
  if (!parser || !window.DOMPurify) {
    node.textContent = text || "";
    return;
  }
  const html = window.DOMPurify.sanitize(parser.parse(text || ""));
  try {
    const target = document.createElement("div");
    target.innerHTML = html;

    if (highlight) {
      if (window.hljs) {
        for (const code of target.querySelectorAll("pre code")) window.hljs.highlightElement(code);
      }
      if (typeof window.renderMathInElement === "function") {
        window.renderMathInElement(target, {
          delimiters: [
            { left: "$$", right: "$$", display: true },
            { left: "$", right: "$", display: false },
            { left: "\\(", right: "\\)", display: false },
            { left: "\\[", right: "\\]", display: true },
          ],
          ignoredTags: ["script", "noscript", "style", "textarea", "pre", "code"],
          throwOnError: false,
        });
      }
      enhanceCodeBlocks(target);
    }

    if (typeof window.morphdom === "function") {
      window.morphdom(node, target, { childrenOnly: true });
    } else {
      node.innerHTML = target.innerHTML;
    }
  } catch (err) {
    console.error("renderMarkdownInto failed, falling back to innerHTML", err);
    node.innerHTML = html;
  }
}

function copyCodeBlock(button) {
  const text = button.dataset.code || "";
  copyToClipboard(text);
  const previous = button.textContent;
  button.textContent = "Copied";
  button.classList.add("copied");
  window.setTimeout(() => { button.textContent = previous; button.classList.remove("copied"); }, 1600);
}

function copyToClipboard(text) {
  const area = el("textarea");
  area.value = text;
  area.style.position = "fixed";
  area.style.opacity = "0";
  document.body.appendChild(area);
  area.select();
  try { document.execCommand("copy"); } catch (err) { /* optional */ }
  area.remove();
}

/* =====================================================================
   Message rows
   ===================================================================== */
function clearEmptyState() {
  const empty = document.getElementById("empty-state");
  if (empty) empty.remove();
  chat.classList.remove("is-empty");
  emptyPick = null;
}

/* ---------------------------------------------------------------------
   Empty chat: icon, greeting and a short saying (texts: greetings.js).
   The pick is cached so repeated renders do not flicker. It is rolled again
   for another agent and after the chat was filled and cleared.
   --------------------------------------------------------------------- */
let emptyPick = null;

function renderEmptyState() {
  // Rebuild on every call: the agent name may only become known
  // after /api/agents or the first snapshot arrives.
  const existing = document.getElementById("empty-state");
  const viewNow = agentView(currentAgentName);
  const signature = [currentAgentName, viewNow.icon, viewNow.description].join("|");
  // Keep the hero as it is when nothing changed: rebuilding it on every status
  // poll restarted the fade-in and the orbit.
  if (existing && existing.dataset.signature === signature && chatInner.childElementCount === 1) return;
  if (existing) existing.remove();
  if (chatInner.childElementCount > 0) {
    chat.classList.remove("is-empty");
    return;
  }

  const now = new Date();
  const view = agentView(currentAgentName);
  if (!emptyPick || emptyPick.agent !== currentAgentName) {
    emptyPick = Object.assign({ agent: currentAgentName }, pickGreeting(now));
  }

  const box = el("div", "empty-state");
  box.id = "empty-state";
  box.dataset.signature = signature;

  // Just the icon, no tile behind it, with two slowly circling rings.
  // The rings are static; only the dots on them circle, and the pointer
  // (see app.js) lightly brightens the arc nearest to it.
  const orbit = el("div", "empty-orbit");
  orbit.innerHTML =
    '<span class="orbit-ring ring-a"></span><span class="orbit-ring ring-b"></span>' +
    '<span class="orbit-nudge"><span class="orbit-track track-a"><span class="orbit-dot"></span>' +
    '<svg class="orbit-sat" width="44" height="18" viewBox="0 0 44 18" fill="none" stroke="currentColor" stroke-width="1.1" stroke-linejoin="round" stroke-linecap="round" aria-hidden="true"><rect x="1" y="4" width="14" height="10" rx="1"/><path d="M8 4v10M1 9h14"/><rect x="29" y="4" width="14" height="10" rx="1"/><path d="M36 4v10M29 9h14"/><path d="M15 9h4M25 9h4"/><rect x="19" y="5.5" width="6" height="7" rx="1.3"/></svg></span></span>' +
    '<span class="orbit-nudge nudge-b"><span class="orbit-track track-b"><span class="orbit-dot dot-b"></span></span></span>' +
    '<span class="empty-disc"></span>';
  const core = el("div", "empty-core accent-moon");
  core.innerHTML = resolveAgentIcon(view.icon, view.name);
  orbit.appendChild(core);
  box.appendChild(orbit);

  box.appendChild(el("h2", "empty-greeting", emptyPick.title));
  if (emptyPick.sub) box.appendChild(el("p", "empty-quip", emptyPick.sub));
  const who = [currentAgentName, view.description].filter(Boolean).join(" · ");
  if (who) box.appendChild(el("p", "empty-agent", who));
  box.appendChild(el("p", "empty-date", now.toLocaleDateString(GREETING_LOCALE, { weekday: "long", day: "numeric", month: "long" })));
  chatInner.appendChild(box);
  chat.classList.add("is-empty");
}

// Consecutive tool calls (and their results) share one collapsible block.
// A normal chat message closes the group, so the next call starts a fresh one.
let toolGroup = null;

function resetToolBlocks() {
  toolBlocks.clear();
  toolGroup = null;
  lastToolBlock = null;
}

function closeToolGroup() {
  toolGroup = null;
}

function makeToolBlock(name, callId) {
  const toolName = name || "tool";

  // Extend the active group instead of adding another row.
  if (toolGroup) {
    toolGroup.names.push(toolName);
    toolGroup.toolName.textContent = toolGroup.names.join(", ");
    toolGroup.pending++;
    if (callId) {
      toolBlocks.set(callId, toolGroup);
      toolGroup.callNames.set(callId, toolName);
    }
    lastToolBlock = toolGroup;
    return toolGroup;
  }

  clearEmptyState();

  const row = el("div", "msg-row tool");
  const details = el("details", "tool-details");
  const summary = el("summary", "tool-summary");
  summary.innerHTML = `<svg class="tool-chevron" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M9 18l6-6-6-6"/></svg>`;

  const label = el("span", "tool-label");
  const labelText = document.createTextNode("calling tool ");
  label.append(labelText);
  const nameEl = el("span", "tool-name");
  nameEl.textContent = toolName;
  label.appendChild(nameEl);

  const status = el("span", "tool-status");
  status.textContent = "running";
  status.classList.add("running");
  details.dataset.state = "running";
  summary.append(label, status);

  const body = el("div", "tool-body");
  details.append(summary, body);
  row.appendChild(details);
  chatInner.appendChild(row);

  const block = {
    row, details, body, status, labelText,
    toolName: nameEl,
    names: [toolName],
    callNames: new Map(),
    calls: new Map(),
    callSeq: 0,
    seenResults: new Set(),
    pending: 1,
  };
  if (callId) {
    toolBlocks.set(callId, block);
    block.callNames.set(callId, toolName);
  }
  toolGroup = block;
  lastToolBlock = block;
  return block;
}

// Arguments and results of the same call live in one .tool-call-group. The
// dashed divider is inserted only when both are present, so an unfinished call
// does not show a dangling separator.
function addToolSection(block, base, content, toolName, callId) {
  const key = callId || ("#" + block.callSeq++);
  let call = block.calls.get(key);
  if (!call) {
    const node = el("div", "tool-call-group");
    block.body.appendChild(node);
    call = { node, hasArguments: false };
    block.calls.set(key, call);
  }

  if (base === "Result" && call.hasArguments) {
    const split = el("div", "tool-split");
    call.node.appendChild(split);
  }

  const section = el("div", "tool-section");
  const label = el("div", "tool-section-label");
  const nameEl = el("span", "tool-call-label-name", toolName || "tool");
  label.append(nameEl, " " + base.toLowerCase());
  const pre = el("pre", "tool-pre");
  pre.textContent = content || "";
  section.append(label, pre);
  call.node.appendChild(section);
  if (base === "Arguments") call.hasArguments = true;
}

function makeMessage(role, type, timestamp) {
  // A regular message ends a run of tool calls; the next call starts a new card.
  closeToolGroup();
  clearEmptyState();
  const timeLabel = formatTime(timestamp);

  if (role === "error") {
    const row = el("div", "msg-error");
    chatInner.appendChild(row);
    return { row, body: row };
  }

  if (role === "user") {
    // Dark bubble on the right, time below it (shown on hover).
    const row = el("div", "msg-row user");
    const col = el("div", "msg-body user-col");
    const bubble = el("div", "msg-bubble user-bubble md-content");
    col.appendChild(bubble);
    if (timeLabel) col.appendChild(el("div", "user-time", timeLabel));
    row.appendChild(col);
    chatInner.appendChild(row);
    return { row, body: bubble };
  }

  const isReasoning = role === "reasoning";
  const row = el("div", "msg-row " + (isReasoning ? "reasoning" : "agent"));

  const bodyCol = el("div", "msg-body");
  const meta = el("div", "msg-meta");
  const author = el("span", "msg-author");
  author.textContent = isReasoning ? "Reasoning" : "Response";
  meta.appendChild(author);
  if (timeLabel) meta.appendChild(el("span", "msg-time", timeLabel));
  const bubble = el("div", "msg-bubble md-content");
  bodyCol.append(meta, bubble);
  row.appendChild(bodyCol);
  chatInner.appendChild(row);
  return { row, body: bubble };
}

function entryText(entry) {
  if (entry.type !== ENTRY_TYPE.REASONING || !entry.reasoning) return entry.text || "";
  const r = entry.reasoning;
  return [...(r.summary || []), ...(r.content || [])].join("");
}

// File links sit next to the images in the user column, ahead of the text.
function appendUserFiles(row, files) {
  const bodyCol = row.querySelector(".msg-body");
  if (!bodyCol || files.length === 0) return;
  const anchor = bodyCol.querySelector(".msg-bubble");
  const wrap = el("div", "user-files");
  const agent = encodeURIComponent(selectedAgent || currentAgentName || "");
  for (const file of files) {
    const filename = file.filename || file.token || "file";
    const url = `/download/${agent}/${encodeURIComponent(file.token || "")}` +
      `?name=${encodeURIComponent(filename)}&size=${encodeURIComponent(String(file.size || 0))}`;
    const link = el("a", "file-link");
    link.href = url;
    link.title = "View file";
    link.addEventListener("click", (event) => {
      if (event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
      event.preventDefault();
      openFileViewer(file, url);
    });

    const icon = el("span", "file-icon");
    icon.innerHTML = fileTypeIcon(fileKind(filename, file.mime_type), 34);
    const info = el("span", "file-info");
    info.append(
      el("span", "file-name", filename),
      el("span", "file-size", formatFileSize(file.size)),
    );
    link.append(icon, info);
    wrap.appendChild(link);
  }
  if (anchor) bodyCol.insertBefore(wrap, anchor);
  else bodyCol.appendChild(wrap);
}

function frozenBubble(entry) {
  const text = entryText(entry);
  const images = entry.images || [];
  const files = entry.files || [];
  if (!text && images.length === 0 && files.length === 0 &&
      entry.type !== ENTRY_TYPE.TOOL_CALL && entry.type !== ENTRY_TYPE.TOOL_RESULT) return null;

  if (entry.type === ENTRY_TYPE.TOOL_CALL) { // tool call: add it to the current tool group
    const call = entry.tool_call || {};
    const name = call.name || "tool";
    const block = makeToolBlock(name, call.call_id);
    addToolSection(block, "Arguments", call.arguments || "", name, call.call_id);
    return block.row;
  }

  if (entry.type === ENTRY_TYPE.TOOL_RESULT) { // tool result: attach to the matching call block
    const result = entry.tool_result || {};
    let block = toolBlocks.get(result.call_id) || lastToolBlock;
    if (!block) block = makeToolBlock("result", result.call_id);
    const name = block.callNames.get(result.call_id) || "tool";
    addToolSection(block, "Result", result.output || "", name, result.call_id);
    if (!block.seenResults.has(result.call_id)) {
      block.seenResults.add(result.call_id);
      block.pending--;
    }
    if (block.pending <= 0) {
      block.status.textContent = "done";
      block.status.classList.remove("running");
      block.status.classList.add("done");
      block.details.dataset.state = "done";
      block.labelText.textContent = "called tool ";
    }
    return block.row;
  }

  const role = ENTRY[entry.type] || "unknown";
  const message = makeMessage(role, entry.type, entry.timestamp);

  switch (entry.type) {
    case ENTRY_TYPE.USER:
      message.row.dataset.userText = text || "";
      if (text) {
        renderMarkdownInto(message.body, text, true, true);
      } else {
        message.body.remove();
      }
      appendUserImages(message.row, images);
      appendUserFiles(message.row, files);
      break;
    case ENTRY_TYPE.ASSISTANT:
    case ENTRY_TYPE.REASONING:
      renderMarkdownInto(message.body, text);
      break;
    default:
      message.body.textContent = text;
  }
  return message.row;
}

/* =====================================================================
   Errors and command results (not stored history entries)
   ===================================================================== */
function showError(message) {
  closeToolGroup();
  const row = el("div", "msg-error");
  row.textContent = message || "Unknown error";
  chatInner.appendChild(row);
  scrollToBottom();
}

// Shared shell for the standalone image/file popups. Callers supply the title,
// their extra CSS and the body HTML; onClose is optional (e.g. to revoke a blob
// URL). Titles and values inserted into the HTML must already be escaped.
function openViewer(title, bodyCss, bodyHtml, onClose) {
  const viewer = window.open("", "_blank");
  if (!viewer) {
    if (onClose) onClose();
    showError("Could not open the viewer. Allow popups for this site.");
    return;
  }
  viewer.document.open();
  viewer.document.write(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>${title}</title>
<style>
  html,body{margin:0;height:100%;background:#0b0d0c;color:#d0c3c6;font-family:system-ui,sans-serif}
  .bar{display:flex;gap:10px}
  .bar a,.bar button{padding:8px 14px;border-radius:2.5px;border:1px solid transparent;background:#927418;color:#000;font:600 13px system-ui,sans-serif;text-decoration:none;cursor:pointer}
  .bar button{background:#111312;color:#d0c3c6;border-color:rgba(208,195,198,.22)}
${bodyCss}
</style></head><body>
${bodyHtml}
</body></html>`);
  viewer.document.close();
  if (onClose) {
    try { viewer.addEventListener("beforeunload", onClose); }
    catch (err) { /* the blob URL dies with the opener */ }
  }
}

function appendCommandResult(text) {
  // Commands are answered over HTTP, not by a streamed token.
  pendingOwnScroll = false;
  closeToolGroup();
  clearEmptyState();
  const row = el("div", "msg-row command");
  const col = el("div", "msg-body");
  const meta = el("div", "msg-meta");
  meta.append(
    el("span", "msg-author", "Command"),
    el("span", "msg-time", formatTime(Date.now()))
  );
  const bubble = el("div", "msg-bubble md-content");
  col.append(meta, bubble);
  row.append(col);
  chatInner.appendChild(row);

  // One single bubble with full markdown / math / code rendering.
  renderMarkdownInto(bubble, text || "");
  updateWordCount();
  scrollToBottom();
}

function appendErrorResult(text) {
  // Errors are answered as a transient, non-persisted chat blob like commands.
  pendingOwnScroll = false;
  closeToolGroup();
  clearEmptyState();
  const row = el("div", "msg-row command error");
  const col = el("div", "msg-body");
  const meta = el("div", "msg-meta");
  meta.append(el("span", "msg-author", `ERROR : ${formatTime(Date.now())}`));
  const bubble = el("div", "msg-bubble md-content");
  col.append(meta, bubble);
  row.append(col);
  chatInner.appendChild(row);

  renderMarkdownInto(bubble, text || "");
  updateWordCount();
  scrollToBottom();
}
