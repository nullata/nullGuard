/*
 * Copyright (c) 2026 nullata
 * SPDX-License-Identifier: Elastic-2.0
 * License: https://www.elastic.co/licensing/elastic-license
 */

$(document).ready(function () {
  function adjustTextareaHeight(textarea) {
    $(textarea).css("height", "auto"); // reset height
    $(textarea).css("height", textarea.scrollHeight + "px"); // set height based on scrollHeight
  }

  function showOwnershipHint(server) {
    // explain a locked page (remote ownership) next to the status line
    if (!server.IsLocal) {
      $("#ownershipHint").removeClass("d-none").text(
        "This server is hosted on instance \"" + (server.HostedOn || "?") +
        "\". Manage it there, or reassign ownership from the API to edit it here."
      );
      $("#autoRestartRow").addClass("d-none");
    } else {
      $("#ownershipHint").addClass("d-none").text("");
      $("#autoRestartRow").removeClass("d-none");
    }
  }

  // #37: lock/unlock the edit form when the selected server belongs to
  // another instance. We record which inputs this script disabled so the
  // unlock restores exactly what was originally enabled — fields that
  // started disabled (the keypair inputs) stay disabled either way.
  function setFormEditable(editable) {
    $("#update-server-form :input, #autoRestart").each(function () {
      if (editable) {
        if ($(this).data("lockedByOwnership")) {
          $(this).prop("disabled", false);
          $(this).removeData("lockedByOwnership");
        }
      } else if (!this.disabled) {
        $(this).data("lockedByOwnership", true);
        $(this).prop("disabled", true);
      }
    });
  }

  function updateServerStatus(isActive, isLocal) {
    if (isLocal === false) {
      // The interface lives on another instance's host: lifecycle
      // controls would act on a different machine (or report success
      // for an interface this host cannot even see), and the edit form
      // would change rows the other host syncs from. Hide the controls
      // and say why instead of guessing at status.
      $("#serverStatusText").text("Remote");
      $("#serverStatusDot").removeClass("active inactive").addClass("remote");
      $("#start").addClass("d-none");
      $("#stop").addClass("d-none");
      $("#restart").addClass("d-none");
      $("#delete").addClass("d-none");
      $("#rotateKeys").addClass("d-none");
      setFormEditable(false);
      return;
    }
    $("#serverStatusDot").removeClass("remote");
    $("#delete").removeClass("d-none");
    $("#rotateKeys").removeClass("d-none");
    setFormEditable(true);
    if (isActive) {
      $("#serverStatusText").text("Active");
      $("#serverStatusDot").removeClass("inactive").addClass("active");
      $("#start").addClass("d-none");
      $("#stop").removeClass("d-none");
      $("#restart").removeClass("d-none");
    } else {
      $("#serverStatusText").text("Inactive");
      $("#serverStatusDot").removeClass("active").addClass("inactive");
      $("#stop").addClass("d-none");
      $("#restart").addClass("d-none");
      $("#start").removeClass("d-none");
    }
  }

  function updateDriftBadge(server) {
    // #5: the database is the source of truth; the badge only reports how
    // far disk/interface reality is from it. ok/remote show no badge.
    var $badge = $("#driftBadge");
    $badge.removeClass("pending pending-muted drifted unknown d-none").text("").attr("title", "");
    if (server.IsLocal === false) return;
    var detail = server.DriftDetail || "";
    switch (server.DriftState) {
      case "pending":
        // muted when the interface is stopped: Deploy/start regenerates
        // the conf anyway, the badge matters only for out-of-band starts
        var muted = !server.IsActive;
        $badge.addClass(muted ? "pending-muted" : "pending").text("Pending changes");
        $badge.attr("title", detail + (muted
          ? " — Deploy will apply it at the next start."
          : " — the running server may need a restart only if the running interface also differs."));
        break;
      case "drifted":
        $badge.addClass("drifted").text("Drifted");
        $badge.attr("title", detail + " — Restart to apply the database state.");
        break;
      case "unknown":
        $badge.addClass("unknown").text("Unknown");
        $badge.attr("title", (detail || "drift could not be determined") + " — refresh the page.");
        break;
      // ok, never-deployed, remote: no badge
    }
  }

  function loadServerData(serverId) {
    if (serverId) {
      $.ajax({
        url: "/api/v1/fetch-server",
        method: "POST",
        contentType: "application/json",
        data: JSON.stringify({ serverId: serverId }),
        success: function (response) {
          $("#interfaceName").val(response.data.InterfaceName);
          $("#comment").val(response.data.Comment);
          $("#address").val(response.data.Address);
          $("#port").val(response.data.Port);
          $("#publicKey").val(response.data.PublicKey);
          $("#privateKey").val(response.data.PrivateKey);
          $("#postUp").val(response.data.PostUp);
          $("#postDown").val(response.data.PostDown);
          $("#wanAddress").val(response.data.WANAddress);
          $("#supernetCidr").val(response.data.SupernetCidr);
          $("#bridgeNetworks").val(response.data.BridgeNetworks);
          $("#defaultKeepAlive").val(response.data.DefaultKeepalive);

          initialData = {
            interfaceName: response.data.InterfaceName,
            comment: response.data.Comment,
            address: response.data.Address,
            port: response.data.Port,
            publicKey: response.data.PublicKey,
            privateKey: response.data.PrivateKey,
            postUp: response.data.PostUp,
            postDown: response.data.PostDown,
            wanAddress: response.data.WANAddress,
            supernetCidr: response.data.SupernetCidr,
            bridgeNetworks: response.data.BridgeNetworks,
            defaultKeepAlive: response.data.DefaultKeepalive,
          };

          // set auto-restart toggle state
          $("#autoRestart").prop("checked", response.data.AutoRestart);

          // adjust height on page load for all matching textareas
          adjustTextareaHeight($("#postUp")[0]);
          adjustTextareaHeight($("#postDown")[0]);

          // update server status and buttons (IsLocal: #37 ownership)
          updateServerStatus(response.data.IsActive, response.data.IsLocal);
          showOwnershipHint(response.data);
          updateDriftBadge(response.data);
        },
        error: function (xhr, status, error) {
          defaultModalError("Load server", xhr, status);
        },
      });
    }
  }

  $("#serverSelect").change(function () {
    var serverId = $(this).val();
    loadServerData(serverId); // fetch data when server is selected
  });

  function refreshServerStatus() {
    var serverId = $("#serverSelect").val();
    if (!serverId) return;
    $.ajax({
      url: "/api/v1/fetch-server",
      method: "POST",
      contentType: "application/json",
      data: JSON.stringify({ serverId: serverId }),
      success: function (response) {
        updateServerStatus(response.data.IsActive, response.data.IsLocal);
        updateDriftBadge(response.data);
      },
    });
  }

  var initialServerId = $("#serverSelect").val(); // currenttly selected server id
  if (initialServerId) {
    loadServerData(initialServerId); // fetch data on initial page load
  }

  // toggle auto-restart setting
  $("#autoRestart").change(function () {
    var serverId = $("#serverSelect").val();
    if (!serverId) return;
    $.ajax({
      url: "/api/v1/toggle-auto-restart",
      method: "POST",
      contentType: "application/json",
      data: JSON.stringify({
        serverId: serverId,
        autoRestart: $(this).is(":checked"),
      }),
      error: function (xhr, status) {
        defaultModalError("Toggle auto-restart", xhr, status);
      },
    });
  });

  // server key rotation (#39): breaks EVERY client of the server, so the
  // operator must type the interface name to confirm (the API also needs
  // serverId + interfaceName to match the row)
  $("#rotateKeys").on("click", function (event) {
    event.preventDefault();
    var serverId = $("#serverSelect").val();
    var iface = typeof initialData !== "undefined" && initialData && initialData.interfaceName;
    if (!serverId || !iface) return;

    var $body = $("<div>")
      .append(
        $("<p>").text(
          "Rotating the keys of " + iface + " gives the server a new keypair. " +
          "EVERY client of this server stops connecting until it gets its new " +
          "config or QR code. If the server is running it is restarted, which " +
          "drops all of its tunnels."
        )
      )
      .append($("<label>").attr("for", "rotateConfirmInput").text("Type " + iface + " to confirm:"))
      .append($("<input>").attr({ type: "text", id: "rotateConfirmInput", autocomplete: "off" }).addClass("form-control mt-1"));

    showModal("Rotate Server Keys", $body, {
      showCloseButton: true,
      showActionButton: true,
      actionName: "Rotate keys",
      actionStyle: "btn btn-danger",
      status: "error",
      onAction: function () {
        if ($("#rotateConfirmInput").val() !== iface) return;
        var $btn = $("#actionButton").prop("disabled", true);
        $.ajax({
          url: "/api/v1/rotate-server-keys",
          method: "POST",
          contentType: "application/json",
          data: JSON.stringify({ serverId: serverId, interfaceName: iface }),
          success: function (response) {
            showModal("Server keys rotated", response.message, {
              showCloseButton: true,
              status: "success",
            });
            loadServerData(serverId); // show the new public key
          },
          error: function (xhr, status) {
            $btn.prop("disabled", false);
            defaultModalError("Rotate server keys", xhr, status);
            loadServerData(serverId); // keys may have changed even on error
          },
        });
      },
    });

    $("#actionButton").prop("disabled", true);
    $("#rotateConfirmInput").on("input", function () {
      $("#actionButton").prop("disabled", $(this).val() !== iface);
    });
  });

  setInterval(refreshServerStatus, 30000); // refresh server status every 30 seconds

  // rotate chevron when collapse is toggled
  var configCollapse = document.getElementById("serverConfigCollapse");
  if (configCollapse) {
    configCollapse.addEventListener("show.bs.collapse", function () {
      document.getElementById("serverConfigChevron").style.transform =
        "rotate(0deg)";
    });
    configCollapse.addEventListener("hide.bs.collapse", function () {
      document.getElementById("serverConfigChevron").style.transform =
        "rotate(-180deg)";
    });
  }
});
