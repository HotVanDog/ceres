"use strict";

/* =====================================================================
   WebSocket, REST calls and composer input handling.

   Incoming frames are dispatched to stream.js; outgoing text and staged
   images go through POST /api/message. Commands are fetched once via
   GET /api/commands and handed to the autocomplete in commands.js.
   ===================================================================== */

function redirectToLogin() {
  const next = encodeURIComponent(location.pathname + location.search);
  location.href = `/login?next=${next}`;
}

function isAuthRedirect(response) {
  if (response.status === 401) {
    redirectToLogin();
    return true;
  }
  return false;
}

function connect() {
  setConnectionState("connecting");
  const protocol = location.protocol === "https:" ? "wss:" : "ws:";
  const query = selectedAgent ? `?agent=${encodeURIComponent(selectedAgent)}` : "";
  const socket = new WebSocket(`${protocol}//${location.host}/ws${query}`);
  ws = socket;

  socket.onopen = () => {
    reconnectAttempts = 0;
    setConnectionState("connected");
    // A fresh socket means a new agent (or a reconnect). Refresh the header
    // counter right away instead of waiting for the next status poll tick.
    pollStatus();
  };
  socket.onerror = () => setConnectionState("disconnected");

  socket.onmessage = (event) => {
    let frame;
    try { frame = JSON.parse(event.data); } catch (err) { return; }

    switch (frame.type) {
      case "snapshot": applySnapshot(frame); break;
      case "delta": applyDelta(frame.entry); break;
      case "message_end":
        // A message ending is not the same as the agent being done: it may go
        // on with tool calls. Ask the server instead of flipping to idle here,
        // otherwise the working indicator flickers and its animation restarts.
        finalizeStream();
        updateWordCount();
        pollStatus();
        break;
      case "reset":
        finalizeStream();
        resetToolBlocks();
        chatInner.replaceChildren();
        setTokenCount(0);
        updateWordCount();
        break;
      case "status":
        if (frame.compressing) setWorkingState("compressing");
        break;
      case "error":
        appendErrorResult(frame.message);
        break;
    }
  };

  socket.onclose = async () => {
    setConnectionState("disconnected");

    // Switching agents closes the socket on purpose; that must not count as a
    // failed attempt and should reconnect immediately.
    if (intentionalClose) {
      intentionalClose = false;
      reconnectAttempts = 0;
      connect();
      return;
    }

    // If the server requires authentication, redirect to login instead of
    // spinning on reconnect attempts.
    try {
      const response = await fetch("/api/agents", { credentials: "same-origin" });
      if (isAuthRedirect(response)) return;
    } catch (err) {
      /* network errors fall through to reconnect logic */
    }

    // Give up after a few failures instead of flipping between states forever.
    if (reconnectAttempts >= MAX_RECONNECT_ATTEMPTS) {
      return;
    }
    reconnectAttempts++;
    window.setTimeout(connect, 1000 * reconnectAttempts);
  };
}

// Rebuild the whole chat from a fresh snapshot. Needed when a display setting
// changes which history entries are rendered (e.g. the reasoning toggle):
// skipped entries never entered the DOM, so a CSS change alone cannot bring
// them back. Closing intentionally reconnects immediately.
function reloadChat() {
  finalizeStream();
  resetToolBlocks();
  chatInner.replaceChildren();
  updateWordCount();
  intentionalClose = true;
  if (ws) ws.close();
  else connect();
}

async function handleMessageResponse(response, showResult) {
  if (isAuthRedirect(response)) throw new Error("Unauthorized");
  if (!response.ok) throw new Error(`HTTP ${response.status}`);
  if (response.status !== 204) {
    const data = await response.json();
    if (data.image_mode !== undefined) imageMode = data.image_mode !== false;
    if (data.command_result && showResult) appendCommandResult(data.command_result);
  }
}

async function postText(text, images, showResult) {
  const response = await fetch("/api/message", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ text, agent: selectedAgent, images: images || [] }),
  });
  await handleMessageResponse(response, showResult);
}

// One request carries text, images and files so they land in a single user
// entry. Images are still bounded in memory; files are streamed to artifacts.
async function postMessageWithAttachments(text, images, files, showResult) {
  const form = new FormData();
  form.append("text", text);
  images.forEach((img, index) => {
    const blob = base64ToBlob(img.base64, img.mime_type || "image/png");
    form.append("image", blob, imageFilename(img));
  });
  files.forEach((file) => form.append("file", file, file.name));

  const response = await fetch(`/api/message?agent=${encodeURIComponent(selectedAgent || "")}`, {
    method: "POST",
    body: form,
  });
  await handleMessageResponse(response, showResult);
}

async function pollStatus() {
  const name = selectedAgent || currentAgentName;
  if (!name) return;
  try {
    const response = await fetch("/api/status?agent=" + encodeURIComponent(name));
    if (isAuthRedirect(response)) return;
    if (!response.ok) return;
    const data = await response.json();
    imageMode = data.image_mode !== false;
    setTokenCount(data.tokens || 0);
    if (!sending) {
      if (data.compressing) setWorkingState("compressing");
      else if (String(data.state || "").toLowerCase() === "busy") setWorkingState("busy");
      else setWorkingState("idle");
    }
  } catch (err) {
    /* polling is best-effort */
  }
}

