const listeners = new Set();
window.personaSetup = Object.freeze({
  platform: "__PLATFORM__",
  state: () => window.__TAURI_INTERNALS__.invoke("setup_state"),
  submit: (value) =>
    window.__TAURI_INTERNALS__.invoke("setup_submit", { value }),
  cancel: () => window.__TAURI_INTERNALS__.invoke("setup_cancel"),
  kiri: () => window.__TAURI_INTERNALS__.invoke("setup_kiri"),
  progress: (listener) => listeners.add(listener),
});
window.addEventListener("persona-setup-progress", (event) => {
  for (const listener of listeners) listener(event.detail);
  // Restored connections have no form submission awaiting their failure.
  if (event.detail.phase === "error") {
    const error = document.querySelector("#error");
    error.textContent = event.detail.message;
    error.hidden = false;
  }
});
