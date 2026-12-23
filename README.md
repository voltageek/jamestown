<div align="center">

<img src="docs/assets/logo-mark.png" width="160" alt="Jamestown Lighthouse Network Beacon Logo" />

# JAMESTOWN

**One binary. One URL. Full branch telemetry.**

Single-binary network diagnostic and roll-call server for LAN/WAN cutovers and field troubleshooting.<br />
Run `jamestown` on one node, share `http://<ip>:8080/`, and let anyone test from a standard browser—zero client install.

<p>
  <a href="https://voltageek.github.io/jamestown/"><img src="https://img.shields.io/badge/Website-voltageek.github.io%2Fjamestown-C82825?style=flat-square&logo=githubpages&logoColor=F4EFE6" alt="Website" /></a>
  <img src="https://img.shields.io/badge/Go-1.24%2B-1E88C7?style=flat-square&logo=go&logoColor=white" alt="Go 1.24+" />
  <img src="https://img.shields.io/badge/Transport-TCP%20%2B%20WebRTC%20UDP-1B2631?style=flat-square" alt="TCP + WebRTC UDP" />
  <img src="https://img.shields.io/badge/Platforms-Linux%20%7C%20Windows-E89B3C?style=flat-square&labelColor=1B2631" alt="Linux and Windows" />
</p>

