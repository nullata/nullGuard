/*
 * Copyright (c) 2026 nullata
 * SPDX-License-Identifier: Elastic-2.0
 * License: https://www.elastic.co/licensing/elastic-license
 */

function formatBytes(bytes) {
  if (bytes === 0) return "0 B";
  var units = ["B", "KiB", "MiB", "GiB", "TiB"];
  var i = Math.floor(Math.log(bytes) / Math.log(1024));
  if (i >= units.length) i = units.length - 1;
  var value = bytes / Math.pow(1024, i);
  return (i === 0 ? value : value.toFixed(2)) + " " + units[i];
}

function ipv4ToInt(addr) {
  var ip = String(addr || "").split("/")[0];
  var parts = ip.split(".");
  if (parts.length !== 4) return Number.MAX_SAFE_INTEGER;
  return parts.reduce(function (acc, p) {
    return acc * 256 + (parseInt(p, 10) || 0);
  }, 0);
}

function sortClientList() {
  var sortBy = $("#sortClient").val() || "address";
  var $list = $("#clientList");
  var items = $list.children("li").not(".no-items-mt").detach().toArray();
  items.sort(function (a, b) {
    var $a = $(a), $b = $(b);
    if (sortBy === "active") {
      var aActive = parseInt($a.attr("data-active"), 10) || 0;
      var bActive = parseInt($b.attr("data-active"), 10) || 0;
      if (aActive !== bActive) return bActive - aActive;
      var aHs = parseInt($a.attr("data-handshake"), 10) || 0;
      var bHs = parseInt($b.attr("data-handshake"), 10) || 0;
      return bHs - aHs;
    }
    if (sortBy === "traffic") {
      var aT = parseInt($a.attr("data-traffic"), 10) || 0;
      var bT = parseInt($b.attr("data-traffic"), 10) || 0;
      return bT - aT;
    }
    if (sortBy === "name") {
      return ($a.attr("data-name") || "").localeCompare($b.attr("data-name") || "");
    }
    return ipv4ToInt($a.attr("data-address")) - ipv4ToInt($b.attr("data-address"));
  });
  $list.append(items);
}

// isPskChangedRecently flags a PSK change recent enough that the device
// has probably NOT re-imported its config yet. 24h window: far beyond the
// ~2–3 min rekey grace, so anything older has had ample time — and a
// stale hint left on forever would be noise.
function isPskChangedRecently(pskChangedAt) {
  if (!pskChangedAt) return false;
  var changed = new Date(pskChangedAt).getTime();
  if (isNaN(changed)) return false;
  return Date.now() - changed < 24 * 60 * 60 * 1000;
}

function formatHandshakeAge(lastHandshake) {
  if (!lastHandshake || lastHandshake <= 0) return "Last handshake: never";
  var seconds = Math.max(0, Math.floor(Date.now() / 1000 - lastHandshake));
  if (seconds < 60) return "Last handshake: " + seconds + "s ago";
  var minutes = Math.floor(seconds / 60);
  if (minutes < 60) return "Last handshake: " + minutes + "m ago";
  var hours = Math.floor(minutes / 60);
  if (hours < 24) return "Last handshake: " + hours + "h ago";
  var days = Math.floor(hours / 24);
  return "Last handshake: " + days + "d ago";
}

// show qr code in a modal
function showQRCodeModal(serverId, clientId, clientName) {
  const qrCodeUrl = `/api/v1/client/${serverId}/${clientId}/qrcode`;
  const modalContent = `
        <div class="text-center">
            <p>Scan this QR code with your WireGuard mobile app</p>
            <img src="${qrCodeUrl}" alt="QR Code" class="img-fluid" style="max-width: 300px;">
        </div>
    `;

  showModal(`QR Code - ${clientName}`, modalContent, {
    showCloseButton: true,
    showActionButton: false,
    status: "info",
  });
}

