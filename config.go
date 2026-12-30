// Package hostsfile is a Traefik provider plugin that writes the hostnames of
// Traefik's routers to a hosts file, for a local DNS server (CoreDNS, dnsmasq,
// Pi-hole, ...) to answer with Traefik's address.
package hostsfile

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"time"
)

// Config is the plugin configuration, set under providers.plugin.<name> in
// Traefik's static configuration.
type Config struct {
	// Path is the hosts file to write. Required.
	Path string `json:"path,omitempty" yaml:"path,omitempty"`
	// Addresses every hostname points at (IPv4 and/or IPv6). Required.
	Addresses []string `json:"addresses,omitempty" yaml:"addresses,omitempty"`

	// EntryPoints limits the file to routers on these entrypoints. Empty = all.
	EntryPoints []string `json:"entryPoints,omitempty" yaml:"entryPoints,omitempty"`
	// Providers limits the file to routers from these providers (docker, file, ...). Empty = all.
	Providers []string `json:"providers,omitempty" yaml:"providers,omitempty"`
	// Domains limits the file to hostnames in these domains. Empty = all.
	Domains []string `json:"domains,omitempty" yaml:"domains,omitempty"`
	// Exclude lists hostnames (with * wildcards) that are never written.
	Exclude []string `json:"exclude,omitempty" yaml:"exclude,omitempty"`

	// PollInterval is how often the Traefik API is read. Default: 10s.
	PollInterval string `json:"pollInterval,omitempty" yaml:"pollInterval,omitempty"`
	// SettlePolls is how many polls in a row must find the same hostnames
	// before hostnames are removed from the file. Additions are written at
	// once. Default: 3.
	SettlePolls int `json:"settlePolls,omitempty" yaml:"settlePolls,omitempty"`
	// DryRun logs what would be written without writing it.
	DryRun bool `json:"dryRun,omitempty" yaml:"dryRun,omitempty"`

	// TraefikAPI describes how to reach Traefik's own API.
	TraefikAPI TraefikAPIConfig `json:"traefikApi,omitempty" yaml:"traefikApi,omitempty"`
}

// TraefikAPIConfig holds the connection settings for Traefik's API.
type TraefikAPIConfig struct {
	// URL is the API base, including the /api path. Default: http://127.0.0.1:8080/api.
	URL string `json:"url,omitempty" yaml:"url,omitempty"`
	// Username and Password enable basic auth.
	Username string `json:"username,omitempty" yaml:"username,omitempty"`
	Password string `json:"password,omitempty" yaml:"password,omitempty"`
	// InsecureSkipVerify disables TLS verification for an https API URL.
	InsecureSkipVerify bool `json:"insecureSkipVerify,omitempty" yaml:"insecureSkipVerify,omitempty"`
	// Timeout per request. Default: 5s.
	Timeout string `json:"timeout,omitempty" yaml:"timeout,omitempty"`
}

const (
	defaultAPIURL       = "http://127.0.0.1:8080/api"
	defaultPollInterval = 10 * time.Second
	defaultTimeout      = 5 * time.Second
	defaultSettlePolls  = 3
	minPollInterval     = 2 * time.Second
)

// CreateConfig returns the default configuration. Called by Traefik.
func CreateConfig() *Config {
	return &Config{
		PollInterval: defaultPollInterval.String(),
		SettlePolls:  defaultSettlePolls,
		TraefikAPI: TraefikAPIConfig{
			URL:     defaultAPIURL,
			Timeout: defaultTimeout.String(),
		},
	}
}

// settings is the validated form of Config.
type settings struct {
	path        string
	addresses   []string
	entryPoints map[string]bool
	providers   map[string]bool
	domains     []string
	exclude     []string

	pollInterval time.Duration
	settlePolls  int
	dryRun       bool

	apiURL   string
	username string
	password string
	insecure bool
	timeout  time.Duration
}

func (c *Config) validate() (*settings, error) {
	if c == nil {
		return nil, errors.New("config is nil")
	}
	s := &settings{
		entryPoints: toSet(c.EntryPoints),
		providers:   toSet(c.Providers),
		settlePolls: c.SettlePolls,
		dryRun:      c.DryRun,
		username:    c.TraefikAPI.Username,
		password:    c.TraefikAPI.Password,
		insecure:    c.TraefikAPI.InsecureSkipVerify,
	}

	s.path = strings.TrimSpace(c.Path)
	if s.path == "" {
		return nil, errors.New("path is required")
	}
	if !filepath.IsAbs(s.path) {
		return nil, fmt.Errorf("path must be absolute, got %q", s.path)
	}
	s.path = filepath.Clean(s.path)

	seen := make(map[string]bool)
	for _, a := range c.Addresses {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		ip := net.ParseIP(a)
		if ip == nil {
			return nil, fmt.Errorf("addresses: %q is not an IP address", a)
		}
		if norm := ip.String(); !seen[norm] {
			seen[norm] = true
			s.addresses = append(s.addresses, norm)
		}
	}
	if len(s.addresses) == 0 {
		return nil, errors.New("addresses: at least one IP address is required")
	}

	for _, d := range c.Domains {
		d = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(d)), ".")
		d = strings.TrimPrefix(d, ".")
		if d != "" {
			s.domains = append(s.domains, d)
		}
	}
	for _, p := range c.Exclude {
		p = strings.ToLower(strings.TrimSpace(p))
		if p != "" {
			s.exclude = append(s.exclude, p)
		}
	}

	var err error
	if s.pollInterval, err = parseDuration(c.PollInterval, defaultPollInterval); err != nil {
		return nil, fmt.Errorf("pollInterval: %w", err)
	}
	if s.pollInterval < minPollInterval {
		return nil, fmt.Errorf("pollInterval must be at least %s", minPollInterval)
	}
	if s.settlePolls == 0 {
		s.settlePolls = defaultSettlePolls
	}
	if s.settlePolls < 1 {
		return nil, fmt.Errorf("settlePolls must be at least 1, got %d", s.settlePolls)
	}
	if s.timeout, err = parseDuration(c.TraefikAPI.Timeout, defaultTimeout); err != nil {
		return nil, fmt.Errorf("traefikApi.timeout: %w", err)
	}
	if s.apiURL, err = parseBaseURL(c.TraefikAPI.URL, defaultAPIURL); err != nil {
		return nil, fmt.Errorf("traefikApi.url: %w", err)
	}
	return s, nil
}

func parseDuration(s string, def time.Duration) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return def, nil
	}
	return time.ParseDuration(s)
}

func parseBaseURL(s, def string) (string, error) {
	u := strings.TrimRight(strings.TrimSpace(s), "/")
	if u == "" {
		return def, nil
	}
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		return "", fmt.Errorf("must start with http:// or https://, got %q", u)
	}
	return u, nil
}

func toSet(values []string) map[string]bool {
	out := make(map[string]bool)
	for _, v := range values {
		v = strings.ToLower(strings.TrimSpace(v))
		if v != "" {
			out[v] = true
		}
	}
	return out
}
