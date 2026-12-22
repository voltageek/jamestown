package config

import (
	"fmt"
	"net/netip"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Band defines warning and failure thresholds for a metric.
type Band struct {
	Warn float64 `yaml:"warn" json:"warn"`
	Fail float64 `yaml:"fail" json:"fail"`
}

// Thresholds holds pass/warn/fail cutoffs for grading a connection.
type Thresholds struct {
	RTTMs    Band `yaml:"rtt_ms" json:"rtt_ms"`
	JitterMs Band `yaml:"jitter_ms" json:"jitter_ms"`
	LossPct  Band `yaml:"loss_pct" json:"loss_pct"`
	BloatMs  Band `yaml:"bloat_ms" json:"bloat_ms"`
	DownMbps Band `yaml:"down_mbps" json:"down_mbps"`
	UpMbps   Band `yaml:"up_mbps" json:"up_mbps"`
}

// Target defines a client-probed HTTP(S) URL for split-DNS / reachability checks.
type Target struct {
	Name string `yaml:"name" json:"name"`
	URL  string `yaml:"url" json:"url"`
}

// Site defines a named branch/location and its associated CIDR subnets.
type Site struct {
	Name       string      `yaml:"name" json:"name"`
	Subnets    []string    `yaml:"subnets" json:"subnets"`
	Thresholds *Thresholds `yaml:"thresholds,omitempty" json:"thresholds,omitempty"`
}

// Config represents the runtime configuration for jamestown.
type Config struct {
	Title            string     `yaml:"title" json:"title"`
	ServerName       string     `yaml:"server_name" json:"server_name"`
	Listen           string     `yaml:"listen" json:"listen"`
	DataFile         string     `yaml:"data_file" json:"data_file"`
	SpeedDurationSec int        `yaml:"speed_duration_sec" json:"speed_duration_sec"`
	TraceWorkers     int        `yaml:"trace_workers" json:"trace_workers"`
	Thresholds       Thresholds `yaml:"thresholds" json:"thresholds"`
	Targets          []Target   `yaml:"targets" json:"targets"`
	Sites            []Site     `yaml:"sites" json:"sites"`

	compiledNets []subnetEntry
	siteByName   map[string]Site
}

type subnetEntry struct {
	prefix netip.Prefix
	bits   int
	site   string
}

// DefaultThresholds returns sensible WAN/LAN grading defaults.
func DefaultThresholds() Thresholds {
	return Thresholds{
		RTTMs:    Band{Warn: 80, Fail: 200},
		JitterMs: Band{Warn: 20, Fail: 50},
		LossPct:  Band{Warn: 1.0, Fail: 5.0},
		BloatMs:  Band{Warn: 100, Fail: 300},
		DownMbps: Band{Warn: 5.0, Fail: 1.0},
		UpMbps:   Band{Warn: 2.0, Fail: 0.5},
	}
}

// Default returns a zero-config ad-hoc configuration.
func Default() *Config {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		host = "Test Server"
	}
	cfg := &Config{
		Title:            "Network Connectivity Check",
		ServerName:       host,
		Listen:           ":8080",
		DataFile:         "results.jsonl",
		SpeedDurationSec: 5,
		TraceWorkers:     6,
		Thresholds:       DefaultThresholds(),
	}
	_ = cfg.Compile()
	return cfg
}

// Load reads a YAML config file and merges unset fields with defaults.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	return Parse(raw)
}

