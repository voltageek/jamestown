(() => {
  "use strict";

  const $ = (id) => document.getElementById(id);

  let boot = {
    ip: "",
    auto_site: "",
    host: location.host,
    host_only: location.hostname,
    client_os_hint: "windows",
    title: "Network Connectivity Check",
    server_name: "Server",
    is_rollcall: false,
    sites: [],
    targets: [],
    thresholds: {
      rtt_ms: { warn: 80, fail: 200 },
      jitter_ms: { warn: 20, fail: 50 },
      loss_pct: { warn: 1, fail: 5 },
      bloat_ms: { warn: 100, fail: 300 },
      down_mbps: { warn: 5, fail: 1 },
      up_mbps: { warn: 2, fail: 0.5 },
    },
    speed_duration_sec: 5,
    tcp_info: {},
  };

  // Pre-build a 4 MiB incompressible buffer using xorshift32 seeded from crypto.getRandomValues.
  const UPLOAD_BUF_SIZE = 4 * 1024 * 1024;
  const randomBuffer = (() => {
    const buf = new Uint8Array(UPLOAD_BUF_SIZE);
    const u32 = new Uint32Array(buf.buffer);
    const seed = new Uint32Array(1);
    if (window.crypto && crypto.getRandomValues) {
      crypto.getRandomValues(seed);
    } else {
      seed[0] = (Date.now() ^ 0x9e3779b9) >>> 0;
    }
    let x = seed[0] || 0x6d2b79f5;
    for (let i = 0; i < u32.length; i++) {
      x ^= x << 13;
      x ^= x >>> 17;
      x ^= x << 5;
      u32[i] = x;
    }
    return buf;
  })();

  function setCell(id, text, cls) {
    const el = $(id);
    if (!el) return;
    el.textContent = text;
    el.className = cls || "";
  }

  function gradeLowBetter(val, band) {
    if (val == null || Number.isNaN(val)) return "mute";
    if (val >= band.fail) return "bad";
    if (val >= band.warn) return "warn";
    return "ok";
  }

  function gradeHighBetter(val, band) {
    if (val == null || Number.isNaN(val)) return "mute";
    if (val < band.fail) return "bad";
    if (val < band.warn) return "warn";
    return "ok";
  }

  function median(arr) {
    if (!arr.length) return null;
    const s = [...arr].sort((a, b) => a - b);
    const m = s.length >> 1;
    return s.length % 2 ? s[m] : (s[m - 1] + s[m]) / 2;
  }

  function percentile(arr, p) {
    if (!arr.length) return null;
    const s = [...arr].sort((a, b) => a - b);
    const idx = Math.min(s.length - 1, Math.max(0, Math.ceil((p / 100) * s.length) - 1));
    return s[idx];
  }

  function detectConnHint() {
    const navConn = navigator.connection || navigator.mozConnection || navigator.webkitConnection;
    if (!navConn || !navConn.type) return;
    const t = String(navConn.type).toLowerCase();
    if (t === "ethernet") $("connType").value = "ethernet";
    else if (t === "wifi") $("connType").value = "wifi";
    else if (t === "cellular") $("connType").value = "cellular";
  }

  function selectedSite() {
    if (boot.is_rollcall) {
      const v = $("siteSelect").value;
      if (v === "__other__") {
        return $("siteInput").value.trim() || "Other";
      }
      return v;
    }
    return $("siteInput").value.trim() || boot.ip || "Ad-hoc Client";
  }

  async function init() {
    detectConnHint();
    try {
      const r = await fetch("/api/bootstrap", { cache: "no-store" });
      if (r.ok) {
        boot = Object.assign(boot, await r.json());
      }
    } catch (_) {}

    document.title = boot.title || "Jamestown Network Check";
    $("speedLabel").textContent = `Include speed & bufferbloat test (~${boot.speed_duration_sec * 2}s)`;
    setCell("rowReach", `Connected to ${boot.server_name} (your IP: ${boot.ip || "unknown"})`, "ok");

    if (boot.targets && boot.targets.length > 0) {
      $("targetsRow").classList.remove("hidden");
    }

    const hostTarget = boot.host_only || location.hostname;
    const traceCmd =
      boot.client_os_hint === "linux" || boot.client_os_hint === "macos"
        ? `traceroute -n ${hostTarget}`
        : `tracert -d ${hostTarget}`;
    $("clientTraceCmd").textContent = traceCmd;

    if (boot.is_rollcall) {
      const sel = $("siteSelect");
      sel.innerHTML = "";
      boot.sites.forEach((s) => sel.add(new Option(s, s)));
      sel.add(new Option("Other / not listed", "__other__"));
      if (boot.auto_site) {
        sel.value = boot.auto_site;
        $("headline").textContent = `You are connecting from ${boot.auto_site}`;
      } else {
        $("headline").textContent = `Connected from ${boot.ip || "your network"}`;
      }
      sel.onchange = () => {
        if (sel.value === "__other__") {
          $("siteCustomWrap").classList.remove("hidden");
          $("siteInputLabel").textContent = "Custom branch / location name";
        } else {
          $("siteCustomWrap").classList.add("hidden");
        }
      };
    } else {
      $("siteSelectWrap").classList.add("hidden");
      $("siteCustomWrap").classList.remove("hidden");
      $("headline").textContent = boot.title || "Network Connectivity Check";
      if (boot.ip) {
        $("siteInput").placeholder = `Label (default: ${boot.ip})`;
      }
    }

    $("lede").innerHTML =
      `Your device can reach <b>${escapeHTML(boot.server_name)}</b>. ` +
      `Press <b>Run tests</b> to measure latency, true UDP packet loss, speed, bufferbloat, and path health.`;
  }

  function escapeHTML(s) {
    return String(s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  }

  $("copyCmdBtn").onclick = async () => {
    try {
      await navigator.clipboard.writeText($("clientTraceCmd").textContent);
      $("copyCmdBtn").textContent = "Copied!";
      setTimeout(() => ($("copyCmdBtn").textContent = "Copy command"), 1800);
    } catch (_) {}
  };

  // Opens the /api/ws control socket for low-overhead pings, live trace streaming, MTU probe, and speed queue.
  function openControlSocket(handlers) {
    return new Promise((resolve) => {
      const proto = location.protocol === "https:" ? "wss:" : "ws:";
      let ws;
      try {
        ws = new WebSocket(`${proto}//${location.host}/api/ws`);
      } catch (_) {
        resolve(null);
        return;
      }

      const pendingPings = new Map();
      let seq = 0;
      let opened = false;

      const timer = setTimeout(() => {
        if (!opened) {
          try { ws.close(); } catch (_) {}
          resolve(null);
        }
      }, 3500);

      ws.onopen = () => {
        opened = true;
        clearTimeout(timer);
      };

      ws.onmessage = (ev) => {
        let msg;
        try {
          msg = JSON.parse(ev.data);
        } catch (_) {
          return;
        }
        if (msg.type === "hello") {
          resolve(api);
          return;
        }
        if (msg.type === "pong") {
          const cb = pendingPings.get(msg.seq);
          if (cb) {
            pendingPings.delete(msg.seq);
            cb(performance.now() - msg.t);
          }
          return;
        }
        if (handlers[msg.type]) {
          handlers[msg.type](msg);
        }
      };

      ws.onerror = () => {
        if (!opened) {
          clearTimeout(timer);
          resolve(null);
        }
      };

      ws.onclose = () => {
        for (const [, cb] of pendingPings) cb(null);
        pendingPings.clear();
      };

      const api = {
        send(obj) {
          if (ws.readyState === WebSocket.OPEN) {
            ws.send(JSON.stringify(obj));
          }
        },
        ping(timeoutMs = 2500) {
          return new Promise((res) => {
            if (ws.readyState !== WebSocket.OPEN) {
              res(null);
              return;
            }
            const id = ++seq;
            const t0 = performance.now();
            const to = setTimeout(() => {
              pendingPings.delete(id);
              res(null);
            }, timeoutMs);
            pendingPings.set(id, (rtt) => {
              clearTimeout(to);
              res(rtt);
            });
            ws.send(JSON.stringify({ type: "ping", seq: id, t: t0 }));
          });
        },
        close() {
          try { ws.close(); } catch (_) {}
        },
      };
    });
  }

  async function httpPing(timeoutMs = 2500) {
    const ctrl = new AbortController();
    const to = setTimeout(() => ctrl.abort(), timeoutMs);
    const t0 = performance.now();
    try {
      const r = await fetch(`/api/ping?t=${t0}`, { cache: "no-store", signal: ctrl.signal });
      await r.text();
      return r.ok ? performance.now() - t0 : null;
    } catch (_) {
      return null;
    } finally {
      clearTimeout(to);
    }
  }

  async function measureBaselineLatency(ctrlSock) {
    const pingFn = ctrlSock ? () => ctrlSock.ping(2500) : () => httpPing(2500);
    // Warmup
    await pingFn();
    const samples = [];
    const N = 24;
    for (let i = 0; i < N; i++) {
      const rtt = await pingFn();
      if (rtt != null) samples.push(rtt);
      await sleep(25);
    }
    if (!samples.length) return null;
    let jit = 0;
    for (let i = 1; i < samples.length; i++) {
      jit += Math.abs(samples[i] - samples[i - 1]);
    }
    jit = samples.length > 1 ? jit / (samples.length - 1) : 0;
    return {
      med: median(samples),
      min: Math.min(...samples),
      max: Math.max(...samples),
      p95: percentile(samples, 95),
      jitter: jit,
    };
  }

  // True UDP loss, RFC 3550 jitter, and out-of-order probe via ICE-Lite WebRTC.
  async function runWebRTCProbe(baselineLatMs) {
    if (!window.RTCPeerConnection) {
      return { udp_status: "unsupported" };
    }
    const pc = new RTCPeerConnection({ iceServers: [] });
    let dc;
    try {
      dc = pc.createDataChannel("probe", { ordered: false, maxRetransmits: 0 });
      dc.binaryType = "arraybuffer";

      const offer = await pc.createOffer();
      await pc.setLocalDescription(offer);

      // Wait briefly for local host candidate gathering (cap at 600ms for multi-adapter Windows machines)
      if (pc.iceGatheringState !== "complete") {
        await new Promise((res) => {
          const to = setTimeout(res, 600);
          pc.onicegatheringstatechange = () => {
            if (pc.iceGatheringState === "complete") {
              clearTimeout(to);
              res();
            }
          };
        });
      }

      if (!/a=candidate:/i.test(pc.localDescription.sdp || "")) {
        pc.close();
        return { udp_status: "unavailable" };
      }

      const resp = await fetch("/api/webrtc/offer", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ sdp: pc.localDescription.sdp }),
      });
      if (!resp.ok) {
        pc.close();
        return { udp_status: "error" };
      }
      const ans = await resp.json();
      await pc.setRemoteDescription({ type: "answer", sdp: ans.sdp });

      const openTimeoutMs = Math.min(8000, Math.max(3500, Math.round((baselineLatMs || 50) * 14)));
      const opened = await new Promise((res) => {
        if (dc.readyState === "open") return res(true);
        const to = setTimeout(() => res(false), openTimeoutMs);
        dc.onopen = () => {
          clearTimeout(to);
          res(true);
        };
        dc.onerror = () => {
          clearTimeout(to);
          res(false);
        };
      });

      if (!opened) {
        pc.close();
        return { udp_status: "blocked" };
      }

      const MAGIC_LAT = 0x4a545531;
      const TOTAL_PKTS = 80;

      const rtts = [];
      let recvCount = 0;
      let oooCount = 0;
      let maxSeq = -1;
      let rfcJitterMs = 0;
      let prevTransitUs = null;

      dc.onmessage = (ev) => {
        if (!(ev.data instanceof ArrayBuffer) || ev.data.byteLength < 24) return;
        const dv = new DataView(ev.data);
        const magic = dv.getUint32(0, true);
        if (magic === MAGIC_LAT) {
          const seq = dv.getUint32(4, true);
          const sentMs = dv.getFloat64(8, true);
          const srvUs = Number(dv.getBigUint64(16, true));
          const nowMs = performance.now();

          recvCount++;
          rtts.push(Math.max(0, nowMs - sentMs));
          if (seq < maxSeq) {
            oooCount++;
          } else {
            maxSeq = seq;
          }

          if (srvUs > 0) {
            const transitUs = srvUs - sentMs * 1000;
            if (prevTransitUs !== null) {
              const dMs = Math.abs(transitUs - prevTransitUs) / 1000;
              rfcJitterMs += (dMs - rfcJitterMs) / 16;
            }
            prevTransitUs = transitUs;
          }
        }
      };

      // Send 80 unordered 32-byte packets at 15ms spacing
      for (let i = 0; i < TOTAL_PKTS; i++) {
        if (dc.readyState !== "open") break;
        const ab = new ArrayBuffer(32);
        const dv = new DataView(ab);
        dv.setUint32(0, MAGIC_LAT, true);
        dv.setUint32(4, i, true);
        dv.setFloat64(8, performance.now(), true);
        try {
          dc.send(ab);
        } catch (_) {}
        await sleep(15);
      }

      await sleep(360);
      pc.close();

      if (recvCount === 0) {
        return { udp_status: "blocked" };
      }

      const lossPct = Math.max(0, ((TOTAL_PKTS - recvCount) / TOTAL_PKTS) * 100);
      return {
        udp_status: "ok",
        udp_lat_med: median(rtts),
        udp_jitter: rfcJitterMs,
        udp_loss: lossPct,
        udp_ooo: oooCount,
        udp_sent: TOTAL_PKTS,
        udp_recv: recvCount,
      };
    } catch (_) {
      try { pc.close(); } catch (_) {}
      return { udp_status: "blocked" };
    }
  }

  async function runTargetProbes(targets) {
    if (!targets || !targets.length) return [];
    const results = [];
    for (const t of targets) {
      const sep = t.url.includes("?") ? "&" : "?";
      const probeUrl = `${t.url}${sep}_jt=${Date.now()}`;
      const probeOnce = async () => {
        const ctrl = new AbortController();
        const to = setTimeout(() => ctrl.abort(), 4000);
        const t0 = performance.now();
        try {
          await fetch(probeUrl, { mode: "no-cors", cache: "no-store", signal: ctrl.signal });
          return performance.now() - t0;
        } finally {
          clearTimeout(to);
        }
      };

      try {
        // First request resolves DNS + TCP/TLS; second measures warm reachability if quick
        let ms = await probeOnce();
        if (ms < 600) {
          try {
            ms = await probeOnce();
          } catch (_) {}
        }
        results.push({ name: t.name, url: t.url, reachable: true, duration_ms: Math.round(ms * 10) / 10 });
      } catch (_) {
        results.push({ name: t.name, url: t.url, reachable: false, error: "Unreachable (DNS or firewall)" });
      }
    }
    return results;
  }

  function startLoadedLatencySampler(ctrlSock) {
    const samples = [];
    let active = true;
    const pingFn = ctrlSock ? () => ctrlSock.ping(2000) : () => httpPing(2000);
    const loop = (async () => {
      while (active) {
        const rtt = await pingFn();
        if (active && rtt != null) samples.push(rtt);
        await sleep(160);
      }
    })();
    return {
      async stop() {
        active = false;
        await loop;
        return median(samples);
      },
    };
  }

  async function runDownloadTest(token, durationSec, ctrlSock, baselineLat) {
    const durMs = durationSec * 1000;
    const warmupMs = 750;
    const sampler = startLoadedLatencySampler(ctrlSock);

    let totalBytes = 0;
    let warmupBytes = 0;
    let warmupRecordedAt = 0;
    const t0 = performance.now();
    const deadline = t0 + durMs;

    const uiTimer = setInterval(() => {
      const elapsed = performance.now() - t0;
      if (elapsed > 250 && totalBytes > 0) {
        const mbps = (totalBytes * 8) / (elapsed / 1000) / 1e6;
        setCell("rowDown", `Testing download... ${mbps.toFixed(1)} Mbps`, "mute");
      }
    }, 250);

    const recordBytes = (n) => {
      totalBytes += n;
      const now = performance.now();
      if (!warmupRecordedAt && now - t0 >= warmupMs) {
        warmupRecordedAt = now;
        warmupBytes = totalBytes;
      }
    };

    // Adaptive fixed-size Content-Length chunks defeat AV web-shields and buffering HTTP proxies
    const downloadWorker = async (idx) => {
      let chunkBytes = 256 * 1024; // start at 256 KiB; adapts from 64 KiB up to 8 MiB
      let seq = 0;
      while (performance.now() < deadline) {
        const remMs = deadline - performance.now();
        if (remMs < 80) break;

        const ctrl = new AbortController();
        const to = setTimeout(() => ctrl.abort(), Math.max(2500, remMs + 2000));
        const cStart = performance.now();
        try {
          const r = await fetch(
            `/api/download?token=${encodeURIComponent(token)}&bytes=${chunkBytes}&s=${idx}&q=${seq++}&_=${Date.now()}`,
            { cache: "no-store", signal: ctrl.signal }
          );
          if (!r.ok) break;
          if (r.body && r.body.getReader) {
            const reader = r.body.getReader();
            while (true) {
              const { done, value } = await reader.read();
              if (done) break;
              if (value) recordBytes(value.byteLength);
              if (performance.now() >= deadline + 1500) {
                ctrl.abort();
                break;
              }
            }
          } else {
            const buf = await r.arrayBuffer();
            recordBytes(buf.byteLength);
          }

          const took = performance.now() - cStart;
          if (took < 120 && chunkBytes < 8 * 1024 * 1024) {
            chunkBytes = Math.min(8 * 1024 * 1024, chunkBytes * 2);
          } else if (took > 1600 && chunkBytes > 64 * 1024) {
            chunkBytes = Math.max(64 * 1024, chunkBytes >> 1);
          }
        } catch (_) {
          break;
        } finally {
          clearTimeout(to);
        }
      }
    };

    await Promise.all([downloadWorker(0), downloadWorker(1)]);
    clearInterval(uiTimer);
    const tEnd = performance.now();
    const loadedLat = await sampler.stop();

    if (totalBytes <= 0) return null;

    let mbps;
    if (warmupRecordedAt && tEnd - warmupRecordedAt >= 1000 && totalBytes > warmupBytes) {
      mbps = ((totalBytes - warmupBytes) * 8) / ((tEnd - warmupRecordedAt) / 1000) / 1e6;
    } else {
      mbps = (totalBytes * 8) / (Math.max(50, tEnd - t0) / 1000) / 1e6;
    }

    const bloat = baselineLat != null && loadedLat != null ? Math.max(0, loadedLat - baselineLat) : null;
    return { mbps, loadedLat, bloat };
  }

  async function runUploadTest(token, durationSec, ctrlSock, baselineLat) {
    const durMs = durationSec * 1000;
    const sampler = startLoadedLatencySampler(ctrlSock);
    const t0 = performance.now();
    const deadline = t0 + durMs;

    let clientBytesSent = 0;
    let latestServerMbps = null;

    const uiTimer = setInterval(() => {
      const elapsed = performance.now() - t0;
      const live = latestServerMbps != null
        ? latestServerMbps
        : elapsed > 300 && clientBytesSent > 0
          ? (clientBytesSent * 8) / (elapsed / 1000) / 1e6
          : null;
      if (live != null) {
        setCell("rowUp", `Testing upload... ${live.toFixed(1)} Mbps`, "mute");
      }
    }, 250);

    const uploadWorker = async (workerIdx) => {
      let chunkSize = 128 * 1024; // start at 128 KiB and adapt up to 4 MiB
      let offset = (workerIdx * 1024 * 1024) % UPLOAD_BUF_SIZE;
      while (performance.now() < deadline) {
        const remMs = deadline - performance.now();
        if (remMs < 80) break;

        const slice = randomBuffer.subarray(offset, Math.min(UPLOAD_BUF_SIZE, offset + chunkSize));
        offset = (offset + chunkSize) % (UPLOAD_BUF_SIZE - chunkSize || 1);

        const ctrl = new AbortController();
        const to = setTimeout(() => ctrl.abort(), Math.max(1200, remMs + 1200));
        const cStart = performance.now();
        try {
          const r = await fetch(`/api/upload?token=${encodeURIComponent(token)}&w=${workerIdx}`, {
            method: "POST",
            headers: { "Content-Type": "application/octet-stream" },
            body: slice,
            cache: "no-store",
            signal: ctrl.signal,
          });
          if (r.ok) {
            clientBytesSent += slice.byteLength;
            const j = await r.json();
            if (j.stats && j.stats.up_mbps != null) {
              latestServerMbps = j.stats.up_mbps;
            }
          }
          const took = performance.now() - cStart;
          if (took < 90 && chunkSize < 4 * 1024 * 1024) {
            chunkSize = Math.min(4 * 1024 * 1024, chunkSize * 2);
          } else if (took > 1300 && chunkSize > 64 * 1024) {
            chunkSize = 64 * 1024;
          }
        } catch (_) {
          break;
        } finally {
          clearTimeout(to);
        }
      }
    };

    await Promise.all([uploadWorker(0), uploadWorker(1)]);
    clearInterval(uiTimer);
    const tEnd = performance.now();
    const loadedLat = await sampler.stop();

    // Fetch authoritative server-timed upload rate & post-download kernel TCP retransmit delta
    let serverStats = {};
    try {
      const sr = await fetch(`/api/speed/stats?token=${encodeURIComponent(token)}`, { cache: "no-store" });
      if (sr.ok) serverStats = await sr.json();
    } catch (_) {}

    const clientMbps =
      clientBytesSent > 0 ? (clientBytesSent * 8) / (Math.max(50, tEnd - t0) / 1000) / 1e6 : null;
    const authoritativeMbps = serverStats.up_mbps != null ? serverStats.up_mbps : clientMbps;
    const bloat = baselineLat != null && loadedLat != null ? Math.max(0, loadedLat - baselineLat) : null;

    return {
      mbps: authoritativeMbps,
      clientMbps,
      loadedLat,
      bloat,
      tcpRetrans: serverStats.tcp_retrans,
      tcpMSS: serverStats.tcp_mss,
      socketPMTU: serverStats.socket_pmtu,
    };
  }

  function formatMTUCell(rep) {
    const parts = [];
    if (rep.tcp_mss) parts.push(`TCP MSS ${rep.tcp_mss} B`);
    if (rep.ping_pmtu) {
      parts.push(`Path MTU ${rep.ping_pmtu} B`);
    } else if (rep.icmp_reachable === false) {
      parts.push("Inbound ICMP filtered on client");
    }
    if (!parts.length) return { text: "Standard / unprobed", cls: "mute" };

    if (rep.ping_pmtu && rep.ping_pmtu < 1500 && rep.tcp_mss && rep.tcp_mss + 40 > rep.ping_pmtu) {
      return { text: `${parts.join(" · ")} — Check VPN MSS clamping`, cls: "warn" };
    }
    return { text: parts.join(" · "), cls: "ok" };
  }

  function sleep(ms) {
    return new Promise((r) => setTimeout(r, ms));
  }

  $("runBtn").onclick = async () => {
    const btn = $("runBtn");
    btn.disabled = true;
    $("summaryBanner").className = "banner hidden";
    $("queueBanner").className = "banner warn hidden";

    const site = selectedSite();
    const includeSpeed = $("includeSpeed").checked;
    const th = boot.thresholds;

    ["rowLat", "rowUDP", "rowDown", "rowUp", "rowMTU", "rowReport"].forEach((id) =>
      setCell(id, "Waiting...", "mute")
    );
    if (boot.targets && boot.targets.length > 0) {
      setCell("rowTargets", "Testing...", "mute");
    }
    $("traceBox").textContent = `Tracing route from ${boot.server_name} back to ${boot.ip || "your device"}...\n`;

    const rep = {
      site,
      conn_type: $("connType").value,
      note: $("noteInput").value.trim(),
      speed_skipped: !includeSpeed,
      tcp_mss: boot.tcp_info && boot.tcp_info.mss ? boot.tcp_info.mss : null,
      socket_pmtu: boot.tcp_info && boot.tcp_info.pmtu ? boot.tcp_info.pmtu : null,
    };

    let traceLines = [];
    let traceFinishedResolve;
    const traceFinished = new Promise((res) => (traceFinishedResolve = res));
    let mtuFinishedResolve;
    const mtuFinished = new Promise((res) => (mtuFinishedResolve = res));
    let speedReadyResolve;
    const speedReadyPromise = new Promise((res) => (speedReadyResolve = res));

    const ctrlSock = await openControlSocket({
      trace_line(msg) {
        traceLines.push(msg.line);
        $("traceBox").textContent = traceLines.join("\n");
      },
      trace_done(msg) {
        rep.trace = msg.output;
        rep.hops = msg.hops;
        $("traceBox").textContent = msg.output;
        traceFinishedResolve(true);
      },
      mtu_result(msg) {
        rep.icmp_reachable = msg.icmp_reachable;
        if (msg.path_mtu) rep.ping_pmtu = msg.path_mtu;
        if (msg.tcp_mss) rep.tcp_mss = msg.tcp_mss;
        if (msg.socket_pmtu) rep.socket_pmtu = msg.socket_pmtu;
        const m = formatMTUCell(rep);
        setCell("rowMTU", m.text, m.cls);
        mtuFinishedResolve(true);
      },
      speed_queued(msg) {
        const qb = $("queueBanner");
        qb.textContent =
          `Another user is currently running a speed test — you are #${msg.position} in queue ` +
          `(starting in ~${msg.eta_sec}s). Other diagnostics are running normally.`;
        qb.classList.remove("hidden");
        setCell("rowDown", `Queued (#${msg.position}, ~${msg.eta_sec}s)`, "warn");
        setCell("rowUp", `Queued (#${msg.position})`, "mute");
      },
      speed_ready(msg) {
        $("queueBanner").classList.add("hidden");
        speedReadyResolve(msg);
      },
    });

    // Start non-bandwidth server diagnostics (reverse trace + DF-ping MTU) & browser target probes in background
    if (ctrlSock) {
      ctrlSock.send({ type: "set_meta", site, stage: "latency" });
      ctrlSock.send({ type: "start_diag" });
    } else {
      // HTTP fallback for trace if WebSocket was blocked by proxy
      fetch("/api/trace", { cache: "no-store" })
        .then((r) => (r.ok ? r.json() : null))
        .then((j) => {
          if (j) {
            rep.trace = j.output;
            rep.hops = j.hops;
            $("traceBox").textContent = j.output;
          }
          traceFinishedResolve(true);
          mtuFinishedResolve(true);
        })
        .catch(() => {
          traceFinishedResolve(false);
          mtuFinishedResolve(false);
        });
    }

    const targetsPromise = runTargetProbes(boot.targets).then((eps) => {
      rep.endpoints = eps;
      if (eps.length > 0) {
        const failed = eps.filter((e) => !e.reachable);
        const summary = eps
          .map((e) => (e.reachable ? `${e.name}: OK (${e.duration_ms.toFixed(0)} ms)` : `${e.name}: Unreachable`))
          .join(" · ");
        setCell("rowTargets", summary, failed.length ? "warn" : "ok");
      }
    });

    // Stage 1A: Baseline unloaded latency
    setCell("rowLat", "Measuring unloaded latency...", "mute");
    const lat = await measureBaselineLatency(ctrlSock);
    if (lat) {
      rep.lat_med = lat.med;
      rep.lat_min = lat.min;
      rep.lat_max = lat.max;
      rep.lat_p95 = lat.p95;
      rep.jitter = lat.jitter;
      setCell(
        "rowLat",
        `${lat.med.toFixed(0)} ms median (min ${lat.min.toFixed(0)}, p95 ${lat.p95.toFixed(0)}, max ${lat.max.toFixed(0)} ms)`,
        gradeLowBetter(lat.med, th.rtt_ms)
      );
    } else {
      setCell("rowLat", "Failed — no replies", "bad");
    }

    // Stage 1B: True UDP packet loss & jitter via WebRTC ICE-Lite DataChannel
    if (ctrlSock) ctrlSock.send({ type: "set_meta", site, stage: "udp probe" });
    setCell("rowUDP", "Probing UDP DataChannel...", "mute");
    const udp = await runWebRTCProbe(lat ? lat.med : null);
    Object.assign(rep, udp);
    if (udp.udp_status === "ok") {
      const lossCls = gradeLowBetter(udp.udp_loss, th.loss_pct);
      const jitCls = gradeLowBetter(udp.udp_jitter, th.jitter_ms);
      const cls = lossCls === "bad" || jitCls === "bad" ? "bad" : lossCls === "warn" || jitCls === "warn" ? "warn" : "ok";
      const oooTxt = udp.udp_ooo > 0 ? `, ${udp.udp_ooo} out-of-order` : "";
      setCell(
        "rowUDP",
        `${udp.udp_loss.toFixed(1)}% loss (${udp.udp_recv}/${udp.udp_sent} pkts) · ${udp.udp_jitter.toFixed(1)} ms jitter${oooTxt}`,
        cls
      );
      const m = formatMTUCell(rep);
      setCell("rowMTU", m.text, m.cls);
    } else if (udp.udp_status === "blocked") {
      setCell(
        "rowUDP",
        `UDP blocked (firewall filtered UDP; TCP jitter ${lat ? lat.jitter.toFixed(1) + " ms" : "n/a"})`,
        "warn"
      );
    } else if (udp.udp_status === "unavailable") {
      setCell(
        "rowUDP",
        `Skipped (loopback-only or browser WebRTC UDP disabled; TCP jitter ${lat ? lat.jitter.toFixed(1) + " ms" : "n/a"})`,
        "mute"
      );
    } else {
      setCell("rowUDP", "WebRTC unsupported in this browser", "mute");
    }

    // Stage 3: Server-queued Throughput & Bufferbloat
    let speedToken = "";
    if (includeSpeed && lat) {
      let leaseInfo = null;
      let usedHTTPQueue = false;
      if (ctrlSock) {
        ctrlSock.send({ type: "acquire_speed", site });
        leaseInfo = await Promise.race([speedReadyPromise, sleep(180000).then(() => null)]);
      } else {
        usedHTTPQueue = true;
        setCell("rowDown", "Waiting for speed test slot...", "mute");
        try {
          const qr = await fetch("/api/speed/acquire", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ site }),
          });
          if (qr.ok) leaseInfo = await qr.json();
        } catch (_) {}
      }

      if (leaseInfo && leaseInfo.token) {
        speedToken = leaseInfo.token;
        const durSec = leaseInfo.duration_sec || boot.speed_duration_sec || 5;

        // Download + Download Bufferbloat
        if (ctrlSock) ctrlSock.send({ type: "set_meta", site, stage: "download" });
        setCell("rowDown", "Testing download...", "mute");
        const dl = await runDownloadTest(speedToken, durSec, ctrlSock, rep.lat_med);
        if (dl) {
          rep.down = dl.mbps;
          rep.down_loaded_lat = dl.loadedLat;
          rep.down_bloat = dl.bloat;
          const bloatTxt = dl.bloat != null ? ` · +${dl.bloat.toFixed(0)} ms loaded latency` : "";
          const spCls = gradeHighBetter(dl.mbps, th.down_mbps);
          const blCls = dl.bloat != null ? gradeLowBetter(dl.bloat, th.bloat_ms) : "ok";
          const cls = spCls === "bad" || blCls === "bad" ? "bad" : spCls === "warn" || blCls === "warn" ? "warn" : "ok";
          setCell("rowDown", `${dl.mbps.toFixed(2)} Mbps${bloatTxt}`, cls);
        } else {
          setCell("rowDown", "Download failed or timed out", "bad");
        }

        // Upload + Upload Bufferbloat (server-timed)
        if (ctrlSock) ctrlSock.send({ type: "set_meta", site, stage: "upload" });
        setCell("rowUp", "Testing upload...", "mute");
        const ul = await runUploadTest(speedToken, durSec, ctrlSock, rep.lat_med);
        if (ul && ul.mbps != null) {
          rep.up = ul.mbps;
          rep.up_loaded_lat = ul.loadedLat;
          rep.up_bloat = ul.bloat;
          if (ul.tcpRetrans != null) rep.tcp_retrans = ul.tcpRetrans;
          if (ul.tcpMSS) rep.tcp_mss = ul.tcpMSS;
          if (ul.socketPMTU) rep.socket_pmtu = ul.socketPMTU;

          const bloatTxt = ul.bloat != null ? ` · +${ul.bloat.toFixed(0)} ms loaded latency` : "";
          const spCls = gradeHighBetter(ul.mbps, th.up_mbps);
          const blCls = ul.bloat != null ? gradeLowBetter(ul.bloat, th.bloat_ms) : "ok";
          const cls = spCls === "bad" || blCls === "bad" ? "bad" : spCls === "warn" || blCls === "warn" ? "warn" : "ok";
          setCell("rowUp", `${ul.mbps.toFixed(2)} Mbps${bloatTxt}`, cls);

          if (ul.tcpRetrans != null && ul.tcpRetrans > 0 && rep.down != null) {
            const cur = $("rowDown").textContent;
            $("rowDown").textContent = `${cur} (${ul.tcpRetrans} TCP retrans)`;
          }
        } else {
          setCell("rowUp", "Upload failed or timed out", "bad");
        }

        // Release slot immediately so waiting testers can proceed while trace finishes
        if (ctrlSock) {
          ctrlSock.send({ type: "release_speed" });
        } else if (usedHTTPQueue) {
          fetch(`/api/speed/release?token=${encodeURIComponent(speedToken)}`, { method: "POST" }).catch(() => {});
        }
      } else {
        setCell("rowDown", "Could not acquire speed test slot", "bad");
        setCell("rowUp", "Skipped", "mute");
      }
    } else {
      setCell("rowDown", "Skipped", "mute");
      setCell("rowUp", "Skipped", "mute");
    }

    // Wait for target checks, MTU probe, and reverse trace to complete (with safety timeout)
    if (ctrlSock) ctrlSock.send({ type: "set_meta", site, stage: "finishing trace" });
    setCell("rowReport", "Waiting for path trace to finish...", "mute");
    await Promise.all([
      targetsPromise,
      Promise.race([mtuFinished, sleep(8000)]),
      Promise.race([traceFinished, sleep(45000)]),
    ]);

    const finalMTU = formatMTUCell(rep);
    setCell("rowMTU", finalMTU.text, finalMTU.cls);
    if (!rep.trace && traceLines.length > 0) {
      rep.trace = traceLines.join("\n");
    }

    // Stage 4: Submit final report
    setCell("rowReport", "Submitting report...", "mute");
    try {
      const payload = Object.assign({ token: speedToken }, rep);
      const r = await fetch("/api/report", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
      if (r.ok) {
        const saved = await r.json();
        const statusLabel =
          saved.status === "healthy" ? "Healthy" : saved.status === "degraded" ? "Degraded" : "Failed";
        const cls = saved.status === "healthy" ? "ok" : saved.status === "degraded" ? "warn" : "bad";
        setCell("rowReport", `Saved to roll-call (${statusLabel})`, cls);

        const sb = $("summaryBanner");
        if (saved.reasons && saved.reasons.length > 0) {
          sb.innerHTML = `<b>Result: ${statusLabel}</b> — ${saved.reasons.map(escapeHTML).join(" &middot; ")}`;
        } else {
          sb.innerHTML = `<b>Result: Healthy</b> — Your connection passed all configured checks and has been recorded.`;
        }
        sb.className = `banner ${cls}`;
      } else {
        setCell("rowReport", "Server rejected report", "bad");
      }
    } catch (_) {
      setCell("rowReport", "Could not submit report", "bad");
    }

    if (ctrlSock) ctrlSock.close();
    btn.disabled = false;
    btn.textContent = "Run again";
  };

  init();
})();