[Live Site](https://voltageek.github.io/jamestown/) &middot; [Releases](https://github.com/voltageek/jamestown/releases) &middot; [Quick Start](#quick-start) &middot; [What It Measures](#what-it-measures) &middot; [Configuration](#roll-call-configuration) &middot; [Build](#building-static-binaries)

</div>

---

## Why Jamestown?

During branch WAN cutovers, VPN migrations, or *"the network feels slow"* tickets, getting non-technical users to install `iperf3`, run `mtr`, or paste terminal output rarely works. On the other hand, naive browser speed-test scripts suffer from hidden measurement traps:

* **Zero-filled buffers** get compressed 10–100× by VPN/SD-WAN appliances.
* **HTTP `fetch` pings** run over TCP, where retransmits hide real packet loss inside tail latency.
* **Client-timed uploads** resolve as soon as data enters the local OS socket buffer, over-reporting slow uplinks.
* **Simultaneous testers** clicking *Run* at once divide the HQ uplink and make every branch look degraded.

**Jamestown** solves all of these inside a single unprivileged static binary (`CGO_ENABLED=0`) with an embedded web UI and live roll-call dashboard.

---

## Architecture & 4-Stage Pipeline

Jamestown binds a **single port number** on both TCP and UDP (`8080/tcp` + `8080/udp` by default)—no external STUN servers and no wide ephemeral UDP firewall ranges required.

```mermaid
flowchart LR
  subgraph Client["Branch Browser (Zero Install)"]
    UI["Client UI (/)<br/>Auto-site · Ethernet/Wi-Fi · Notes"]
  end

  subgraph Node["Jamestown Single Binary (:8080/tcp + :8080/udp)"]
    S1["1. Baseline Latency<br/>WebSocket RTT + ICE-Lite WebRTC UDP"]
    S2["2. Path & MTU Pool<br/>Streaming Trace · TCP_INFO · DF-Ping"]
    S3["3. FIFO Speed Queue<br/>ChaCha8 Download · Server-Timed Upload · Bufferbloat"]
    S4["4. Roll-Call Store<br/>results.jsonl · Grading · SSE Broadcast"]
  end

  subgraph Admin["Ops Dashboard (/results)"]
    Dash["Live Roll-Call Matrix<br/>Before/After Deltas · CSV & JSON Exports"]
  end

  UI -- "HTTP / WS / WebRTC UDP" --> S1
  S1 --> S2 --> S3 --> S4
  S4 -- "Server-Sent Events" --> Dash
```

---

## What It Measures

| Diagnostic | Mechanism | Field Problem It Catches |
| :--- | :--- | :--- |
| **Unloaded TCP Latency** | Persistent WebSocket ping burst (`min`, `median`, `p95`, `max`, jitter) | Baseline routing delay and tail spikes |
| **True UDP Loss & Jitter** | Embedded **ICE-Lite WebRTC DataChannel** (`ordered: false, maxRetransmits: 0`) on `:8080/udp` | Real UDP packet loss, RFC 3550 jitter, out-of-order delivery, or *"UDP blocked"* firewalls |
| **Download & Upload Throughput** | Time-boxed `ChaCha8` incompressible streams (warmup discarded) + **server-clocked upload arrival** | True link capacity from 128 kbps backup links to 10 Gbps LANs without VPN compression inflation |
| **Bufferbloat (Loaded Latency)** | Continuous WebSocket pings *during* download and upload saturation (`+ms` delta) | Router/CPE queue bloat that breaks VoIP/Teams calls even when speed looks fine |
| **Unprivileged MTU & MSS** | Socket `TCP_INFO` MSS & retransmits (`getsockopt` / `WSAIoctl`) + DF-bit `ping` reverse Path MTU search | IPsec/GRE/WireGuard/PPPoE tunnel overhead and missing TCP MSS clamping |
| **Reverse Path Trace** | Bounded concurrent worker pool streaming `traceroute` / `tracepath` / `tracert` hop-by-hop | Asymmetric routing, suboptimal WAN failover paths, and dead hops |
| **Split-DNS / Endpoint Probes** | Browser `no-cors` probes to operator-configured internal/external URLs | Broken internal DNS when raw IP reaches the test node but hostnames fail |

---

## Quick Start

### 1. Zero-Config (Ad-Hoc Mode)

Run the binary on any Linux or Windows node—no config file, no root/admin privileges:

```bash
./jamestown
# or specify a port:
./jamestown 9000
```

Share the printed `http://<ip>:8080/` URL with users and open `/results` to watch check-ins arrive live.

### 2. Branch Roll-Call / Cutover Mode

Generate a starter configuration or adapt [`sites.example.yaml`](sites.example.yaml):

```bash
./jamestown --init-config sites.yaml
./jamestown --config sites.yaml
```

### 3. Add Quick Split-DNS / Service Probes

```bash
./jamestown \
  --config sites.yaml \
  --target "Internal ERP=https://erp.corp.internal/" \
  --target "Cloudflare HTTPS=https://1.1.1.1/"
```

### CLI Flags

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--config <path>` | *(none)* | YAML config file (enables site roll-call, CIDR auto-detection, custom thresholds & targets) |
| `--init-config <path>` | *(none)* | Write a commented starter YAML config (`-` for stdout) and exit |
| `--listen <addr>` | `:8080` | Bind address `host:port` for both TCP and WebRTC UDP |
| `--port <num>` | `8080` | Shortcut to change listen port (also accepted as a positional arg: `jamestown 9000`) |
| `--data <path>` | `results.jsonl` | Append-only JSONL file for persisted test reports |
| `--title <text>` | `Network Connectivity Check` | Custom header title shown in the UI |
| `--server-name <name>` | *(OS hostname)* | Display name of the host node |
| `--speed-duration <sec>` | `5` | Seconds per throughput direction (download and upload) |
| `--target "Name=URL"` | *(none)* | Repeatable browser reachability / split-DNS check |
| `--trust-proxy` | `false` | Trust `X-Forwarded-For` / `X-Real-IP` when deployed behind a reverse proxy |

---

## Roll-Call Configuration

Subnets are matched **most-specific CIDR first** (longest prefix match), and individual sites can override global thresholds:

```yaml
title: "Branch Connectivity Check"
server_name: "Kokomlemle (HQ)"
listen: ":8080"
data_file: "results.jsonl"
speed_duration_sec: 5
trace_workers: 6

thresholds:
  rtt_ms:    { warn: 80,  fail: 200 }
  jitter_ms: { warn: 20,  fail: 50  }
  loss_pct:  { warn: 1.0, fail: 5.0 }
  bloat_ms:  { warn: 100, fail: 300 }
  down_mbps: { warn: 5.0, fail: 1.0 }
  up_mbps:   { warn: 2.0, fail: 0.5 }

targets:
  - name: "HQ Intranet"
    url: "https://intranet.corp.example/"

sites:
  - name: "Kokomlemle (HQ)"
    subnets: ["172.21.11.0/24", "192.168.0.0/24"]
  - name: "Asokwa"
    subnets: ["172.21.40.0/24", "10.17.100.0/24"]
  - name: "Tamale"
    subnets: ["172.21.5.0/24"]
```

---

## Web Endpoints & Exports

| Path | Purpose |
| :--- | :--- |
| `/` | Zero-install client test page (auto-matched site, Ethernet/Wi-Fi/Cellular tag, notes, live queue banner, streaming trace) |
| `/results` | Live SSE roll-call dashboard with active/queued tester status, expandable history drawers, and before/after deltas |
| `/results.csv` | Full historical report export as CSV |
| `/results.json` | Full historical report export as JSON |

---

## Building Static Binaries

Jamestown compiles cleanly with `CGO_ENABLED=0` and embeds all frontend assets directly inside the executable:

```bash
# Linux (static amd64)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/jamestown ./cmd/jamestown

# Windows (standalone .exe amd64)
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/jamestown.exe ./cmd/jamestown
```

Run the unit and end-to-end test suite:

```bash
CGO_ENABLED=0 go test ./...
```
