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

  // Start screen: the pointer lightly brightens the orbit arc nearest to it and
  // nudges the dots on their rings. Nothing ever leaves its orbit.
  const reduceMotion = window.matchMedia("(prefers-reduced-motion: reduce)");
  let orbitRaf = 0, orbitAngle = 0, orbitLast = null;
  document.addEventListener("pointermove", (e) => {
    if (orbitRaf || reduceMotion.matches) return;
    orbitRaf = requestAnimationFrame(() => {
      orbitRaf = 0;
      const orbit = document.querySelector(".empty-orbit");
      if (!orbit) return;
      const r = orbit.getBoundingClientRect();
      const dx = e.clientX - (r.left + r.width / 2);
      const dy = e.clientY - (r.top + r.height / 2);
      const dist = Math.hypot(dx, dy);
      let angle = (Math.atan2(dx, -dy) * 180) / Math.PI; // 0deg = top, clockwise
      if (orbitLast !== null) {
        let delta = angle - orbitLast;
        while (delta > 180) delta -= 360;
        while (delta < -180) delta += 360;
        orbitAngle += delta; // unwrapped, so the highlight never spins the long way round
      } else {
        orbitAngle = angle;
      }
      orbitLast = angle;
      const near = Math.max(0, Math.min(1, 1 - (dist - 120) / 380));
      orbit.style.setProperty("--ma", orbitAngle.toFixed(1) + "deg");
      orbit.style.setProperty("--near", near.toFixed(2));
      orbit.style.setProperty("--px", Math.max(-1, Math.min(1, dx / 420)).toFixed(2));
      orbit.style.setProperty("--py", Math.max(-1, Math.min(1, dy / 420)).toFixed(2));
    });
  }, { passive: true });
  document.addEventListener("pointerleave", () => {
    const orbit = document.querySelector(".empty-orbit");
    if (orbit) orbit.style.setProperty("--near", "0");
  });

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