// The command tree is fetched once on page load; the autocomplete logic lives
// in commands.js and consumes the plain {name, description, subcommands} shape.
async function loadCommands() {
  try {
    const response = await fetch("/api/commands");
    if (isAuthRedirect(response)) return;
    if (!response.ok) return;
    const data = await response.json();
    if (commandAC) commandAC.setCommands(data.commands || []);
  } catch (err) {
    /* autocomplete is optional */
  }
}

async function loadAgents() {
  try {
    const response = await fetch("/api/agents");
    if (isAuthRedirect(response)) return;
    if (!response.ok) return;
    const data = await response.json();
    agents = data.agents || [];

    if (selectedAgent && !agents.some((a) => a.name === selectedAgent)) {
      selectedAgent = "";
      try { window.localStorage.removeItem("ceres-agent"); } catch (err) { /* optional */ }
      intentionalClose = true;
      if (ws) ws.close();
    }

    renderAgentList();
    setCurrentAgent(selectedAgent || data.current || "");
  } catch (err) {
    // The sidebar is informational; a failed load is not fatal.
  }
}

/* Poll other agents' states to detect finished transitions. Only runs when
   the tab is visible. Every 5 s. */
let _prevAgentStates = {};

async function pollAgentStates() {
  if (document.visibilityState !== "visible") return;
  try {
    const response = await fetch("/api/agents");
    if (isAuthRedirect(response)) return;
    if (!response.ok) return;
    const data = await response.json();
    const list = data.agents || [];
    let changed = false;

    for (const a of list) {
      const name = a.name;
      const wasBusy = _prevAgentStates[name] === "busy";
      const isBusy = String(a.state || "").toLowerCase() === "busy";

      if (wasBusy && !isBusy && name !== selectedAgent && name !== currentAgentName) {
        finishedAgents.add(name);
        changed = true;
      }
      if (isBusy) {
        finishedAgents.delete(name);
      }
      _prevAgentStates[name] = String(a.state || "").toLowerCase();
      const cached = agents.find((x) => x.name === name);
      if (cached && cached.state !== a.state) { cached.state = a.state; changed = true; }
    }

    if (changed) renderAgentList();
  } catch (err) { /* best-effort */ }
}

async function sendMessage() {
  const text = promptEl.value.trim();
  const images = stagedImages.slice();
  const files = stagedFiles.slice();
  if ((!text && images.length === 0 && files.length === 0) || sending) return;

  // The user's own entry arrives over the socket; scroll down once when the
  // first token of this turn is rendered, even if the chat was scrolled up.
  pendingOwnScroll = true;
  sending = true;
  setWorkingState("busy");
  promptEl.value = "";
  promptEl.style.height = "auto";
  composer.classList.remove("expanded");
  stagedImages = [];
  stagedFiles = [];
  renderStagedAttachments();
  if (commandAC) commandAC.update();

  try {
    if (images.length || files.length) await postMessageWithAttachments(text, images, files, true);
    else await postText(text, [], true);
  } catch (err) {
    pendingOwnScroll = false;
    showError(`Could not send message: ${err.message}`);
  } finally {
    sending = false;
    promptEl.focus();
    pollStatus();
  }
}

let interruptPending = false;
async function interruptAgent() {
  if (interruptPending) return;
  interruptPending = true;
  try {
    await postText("/interrupt", [], false);
  } catch (err) {
    showError(`Could not interrupt: ${err.message}`);
  } finally {
    interruptPending = false;
  }
}

composer.addEventListener("submit", (event) => {
  event.preventDefault();
  sendMessage();
});

sendButton.addEventListener("click", () => {
  if (workingState === "idle") composer.requestSubmit();
  else interruptAgent();
  promptEl.focus();
});

promptEl.addEventListener("input", () => {
  promptEl.style.height = "auto";
  const wasExpanded = composer.classList.contains("expanded");
  const height = promptEl.scrollHeight;

  // Once multi-line, keep the full-width layout until the prompt is cleared.
  // Re-measuring after the toggle avoids a narrow/wide oscillation loop.
  if (!wasExpanded && height > 48) composer.classList.add("expanded");
  else if (wasExpanded && promptEl.value.trim() === "") composer.classList.remove("expanded");

  promptEl.style.height = "auto";
  promptEl.style.height = Math.min(promptEl.scrollHeight, 300) + "px";
  if (commandAC) commandAC.update();
});

promptEl.addEventListener("keydown", (event) => {
  if (commandAC && commandAC.visible) {
    if (event.key === "ArrowDown") {
      event.preventDefault();
      commandAC.move(1);
      return;
    }
    if (event.key === "ArrowUp") {
      event.preventDefault();
      commandAC.move(-1);
      return;
    }
    if (event.key === "Escape") {
      event.preventDefault();
      commandAC.hide();
      return;
    }
    if (event.key === "Tab") {
      event.preventDefault();
      commandAC.accept();
      return;
    }
    if (event.key === "Enter" && !event.shiftKey) {
      event.preventDefault();
      if (commandAC.accept()) return;
    }
  }

  if (event.key === "Escape" && workingState !== "idle" && !isOverlayOpen()) {
    event.preventDefault();
    interruptAgent();
    return;
  }

  if (event.key === "Enter" && !event.shiftKey) {
    event.preventDefault();
    composer.requestSubmit();
  }
});
