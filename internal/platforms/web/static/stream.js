"use strict";

/* =====================================================================
   Streaming lifecycle and snapshot/delta application.

   Reparse the whole partial text, throttle via rAF, freeze finished messages
   and never touch them again. Depends on render.js for the DOM builders and
   util.js for state and UI primitives.
   ===================================================================== */

function nearBottom() {
  return chat.scrollHeight - chat.scrollTop - chat.clientHeight < 80;
}

function shouldAutoScroll() {
  if (Date.now() < scrollLockUntil) return false;
  return nearBottom();
}

function scrollToBottom() {
  chat.scrollTop = chat.scrollHeight;
}

const SCROLL_LOCK_MS = 1000;

chat.addEventListener("wheel", (event) => {
  if (event.deltaY < 0 && nearBottom()) scrollLockUntil = Date.now() + SCROLL_LOCK_MS;
}, { passive: true });

chat.addEventListener("touchstart", (event) => {
  if (event.touches.length === 1) chat._touchY = event.touches[0].clientY;
}, { passive: true });

chat.addEventListener("touchmove", (event) => {
  if (event.touches.length !== 1) return;
  const y = event.touches[0].clientY;
  if (typeof chat._touchY === "number" && y > chat._touchY && nearBottom()) scrollLockUntil = Date.now() + SCROLL_LOCK_MS;
  chat._touchY = y;
}, { passive: true });

let lastScrollTop = 0;
chat.addEventListener("scroll", () => {
  const scrollingDown = chat.scrollTop > lastScrollTop;
  lastScrollTop = chat.scrollTop;
  if (scrollLockUntil && scrollingDown && nearBottom()) scrollLockUntil = 0;
}, { passive: true });

function startStream(type) {
  streamType = type;
  const message = makeMessage(ENTRY[type] || "assistant", type);
  streamBubble = message.body;
  streamBubble.closest(".msg-row").classList.add("streaming");
  rawMarkdown = "";
}

function finalizeStream() {
  if (!streamBubble) return;
  if (renderFrame) {
    cancelAnimationFrame(renderFrame);
    renderFrame = 0;
  }
  const stick = shouldAutoScroll();
  renderMarkdownInto(streamBubble, rawMarkdown, true, streamType === ENTRY_TYPE.USER);
  const row = streamBubble.closest(".msg-row");
  if (row) {
    if (streamType === ENTRY_TYPE.USER) row.dataset.userText = rawMarkdown;
    row.classList.remove("streaming");
    stampMessageTime(row, Date.now());
  }
  if (stick) scrollToBottom();
  streamBubble = null;
  streamType = null;
  rawMarkdown = "";
}

function scheduleStreamRender() {
  if (renderFrame) return;
  renderFrame = requestAnimationFrame(() => {
    renderFrame = 0;
    if (!streamBubble) return;
    const stick = shouldAutoScroll();
    renderMarkdownInto(streamBubble, rawMarkdown, true, streamType === ENTRY_TYPE.USER);
    if (stick) scrollToBottom();
  });
}

// Tool results are rendered into the card that the tool call already created,
// so frozenBubble returns an element that is mounted already. appendChild would
// move that card to the end of the chat - past a file bubble that arrived
// between call and result. Mount only rows that are not in the DOM yet.
function mountFrozen(bubble) {
  if (bubble && bubble.parentElement !== chatInner) chatInner.appendChild(bubble);
}

// Route one entry to the right renderer. Snapshots replay several entries at
// once and render once at the end (schedule=false); live deltas queue an
// incremental render (schedule=true).
function applyEntry(entry, schedule) {
  if (hasAttachments(entry)) {
    finalizeStream();
    mountFrozen(frozenBubble(entry));
  } else if (TEXT_TYPES.has(entry.type)) {
    if (streamBubble && streamType !== entry.type) finalizeStream();
    if (!streamBubble) startStream(entry.type);
    rawMarkdown += entryText(entry);
    if (entry.type === ENTRY_TYPE.USER && streamBubble) {
      const row = streamBubble.closest(".msg-row");
      if (row) row.dataset.userText = rawMarkdown;
    }
    if (schedule) scheduleStreamRender();
  } else {
    finalizeStream();
    mountFrozen(frozenBubble(entry));
  }
}

function applySnapshot(frame) {
  finalizeStream();
  resetToolBlocks();
  chatInner.replaceChildren();
  setCurrentAgent(frame.agent || "");

  for (const entry of frame.entries || []) {
    if (!showReasoning && entry.type === ENTRY_TYPE.REASONING) continue;
    mountFrozen(frozenBubble(entry));
  }

  // Tokens already streaming when the socket connected are replayed as a
  // partial message, so the view matches what other clients see.
  for (const entry of frame.partial || []) {
    if (!showReasoning && entry.type === ENTRY_TYPE.REASONING) continue;
    applyEntry(entry, false);
  }

  if (streamBubble) renderMarkdownInto(streamBubble, rawMarkdown, true, streamType === ENTRY_TYPE.USER);
  // The snapshot is the only place that builds the empty state. Rendering it
  // earlier (on load, on agent switch, on reset) made the orbit flash briefly.
  renderEmptyState();
  updateWordCount();
  if (frame.compressing) setWorkingState("compressing");
  scrollToBottom();
}

function applyDelta(entry) {
  if (!entry) return;
  if (!showReasoning && entry.type === ENTRY_TYPE.REASONING) return;
  // Live tokens mean the agent is working (also when started by a wakeup).
  // setWorkingState is idempotent, so this never restarts the animation.
  if (workingState === "idle") setWorkingState("busy");
  // Scroll down once for the first token of a message the user just sent.
  const stick = shouldAutoScroll() || (Date.now() >= scrollLockUntil && pendingOwnScroll);
  pendingOwnScroll = false;

  // A user token can carry text, images and files at once. Attachments are
  // rendered as a static bubble, never as streamed markdown text.
  applyEntry(entry, true);

  if (stick) scrollToBottom();
}
