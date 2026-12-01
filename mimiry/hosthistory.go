package mimiry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DefaultHost is the host used when none is named, on a machine that has only
// ever signed in to it: the customers' platform. Subdomains name a purpose and
// are permanent (an instance behind one may change), so this one cannot go stale
// the way the instance-named defaults of earlier clients did.
const DefaultHost = "platform"

// ErrHostRequired is returned when no host was named on a machine that has
// signed in to a host other than DefaultHost: someone who works with more than
// one host names the one they mean, every time.
var ErrHostRequired = errors.New("mimiry: name the host")

// HostsDir is HomeDir/hosts: one file per host this machine has signed in to.
func HostsDir() (string, error) {
	h, err := HomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, "hosts"), nil
}

// rememberHost records that this machine signed in to baseURL. One file per
// host, created once and never rewritten, so concurrent processes cannot lose
// each other's records.
func rememberHost(dir, baseURL string) error {
	sum := sha256.Sum256([]byte(baseURL))
	p := filepath.Join(dir, hex.EncodeToString(sum[:8]))
	if _, err := os.Stat(p); err == nil {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("mimiry: record host: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".host-*")
	if err != nil {
		return fmt.Errorf("mimiry: record host: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(baseURL + "\n"); err != nil {
		tmp.Close()
		return fmt.Errorf("mimiry: record host: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("mimiry: record host: %w", err)
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return fmt.Errorf("mimiry: record host: %w", err)
	}
	return nil
}

// KnownHosts returns the base URL of every host this machine has signed in to,
// sorted: the hosts directory, and what older versions left behind (the saved
// default host, the per-host keys, the cached tokens). A record that cannot be
// read is an error: guessing past it could take someone who works with several
// hosts to the platform without asking.
func KnownHosts() ([]string, error) {
	seen := map[string]bool{}
	add := func(host string) {
		if base, err := ResolveBaseURL(host); err == nil {
			seen[base] = true
		}
	}

	dir, err := HostsDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("mimiry: read %s: %w", dir, err)
	}
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("mimiry: read %s: %w", dir, err)
		}
		add(strings.TrimSpace(string(data)))
	}

	cfg, err := LoadConfig()
	if err != nil {
		return nil, err
	}
	if cfg.Host != "" {
		add(cfg.Host)
	}
	for base := range cfg.Keys {
		add(base)
	}

	tokens, err := DefaultTokenDir()
	if err != nil {
		return nil, err
	}
	files, err := os.ReadDir(tokens)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("mimiry: read %s: %w", tokens, err)
	}
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(tokens, f.Name()))
		if err != nil {
			return nil, fmt.Errorf("mimiry: read %s: %w", tokens, err)
		}
		var t struct {
			BaseURL string `json:"base_url"`
		}
		// A damaged token file is a cache entry, not a record; the hosts
		// directory is the record.
		if json.Unmarshal(data, &t) == nil && t.BaseURL != "" {
			add(t.BaseURL)
		}
	}

	out := make([]string, 0, len(seen))
	for base := range seen {
		out = append(out, base)
	}
	sort.Strings(out)
	return out, nil
}

// defaultHost is DefaultHost when this machine has signed in to no other host,
// and ErrHostRequired, naming the others, when it has.
func defaultHost() (string, error) {
	platform, err := ResolveBaseURL(DefaultHost)
	if err != nil {
		return "", err
	}
	known, err := KnownHosts()
	if err != nil {
		return "", err
	}
	var others []string
	for _, base := range known {
		if base != platform {
			others = append(others, HostName(base))
		}
	}
	if len(others) > 0 {
		return "", fmt.Errorf("%w: this machine has signed in to %s before, so no host is chosen for you. Name it with --host, MIMIRY_HOST or the client's host option (e.g. %s)",
			ErrHostRequired, strings.Join(others, ", "), DefaultHost)
	}
	return DefaultHost, nil
}

// HostName is a base URL as a person reads it: "https://platform.mimiry.com"
// is "platform.mimiry.com".
func HostName(baseURL string) string {
	return strings.TrimPrefix(strings.TrimPrefix(baseURL, "https://"), "http://")
}
