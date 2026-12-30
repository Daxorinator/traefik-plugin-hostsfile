package hostsfile

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// nextNames decides which names to write. New names are written at once.
// Names that disappeared are only removed once the discovered list has
// settled, so a partial router list (Traefik still loading its providers)
// doesn't remove them, and the file is never emptied by an empty list.
func nextNames(current, discovered []string, settled bool) []string {
	if len(discovered) == 0 {
		return current
	}
	if settled {
		return discovered
	}
	return union(current, discovered)
}

func union(a, b []string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, list := range [][]string{a, b} {
		for _, v := range list {
			if !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
	}
	sort.Strings(out)
	return out
}

// diffNames returns the names only in next (added) and only in current (removed).
func diffNames(current, next []string) ([]string, []string) {
	in := func(list []string) map[string]bool {
		m := make(map[string]bool)
		for _, v := range list {
			m[v] = true
		}
		return m
	}
	cur, nxt := in(current), in(next)
	var added, removed []string
	for _, v := range next {
		if !cur[v] {
			added = append(added, v)
		}
	}
	for _, v := range current {
		if !nxt[v] {
			removed = append(removed, v)
		}
	}
	return added, removed
}

// render produces the hosts file: a header, then one line per address and name.
func render(name string, names, addresses []string) string {
	var b strings.Builder
	b.WriteString("# Written by the Traefik hostsfile plugin (" + name + "). Changes are overwritten.\n")
	for _, n := range names {
		for _, a := range addresses {
			b.WriteString(a + " " + n + "\n")
		}
	}
	return b.String()
}

// parseNames returns the sorted, unique hostnames in a hosts file.
func parseNames(content string) []string {
	seen := make(map[string]bool)
	var names []string
	for _, line := range strings.Split(content, "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		for _, n := range fields[1:] {
			n = strings.ToLower(n)
			if !seen[n] {
				seen[n] = true
				names = append(names, n)
			}
		}
	}
	sort.Strings(names)
	return names
}

// readFile returns the file's content, or "" if it doesn't exist.
func readFile(path string) (string, error) {
	b, err := os.ReadFile(path) //nolint:gosec // path is set by the Traefik administrator
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}

// writeFileAtomic replaces path with data through a temporary file in the same
// directory, so readers never see a partly written file.
func writeFileAtomic(path, data string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.WriteString(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Chmod(name, 0o644); err != nil { //nolint:gosec // hosts files are world-readable
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}
