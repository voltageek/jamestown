# Jamestown

Single-binary network connectivity, throughput, bufferbloat, UDP loss, MTU, and roll-call diagnostic server. Run `jamestown` on one node and share the printed `http://<ip>:8080/` URL with users across your LAN/WAN—no client software required.

## Quick Start

### 1. Zero-config (Ad-hoc mode)
```bash
./dist/jamestown
# or pick a custom port:
./dist/jamestown 9000
```

### 2. Branch Roll-Call / Cutover Mode
Generate a starter YAML config or customize `sites.example.yaml`:
```bash
./dist/jamestown --init-config sites.yaml
./dist/jamestown --config sites.yaml
```

Add ad-hoc split-DNS / endpoint reachability probes from the CLI:
```bash
./dist/jamestown --target "Intranet=https://intranet.internal/" --target "DNS-HTTPS=https://1.1.1.1/"
```

## What It Measures

1. **Unloaded TCP/WebSocket RTT:** Median, min, p95, max, and app-layer jitter over a persistent WebSocket.
2. **True UDP Packet Loss, RFC 3550 Jitter & Reordering:** Embedded **ICE-Lite WebRTC DataChannel** (`ordered: false, maxRetransmits: 0`) muxed onto the **same port number on UDP** (`8080/tcp` + `8080/udp`) with zero external STUN dependencies. Automatically flags `UDP Blocked` and falls back cleanly if a firewall drops UDP.
3. **Server-Queued Throughput & Bufferbloat:**
   - Serializes active throughput tests via a server-side FIFO slot queue (showing waiting users live queue position and ETA) so simultaneous branch testers do not starve the host node's WAN link.
   - Streams incompressible `ChaCha8` random payloads (defeating VPN/SD-WAN compression), discards TCP slow-start warmup, clocks upload arrival **on the server** (eliminating browser socket-buffer inflation), and continuously pings under load to measure **download/upload bufferbloat (`+ms`)**.
4. **3-Layer Unprivileged Tunnel / Path MTU Check:**
   - Socket-level `TCP_INFO` (`getsockopt` on Linux, `WSAIoctl SIO_TCP_INFO` on Windows) inspects negotiated **TCP MSS** and **exact kernel TCP retransmit counts** without root/admin privileges.
   - DF-bit `ping` binary search discovers reverse Path MTU (`1500` down to `1280` B).
   - Bidirectional padded UDP DataChannel sweep (`1200`–`1440` B) catches tunnel MTU blackholes even when client firewalls filter inbound ICMP.
5. **Streaming Reverse Traceroute & Split-DNS Target Checks:** Bounded worker pool streams `traceroute`/`tracepath`/`tracert` hops live to the browser while the client probes configured URLs.

## Endpoints & Exports

- `/` — Client test UI (light/dark mode, auto-matched site, Ethernet/Wi-Fi/Cellular tag, notes, copyable client outbound trace snippet)
- `/results` — Live SSE dashboard (active/queued testers banner, roll-call matrix, before/after historical run deltas, expandable trace & socket drawer)
- `/results.csv` — CSV export of all recorded runs
- `/results.json` — JSON export of all recorded runs

## Building Static Binaries (Linux & Windows)

```bash
# Linux (static amd64)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/jamestown ./cmd/jamestown

# Windows (standalone .exe amd64)
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/jamestown.exe ./cmd/jamestown
```
