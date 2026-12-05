"use strict";

/* =====================================================================
   Bootstrap.

   All behaviour lives in the focused modules loaded before this one:
   util, render, image, agents, commands, stream and connection. This file only
   builds the autocomplete controller and wires up the initial state.
   ===================================================================== */
function init() {
  commandAC = new CommandAutocomplete(promptEl, cmdPopup);
  updateReasoningToggle();
  setWorkingState("idle");
  // Do not build the empty state here: the first snapshot arrives a few ms
  // later and would immediately remove the orbit again, causing a flash.
  updateWordCount();

  document.addEventListener("click", closeIconPicker);
  document.addEventListener("keydown", (event) => {
    if (event.defaultPrevented) return;
    if (event.key === "Escape") {
      closeIconPicker();
      closeConfirmModal();
      closeLeftDrawer();
    }
  });

  loadAgents();
  loadCommands();
  connect();
  pollStatus();
  window.setInterval(pollStatus, 2000);
  window.setInterval(pollAgentStates, 5000);

  // Mouse spotlight (.glow)
  let glowRaf = 0;
  document.addEventListener("pointermove", (e) => {
    if (glowRaf) return;
    glowRaf = requestAnimationFrame(() => {
      glowRaf = 0;
      const el = document.elementFromPoint(e.clientX, e.clientY);
      const glowEl = el && el.closest ? el.closest(".glow") : null;
      if (glowEl) {
        const r = glowEl.getBoundingClientRect();
        glowEl.style.setProperty("--mx", (e.clientX - r.left) + "px");
        glowEl.style.setProperty("--my", (e.clientY - r.top) + "px");
      }
    });
  });
}

init();
