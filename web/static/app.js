(function () {
    "use strict";

    const maxRows = 1000;

    let paused = false;
    let pending = [];
    let eventSource = null;
    let peripherals = [];
    let selectedPeripheral = null;
    let pendingPowerAction = "";
    let powerSubmitting = false;

    const $ = (id) => document.getElementById(id);

    function setText(id, text) {
        const el = $(id);
        if (el) el.textContent = text;
    }

    function api(path, opts) {
        return fetch(path, opts).then(async (r) => {
            const data = await r.json().catch(() => ({}));
            if (!r.ok) {
                throw new Error(data.error && data.error.message ? data.error.message : r.statusText);
            }
            return data;
        });
    }

    // Tab switching
    document.querySelectorAll("[data-tab]").forEach((btn) => {
        btn.addEventListener("click", () => {
            document.querySelectorAll("[data-tab]").forEach((b) => {
                b.classList.toggle("active", b === btn);
            });
            document.querySelectorAll(".tab-panel").forEach((p) => {
                p.classList.toggle("active", p.id === btn.dataset.tab);
            });
        });
    });

    function addLog(msg) {
        if (paused) {
            pending.push(msg);
            return;
        }

        const pane = $("logOutput");
        const row = document.createElement("div");
        row.className = "log-row " + (msg.priority_label || "unknown");

        [
            new Date(msg.timestamp).toLocaleTimeString(),
            msg.source_name || msg.source_id || "",
            msg.priority_label || String(msg.priority),
            msg.message || ""
        ].forEach((t) => {
            const s = document.createElement("span");
            s.textContent = t;
            row.appendChild(s);
        });

        pane.appendChild(row);

        // Limit number of rows
        while (pane.children.length > maxRows) {
            pane.removeChild(pane.firstChild);
        }

        pane.scrollTop = pane.scrollHeight;
    }

    function connectLogs() {
        if (!window.EventSource) {
            setText("logState", "logs: unsupported");
            return;
        }

        if (eventSource) eventSource.close();

        const source = $("logSource").value;
        const url = "/api/v1/logs/stream" + (source ? "?source=" + encodeURIComponent(source) : "");

        const es = new EventSource(url);
        eventSource = es;

        es.onopen = () => setText("logState", "logs: connected");
        es.onerror = () => setText("logState", "logs: reconnecting");

        es.addEventListener("log", (ev) => {
            try {
                addLog(JSON.parse(ev.data));
            } catch (e) {
                console.error(e);
            }
        });
    }

    $("pauseLogs").addEventListener("click", () => {
        paused = !paused;
        $("pauseLogs").textContent = paused ? "Resume" : "Pause";

        if (!paused) {
            const copy = pending;
            pending = [];
            copy.forEach(addLog);
        }
    });

    $("clearLogs").addEventListener("click", () => {
        $("logOutput").textContent = "";
        pending = [];
    });

    function loadSources() {
        api("/api/v1/log-sources")
            .then((sources) => {
                const sel = $("logSource");
                const current = sel.value;
                sel.textContent = "";

                const all = document.createElement("option");
                all.value = "";
                all.textContent = "All sources";
                sel.appendChild(all);

                sources.forEach((src) => {
                    const opt = document.createElement("option");
                    opt.value = src.id;
                    opt.textContent = src.name;
                    sel.appendChild(opt);
                });

                sel.value = current;
                setText("journalState", sources.length ? "journal: configured" : "journal: disabled");
            })
            .catch(() => setText("journalState", "journal: source error"));
    }

    $("memoryForm").addEventListener("submit", (ev) => {
        ev.preventDefault();
        setText("memoryStatus", "Loading...");
        $("memoryStatus").className = "status";

        const p = new URLSearchParams(new FormData(ev.target));

        api("/api/v1/memory?" + p.toString())
            .then((d) => {
                $("memoryOutput").textContent = d.dump || "";
                $("memoryStatus").textContent = d.byte_count + " bytes";
                $("memoryStatus").className = "status ok";
            })
            .catch((e) => {
                $("memoryStatus").textContent = e.message;
                $("memoryStatus").className = "status error";
            });
    });

    $("clearMemory").addEventListener("click", () => {
        $("memoryOutput").textContent = "";
        setText("memoryStatus", "");
    });

    $("copyMemory").addEventListener("click", () => {
        navigator.clipboard?.writeText($("memoryOutput").textContent);
    });

    function loadPeripherals() {
        api("/api/v1/peripherals")
            .then((data) => {
                peripherals = data || [];
                renderPeripheralTree();

                if (!selectedPeripheral && peripherals.length) {
                    selectPeripheral(peripherals[0]);
                }
                if (!peripherals.length) {
                    setText("registerStatus", "No peripherals configured");
                }
            })
            .catch((e) => {
                setText("registerStatus", e.message);
                $("registerStatus").className = "status error";
            });
    }

    function renderPeripheralTree() {
        const tree = $("peripheralTree");
        tree.textContent = "";
        peripherals.forEach((p) => tree.appendChild(peripheralNode(p)));
    }

    function peripheralNode(p) {
        const wrap = document.createElement("div");
        wrap.className = "peripheral-node";

        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "btn btn-sm " +
            (selectedPeripheral && selectedPeripheral.path === p.path ? "btn-primary" : "btn-outline-secondary");
        btn.textContent = p.name;
        btn.addEventListener("click", () => selectPeripheral(p));

        wrap.appendChild(btn);

        if (p.sub_peripherals && p.sub_peripherals.length) {
            const children = document.createElement("div");
            children.className = "children";
            p.sub_peripherals.forEach((c) => children.appendChild(peripheralNode(c)));
            wrap.appendChild(children);
        }

        return wrap;
    }

    function selectPeripheral(p) {
        selectedPeripheral = p;
        renderPeripheralTree();
        renderPeripheral(p);
        refreshSelectedPeripheral();
    }

    function renderPeripheral(p) {
        const root = $("registerCatalog");
        root.textContent = "";

        const title = document.createElement("h2");
        title.className = "h5";
        title.textContent = "Register Catalog: " + p.name;
        root.appendChild(title);

        if (p.description) {
            const desc = document.createElement("p");
            desc.textContent = p.description;
            root.appendChild(desc);
        }

        (p.regions || []).forEach((region) => root.appendChild(regionPanel(region)));

        if (!p.regions || !p.regions.length) {
            const empty = document.createElement("p");
            empty.textContent = "No regions configured for this peripheral.";
            root.appendChild(empty);
        }
    }

    function regionPanel(region) {
        const panel = document.createElement("section");
        panel.className = "region-panel";
        panel.dataset.regionPath = region.path;

        const header = document.createElement("div");
        header.className = "region-header";

        const h = document.createElement("h3");
        h.className = "h6";
        h.textContent = `${region.name} (${region.base_address}, size ${region.size})`;
        header.appendChild(h);

        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "btn btn-sm btn-outline-primary";
        btn.textContent = "Refresh Region";
        btn.addEventListener("click", () => refreshRegion(region.path));
        header.appendChild(btn);

        panel.appendChild(header);

        const table = document.createElement("table");
        table.className = "table table-sm align-middle register-table";

        const head = document.createElement("thead");
        const headRow = document.createElement("tr");
        ["Name", "Description", "Offset", "Address", "Width", "Value", "Last Updated", ""].forEach((label) => {
            const th = document.createElement("th");
            th.textContent = label;
            headRow.appendChild(th);
        });
        head.appendChild(headRow);
        table.appendChild(head);

        const body = document.createElement("tbody");
        (region.registers || []).forEach((reg) => body.appendChild(registerRow(reg)));
        table.appendChild(body);

        panel.appendChild(table);
        return panel;
    }

    function registerRow(reg) {
        const tr = document.createElement("tr");
        tr.dataset.registerPath = reg.path;

        [reg.name, reg.description || "", reg.offset, reg.address, String(reg.width_bits), "", ""].forEach((v, i) => {
            const td = document.createElement("td");
            if (i === 2 || i === 3 || i === 5) {
                const code = document.createElement("code");
                code.textContent = v;
                td.appendChild(code);
            } else {
                td.textContent = v;
            }
            tr.appendChild(td);
        });

        const action = document.createElement("td");
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "btn btn-sm btn-outline-primary";
        btn.textContent = "Refresh";
        btn.addEventListener("click", () => refreshRegister(reg.path));
        action.appendChild(btn);
        tr.appendChild(action);

        return tr;
    }

    function refreshRegister(path) {
        const row = document.querySelector(`[data-register-path="${CSS.escape(path)}"]`);
        if (!row) return;

        row.children[6].textContent = "Loading";

        api("/api/v1/registers/" + encodeURIComponent(path))
            .then((reg) => updateRegisterRow(reg))
            .catch((e) => {
                row.children[6].textContent = e.message;
                row.children[6].className = "read-error";
            });
    }

    function refreshRegion(path) {
        const panel = document.querySelector(`[data-region-path="${CSS.escape(path)}"]`);
        if (!panel) return;

        api("/api/v1/regions/" + encodeURIComponent(path) + "/registers")
            .then((rows) => {
                rows.forEach(updateRegisterRow);
                setText("registerStatus", "(Last Updated: " + new Date().toLocaleTimeString() + ")");
                $("registerStatus").className = "status ok";
            })
            .catch((e) => {
                setText("registerStatus", e.message);
                $("registerStatus").className = "status error";
            });
    }

    function refreshSelectedPeripheral() {
        if (!selectedPeripheral) return;
        (selectedPeripheral.regions || []).forEach((region) => refreshRegion(region.path));
    }

    function updateRegisterRow(reg) {
        const row = document.querySelector(`[data-register-path="${CSS.escape(reg.path)}"]`);
        if (!row) return;

        row.children[5].textContent = "";
        const code = document.createElement("code");
        code.textContent = reg.value || "";
        row.children[5].appendChild(code);

        row.children[6].className = reg.read_error ? "read-error" : "";
        row.children[6].textContent = reg.read_error || (new Date().toLocaleTimeString());
    }

    $("refreshSelectedPeripheral").addEventListener("click", refreshSelectedPeripheral);

    $("logSource").addEventListener("change", () => {
        $("logOutput").textContent = "";
        pending = [];
        connectLogs();
    });

    function setupPowerControls() {
        const modalEl = $("powerModal");
        if (!modalEl) return;

        const modal = window.bootstrap ? new bootstrap.Modal(modalEl) : null;

        document.querySelectorAll("[data-power-action]").forEach((btn) => {
            btn.addEventListener("click", () => {
                pendingPowerAction = btn.dataset.powerAction;

                $("powerModalTitle").textContent = pendingPowerAction === "reboot"
                    ? "Confirm Host Reboot"
                    : "Confirm Host Shut Down";

                $("powerModalMessage").textContent = pendingPowerAction === "reboot"
                    ? "The host operating system will reboot."
                    : "The host operating system will power off and remain shut down.";

                $("powerModalError").textContent = "";
                $("confirmPowerAction").disabled = false;
                $("confirmPowerAction").textContent = pendingPowerAction === "reboot"
                    ? "Confirm Reboot"
                    : "Confirm Shut Down";

                if (modal) modal.show();
                else modalEl.hidden = false;
            });
        });

        $("confirmPowerAction").addEventListener("click", () => {
            if (powerSubmitting || !pendingPowerAction) return;

            powerSubmitting = true;
            $("confirmPowerAction").disabled = true;
            $("powerModalError").textContent = "";

            fetch("/api/v1/system/" + pendingPowerAction, {
                method: "POST",
                headers: {
                    "Content-Type": "application/json",
                    "X-Host-Control-Request": "power-action"
                },
                body: JSON.stringify({ confirm: true })
            })
            .then(async (r) => {
                const data = await r.json().catch(() => ({}));
                if (!r.ok) throw new Error(data.error && data.error.message ? data.error.message : r.statusText);

                document.querySelectorAll("[data-power-action]").forEach((b) => b.disabled = true);
                if (eventSource) eventSource.close();

                if (modal) modal.hide();

                const final = $("powerFinal");
                final.hidden = false;

                $("powerFinalTitle").textContent = pendingPowerAction === "reboot"
                    ? "Host reboot requested."
                    : "Host shutdown requested.";

                $("powerFinalMessage").textContent = pendingPowerAction === "reboot"
                    ? "Waiting for the host to restart."
                    : "This page will become unavailable.";

                if (pendingPowerAction === "reboot") startReconnectLoop();
            })
            .catch((e) => {
                powerSubmitting = false;
                $("confirmPowerAction").disabled = false;
                $("powerModalError").textContent = e.message;
            });
        });
    }

    function startReconnectLoop() {
        let inFlight = false;

        setInterval(() => {
            if (inFlight) return;
            inFlight = true;

            fetch("/healthz", { cache: "no-store" })
                .then((r) => {
                    if (r.ok) window.location.reload();
                })
                .catch(() => {})
                .finally(() => {
                    inFlight = false;
                });
        }, 3000);
    }

    // Initialize everything
    setupPowerControls();
    loadSources();
    connectLogs();
    loadPeripherals();

})();
