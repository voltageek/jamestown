package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"jamestown/internal/config"
	"jamestown/internal/server"
	"jamestown/internal/store"
)

type targetFlags []config.Target

func (t *targetFlags) String() string { return "" }

func (t *targetFlags) Set(val string) error {
	parts := strings.SplitN(val, "=", 2)
	if len(parts) == 2 {
		*t = append(*t, config.Target{
			Name: strings.TrimSpace(parts[0]),
			URL:  strings.TrimSpace(parts[1]),
		})
		return nil
	}
	*t = append(*t, config.Target{
		Name: strings.TrimSpace(val),
		URL:  strings.TrimSpace(val),
	})
	return nil
}

func main() {
	var (
		configPath  string
		initConfig  string
		printConfig bool
		listenAddr  string
		port        int
		dataFile    string
		title       string
		serverName  string
		speedSec    int
		trustProxy  bool
		cliTargets  targetFlags
	)

	flag.StringVar(&configPath, "config", "", "Path to YAML configuration file (enables site roll-call & custom thresholds)")
	flag.StringVar(&initConfig, "init-config", "", "Write a starter YAML config to this file path (use '-' for stdout) and exit")
	flag.BoolVar(&printConfig, "print-starter-config", false, "Print starter YAML config to stdout and exit")
	flag.StringVar(&listenAddr, "listen", "", "Listen address host:port for TCP & WebRTC UDP (default :8080)")
	flag.IntVar(&port, "port", 0, "Shortcut to set listen port (e.g. --port 9000)")
	flag.StringVar(&dataFile, "data", "", "Path to JSONL results file (default results.jsonl)")
	flag.StringVar(&title, "title", "", "Custom page title")
	flag.StringVar(&serverName, "server-name", "", "Display name of this server node")
	flag.IntVar(&speedSec, "speed-duration", 0, "Duration in seconds for each throughput direction (default 5)")
	flag.BoolVar(&trustProxy, "trust-proxy", false, "Trust X-Forwarded-For / X-Real-IP headers from a reverse proxy")
	flag.Var(&cliTargets, "target", "Add browser reachability check 'Name=https://host/' (repeatable)")
	flag.Parse()

	// Also accept a positional port argument like `jamestown 9000` (matching netcheck.py ergonomics)
	if port == 0 && listenAddr == "" && flag.NArg() == 1 {
		if p, err := strconv.Atoi(flag.Arg(0)); err == nil && p > 0 && p <= 65535 {
			port = p
		}
	}

	if printConfig || initConfig == "-" {
		fmt.Print(config.StarterYAML())
		return
	}
	if initConfig != "" {
		if err := os.WriteFile(initConfig, []byte(config.StarterYAML()), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "jamestown: write %s: %v\n", initConfig, err)
			os.Exit(1)
		}
		fmt.Printf("Wrote starter configuration to %s\n", initConfig)
		return
	}

	var cfg *config.Config
	var err error
	if configPath != "" {
		cfg, err = config.Load(configPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "jamestown: %v\n", err)
			os.Exit(1)
		}
	} else {
		cfg = config.Default()
	}

	if port > 0 {
		host, _, splitErr := net.SplitHostPort(cfg.Listen)
		if splitErr != nil {
			host = ""
		}
		cfg.Listen = net.JoinHostPort(host, strconv.Itoa(port))
	}
	if listenAddr != "" {
		cfg.Listen = listenAddr
	}
	if dataFile != "" {
		cfg.DataFile = dataFile
	}
	if title != "" {
		cfg.Title = title
	}
	if serverName != "" {
		cfg.ServerName = serverName
	}
	if speedSec > 0 {
		cfg.SpeedDurationSec = speedSec
	}
	if len(cliTargets) > 0 {
		cfg.Targets = append(cfg.Targets, cliTargets...)
	}

	st, err := store.New(cfg.DataFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "jamestown: storage init failed: %v\n", err)
		os.Exit(1)
	}

	srv, ln, err := server.New(cfg, st, server.Options{TrustProxy: trustProxy})
	if err != nil {
		fmt.Fprintf(os.Stderr, "jamestown: %v\n", err)
		os.Exit(1)
	}

	boundPort := ln.Addr().(*net.TCPAddr).Port
	modeLabel := "Ad-hoc mode (zero-config)"
	if cfg.IsRollCall() {
		modeLabel = fmt.Sprintf("Roll-call mode (%d sites configured)", len(cfg.Sites))
	}

	fmt.Printf("Jamestown running [%s]\n", modeLabel)
	fmt.Printf("  Node:    %s\n", cfg.ServerName)
	fmt.Printf("  Port:    %d/tcp (HTTP & WebSocket) + %d/udp (WebRTC DataChannel)\n", boundPort, boundPort)
	fmt.Printf("  Storage: %s\n\n", cfg.DataFile)

	ips := discoverLocalIPv4s(ln.Addr().(*net.TCPAddr).IP)
	fmt.Println("Share one of these test links with users:")
	for _, ip := range ips {
		fmt.Printf("  http://%s:%d/\n", ip, boundPort)
	}
	fmt.Printf("\nLive dashboard:  /results\n")
	fmt.Printf("Exports:         /results.csv  |  /results.json\n")
	fmt.Println("Press Ctrl+C to stop.")

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		fmt.Println("\nShutting down...")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	if err := srv.Serve(ln); err != nil && err != net.ErrClosed && !strings.Contains(err.Error(), "Server closed") {
		fmt.Fprintf(os.Stderr, "jamestown: server error: %v\n", err)
		os.Exit(1)
	}
}

func discoverLocalIPv4s(boundIP net.IP) []string {
	if len(boundIP) > 0 && !boundIP.IsUnspecified() {
		return []string{boundIP.String()}
	}
	seen := make(map[string]bool)
	ifaces, err := net.Interfaces()
	if err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, _ := iface.Addrs()
			for _, a := range addrs {
				var ip net.IP
				switch v := a.(type) {
				case *net.IPNet:
					ip = v.IP
				case *net.IPAddr:
					ip = v.IP
				}
				if ip4 := ip.To4(); ip4 != nil && !ip4.IsLoopback() {
					seen[ip4.String()] = true
				}
			}
		}
	}
	if len(seen) == 0 {
		return []string{"127.0.0.1"}
	}
	out := make([]string, 0, len(seen))
	for ip := range seen {
		out = append(out, ip)
	}
	sort.Strings(out)
	return out
}
