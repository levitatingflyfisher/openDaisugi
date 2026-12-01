/* openDaisugi Liquid UI Runtime (strict CSP script-src 'self', zero dependencies)
 * Powers table sort/filter, checklist counters, Warden-bound approval/form actions,
 * artifact copy/download, gallery tab switching, and offline prompt synthesizer.
 */
(function () {
  "use strict";

  function parseManifests() {
    var map = {};
    var nodes = document.querySelectorAll("template.lq-runtime-manifest");
    for (var i = 0; i < nodes.length; i++) {
      var sid = nodes[i].getAttribute("data-surface-id");
      if (!sid) continue;
      try {
        var rawManifest = nodes[i].content ? nodes[i].content.textContent : nodes[i].textContent;
        map[sid] = JSON.parse(rawManifest || "{}");
      } catch (_err) {
        map[sid] = {};
      }
    }
    return map;
  }

  var manifests = parseManifests();

  function fnv1aHex(str) {
    var h = 2166136261;
    for (var i = 0; i < str.length; i++) {
      h ^= str.charCodeAt(i);
      h = (h + (h << 1) + (h << 4) + (h << 7) + (h << 8) + (h << 24)) >>> 0;
    }
    return ("00000000" + h.toString(16)).slice(-8);
  }

  function findSurfaceId(el) {
    var surface = el.closest(".lq-surface");
    return surface ? surface.getAttribute("data-surface-id") : "";
  }

  function setReceipt(blockId, text, state) {
    var node = document.querySelector('[data-receipt-for="' + blockId + '"]');
    if (!node) return;
    node.textContent = text;
    if (state) {
      node.setAttribute("data-state", state);
    } else {
      node.removeAttribute("data-state");
    }
  }

  function dispatchBoundAction(surfaceId, actionId, args, blockId, decision) {
    var manifest = manifests[surfaceId];
    if (!manifest || !manifest.actions || !manifest.actions[actionId]) {
      setReceipt(blockId, "DENIED fail-closed: undeclared action '" + actionId + "'.", "denied");
      return;
    }
    var act = manifest.actions[actionId];
    if (decision === "deny") {
      setReceipt(
        blockId,
        "Denied by operator | action=" + actionId + " | envelope=" + act.warden_envelope + " | tool not invoked",
        "denied"
      );
      return;
    }

    var isLiveServer = document.body.getAttribute("data-live-api") === "true";
    if (isLiveServer) {
      fetch("/api/liquid/action", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          surface_id: surfaceId,
          action_id: actionId,
          args: args,
        }),
      })
        .then(function (resp) {
          return resp.json().then(function (data) {
            return { ok: resp.ok, data: data };
          });
        })
        .then(function (res) {
          if (res.ok && res.data && res.data.ok) {
            setReceipt(
              blockId,
              "ALLOWED (" +
                res.data.mode +
                ") | tool=" +
                res.data.tool +
                " | envelope=" +
                res.data.warden_envelope +
                " | receipt=" +
                res.data.receipt_hash,
              "allowed"
            );
          } else {
            var msg =
              res.data && res.data.error && res.data.error.message
                ? res.data.error.message
                : "Warden rejected action";
            setReceipt(blockId, "DENIED fail-closed: " + msg, "denied");
          }
        })
        .catch(function () {
          setReceipt(blockId, "DENIED fail-closed: local action endpoint unreachable.", "denied");
        });
      return;
    }

    // Static / dry-run deterministic local envelope receipt
    var stamp = fnv1aHex(surfaceId + "|" + actionId + "|" + JSON.stringify(args));
    setReceipt(
      blockId,
      "VERIFIED (" +
        act.mode +
        ") | tool=" +
        act.tool +
        " | envelope=" +
        act.warden_envelope +
        " | receipt=lq_" +
        stamp,
      "allowed"
    );
  }

  function wireTables(root) {
    var tables = root.querySelectorAll("table[data-sortable-table]");
    for (var i = 0; i < tables.length; i++) {
      (function (table) {
        var tid = table.getAttribute("data-sortable-table");
        var tbody = table.querySelector("tbody");
        if (!tbody) return;
        var sortState = { col: -1, asc: true };

        var buttons = table.querySelectorAll(".lq-sort-btn");
        for (var b = 0; b < buttons.length; b++) {
          buttons[b].addEventListener("click", function (ev) {
            var btn = ev.currentTarget;
            var col = parseInt(btn.getAttribute("data-col-index"), 10);
            var isNum = btn.getAttribute("data-numeric") === "true";
            sortState.asc = sortState.col === col ? !sortState.asc : true;
            sortState.col = col;

            var rows = Array.prototype.slice.call(tbody.querySelectorAll("tr"));
            rows.sort(function (a, bRow) {
              var ta = (a.children[col] && a.children[col].textContent ? a.children[col].textContent : "").trim();
              var tb = (bRow.children[col] && bRow.children[col].textContent ? bRow.children[col].textContent : "").trim();
              if (isNum) {
                var na = parseFloat(ta.replace(/[^0-9.-]/g, ""));
                var nb = parseFloat(tb.replace(/[^0-9.-]/g, ""));
                if (!isNaN(na) && !isNaN(nb)) {
                  return sortState.asc ? na - nb : nb - na;
                }
              }
              return sortState.asc ? ta.localeCompare(tb) : tb.localeCompare(ta);
            });
            for (var r = 0; r < rows.length; r++) {
              tbody.appendChild(rows[r]);
            }
            var inds = table.querySelectorAll(".lq-sort-ind");
            for (var k = 0; k < inds.length; k++) {
              inds[k].textContent = "";
            }
            var myInd = btn.querySelector(".lq-sort-ind");
            if (myInd) myInd.textContent = sortState.asc ? "▲" : "▼";
          });
        }

        var filterInput = root.querySelector('input[data-filter-table="' + tid + '"]');
        if (filterInput) {
          filterInput.addEventListener("input", function () {
            var q = filterInput.value.trim().toLowerCase();
            var rows = tbody.querySelectorAll("tr");
            for (var r = 0; r < rows.length; r++) {
              var txt = (rows[r].textContent || "").toLowerCase();
              rows[r].hidden = q.length > 0 && txt.indexOf(q) === -1;
            }
          });
        }
      })(tables[i]);
    }
  }

  function wireChecklists(root) {
    var lists = root.querySelectorAll("section.lq-checklist");
    for (var i = 0; i < lists.length; i++) {
      (function (sec) {
        var bid = sec.getAttribute("id");
        var boxes = sec.querySelectorAll("input.lq-chk-box");
        var badge = sec.querySelector('[data-check-progress="' + bid + '"]');
        function update() {
          var done = 0;
          for (var j = 0; j < boxes.length; j++) {
            if (boxes[j].checked) done++;
          }
          if (badge) badge.textContent = done + "/" + boxes.length + " complete";
        }
        for (var j = 0; j < boxes.length; j++) {
          boxes[j].addEventListener("change", update);
        }
      })(lists[i]);
    }
  }

  function wireApprovalsAndForms(root) {
    var approvalBtns = root.querySelectorAll("button[data-approval-decision]");
    for (var i = 0; i < approvalBtns.length; i++) {
      approvalBtns[i].addEventListener("click", function (ev) {
        var btn = ev.currentTarget;
        var approval = btn.closest(".lq-approval");
        if (!approval) return;
        var bid = approval.getAttribute("id") || "";
        var sid = findSurfaceId(approval);
        var aid = btn.getAttribute("data-action-id") || "";
        var decision = btn.getAttribute("data-approval-decision") || "deny";
        var rawArgs = btn.getAttribute("data-args") || "{}";
        var parsedArgs = {};
        try {
          parsedArgs = JSON.parse(rawArgs);
        } catch (_e) {
          parsedArgs = {};
        }
        dispatchBoundAction(sid, aid, parsedArgs, bid, decision);
      });
    }

    var forms = root.querySelectorAll("form[data-action-form]");
    for (var f = 0; f < forms.length; f++) {
      forms[f].addEventListener("submit", function (ev) {
        ev.preventDefault();
        var form = ev.currentTarget;
        var sid = findSurfaceId(form);
        var aid = form.getAttribute("data-action-form") || "";
        var bid = form.getAttribute("data-block-id") || "";
        var manifest = manifests[sid] || {};
        var schemaProps =
          manifest.actions && manifest.actions[aid] && manifest.actions[aid].args_schema
            ? manifest.actions[aid].args_schema.properties || {}
            : {};
        var fd = new FormData(form);
        var payload = {};
        fd.forEach(function (val, key) {
          var prop = schemaProps[key] || {};
          if (prop.type === "integer") {
            payload[key] = parseInt(String(val), 10);
          } else if (prop.type === "number") {
            payload[key] = parseFloat(String(val));
          } else {
            payload[key] = String(val);
          }
        });
        dispatchBoundAction(sid, aid, payload, bid, "approve");
      });
    }
  }

  function wireArtifacts(root) {
    var copyBtns = root.querySelectorAll("button[data-copy-target]");
    for (var i = 0; i < copyBtns.length; i++) {
      copyBtns[i].addEventListener("click", function (ev) {
        var btn = ev.currentTarget;
        var target = document.getElementById(btn.getAttribute("data-copy-target"));
        if (!target) return;
        var text = target.textContent || "";
        if (navigator.clipboard && navigator.clipboard.writeText) {
          navigator.clipboard.writeText(text).then(function () {
            btn.textContent = "Copied";
            setTimeout(function () {
              btn.textContent = "Copy";
            }, 1400);
          });
        }
      });
    }

    var dlBtns = root.querySelectorAll("button[data-download-target]");
    for (var j = 0; j < dlBtns.length; j++) {
      dlBtns[j].addEventListener("click", function (ev) {
        var btn = ev.currentTarget;
        var target = document.getElementById(btn.getAttribute("data-download-target"));
        if (!target) return;
        var fname = btn.getAttribute("data-filename") || "artifact.txt";
        var blob = new Blob([target.textContent || ""], { type: "text/plain;charset=utf-8" });
        var url = URL.createObjectURL(blob);
        var a = document.createElement("a");
        a.href = url;
        a.download = fname;
        document.body.appendChild(a);
        a.click();
        a.remove();
        setTimeout(function () {
          URL.revokeObjectURL(url);
        }, 500);
      });
    }
  }

  function wireSurface(root) {
    wireTables(root);
    wireChecklists(root);
    wireApprovalsAndForms(root);
    wireArtifacts(root);
  }

  // Gallery tabs
  var tabBtns = document.querySelectorAll(".lq-tab-btn[data-surface-tab]");
  function activateTab(surfaceId) {
    for (var i = 0; i < tabBtns.length; i++) {
      var active = tabBtns[i].getAttribute("data-surface-tab") === surfaceId;
      tabBtns[i].setAttribute("aria-selected", active ? "true" : "false");
    }
    var panels = document.querySelectorAll(".lq-surface-panel[data-surface-panel]");
    for (var p = 0; p < panels.length; p++) {
      var match = panels[p].getAttribute("data-surface-panel") === surfaceId;
      panels[p].hidden = !match;
    }
  }

  for (var t = 0; t < tabBtns.length; t++) {
    tabBtns[t].addEventListener("click", function (ev) {
      activateTab(ev.currentTarget.getAttribute("data-surface-tab"));
    });
  }

  // Prompt-to-Liquid-UI bar (works live on serve_liquid.py AND offline in static preview)
  var synthForm = document.getElementById("lq-synth-form");
  var synthStatus = document.getElementById("lq-synth-status");
  if (synthForm) {
    synthForm.addEventListener("submit", function (ev) {
      ev.preventDefault();
      var input = document.getElementById("lq-synth-prompt");
      var prompt = input ? input.value.trim() : "";
      if (!prompt) return;

      var isLiveServer = document.body.getAttribute("data-live-api") === "true";
      if (isLiveServer) {
        if (synthStatus) synthStatus.textContent = "Synthesizing and validating liquid.v1 surface...";
        fetch("/api/liquid/synthesize", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ prompt: prompt }),
        })
          .then(function (resp) {
            return resp.json().then(function (d) {
              return { ok: resp.ok, data: d };
            });
          })
          .then(function (res) {
            if (!res.ok || !res.data || !res.data.ok) {
              var msg =
                res.data && res.data.error && res.data.error.message
                  ? res.data.error.message
                  : "Synthesis failed";
              if (synthStatus) synthStatus.textContent = "Rejected: " + msg;
              return;
            }
            var slot = document.getElementById("lq-custom-panel");
            if (slot) {
              slot.innerHTML = res.data.html_fragment;
              manifests = parseManifests();
              wireSurface(slot);
              activateTab("__custom__");
              var customTab = document.querySelector('[data-surface-tab="__custom__"]');
              if (customTab) customTab.hidden = false;
            }
            if (synthStatus) {
              synthStatus.textContent =
                "Compiled " + res.data.surface_id + " (" + res.data.blocks + " blocks, digest " + res.data.digest + ").";
            }
          })
          .catch(function () {
            if (synthStatus) synthStatus.textContent = "Local synthesis server unavailable.";
          });
        return;
      }

      // Offline static mode: route prompt to best matching compiled problem surface
      var lower = prompt.toLowerCase();
      var chosen = "release-readiness-triage";
      if (lower.indexOf("vendor") !== -1 || lower.indexOf("part") !== -1 || lower.indexOf("bom") !== -1 || lower.indexOf("buy") !== -1 || lower.indexOf("supplier") !== -1) {
        chosen = "vendor-part-sourcing";
      } else if (lower.indexOf("model") !== -1 || lower.indexOf("bench") !== -1 || lower.indexOf("cost") !== -1 || lower.indexOf("token") !== -1 || lower.indexOf("context") !== -1) {
        chosen = "model-benchmark-workbench";
      } else if (lower.indexOf("week") !== -1 || lower.indexOf("brief") !== -1 || lower.indexOf("household") !== -1 || lower.indexOf("schedule") !== -1 || lower.indexOf("priority") !== -1) {
        chosen = "weekly-priority-brief";
      }
      activateTab(chosen);
      if (synthStatus) {
        synthStatus.textContent =
          "Offline preview routed prompt to compiled surface '" +
          chosen +
          "'. Run serve_liquid.py for live custom synthesis.";
      }
    });
  }

  // Light / Dark theme toggle
  var themeBtn = document.querySelector("[data-theme-toggle]");
  if (themeBtn) {
    themeBtn.addEventListener("click", function () {
      var isDark = document.documentElement.getAttribute("data-theme") === "dark";
      if (isDark) {
        document.documentElement.removeAttribute("data-theme");
        themeBtn.textContent = "Dark mode";
      } else {
        document.documentElement.setAttribute("data-theme", "dark");
        themeBtn.textContent = "Paper mode";
      }
    });
  }

  wireSurface(document);
})();
