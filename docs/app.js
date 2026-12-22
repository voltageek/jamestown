(() => {
  "use strict";

  const $ = (id) => document.getElementById(id);

  // Sample roll-call dataset for interactive website preview
  const sitesData = [
    {
      site: "Kokomlemle (HQ)",
      status: "healthy",
      ip: "172.21.11.24",
      rtt: "2 ms",
      udp: "0.0% / 0.4 ms",
      down: "842.0 Mbps (+3 ms)",
      up: "615.4 Mbps (+5 ms)",
      mtu: "1500 B · 1 hop",
      detail: "Passed all configured thresholds. TCP MSS 1460 B · Reverse Path MTU 1500 B · 0 TCP retransmits.",
      trace: " 1  172.21.11.24  0.34 ms  0.29 ms",
    },
    {
      site: "Asokwa",
      status: "healthy",
      ip: "172.21.40.15",
      rtt: "24 ms",
      udp: "0.0% / 2.1 ms",
      down: "48.6 Mbps (+14 ms)",
      up: "21.4 Mbps (+28 ms)",
      mtu: "1420 B · 4 hops",
      detail: "Tunnel/encapsulation detected (Path MTU 1420 B, MSS properly clamped to 1380 B). All split-DNS targets reachable.",
      trace: " 1  172.21.11.1   0.51 ms\n 2  10.255.0.1    11.4 ms\n 3  10.255.0.40   22.1 ms\n 4  172.21.40.15  23.9 ms",
    },
    {
      site: "Tamale",
      status: "degraded",
      ip: "172.21.5.18",
      rtt: "58 ms",
      udp: "0.0% / 8.4 ms",
      down: "14.2 Mbps (+185 ms)",
      up: "4.1 Mbps (+210 ms)",
      mtu: "1400 B · 6 hops",
      detail: "Moderate bufferbloat +210 ms under upload load. TCP MSS (1460 -> 1500 MTU) exceeds reverse Path MTU (1400); check IPSec MSS clamping.",
      trace: " 1  172.21.11.1   0.48 ms\n 2  10.255.0.1    12.8 ms\n 3  10.255.4.2    39.2 ms\n 4  10.255.4.5    54.6 ms\n 5  172.21.5.1    57.1 ms\n 6  172.21.5.18   58.3 ms",
    },
    {
      site: "Wa",
      status: "failed",
      ip: "172.21.9.11",
      rtt: "112 ms",
      udp: "6.3% / 34.2 ms",
      down: "2.4 Mbps (+340 ms)",
      up: "0.4 Mbps (+410 ms)",
      mtu: "1400 B · 7 hops",
      detail: "Packet loss 6.3% (>= 5.0%) · Low upload 0.40 Mbps (< 0.5 Mbps) · Severe bufferbloat +410 ms under load · 19 TCP retransmits.",
      trace: " 1  172.21.11.1   0.50 ms\n 2  10.255.0.1    14.2 ms\n 3  10.255.8.1    62.5 ms\n 4  * *\n 5  172.21.9.1   109.4 ms\n 6  172.21.9.11  112.1 ms",
    },
    {
      site: "Cape Coast",
      status: "missing",
      ip: "-",
      rtt: "-",
      udp: "-",
      down: "-",
      up: "-",
      mtu: "-",
      detail: "",
      trace: "",
    },
  ];

  let expandedSite = "Tamale";

  function renderPreviewTable() {
    const tbody = $("previewTableBody");
    if (!tbody) return;
    const rows = [];
    for (const s of sitesData) {
      const open = expandedSite === s.site && s.status !== "missing";
      if (s.status === "missing") {
        rows.push(`
          <tr>
            <td><strong>${s.site}</strong></td>
            <td><span class="pill missing">Not checked in</span></td>
            <td colspan="6" style="color:var(--muted);" class="mono">Waiting for report...</td>
          </tr>
        `);
        continue;
      }
      rows.push(`
        <tr class="expandable" data-site="${s.site}">
          <td><strong>${open ? "▾" : "▸"} ${s.site}</strong></td>
          <td><span class="pill ${s.status}">${s.status[0].toUpperCase() + s.status.slice(1)}</span></td>
          <td class="mono">${s.ip}</td>
          <td class="mono">${s.rtt}</td>
          <td class="mono">${s.udp}</td>
          <td class="mono">${s.down}</td>
          <td class="mono">${s.up}</td>
          <td class="mono">${s.mtu}</td>
        </tr>
      `);
      if (open) {
        rows.push(`
          <tr>
            <td colspan="8" class="drawer-cell">
              <div><strong style="color:#E89B3C;">Findings:</strong> ${s.detail}</div>
              <pre>${s.trace}</pre>
            </td>
          </tr>
        `);
      }
    }
    tbody.innerHTML = rows.join("");
    tbody.querySelectorAll("tr.expandable").forEach((tr) => {
      tr.onclick = () => {
        const name = tr.getAttribute("data-site");
        expandedSite = expandedSite === name ? "" : name;
        renderPreviewTable();
      };
    });
  }

  // Preview mode tabs
  document.querySelectorAll("[data-preview]").forEach((btn) => {
    btn.onclick = () => {
      document.querySelectorAll("[data-preview]").forEach((b) => b.classList.remove("active"));
      btn.classList.add("active");
      const target = btn.getAttribute("data-preview");
      $("panelDashboard").classList.toggle("hidden", target !== "dashboard");
      $("panelClient").classList.toggle("hidden", target !== "client");
    };
  });

  // Simulate Cape Coast branch checking in live
  let simRunning = false;
  if ($("simulateBtn")) $("simulateBtn").onclick = async () => {
    if (simRunning) return;
    simRunning = true;
    const btn = $("simulateBtn");
    const banner = $("simBanner");
    btn.disabled = true;

    // Ensure roll-call tab is active
    document.querySelector('[data-preview="dashboard"]').click();

    const steps = [
      "Cape Coast (172.21.6.14) connected — measuring latency and packet loss...",
      "Cape Coast — 0.0% packet loss. Tracing path back to branch...",
      "Cape Coast — Running download & load test...",
      "Cape Coast — Running upload test...",
    ];

    banner.classList.remove("hidden");
    for (const msg of steps) {
      banner.textContent = msg;
      await new Promise((r) => setTimeout(r, 650));
    }

    const cc = sitesData.find((x) => x.site === "Cape Coast");
    if (cc) {
      Object.assign(cc, {
        status: "healthy",
        ip: "172.21.6.14",
        rtt: "19 ms",
        udp: "0.0% / 1.8 ms",
        down: "62.4 Mbps (+9 ms)",
        up: "28.9 Mbps (+16 ms)",
        mtu: "1500 B · 3 hops",
        detail: "Passed all configured thresholds. TCP MSS 1460 B · Reverse Path MTU 1500 B · 0 TCP retransmits.",
        trace: " 1  172.21.11.1   0.45 ms\n 2  10.255.0.6    15.8 ms\n 3  172.21.6.14   19.1 ms",
      });
      expandedSite = "Cape Coast";
      renderPreviewTable();
    }

    banner.textContent = "Cape Coast checked in — Healthy (saved to results.jsonl and broadcast via SSE).";
    setTimeout(() => {
      banner.classList.add("hidden");
    }, 3500);
    btn.textContent = "Re-run Simulation";
    btn.disabled = false;
    simRunning = false;
  };

  // Code snippet tabs
  const snippets = {
    adhoc: `# Run immediately in ad-hoc mode (no config file, no root required)
./jamestown

# Or choose a custom port (binds both TCP and WebRTC UDP on 9000)
./jamestown 9000

# Share the printed URL with users:
#   http://172.21.11.5:8080/
# Open the live dashboard:
#   http://172.21.11.5:8080/results`,
    yaml: `# Generate a commented starter config:
./jamestown --init-config sites.yaml

# sites.yaml
title: "Branch Connectivity Check"
server_name: "Kokomlemle (HQ)"
listen: ":8080"
speed_duration_sec: 5

thresholds:
  rtt_ms:    { warn: 80,  fail: 200 }
  loss_pct:  { warn: 1.0, fail: 5.0 }
  bloat_ms:  { warn: 100, fail: 300 }
  down_mbps: { warn: 5.0, fail: 1.0 }
  up_mbps:   { warn: 2.0, fail: 0.5 }

sites:
  - name: "Kokomlemle (HQ)"
    subnets: ["172.21.11.0/24", "192.168.0.0/24"]
  - name: "Asokwa"
    subnets: ["172.21.40.0/24", "10.17.100.0/24"]
  - name: "Tamale"
    subnets: ["172.21.5.0/24"]`,
    targets: `# Probe internal hostnames from each branch browser to catch split-DNS issues
./jamestown \\
  --config sites.yaml \\
  --target "HQ Intranet=https://intranet.corp.internal/" \\
  --target "ERP Portal=https://erp.corp.internal/" \\
  --target "Cloudflare HTTPS=https://1.1.1.1/"`,
    build: `# Clone and build zero-dependency static binaries
git clone https://github.com/voltageek/jamestown.git
cd jamestown

# Linux (static amd64)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/jamestown ./cmd/jamestown

# Windows (standalone .exe amd64)
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/jamestown.exe ./cmd/jamestown`,
  };

  let activeSnippet = "adhoc";
  function renderSnippet() {
    const el = $("codeDisplay");
    if (el) el.textContent = snippets[activeSnippet];
  }

  document.querySelectorAll("[data-code]").forEach((btn) => {
    btn.onclick = () => {
      document.querySelectorAll("[data-code]").forEach((b) => b.classList.remove("active"));
      btn.classList.add("active");
      activeSnippet = btn.getAttribute("data-code");
      renderSnippet();
    };
  });

  if ($("copyCodeBtn")) $("copyCodeBtn").onclick = async () => {
    try {
      await navigator.clipboard.writeText(snippets[activeSnippet]);
      $("copyCodeBtn").textContent = "Copied!";
      setTimeout(() => ($("copyCodeBtn").textContent = "Copy snippet"), 1600);
    } catch (_) {}
  };

  document.querySelectorAll("[data-copy]").forEach((btn) => {
    btn.onclick = async () => {
      try {
        await navigator.clipboard.writeText(btn.getAttribute("data-copy"));
        const old = btn.textContent;
        btn.textContent = "Copied!";
        setTimeout(() => (btn.textContent = old), 1600);
      } catch (_) {}
    };
  });

  renderPreviewTable();
  renderSnippet();
})();
