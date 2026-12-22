package config

import "testing"

func TestStarterYAMLAndLongestPrefixMatch(t *testing.T) {
	yamlText := `
title: "Cutover"
server_name: "Kokomlemle"
sites:
  - name: "Wide VPN Pool"
    subnets: ["172.21.0.0/16"]
  - name: "Tamale"
    subnets: ["172.21.5.0/24"]
  - name: "Gateway Host"
    subnets: ["172.21.5.1"]
`
	cfg, err := Parse([]byte(yamlText))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if !cfg.IsRollCall() {
		t.Fatalf("expected IsRollCall() = true")
	}
	if got := cfg.SiteOf("172.21.5.1"); got != "Gateway Host" {
		t.Fatalf("expected /32 match Gateway Host, got %q", got)
	}
	if got := cfg.SiteOf("::ffff:172.21.5.42"); got != "Tamale" {
		t.Fatalf("expected IPv4-mapped /24 match Tamale, got %q", got)
	}
	if got := cfg.SiteOf("172.21.99.8"); got != "Wide VPN Pool" {
		t.Fatalf("expected /16 match Wide VPN Pool, got %q", got)
	}
	if got := cfg.SiteOf("10.0.0.5"); got != "" {
		t.Fatalf("expected empty match, got %q", got)
	}

	if _, err := Parse([]byte(StarterYAML())); err != nil {
		t.Fatalf("StarterYAML failed to parse: %v", err)
	}
}
