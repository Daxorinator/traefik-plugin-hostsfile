package hostsfile

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// router is the subset of Traefik's /api/http/routers item that we use.
type router struct {
	Name        string   `json:"name"`
	Rule        string   `json:"rule"`
	Provider    string   `json:"provider"`
	Status      string   `json:"status"`
	EntryPoints []string `json:"entryPoints"`
}

const maxPages = 100

type apiClient struct {
	base     string
	username string
	password string
	http     *http.Client
}

func newAPIClient(s *settings) *apiClient {
	transport := &http.Transport{Proxy: nil}
	if s.insecure {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // opt-in
	}
	return &apiClient{
		base:     s.apiURL,
		username: s.username,
		password: s.password,
		http:     &http.Client{Timeout: s.timeout, Transport: transport},
	}
}

// listRouters reads all pages of /http/routers. Traefik paginates with the
// per_page/page query parameters and an X-Next-Page response header.
func (c *apiClient) listRouters(ctx context.Context) ([]router, error) {
	var all []router
	page := 1
	for n := 0; n < maxPages; n++ {
		q := url.Values{}
		q.Set("per_page", "100")
		q.Set("page", strconv.Itoa(page))

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/http/routers?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}
		if c.username != "" {
			req.SetBasicAuth(c.username, c.password)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("GET /http/routers: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}

		var items []router
		if err := json.Unmarshal(body, &items); err != nil {
			return nil, fmt.Errorf("decode /http/routers: %w", err)
		}
		all = append(all, items...)

		next, err := strconv.Atoi(resp.Header.Get("X-Next-Page"))
		if err != nil || next <= page {
			return all, nil
		}
		page = next
	}
	return all, fmt.Errorf("more than %d pages of routers", maxPages)
}

// collectNames returns the sorted, unique hostnames the routers serve, after
// the entrypoint, provider, domain and exclude filters.
func collectNames(routers []router, s *settings) []string {
	seen := make(map[string]bool)
	var names []string
	for _, r := range routers {
		if r.Status != "" && r.Status != "enabled" {
			continue
		}
		if r.Provider == "internal" {
			continue
		}
		if len(s.providers) > 0 && !s.providers[strings.ToLower(r.Provider)] {
			continue
		}
		if len(s.entryPoints) > 0 && !anyIn(r.EntryPoints, s.entryPoints) {
			continue
		}
		hosts, _ := extractHosts(r.Rule)
		for _, h := range hosts {
			if seen[h] || !inDomains(h, s.domains) || matchesAny(s.exclude, h) {
				continue
			}
			seen[h] = true
			names = append(names, h)
		}
	}
	sort.Strings(names)
	return names
}

func anyIn(values []string, set map[string]bool) bool {
	for _, v := range values {
		if set[strings.ToLower(v)] {
			return true
		}
	}
	return false
}

func inDomains(host string, domains []string) bool {
	if len(domains) == 0 {
		return true
	}
	for _, d := range domains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

// matchesAny reports whether host matches one of the patterns, where * matches
// any run of characters, dots included.
func matchesAny(patterns []string, host string) bool {
	for _, p := range patterns {
		if globMatch(p, host) {
			return true
		}
	}
	return false
}

func globMatch(pattern, s string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == s
	}
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	last := parts[len(parts)-1]
	for _, part := range parts[1 : len(parts)-1] {
		i := strings.Index(s, part)
		if i < 0 {
			return false
		}
		s = s[i+len(part):]
	}
	return strings.HasSuffix(s, last)
}
