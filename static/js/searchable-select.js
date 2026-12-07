// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

// Searchable select (#36): turns a plain <select class="searchable-select">
// into a type-to-filter combobox WITHOUT replacing it. The real <select>
// stays in the DOM (visually hidden) as the source of truth, so every
// existing consumer keeps working untouched: $("#serverSelect").val(),
// $("#serverSelect option:selected").text(), $("#serverSelect option")
// iteration, and .change() handlers. A commit sets select.value and
// triggers jQuery "change", exactly like a native pick.
//
// Keyboard: ArrowDown/ArrowUp move the highlight (opening if closed),
// Enter commits the highlighted match, Escape closes and restores the
// current selection, Tab closes keeping the current selection.
// Screen readers see the standard combobox pattern (aria-expanded,
// aria-controls, aria-activedescendant, listbox/option roles); the
// duplicated hidden select is aria-hidden to avoid double announcement.
$(function () {
  "use strict";

  function escapeHtml(s) {
    return $("<div>").text(s).html(); // encode whatever the option label contains
  }

  function enhanceSelect(sel) {
    var $sel = $(sel);
    if ($sel.data("searchableEnhanced")) return;
    $sel.data("searchableEnhanced", true);

    // A select with no options must stay native: page logic inspects
    // its options (e.g. the "no servers configured" modal) and there is
    // nothing to filter anyway.
    if ($sel.find("option").length === 0) return;

    var options = [];
    $sel.find("option").each(function () {
      options.push({ value: this.value, text: $(this).text() });
    });

    var listId = (sel.id || "searchable-select") + "-list";

    // wrapper takes the select's inline sizing (width: 360px; max-width...)
    var $wrap = $('<span class="searchable-select-wrap"></span>');
    if (sel.getAttribute("style")) {
      $wrap.attr("style", sel.getAttribute("style"));
    }
    $sel.before($wrap);
    $wrap.append($sel); // keep the real select inside the wrapper

    var $input = $('<input type="text" class="form-control searchable-select-input">');
    $input.attr({
      autocomplete: "off",
      autocapitalize: "off",
      spellcheck: "false",
      role: "combobox",
      "aria-expanded": "false",
      "aria-autocomplete": "list",
      "aria-controls": listId,
      placeholder: $sel.attr("placeholder") || "Type to filter...",
    });

    var $chevron = $('<i class="fas fa-chevron-down searchable-select-chevron" aria-hidden="true"></i>');
    var $list = $('<ul class="searchable-select-list" role="listbox"></ul>').attr("id", listId).attr("hidden", true);
    $wrap.append($input).append($chevron).append($list);

    // the real select is now purely programmatic state
    $sel.addClass("searchable-select-hidden").attr({ tabindex: -1, "aria-hidden": "true" });

    // re-point the <label for="..."> at the visible input so clicking /
    // label-based accessible naming follow what the user actually sees
    var inputId = sel.id ? sel.id + "-searchable" : null;
    if (inputId) {
      $input.attr("id", inputId);
      $('label[for="' + sel.id + '"]').attr("for", inputId);
    }

    var current = function () {
      // the hidden select is the truth; its selectedIndex drives display
      var idx = sel.selectedIndex;
      return idx >= 0 ? options[idx] : null;
    };

    var inputText = function () {
      var c = current();
      $input.val(c ? c.text : "");
    };
    inputText();

    var open = false;
    var matches = []; // indices into options for the currently rendered list
    var highlight = -1; // index into matches

    function renderMatches(query) {
      var q = (query || "").toLowerCase();
      matches = [];
      for (var i = 0; i < options.length; i++) {
        if (!q || options[i].text.toLowerCase().indexOf(q) !== -1) {
          matches.push(i);
        }
      }
      $list.empty();
      if (matches.length === 0) {
        $list.append('<li class="searchable-select-empty" role="presentation">No matches</li>');
        return;
      }
      matches.forEach(function (optIdx, mIdx) {
        var $li = $('<li role="option"></li>')
          .attr("id", listId + "-" + mIdx)
          .attr("aria-selected", "false")
          .data("optIndex", optIdx)
          .html(escapeHtml(options[optIdx].text));
        var c = current();
        if (c && options[optIdx].value === c.value) {
          $li.addClass("searchable-select-current");
        }
        $list.append($li);
      });
    }

    function setHighlight(mIdx) {
      highlight = mIdx;
      $list.children().removeClass("searchable-select-active");
      if (mIdx >= 0 && mIdx < matches.length) {
        $list.children().eq(mIdx).addClass("searchable-select-active");
        $input.attr("aria-activedescendant", listId + "-" + mIdx);
      } else {
        $input.removeAttr("aria-activedescendant");
      }
    }

    function highlightCurrentOrFirst() {
      var c = current();
      var pos = 0;
      if (c) {
        for (var i = 0; i < matches.length; i++) {
          if (options[matches[i]].value === c.value) {
            pos = i;
            break;
          }
        }
      }
      setHighlight(matches.length ? pos : -1);
    }

    function openList() {
      if (!open) {
        open = true;
        $list.attr("hidden", false);
        $input.attr("aria-expanded", "true");
      }
      renderMatches($input.val());
      highlightCurrentOrFirst();
    }

    function closeList() {
      open = false;
      $list.attr("hidden", true);
      $input.attr("aria-expanded", "false").removeAttr("aria-activedescendant");
      setHighlight(-1);
      inputText(); // discard any half-typed filter
    }

    function commit(optIdx) {
      if (optIdx < 0 || optIdx >= options.length) return;
      if (sel.value !== options[optIdx].value) {
        sel.value = options[optIdx].value;
        // native assignment does not fire the native change event;
        // jQuery's trigger covers the .change(...) handlers the pages
        // attach (server.js, client.js, create-client.js)
        $sel.trigger("change");
      }
      inputText();
    }

    // --- input events -------------------------------------------------
    $input.on("focus", function () {
      var el = this;
      // combobox convention: focusing selects the current label so the
      // first typed char replaces it (otherwise the label would prefix
      // every query). Deferred: select() during focus is flaky in some
      // browsers.
      setTimeout(function () {
        el.select();
      }, 0);
      openList();
    });

    // clicking places the caret like a normal text field; keep the list
    // open but do not force a selection
    $input.on("click", function () {
      openList();
    });

    $input.on("input", function () {
      openList();
    });

    $input.on("keydown", function (e) {
      var key = e.key;
      if (key === "ArrowDown" || key === "ArrowUp") {
        e.preventDefault();
        if (!open) {
          openList(false);
          return;
        }
        if (matches.length === 0) return;
        var next = key === "ArrowDown" ? highlight + 1 : highlight - 1;
        if (next < 0) next = matches.length - 1;
        if (next >= matches.length) next = 0;
        setHighlight(next);
      } else if (key === "Enter") {
        e.preventDefault();
        if (open && highlight >= 0 && highlight < matches.length) {
          commit(matches[highlight]);
        }
        closeList();
      } else if (key === "Escape") {
        e.preventDefault();
        closeList(); // inputText() inside restores the selection
      } else if (key === "Tab") {
        closeList();
        // not prevented: focus moves on
      }
    });

    // mousedown, not click: blur on the input fires before click and
    // would close the list before the click lands (desktop). preventDefault
    // keeps focus on the input, so blur does not fire at all.
    var blurTimer = null;
    $list.on("mousedown", "li[role=option]", function (e) {
      e.preventDefault();
      if (blurTimer) {
        clearTimeout(blurTimer);
        blurTimer = null;
      }
      commit($(this).data("optIndex"));
      closeList();
    });

    // touch fallback: some mobile browsers blur the input on tap before
    // anything else, so blur only closes after a short grace period and a
    // click on an option (which still lands on a visible list) commits.
    $list.on("click", "li[role=option]", function (e) {
      e.preventDefault();
      commit($(this).data("optIndex"));
      closeList();
    });

    $input.on("blur", function () {
      // Tab/click-away closes; the grace period lets a touch tap on a
      // still-visible option land before the list disappears
      if (!open) return;
      blurTimer = setTimeout(function () {
        blurTimer = null;
        if (open) closeList();
      }, 150);
    });

    // chevron is decorative; clicking the wrapper focuses the input
    $chevron.on("mousedown", function (e) {
      e.preventDefault();
      $input.trigger("focus");
    });

    // if page code ever re-renders options (none does today, but this
    // keeps display honest if that changes) the label re-syncs on change
    $sel.on("change.searchableSelect", function () {
      inputText();
      if (open) renderMatches($input.val());
    });
  }

  // Opt-in per template: selects carry class "searchable-select".
  $(".searchable-select").each(function () {
    enhanceSelect(this);
  });
});
