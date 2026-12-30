package hostsfile

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// Provider is the Traefik provider plugin. It reads router hostnames from the
// Traefik API and keeps the hosts file in step with them.
type Provider struct {
	name     string
	settings *settings
	api      *apiClient
	logger   *log.Logger

	cancel context.CancelFunc
	wg     sync.WaitGroup

	// namesKey and stablePolls track how many polls in a row discovered the
	// same names; removals wait until the list has settled.
	namesKey    string
	stablePolls int
	lastMsg     string
}

// New creates the provider. Called by Traefik.
func New(_ context.Context, config *Config, name string) (*Provider, error) {
	s, err := config.validate()
	if err != nil {
		return nil, fmt.Errorf("%s: invalid configuration: %w", name, err)
	}
	return &Provider{
		name:     name,
		settings: s,
		api:      newAPIClient(s),
		logger:   log.New(os.Stdout, "["+name+"] ", log.LstdFlags),
	}, nil
}

// Init is called by Traefik before Provide.
func (p *Provider) Init() error {
	s := p.settings
	p.logf("init: path=%s addresses=%s entryPoints=%s domains=%s pollInterval=%s dryRun=%t",
		s.path, strings.Join(s.addresses, ","), joinSet(s.entryPoints), strings.Join(s.domains, ","), s.pollInterval, s.dryRun)
	return nil
}

// Provide starts the background loop and returns immediately. The plugin adds
// no routing configuration, so nothing is sent on the channel.
func (p *Provider) Provide(_ chan<- json.Marshaler) error {
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		p.run(ctx)
	}()
	return nil
}

// Stop is called by Traefik on shutdown.
func (p *Provider) Stop() error {
	if p.cancel != nil {
		p.cancel()
	}
	p.wg.Wait()
	p.logf("stopped")
	return nil
}

func (p *Provider) run(ctx context.Context) {
	// The API usually isn't serving yet when Provide is called, so the first
	// poll retries with back-off before settling into the normal interval.
	backoff := time.Second
	for {
		err := p.tick(ctx)
		if err == nil {
			break
		}
		p.logf("waiting for Traefik API (retry in %s): %v", backoff, err)
		if !sleep(ctx, backoff) {
			return
		}
		backoff *= 2
		if backoff > p.settings.pollInterval {
			backoff = p.settings.pollInterval
		}
	}

	ticker := time.NewTicker(p.settings.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := p.tick(ctx); err != nil {
				p.logOnce("error: %v", err)
			}
		}
	}
}

// tick runs one poll. It returns an error only when the Traefik API could not
// be read; the file is then left as it is.
func (p *Provider) tick(ctx context.Context) error {
	reqCtx, cancel := context.WithTimeout(ctx, p.settings.timeout)
	routers, err := p.api.listRouters(reqCtx)
	cancel()
	if err != nil {
		return err
	}
	p.update(collectNames(routers, p.settings))
	return nil
}

// update writes the file for the discovered names, if its content changes.
func (p *Provider) update(discovered []string) {
	s := p.settings
	settled := p.trackSettling(discovered)

	content, err := readFile(s.path)
	if err != nil {
		p.logOnce("error: read %s: %v", s.path, err)
		return
	}
	current := parseNames(content)
	next := nextNames(current, discovered, settled)
	want := render(p.name, next, s.addresses)
	if want == content {
		p.lastMsg = ""
		return
	}

	added, removed := diffNames(current, next)
	change := fmt.Sprintf("%d name(s)", len(next))
	if len(added) > 0 {
		change += ", added " + strings.Join(added, " ")
	}
	if len(removed) > 0 {
		change += ", removed " + strings.Join(removed, " ")
	}
	if s.dryRun {
		p.logOnce("[dry-run] would write %s: %s", s.path, change)
		return
	}
	if err := writeFileAtomic(s.path, want); err != nil {
		p.logOnce("error: write %s: %v", s.path, err)
		return
	}
	p.lastMsg = ""
	p.logf("wrote %s: %s", s.path, change)
}

// trackSettling counts the polls in a row that discovered the same names and
// reports whether the list has settled enough for removals.
func (p *Provider) trackSettling(names []string) bool {
	key := strings.Join(names, " ")
	if key == p.namesKey {
		p.stablePolls++
	} else {
		p.namesKey = key
		p.stablePolls = 1
	}
	return p.stablePolls >= p.settings.settlePolls
}

func (p *Provider) logf(format string, args ...any) {
	p.logger.Printf(format, args...)
}

// logOnce logs a message unless it repeats the previous one, so a lasting
// problem or a pending dry-run change doesn't fill the log on every poll.
func (p *Provider) logOnce(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if msg == p.lastMsg {
		return
	}
	p.lastMsg = msg
	p.logger.Print(msg)
}

func joinSet(set map[string]bool) string {
	if len(set) == 0 {
		return "all"
	}
	var out []string
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
