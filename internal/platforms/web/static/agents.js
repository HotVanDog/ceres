"use strict";

/* =====================================================================
   Agent list, selection and the per-agent icon/accent picker.

   Depends on util.js for DOM refs, state, helpers and UI primitives.
   selectAgent() calls into stream.js/render.js at runtime, which is safe
   because classic scripts resolve functions when they are invoked.
   ===================================================================== */

function agentView(name) {
  const base = agents.find((a) => a.name === name) || { name: name || "Agent" };
  const override = visualOverrides[name] || {};
  return {
    name: base.name,
    description: base.description || "",
    state: base.state || "",
    icon: override.icon !== undefined ? override.icon : (base.icon || ""),
    accent: override.accent !== undefined ? override.accent : (base.accent || ""),
  };
}

function accentOf(view) {
  return { key: "moon", cls: "accent-moon" };
}

// Returns an HTML string so the same icon can be used in the sidebar, header,
// empty state and message rows.
function resolveAgentIcon(iconSpec, name) {
  const raw = String(iconSpec || "").trim();
  const monogram = escapeHtml(getMonogram(name));
  const monoHtml = `<span class="monogram">${monogram}</span>`;

  if (raw === "satellite") raw = "planet";
  if (!raw || raw.toLowerCase() === "auto") return AGENT_ICONS.planet;
  if (AGENT_ICONS[raw]) return AGENT_ICONS[raw];
  if (raw.startsWith("<svg")) return raw;
  if (/^(https?:\/\/|\/|\.\/|data:image\/)/i.test(raw)) {
    return `<img src="${escapeHtml(raw)}" alt="" onerror="this.outerHTML='&lt;span class=&quot;monogram&quot;&gt;${monogram}&lt;/span&gt;'">`;
  }
  return `<span style="font-size:14px;line-height:1">${escapeHtml(raw.slice(0, 4))}</span>`;
}

/* =====================================================================
   Agent list + selection
   ===================================================================== */
function updateActiveHighlight() {
  for (const item of agentList.children) {
    if (item.dataset && item.dataset.agent) {
      item.classList.toggle("active", item.dataset.agent === currentAgentName);
    }
  }
}

function toggleSearchClear() {
  const btn = document.getElementById("search-clear");
  if (btn) btn.classList.toggle("hidden", !agentSearch.value);
}

function renderAgentList() {
  const query = (agentSearch.value || "").trim().toLowerCase();
  const filtered = agents.filter((a) =>
    (a.name + " " + (a.description || "")).toLowerCase().includes(query)
  );

  agentList.replaceChildren();
  if (filtered.length === 0) {
    const empty = el("div", "no-agents");
    const satIcon = el("div", "no-agents-icon");
    satIcon.innerHTML = '<svg viewBox="0 0 88 88" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" style="width:88px;height:88px"><g stroke-width="1.2"><rect x="35.6" y="37" width="16.8" height="14" rx="3"/><rect x="21" y="36.4" width="19" height="15.2" rx="1.4"/><path d="M28.5 36.4V51.6M21 44H33M33 44H35.6"/><rect x="48" y="36.4" width="19" height="15.2" rx="1.4"/><path d="M55.5 36.4V51.6M48 44H60M42.4 44H48"/><path d="M44 37V29.2M40 27.4Q44 30.8 48 27.4"/><circle cx="44" cy="25.6" r="1.9" fill="currentColor" stroke="none"/></g><g class="logo-signal" stroke-width="1.1" stroke-dasharray="1.4 2"><path d="M38.5 18.5a7.5 7.5 0 0111 0"/><path d="M35.5 14a12 12 0 0117 0"/></g></svg>';
    const label = el("div", "no-agents-label", "No agents found");
    empty.append(satIcon, label);
    agentList.appendChild(empty);
    return;
  }

  for (const info of filtered) {
    const view = agentView(info.name);
    const accent = accentOf(view);
    const item = el("div", "agent-item glow");
    item.setAttribute("role", "button");
    item.setAttribute("tabindex", "0");
    item.dataset.agent = info.name;

    const icon = el("div", "icon-box " + accent.cls);
    icon.innerHTML = resolveAgentIcon(view.icon, view.name);

    const text = el("div", "agent-text");
    const name = el("div", "agent-name");
    name.textContent = view.name;
    const desc = el("div", "agent-desc");
    desc.textContent = view.description;
    text.append(name, desc);

    item.append(icon, text);

    const st = String(info.state || "").toLowerCase();
    if (st === "busy") {
      item.dataset.state = "busy";
    } else if (finishedAgents.has(info.name) && info.name !== currentAgentName) {
      item.dataset.state = "finished";
    } else {
      item.dataset.state = "idle";
    }

    item.addEventListener("click", () => selectAgent(info.name));
    item.addEventListener("keydown", (event) => {
      if (event.target === item && (event.key === "Enter" || event.key === " ")) {
        event.preventDefault();
        selectAgent(info.name);
      }
    });
    agentList.appendChild(item);
  }
  updateActiveHighlight();
}

