/*
 * Copyright (c) 2026 nullata
 * SPDX-License-Identifier: Elastic-2.0
 * License: https://www.elastic.co/licensing/elastic-license
 */

// Release notes modal (GET /api/v1/release-notes). Opens by itself once per
// admin per version; closing that automatic showing records it as seen. The
// footer link reopens it any time without recording anything.
(function () {
  const modalEl = document.getElementById("release-notes-modal");
  if (!modalEl || typeof bootstrap === "undefined") return;
  const modal = bootstrap.Modal.getOrCreateInstance(modalEl);
  let autoShown = false;

  async function load() {
    const res = await fetch("/api/v1/release-notes", { credentials: "same-origin" });
    if (!res.ok) return null;
    const body = await res.json();
    return body && body.status === "success" ? body.data : null;
  }

  function show(data) {
    document.getElementById("release-notes-title").textContent =
      "Release notes - v" + data.version;
    const body = document.getElementById("release-notes-body");
    if (data.html) body.innerHTML = data.html; // escaped server-side
    else body.textContent = "No release notes for this version.";
    modal.show();
  }

  modalEl.addEventListener("hidden.bs.modal", function () {
    if (!autoShown) return;
    autoShown = false;
    fetch("/api/v1/release-notes/seen", {
      method: "POST",
      credentials: "same-origin",
    }).catch(function () {
      /* shows again next time; nothing else to do */
    });
  });

  const link = document.getElementById("btn-release-notes");
  if (link) {
    link.addEventListener("click", async function () {
      let data = null;
      try {
        data = await load();
      } catch (e) {
        /* handled below */
      }
      if (data) show(data);
      else if (typeof showModal === "function")
        showModal("Release notes", "Could not load the release notes.", {
          showCloseButton: true,
          status: "error",
        });
    });
  }

  load()
    .then(function (data) {
      if (data && data.unseen) {
        autoShown = true;
        show(data);
      }
    })
    .catch(function () {
      /* the footer link still works */
    });
})();