// Parse parses YAML bytes into a validated Config.
func Parse(raw []byte) (*Config, error) {
	cfg := Default()
	if err := yaml.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("parse yaml: %w", err)
	}
	if cfg.SpeedDurationSec < 2 {
		cfg.SpeedDurationSec = 2
	}
	if cfg.SpeedDurationSec > 30 {
		cfg.SpeedDurationSec = 30
	}
	if cfg.TraceWorkers < 1 {
		cfg.TraceWorkers = 1
	}
	if cfg.TraceWorkers > 32 {
		cfg.TraceWorkers = 32
	}
	applyThresholdDefaults(&cfg.Thresholds, DefaultThresholds())
	if err := cfg.Compile(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func applyThresholdDefaults(dst *Thresholds, def Thresholds) {
	if dst.RTTMs.Warn <= 0 && dst.RTTMs.Fail <= 0 {
		dst.RTTMs = def.RTTMs
	}
	if dst.JitterMs.Warn <= 0 && dst.JitterMs.Fail <= 0 {
		dst.JitterMs = def.JitterMs
	}
	if dst.LossPct.Warn <= 0 && dst.LossPct.Fail <= 0 {
		dst.LossPct = def.LossPct
	}
	if dst.BloatMs.Warn <= 0 && dst.BloatMs.Fail <= 0 {
		dst.BloatMs = def.BloatMs
	}
	if dst.DownMbps.Warn <= 0 && dst.DownMbps.Fail <= 0 {
		dst.DownMbps = def.DownMbps
	}
	if dst.UpMbps.Warn <= 0 && dst.UpMbps.Fail <= 0 {
		dst.UpMbps = def.UpMbps
	}
}

// Compile validates and indexes site CIDR blocks (most-specific prefix first).
func (c *Config) Compile() error {
	c.siteByName = make(map[string]Site, len(c.Sites))
	var entries []subnetEntry
	for i := range c.Sites {
		s := &c.Sites[i]
		s.Name = strings.TrimSpace(s.Name)
		if s.Name == "" {
			return fmt.Errorf("site #%d is missing a name", i+1)
		}
		if s.Thresholds != nil {
			applyThresholdDefaults(s.Thresholds, c.Thresholds)
		}
		c.siteByName[s.Name] = *s
		for _, cidr := range s.Subnets {
			cidr = strings.TrimSpace(cidr)
			if cidr == "" {
				continue
			}
			var p netip.Prefix
			var err error
			if strings.Contains(cidr, "/") {
				p, err = netip.ParsePrefix(cidr)
			} else {
				var addr netip.Addr
				addr, err = netip.ParseAddr(cidr)
				if err == nil {
					p = netip.PrefixFrom(addr, addr.BitLen())
				}
			}
			if err != nil {
				return fmt.Errorf("site %q invalid subnet %q: %w", s.Name, cidr, err)
			}
			p = p.Masked()
			entries = append(entries, subnetEntry{
				prefix: p,
				bits:   p.Bits(),
				site:   s.Name,
			})
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].bits > entries[j].bits
	})
	c.compiledNets = entries
	return nil
}

// IsRollCall returns true when predefined sites are configured.
func (c *Config) IsRollCall() bool {
	return len(c.Sites) > 0
}

// SiteNames returns configured site names in order.
func (c *Config) SiteNames() []string {
	out := make([]string, 0, len(c.Sites))
	for _, s := range c.Sites {
		out = append(out, s.Name)
	}
	return out
}

// SiteOf matches a client IP string to the most specific configured subnet.
func (c *Config) SiteOf(ipStr string) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(ipStr))
	if err != nil {
		return ""
	}
	addr = addr.Unmap()
	for _, e := range c.compiledNets {
		if e.prefix.Contains(addr) {
			return e.site
		}
	}
	return ""
}

// ThresholdsFor returns site-specific thresholds if configured, else global thresholds.
func (c *Config) ThresholdsFor(siteName string) Thresholds {
	if s, ok := c.siteByName[siteName]; ok && s.Thresholds != nil {
		return *s.Thresholds
	}
	return c.Thresholds
}

// StarterYAML returns a commented starter configuration template for --init-config.
func StarterYAML() string {
	return `# Jamestown configuration file
# Run with: jamestown --config sites.yaml

title: "Branch Connectivity Check"
server_name: "HQ Server"
listen: ":8080"
data_file: "results.jsonl"
speed_duration_sec: 5
trace_workers: 6

# Grading thresholds (used to mark check-ins healthy / degraded / failed)
thresholds:
  rtt_ms:    { warn: 80,  fail: 200 }
  jitter_ms: { warn: 20,  fail: 50  }
  loss_pct:  { warn: 1.0, fail: 5.0 }
  bloat_ms:  { warn: 100, fail: 300 }
  down_mbps: { warn: 5.0, fail: 1.0 }
  up_mbps:   { warn: 2.0, fail: 0.5 }

# Optional client-side reachability / split-DNS checks probed from the user's browser
targets:
  # - name: "Internal Intranet"
  #   url: "https://intranet.corp.example/"
  # - name: "Cloudflare DNS HTTPS"
  #   url: "https://1.1.1.1/"

# Optional branch roll-call definitions (omit 'sites' for open ad-hoc mode)
sites:
  - name: "Kokomlemle (HQ)"
    subnets:
      - "172.21.11.0/24"
      - "192.168.0.0/24"
  - name: "Asokwa"
    subnets:
      - "172.21.40.0/24"
      - "10.17.100.0/24"
  - name: "Tamale"
    subnets:
      - "172.21.5.0/24"
`
}
