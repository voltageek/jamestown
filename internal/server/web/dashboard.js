(() => {
  "use strict";

  const $ = (id) => document.getElementById(id);

  let state = {
    title: "Network Roll-Call",
    server_name: "Server",
    is_rollcall: false,
    expected_count: 0,
    summaries: [],
    active_sessions: [],
    queue: { active: null, waiting: [] },
  };

  let activeFilter = "all";
  let searchQuery = "";
  const expandedSites = new Set();
  const selectedRunIndex = new Map(); // site -> history index

  function esc(s) {
    return String(s == null ? "" : s).replace(/[&<>"']/g, (c) => ({
      "&": "&amp;",
      "<": "&lt;",
      ">": "&gt;",
      '"': "&quot;",
      "'": "&#39;",
    }[c]));
  }

  function fmtNum(v, digits = 1, unit = "") {
    if (v == null) return "-";
    return `${Number(v).toFixed(digits)}${unit}`;
  }

  function fmtDelta(curr, prev, digits = 1, unit = "", invertGood = false) {
    if (curr == null || prev == null) return "";
    const diff = curr - prev;
    if (Math.abs(diff) < 0.05) return "";
    const sign = diff > 0 ? "+" : "";
    const good = invertGood ? diff < 0 : diff > 0;
    const cls = good ? "ok" : "warn";
    return `<span class="delta ${cls}">vs prev: ${sign}${diff.toFixed(digits)}${unit}</span>`;
  }

  function renderStats() {
    const sums = state.summaries || [];
    let checkedExpected = 0;
    let healthy = 0;
    let degraded = 0;
    let failed = 0;
    let missing = 0;
    let totalRuns = 0;

    for (const s of sums) {
      totalRuns += s.run_count || 0;
      if (s.expected && s.checked_in) checkedExpected++;
      if (!s.checked_in || s.status === "missing") missing++;
      else if (s.status === "healthy") healthy++;
      else if (s.status === "degraded") degraded++;
      else if (s.status === "failed") failed++;
    }

    if (state.is_rollcall) {
      $("dashTitle").textContent = `${state.title} — ${state.server_name}`;
      $("statPrimaryLabel").textContent = "Branches Checked In";
      $("statPrimaryValue").textContent = `${checkedExpected} / ${state.expected_count}`;
      $("statMissingCard").classList.remove("hidden");
      $("chipMissing").classList.remove("hidden");
    } else {
      $("dashTitle").textContent = `${state.title} (${state.server_name})`;
      $("statPrimaryLabel").textContent = "Total Test Runs";
      $("statPrimaryValue").textContent = `${totalRuns} (${sums.length} hosts)`;
      $("statMissingCard").classList.add("hidden");
      $("chipMissing").classList.add("hidden");
    }

    $("statHealthy").textContent = healthy;
    $("statDegraded").textContent = degraded;
    $("statFailed").textContent = failed;
    $("statMissing").textContent = missing;
  }

  function renderActiveBanner() {
    const sessions = state.active_sessions || [];
    const q = state.queue || {};
    const items = [];

    if (q.active) {
      items.push(`<b>${esc(q.active.site)}</b> (${esc(q.active.ip)}): running ${esc(q.active.phase)}`);
    }
    if (q.waiting && q.waiting.length) {
      for (const w of q.waiting) {
        items.push(`<b>${esc(w.site)}</b>: queued #${w.position} (~${w.eta_sec}s)`);
      }
    }
    for (const sess of sessions) {
      const dupActive = q.active && q.active.ip === sess.ip && q.active.site === sess.site;
      const dupWait = q.waiting && q.waiting.some((w) => w.ip === sess.ip && w.site === sess.site);
      if (!dupActive && !dupWait) {
        items.push(`<b>${esc(sess.site)}</b> (${esc(sess.ip)}): ${esc(sess.stage)}`);
      }
    }

    const banner = $("activeBanner");
    if (items.length === 0) {
      banner.classList.add("hidden");
      return;
    }
    banner.innerHTML = `<b>Tests in progress:</b> ${items.join(" &middot; ")}`;
    banner.classList.remove("hidden");
  }

  function matchesFilter(s) {
    if (activeFilter !== "all" && s.status !== activeFilter) {
      return false;
    }
    if (!searchQuery) return true;
    const q = searchQuery.toLowerCase();
    if (s.site.toLowerCase().includes(q)) return true;
    if (s.latest) {
      const r = s.latest;
      if ((r.ip || "").toLowerCase().includes(q)) return true;
      if ((r.note || "").toLowerCase().includes(q)) return true;
      if ((r.conn_type || "").toLowerCase().includes(q)) return true;
      if ((r.reasons || []).some((x) => x.toLowerCase().includes(q))) return true;
    }
    return false;
  }

  function renderTable() {
    const tbody = $("tableBody");
    const list = (state.summaries || []).filter(matchesFilter);

    if (list.length === 0) {
      tbody.innerHTML = `<tr><td colspan="9" class="mute">No sites or test reports match the current filter.</td></tr>`;
      return;
    }

    const rowsHTML = [];
    for (const s of list) {
      if (!s.checked_in || !s.latest) {
        rowsHTML.push(`
          <tr>
            <td><b>${esc(s.site)}</b></td>
            <td><span class="badge missing">Not checked in</span></td>
            <td colspan="7" class="mute">Waiting for report&hellip;</td>
          </tr>
        `);
        continue;
      }

      const r = s.latest;
      const p = s.previous || null;
      const isOpen = expandedSites.has(s.site);
      const runsBadge = s.run_count > 1 ? ` <span class="badge neutral">${s.run_count} runs</span>` : "";
      const connTag = r.conn_type && r.conn_type !== "unknown" ? `<div class="subtext">${esc(r.conn_type)}</div>` : "";
      const reasonSub =
        r.reasons && r.reasons.length
          ? `<div class="subtext">${esc(r.reasons[0])}${r.reasons.length > 1 ? ` (+${r.reasons.length - 1})` : ""}</div>`
          : "";

      let udpCell = "-";
      if (r.udp_status === "ok") {
        udpCell = `${fmtNum(r.udp_loss, 1, "%")} / ${fmtNum(r.udp_jitter, 1, " ms")}`;
      } else if (r.udp_status === "blocked") {
        udpCell = `<span class="warn">UDP Blocked</span>`;
      } else {
        udpCell = `<span class="mute">${esc(r.udp_status || "-")}</span>`;
      }

      const downCell = r.speed_skipped
        ? `<span class="mute">Skipped</span>`
        : `${fmtNum(r.down, 1, " Mbps")}${r.down_bloat != null ? ` <span class="subtext">(+${ Math.round(r.down_bloat) } ms)</span>` : ""}${p ? fmtDelta(r.down, p.down, 1, " Mbps", false) : ""}`;

      const upCell = r.speed_skipped
        ? `<span class="mute">Skipped</span>`
        : `${fmtNum(r.up, 1, " Mbps")}${r.up_bloat != null ? ` <span class="subtext">(+${ Math.round(r.up_bloat) } ms)</span>` : ""}${p ? fmtDelta(r.up, p.up, 1, " Mbps", false) : ""}`;

      const mtuTxt = r.ping_pmtu ? `${r.ping_pmtu} B` : r.tcp_mss ? `MSS ${r.tcp_mss}` : "-";
      const hopTxt = r.hops != null ? `${r.hops} hops` : "-";

      rowsHTML.push(`
        <tr class="clickable" data-site="${esc(s.site)}">
          <td><b>${isOpen ? "&#9662;" : "&#9656;"} ${esc(s.site)}</b>${runsBadge}${connTag}</td>
          <td><span class="badge ${esc(s.status)}">${esc(capitalize(s.status))}</span>${reasonSub}</td>
          <td>${esc(r.time)}</td>
          <td>${esc(r.ip)}</td>
          <td>${fmtNum(r.lat_med, 0, " ms")}${p ? fmtDelta(r.lat_med, p.lat_med, 0, " ms", true) : ""}</td>
          <td>${udpCell}</td>
          <td>${downCell}</td>
          <td>${upCell}</td>
          <td>${esc(mtuTxt)} &middot; ${esc(hopTxt)}</td>
        </tr>
      `);

      if (isOpen) {
        rowsHTML.push(renderDetailDrawer(s));
      }
    }

    tbody.innerHTML = rowsHTML.join("");

    tbody.querySelectorAll("tr.clickable").forEach((tr) => {
      tr.onclick = () => {
        const site = tr.getAttribute("data-site");
        if (expandedSites.has(site)) expandedSites.delete(site);
        else expandedSites.add(site);
        renderTable();
      };
    });

    tbody.querySelectorAll("select.run-picker").forEach((sel) => {
      sel.onclick = (e) => e.stopPropagation();
      sel.onchange = () => {
        selectedRunIndex.set(sel.getAttribute("data-site"), Number(sel.value));
        renderTable();
      };
    });
  }

  function renderDetailDrawer(s) {
    const hist = s.history || [];
    const idx = Math.min(hist.length - 1, selectedRunIndex.get(s.site) || 0);
    const run = hist[idx];
    if (!run) return "";

    const runOptions = hist
      .map(
        (h, i) =>
          `<option value="${i}" ${i === idx ? "selected" : ""}>Run #${hist.length - i} — ${esc(h.time)} (${esc(capitalize(h.status))}, ${esc(h.conn_type || "n/a")})</option>`
      )
      .join("");

    const reasonsHTML =
      run.reasons && run.reasons.length
        ? `<ul class="reason-list">${run.reasons.map((x) => `<li>${esc(x)}</li>`).join("")}</ul>`
        : `<div class="ok" style="font-size:13px;">Passed all configured thresholds.</div>`;

    const epHTML =
      run.endpoints && run.endpoints.length
        ? `<ul class="reason-list">${run.endpoints
            .map((e) =>
              e.reachable
                ? `<li class="ok">${esc(e.name)}: Reachable (${fmtNum(e.duration_ms, 0, " ms")})</li>`
                : `<li class="bad">${esc(e.name)}: Unreachable (${esc(e.url)})</li>`
            )
            .join("")}</ul>`
        : `<div class="subtext">No custom target endpoints configured.</div>`;

    return `
      <tr class="detail-row">
        <td colspan="9">
          <div style="display:flex; flex-wrap:wrap; justify-content:space-between; align-items:center; gap:10px; margin-bottom:12px;">
            <div>
              <b>Diagnostic Details — ${esc(s.site)}</b>
              ${run.note ? `<span class="badge neutral" style="margin-left:8px;">Note: ${esc(run.note)}</span>` : ""}
            </div>
            <div>
              <label class="subtext" style="margin-right:6px;">Inspect historical run:</label>
              <select class="run-picker" data-site="${esc(s.site)}">${runOptions}</select>
            </div>
          </div>

          <div class="detail-grid">
            <div class="card" style="margin:0;">
              <b>Health Findings</b>
              ${reasonsHTML}
              ${run.mtu_warning ? `<div class="warn" style="font-size:13px; margin-top:6px;">${esc(run.mtu_warning)}</div>` : ""}
            </div>

            <div class="card" style="margin:0; font-size:13px;">
              <b>Transport &amp; Socket Metrics</b>
              <div>TCP RTT: min ${fmtNum(run.lat_min, 1)} / med ${fmtNum(run.lat_med, 1)} / p95 ${fmtNum(run.lat_p95, 1)} / max ${fmtNum(run.lat_max, 1, " ms")}</div>
              <div>UDP Probe: ${esc(run.udp_status)} (${run.udp_recv != null ? `${run.udp_recv}/${run.udp_sent} pkts, ooo=${run.udp_ooo || 0}` : "n/a"})</div>
              <div>TCP Retransmits (download): ${run.tcp_retrans != null ? run.tcp_retrans : "n/a"}</div>
              <div>TCP MSS: ${run.tcp_mss ? run.tcp_mss + " B" : "n/a"} &middot; Reverse Ping MTU: ${run.ping_pmtu ? run.ping_pmtu + " B" : run.icmp_reachable === false ? "ICMP filtered" : "n/a"} &middot; UDP Max Payload: ${run.udp_max_payload ? run.udp_max_payload + " B" : "n/a"}</div>
            </div>

            <div class="card" style="margin:0; font-size:13px;">
              <b>Endpoint / Split-DNS Checks</b>
              ${epHTML}
            </div>
          </div>

          <div style="font-size:13px; font-weight:600; margin-bottom:6px;">Reverse Traceroute (${run.hops != null ? run.hops + " hops" : "n/a"})</div>
          <pre>${esc(run.trace || "No trace recorded for this run.")}</pre>
        </td>
      </tr>
    `;
  }

  function capitalize(s) {
    if (!s) return "";
    return s.charAt(0).toUpperCase() + s.slice(1);
  }

  function renderAll() {
    renderStats();
    renderActiveBanner();
    renderTable();
  }

  async function loadInitial() {
    try {
      const r = await fetch("/api/state", { cache: "no-store" });
      if (r.ok) {
        state = Object.assign(state, await r.json());
        renderAll();
      }
    } catch (_) {}
  }

  function connectSSE() {
    const es = new EventSource("/api/events");
    es.onopen = () => {
      $("liveDot").style.background = "var(--ok)";
      $("liveStatus").textContent = "Live updates active";
    };
    es.onerror = () => {
      $("liveDot").style.background = "var(--warn)";
      $("liveStatus").textContent = "Reconnecting to live stream...";
    };
    es.addEventListener("report", (ev) => {
      try {
        const d = JSON.parse(ev.data);
        if (d.summaries) state.summaries = d.summaries;
        renderAll();
      } catch (_) {}
    });
    es.addEventListener("sessions", (ev) => {
      try {
        state.active_sessions = JSON.parse(ev.data) || [];
        renderActiveBanner();
      } catch (_) {}
    });
    es.addEventListener("queue", (ev) => {
      try {
        state.queue = JSON.parse(ev.data) || {};
        renderActiveBanner();
      } catch (_) {}
    });
  }

  $("filterGroup").querySelectorAll("button.chip").forEach((btn) => {
    btn.onclick = () => {
      $("filterGroup").querySelectorAll("button.chip").forEach((b) => b.classList.remove("active"));
      btn.classList.add("active");
      activeFilter = btn.getAttribute("data-filter");
      renderTable();
    };
  });

  $("searchBox").oninput = (ev) => {
    searchQuery = ev.target.value.trim();
    renderTable();
  };

  loadInitial().then(connectSSE);
})();