// Title block above the chat: icon tile, name and description of the agent.
function updateAgentHead() {
  const view = agentView(currentAgentName);
  const nameEl = document.getElementById("current-agent");
  const descEl = document.getElementById("header-agent-desc");
  const iconEl = document.getElementById("head-icon");
  if (nameEl) nameEl.textContent = currentAgentName || "Connecting…";
  if (descEl) descEl.textContent = view.description;
  if (iconEl) iconEl.innerHTML = resolveAgentIcon(view.icon, view.name);
}

function setCurrentAgent(name) {
  currentAgentName = name || "";
  promptEl.placeholder = `Message ${currentAgentName || "agent"}…`;
  updateAgentHead();
  updateActiveHighlight();
}

// Switching agents needs a fresh WebSocket; the server sends a new snapshot
// which rebuilds the whole conversation. No page reload required.
function selectAgent(name) {
  if (!name) return;
  closeLeftDrawer();
  if (name === selectedAgent) return;

  finishedAgents.delete(name);
  selectedAgent = name;
  try { window.localStorage.setItem("ceres-agent", name); } catch (err) { /* optional */ }
  setCurrentAgent(name);

  finalizeStream();
  resetToolBlocks();
  stagedImages = [];
  stagedFiles = [];
  renderStagedAttachments();
  chatInner.replaceChildren();
  setTokenCount(0);
  updateWordCount();
  setWorkingState("idle");

  intentionalClose = true;
  if (ws) ws.close();
}

/* =====================================================================
    Agent icon & accent picker
    ===================================================================== */
function closeIconPicker() {
  iconPicker.classList.add("hidden");
  document.body.classList.remove("has-picker");
}

// Opened from the pencil button at the top right. stopPropagation keeps the
// global document click handler (closeIconPicker) from closing it again.
function openIconPicker(event) {
  if (event) event.stopPropagation();
  renderIconPickerContent();
  iconPicker.classList.remove("hidden");
  document.body.classList.add("has-picker");
}

function renderIconPickerContent() {
  const view = agentView(currentAgentName);

  iconPresetGrid.replaceChildren();
  for (const [key, svg] of Object.entries(AGENT_ICONS)) {
    const isSelected = view.icon === key || (!view.icon && key === "planet");
    const btn = el("button", "preset-btn" + (isSelected ? " selected" : ""));
    btn.type = "button";
    btn.title = key;
    btn.innerHTML = svg;
    btn.addEventListener("click", () => selectPresetIcon(key));
    iconPresetGrid.appendChild(btn);
  }

  customIconInput.value = view.icon;
}

function setOverride(field, value) {
  const name = currentAgentName;
  if (!name) return;
  visualOverrides[name] = Object.assign({}, visualOverrides[name], { [field]: value });
  saveJSON("ceres-visuals", visualOverrides);
  setCurrentAgent(name);
  renderAgentList();
}

function selectPresetIcon(key) {
  setOverride("icon", key);
  renderIconPickerContent();
  iconPicker.classList.remove("hidden");
}

function applyCustomIconInput(value) {
  setOverride("icon", value.trim());
}

function resetAgentVisuals() {
  if (!currentAgentName) return;
  delete visualOverrides[currentAgentName];
  saveJSON("ceres-visuals", visualOverrides);
  setCurrentAgent(currentAgentName);
  renderAgentList();
  renderIconPickerContent();
  iconPicker.classList.remove("hidden");
  showToast("Agent icon reset to default.");
}