// download client configuration as zip
function downloadClientConfig(serverId, clientId) {
  const downloadUrl = `/api/v1/client/${serverId}/${clientId}/download`;
  window.location.href = downloadUrl;
}

$(document).ready(function () {
  // valid values for the sort dropdown, used to validate the stored value
  var CLIENT_SORT_VALUES = ["address", "name", "active", "traffic"];

  // restore the previously saved sort option (falls back to the default "address")
  function initClientSort() {
    var $select = $("#sortClient");
    if (!$select.length) return;
    var saved = localStorage.getItem("clientSort");
    if (saved && CLIENT_SORT_VALUES.indexOf(saved) !== -1) {
      $select.val(saved);
    }
  }
  initClientSort();

  function toggleClientEnabled(clientId, clientName, serverId, enabled) {
    $.ajax({
      url: "/api/v1/toggle-client-enabled",
      type: "POST",
      contentType: "application/json",
      data: JSON.stringify({ clientId: clientId, serverId: serverId, enabled: enabled }),
      success: function (response) {
        // the 5s poll repaints the card (search filter and sort survive),
        // so no page reload is needed — keep the outcome message visible:
        // it is the only signal when a revoke did NOT go live
        showModal("Client " + (enabled ? "enabled" : "disabled"), response.message, {
          showCloseButton: true,
          status: response.message && response.message.indexOf("failed") !== -1 ? "error" : "success",
        });
        loadServerClients(serverId, { silent: true });
      },
      error: function (xhr, status, error) {
        defaultModalError(enabled ? "Enable client" : "Disable client", xhr, status);
      },
    });
  }

  // key rotation (#39): new keypair in place (same client, IP, settings);
  // the old key stops working as soon as it leaves the server's peer set
  function rotateClientKeys(clientId, clientName, serverId, disabled) {
    showModal(
      "Rotate Keys",
      "Rotate the keys of client " +
        $("<div>").text(clientName).html() +
        "? Its current config and QR code stop working immediately, and the " +
        "device needs the new config. Other clients are not affected.",
      {
        showCloseButton: true,
        showActionButton: true,
        actionName: "Rotate",
        actionStyle: "btn btn-warning",
        status: "error",
        onAction: function () {
          $.ajax({
            url: "/api/v1/rotate-client-keys",
            type: "POST",
            contentType: "application/json",
            data: JSON.stringify({ clientId: clientId, serverId: serverId }),
            success: function (response) {
              var failed = response.message && response.message.indexOf("failed") !== -1;
              showModal("Keys rotated", response.message, {
                showCloseButton: true,
                // a disabled client's QR endpoint answers 409
                showActionButton: !disabled,
                actionName: "Show new QR code",
                actionStyle: "btn btn-primary",
                status: failed ? "error" : "success",
                onAction: function () {
                  showQRCodeModal(serverId, clientId, clientName);
                },
              });
              loadServerClients(serverId, { silent: true });
            },
            error: function (xhr, status, error) {
              defaultModalError("Rotate keys", xhr, status);
            },
          });
        },
      },
    );
  }

  // per-client preshared key (#44). "generate" on a client that
  // already has a PSK is the regenerate action; the value is always
  // generated server-side.
  function setClientPsk(clientId, clientName, serverId, action, clientIsDisabled) {
    var isOff = action === "off";
    $.ajax({
      url: "/api/v1/client-psk",
      type: "POST",
      contentType: "application/json",
      data: JSON.stringify({ clientId: clientId, serverId: serverId, action: action }),
      success: function (response) {
        var failed = response.message && response.message.indexOf("failed") !== -1;
        var noOp = !failed && response.message && response.message.indexOf("nothing changed") !== -1;
        showModal(isOff ? "PSK disabled" : "PSK updated", response.message, {
          showCloseButton: true,
          // the device needs the new config either way (with or without
          // the PSK); a disabled client's QR endpoint answers 409
          showActionButton: !clientIsDisabled && !noOp,
          actionName: "Show new QR code",
          actionStyle: "btn btn-primary",
          status: failed ? "error" : "success",
          onAction: function () {
            showQRCodeModal(serverId, clientId, clientName);
          },
        });
        loadServerClients(serverId, { silent: true });
      },
      error: function (xhr, status) {
        defaultModalError("Preshared key", xhr, status);
      },
    });
  }

  // one confirmation modal: Enable when off; Regenerate + Disable when set
  function openPskMenu(clientId, clientName, serverId, hasPsk, clientIsDisabled) {
    var name = $("<div>").text(clientName).html();
    var body =
      "<p>A preshared key mixes an extra secret into every handshake of <strong>" + name +
      "</strong>. The same key goes into the server config and this client's config.</p>" +
      "<p class=\"mb-0\">" +
      (hasPsk ? "Regenerating or disabling it" : "Enabling it") +
      " makes the device's current config stop working within ~2–3 minutes, until it " +
      "imports the new config or QR code. Other clients are normally not affected.</p>";

    showModal(hasPsk ? "Preshared key" : "Enable PSK", body, {
      showCloseButton: true,
      showActionButton: true,
      actionName: hasPsk ? "Regenerate" : "Enable",
      actionStyle: hasPsk ? "btn btn-warning" : "btn btn-primary",
      status: "error",
      onAction: function () {
        setClientPsk(clientId, clientName, serverId, "generate", clientIsDisabled);
      },
    });

    if (hasPsk) {
      $('<button type="button" class="btn btn-danger me-auto">')
        .append($("<i>").addClass("fas fa-lock-open me-2"))
        .append("Disable PSK")
        .on("click", function () {
          setClientPsk(clientId, clientName, serverId, "off", clientIsDisabled);
        })
        .prependTo("#modal .modal-footer");
    }
  }

  function deleteClient(clientId, clientName, serverId) {
    var server = $("#serverSelect");
    if (server.val() === serverId) {
      showModal(
        "Delete Client",
        "Are you sure you want to delete client " +
          clientName +
          " for server " +
          $("#serverSelect option:selected").text() +
          "?",
        {
          showCloseButton: true,
          showActionButton: true,
          actionName: "Delete",
          actionStyle: "btn btn-danger",
          status: "error",
          onAction: function () {
            var data = {};
            data["clientId"] = clientId;
            data["serverId"] = serverId;
            $.ajax({
              url: "/api/v1/delete-client",
              type: "DELETE",
              contentType: "application/json",
              data: JSON.stringify(data),
              success: function (response) {
                hideModal();
                location.reload();
              },
              error: function (xhr, status, error) {
                defaultModalError("Delete client", xhr, status);
              },
            });
          },
        },
      );
    }
  }

  function buildDefaultListItem(message) {
    return $("<li>").text(message).addClass("text-center no-items-mt");
  }
  function loadServerClients(serverId, options = {}) {
    var data = {};
    data["serverId"] = serverId;
    $.ajax({
      url: "/api/v1/load-clients",
      type: "POST",
      contentType: "application/json",
      data: JSON.stringify(data),
      success: function (response) {
        $("#clientList").empty();
        if (response.data) {
          response.data.forEach((client) => {
            const $card = $("<li>").addClass("card mb-3");
            const $cardBody = $("<div>").addClass("card-body");
            // create a container for the title and buttons
            const $headerContainer = $("<div>").addClass(
              "d-flex justify-content-between align-items-center",
            );
            const $editIcon = $("<i>")
              .addClass("fas fa-pencil ms-2 edit-icon");
            const $statusDot = $("<span>")
              .addClass("status-dot inline " + (client.isConnected ? "active" : "inactive"))
              .attr("title", client.isConnected
                ? "Handshake within the last 3 minutes"
                : "No handshake within the last 3 minutes");
            const $cardTitle = $("<h5>")
              .addClass("card-title d-inline mb-0");
            const $disabledBadge = client.disabled
              ? $("<span>")
                  .addClass("badge bg-danger client-disabled-badge ms-2")
                  .attr("title", client.disabledAt ? "Disabled since " + client.disabledAt : "Disabled")
                  .text("Disabled")
              : null;
            // PSK indicator (#44): a small lock badge when a preshared
            // key is set, plus a "redistribute config" warning while the
            // current config is likely stale (PSK changed recently and the
            // device has not re-imported — we cannot know that, so it is a
            // time-boxed hint, not an alert).
            const $pskBadge = client.presharedKeyEnabled
              ? $("<span>")
                  .addClass("badge bg-secondary client-psk-badge ms-2")
                  .attr("title", client.pskChangedAt
                    ? "Preshared key enabled (changed " + client.pskChangedAt + ")"
                    : "Preshared key enabled")
                  .append($("<i>").addClass("fas fa-lock me-1"))
                  .append("PSK")
              : null;
            // The stale warning must fire on a DISABLE too: clearing a PSK
            // breaks the device just as much as rotating one, because its
            // config still carries a key the server no longer accepts. So
            // the condition is "changed recently", not "has a key".
            const $pskStaleBadge = client.pskChangedAt && isPskChangedRecently(client.pskChangedAt)
              ? $("<span>")
                  .addClass("badge bg-warning text-dark client-psk-stale-badge ms-2")
                  .attr("title", client.presharedKeyEnabled
                    ? "The preshared key changed recently — make sure the device re-imported its new config, or it cannot connect"
                    : "The preshared key was cleared recently — the device must re-import its config (without a PSK), or it cannot connect")
                  .text("Redistribute config")
              : null;
            const $cardTitleLink = $("<a>")
              .attr("href", "#")
              .addClass("client-edit-link")
              .attr("title", "Edit Client")
              .text(client.name)
              .append($editIcon)
              .on("click", function (event) {
                event.preventDefault();
                var editData = {};
                editData["clientId"] = client.clientId;
                editData["serverId"] = serverId;
                $.ajax({
                  url: "/api/v1/set-update-client-session",
                  type: "POST",
                  data: JSON.stringify(editData),
                  contentType: "application/json",
                  success: function () {
                    window.location.href = "/update-client";
                  },
                  error: function (xhr, status, error) {
                    defaultModalError("Edit client", xhr, status);
                  },
                });
              });
            $cardTitle.append($cardTitleLink);
            if ($disabledBadge) {
              $cardTitle.append($disabledBadge);
            }
            if ($pskBadge) {
              $cardTitle.append($pskBadge);
            }
            if ($pskStaleBadge) {
              $cardTitle.append($pskStaleBadge);
            }

            // button group
            const $buttonGroup = $("<div>").addClass("btn-group");

            // delete button
            const $deleteButton = $("<button>")
              .addClass("btn btn-client-action btn-client-delete btn-md")
              .attr("type", "button")
              .attr("title", "Delete Client")
              .append($("<i>").addClass("fas fa-trash"))
              .on("click", function (event) {
                event.preventDefault();
                deleteClient(client.clientId, client.name, serverId);
              });

            // enable/disable toggle: a disabled client keeps its row, keys
            // and IP but loses its peer on the server and cannot download
            // its config until re-enabled
            const $toggleButton = $("<button>")
              .addClass("btn btn-client-action btn-client-toggle btn-md")
              .attr("type", "button")
              .attr("title", client.disabled ? "Enable Client" : "Disable Client")
              .append($("<i>").addClass(client.disabled ? "fas fa-toggle-off" : "fas fa-toggle-on"))
              .on("click", function (event) {
                event.preventDefault();
                // desired new state = opposite of current. client.disabled
                // IS that value (disabled now -> enable; enabled -> disable).
                // Sending !client.disabled would re-send the CURRENT state,
                // making every toggle a no-op.
                toggleClientEnabled(client.clientId, client.name, serverId, client.disabled);
              });

            // rotate keys button
            const $rotateButton = $("<button>")
              .addClass("btn btn-client-action btn-client-rotate btn-md")
              .attr("type", "button")
              .attr("title", client.keyRotatedAt ? "Rotate Keys (last rotated " + client.keyRotatedAt + ")" : "Rotate Keys")
              .append($("<i>").addClass("fas fa-key"))
              .on("click", function (event) {
                event.preventDefault();
                rotateClientKeys(client.clientId, client.name, serverId, client.disabled);
              });

            // preshared key button (#44): enable / regenerate / disable.
            // The icon reflects the current state — a locked padlock when a
            // PSK is set, an open one when off.
            const $pskButton = $("<button>")
              .addClass("btn btn-client-action btn-client-psk btn-md")
              .attr("type", "button")
              .attr("title", client.presharedKeyEnabled
                ? (client.pskChangedAt ? "Preshared key (changed " + client.pskChangedAt + ") — regenerate or disable" : "Preshared key enabled — regenerate or disable")
                : "Enable preshared key")
              .append($("<i>").addClass(client.presharedKeyEnabled ? "fas fa-lock" : "fas fa-lock-open"))
              .on("click", function (event) {
                event.preventDefault();
                openPskMenu(client.clientId, client.name, serverId, client.presharedKeyEnabled, client.disabled);
              });

            // qr code button
            const $qrButton = $("<button>")
              .addClass("btn btn-client-action btn-client-qr btn-md")
              .attr("type", "button")
              .attr("title", "Show QR Code")
              .append($("<i>").addClass("fas fa-qrcode"))
              .on("click", function (event) {
                event.preventDefault();
                showQRCodeModal(serverId, client.clientId, client.name);
              });

            // download button
            const $downloadButton = $("<button>")
              .addClass("btn btn-client-action btn-client-download btn-md")
              .attr("type", "button")
              .attr("title", "Download Config")
              .append($("<i>").addClass("fas fa-download"))
              .on("click", function (event) {
                event.preventDefault();
                downloadClientConfig(serverId, client.clientId);
              });

            // append buttons to button group
            $buttonGroup.append($toggleButton).append($rotateButton).append($pskButton);
            // a disabled client's config/QR endpoints answer 409 — hide the
            // buttons so the UI matches what the API will accept
            if (!client.disabled) {
              $buttonGroup.append($qrButton).append($downloadButton);
            }
            $buttonGroup.append($deleteButton);

            // wrap dot and title together so justify-content-between only splits title group vs buttons
            const $titleGroup = $("<div>").addClass("d-flex align-items-center")
              .append($statusDot)
              .append($cardTitle);

            // append title group and button group to header container
            $headerContainer.append($titleGroup).append($buttonGroup);

            // text content
            const $cardText = $("<p>").addClass("card-text");
            $cardText
              .append($("<strong>").text("Address CIDR: "))
              .append(document.createTextNode(client.address))
              .append("<br>");
            $cardText
              .append($("<strong>").text("Allowed IPs: "))
              .append(document.createTextNode(client.allowedIps))
              .append("<br>");
            $cardText
              .append($("<strong>").text("Keepalive: "))
              .append(document.createTextNode(client.keepalive))
              .append("<br>");

            // traffic stats
            const $trafficRow = $("<div>")
              .addClass("d-flex justify-content-end text-muted client-traffic")
              .append($("<span>").text(formatHandshakeAge(client.lastHandshake)))
              .append($("<span>").addClass("ms-3").append($("<i>").addClass("fas fa-arrow-up client-traffic-icon me-1")).append(formatBytes(client.transferRx)))
              .append($("<span>").addClass("ms-3").append($("<i>").addClass("fas fa-arrow-down client-traffic-icon me-1")).append(formatBytes(client.transferTx)));

            // append elements to their respective parents
            $cardBody.append($headerContainer).append($cardText).append($trafficRow);
            $card.append($cardBody);
            $card.attr("id", client.clientId);
            $card.attr("data-name", client.name.toLowerCase());
            $card.attr("data-address", client.address.toLowerCase());
            $card.attr("data-active", client.isConnected ? "1" : "0");
            $card.attr("data-handshake", client.lastHandshake || 0);
            $card.attr("data-traffic", (client.transferRx || 0) + (client.transferTx || 0));
            $card.attr("data-disabled", client.disabled ? "1" : "0");
            if (client.disabled) {
              $card.addClass("client-disabled-card");
            }

            $("#clientList").append($card);
          });

          sortClientList();
          // re-apply the active search filter so polling refreshes don't wipe it
          applyClientSearch();
          return;
        }

        // no data: let applyClientSearch pick the right message
        // ("No clients configured." or "No clients found." while searching)
        applyClientSearch();
      },
      error: function (xhr, status, error) {
        // Only show modal if NOT a background poll
        if (!options.silent) {
          defaultModalError("Load clients", xhr, status);
        }
        // Log error for debugging
        console.error("Failed to load clients:", error);
      },
    });
  }

  // dynamic search
  // applied on every client-list (re)load too, so the 5s poll keeps the active filter
  function applyClientSearch() {
    const query = String($("#searchClient").val() || "").toLowerCase();
    let visibleCount = 0;

    $("#clientList li").each(function () {
      // ensure both values are always treated as strings - otherwise numbers will break the search bc of the value interpretation
      const name = String($(this).data("name") || "").toLowerCase();
      const address = String($(this).data("address") || "").toLowerCase();

      if (name.includes(query) || address.includes(query)) {
        $(this).show();
        visibleCount++;
      } else {
        $(this).hide();
      }
    });

    // remove any existing "No clients found" or "No clients configured" messages
    $("#clientList .no-items-mt").remove();

    if (query === "") {
      // if search is cleared and there are no clients, restore the default message
      if ($("#clientList li:visible").length === 0) {
        const $listEmptyDefault = buildDefaultListItem(
          "No clients configured.",
        );
        $("#clientList").append($listEmptyDefault);
      }
    } else if (visibleCount === 0) {
      // ff no items match the search, show "No clients found" message
      const $listEmptySearch = buildDefaultListItem("No clients found.");
      $("#clientList").append($listEmptySearch);
    }
  }

  // input instead of keyup because keyup does not work if x in the search field is pressed to clear it
  $("#searchClient").on("input", applyClientSearch);

  $("#sortClient").on("change", function () {
    localStorage.setItem("clientSort", $(this).val());
    sortClientList();
  });

  $("#create-client").on("click", function (event) {
    event.preventDefault();

    var data = {};
    data["serverId"] = $("#serverSelect").val();
    $.ajax({
      url: "/api/v1/set-create-client-session",
      type: "POST",
      contentType: "application/json",
      data: JSON.stringify(data),
      success: function (response) {
        location.replace("/create-client");
      },
      error: function (xhr, status, error) {
        defaultModalError("Create client", xhr, status);
      },
    });
  });

  // get all available server options
  var optionValues = [];
  $("#serverSelect option").each(function () {
    optionValues.push($(this).val());
  });

  var optionCount = optionValues.length;
  if (optionCount === 0) {
    showModal(
      "Clients",
      "There are no servers configured. Please create a server",
      {
        showCloseButton: false,
        showActionButton: true,
        status: "error",
        onAction: function () {
          hideModal();
          location.replace("/create-server");
        },
      },
    );
  } else {
    // Initial load - show errors
    loadServerClients($("#serverSelect").val());
    // Polling - silent failures
    setInterval(function () {
      loadServerClients($("#serverSelect").val(), { silent: true });
    }, 5000);
    $("#serverSelect").change(function () {
      loadServerClients($(this).val());
    });
  }
});
