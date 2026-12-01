package mimiry

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// home gives the test a fresh ~/.mimiry and no host from the environment.
func home(t *testing.T) string {
	t.Helper()
	h := t.TempDir()
	t.Setenv("MIMIRY_HOME", h)
	t.Setenv("MIMIRY_HOST", "")
	t.Setenv("MIMIRY_SSH_KEY", "")
	return h
}

// signIn saves a token the way a sign-in through ResolveOptions does.
func signIn(t *testing.T, host string) {
	t.Helper()
	o, err := ResolveOptions(host, "")
	if err != nil {
		t.Fatal(err)
	}
	base, _ := ResolveBaseURL(host)
	if err := o.TokenStore.Save(&Token{BaseURL: base, Fingerprint: "SHA256:x", AccessToken: "t",
		ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
}

func resolvedHost(t *testing.T) (string, error) {
	t.Helper()
	o, err := ResolveOptions("", "")
	return o.Host, err
}

func TestAFreshMachineUsesThePlatform(t *testing.T) {
	home(t)
	if h, err := resolvedHost(t); err != nil || h != DefaultHost {
		t.Fatalf("got %q, %v; want %q", h, err, DefaultHost)
	}
}

func TestAMachineThatOnlyUsedThePlatformKeepsTheDefault(t *testing.T) {
	home(t)
	signIn(t, "platform")
	signIn(t, "platform.mimiry.com")
	signIn(t, "https://platform.mimiry.com")
	if h, err := resolvedHost(t); err != nil || h != DefaultHost {
		t.Fatalf("got %q, %v; want %q", h, err, DefaultHost)
	}
}

func TestAMachineThatSignedInElsewhereMustNameTheHost(t *testing.T) {
	h := home(t)
	signIn(t, "platform")
	signIn(t, "trunk")
	// The record outlives the token cache: signing out by deleting it does not
	// make this machine look like a customer's.
	if err := os.RemoveAll(filepath.Join(h, "tokens")); err != nil {
		t.Fatal(err)
	}
	_, err := resolvedHost(t)
	if !errors.Is(err, ErrHostRequired) {
		t.Fatalf("got %v, want ErrHostRequired", err)
	}
	if !strings.Contains(err.Error(), "trunk.mimiry.com") || strings.Contains(err.Error(), "platform.mimiry.com,") {
		t.Errorf("the error should name the other host only: %v", err)
	}
	// Named, it is used: by argument and by MIMIRY_HOST, the platform included.
	for _, h := range []string{"platform", "trunk"} {
		if o, err := ResolveOptions(h, ""); err != nil || o.Host != h {
			t.Errorf("--host %s: got %q, %v", h, o.Host, err)
		}
	}
	t.Setenv("MIMIRY_HOST", "platform")
	if h, err := resolvedHost(t); err != nil || h != "platform" {
		t.Errorf("MIMIRY_HOST=platform: got %q, %v", h, err)
	}
}

// What earlier versions left behind counts as history, so a machine already used
// with trunk is not sent to the platform after an upgrade.
func TestOlderRecordsCount(t *testing.T) {
	write := func(t *testing.T, path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tokenFile := func(base string) string {
		b, _ := json.Marshal(Token{BaseURL: base, Fingerprint: "SHA256:x"})
		return string(b)
	}
	cases := map[string]struct {
		file, content string
		required      bool
	}{
		"saved default trunk":    {"config.json", `{"host":"trunk"}`, true},
		"saved default platform": {"config.json", `{"host":"platform"}`, false},
		"a key saved for trunk":  {"config.json", `{"keys":{"https://trunk.mimiry.com":"/k"}}`, true},
		"a key for the platform": {"config.json", `{"keys":{"https://platform.mimiry.com":"/k"}}`, false},
		"a token for trunk":      {"tokens/abc.json", tokenFile("https://trunk.mimiry.com"), true},
		"a token for a URL":      {"tokens/abc.json", tokenFile("http://localhost:8080"), true},
		"a damaged token":        {"tokens/abc.json", "{not json", false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := home(t)
			write(t, filepath.Join(h, c.file), c.content)
			_, err := resolvedHost(t)
			if got := errors.Is(err, ErrHostRequired); got != c.required {
				t.Fatalf("host required = %v (%v), want %v", got, err, c.required)
			}
			if !c.required && err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A history that cannot be read is not "no history": guessing past it could send
// someone who works with trunk to the platform.
func TestAnUnreadableHistoryIsAnErrorNotTheDefault(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads anything")
	}
	h := home(t)
	signIn(t, "trunk")
	dir := filepath.Join(h, "hosts")
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) }) //nolint:errcheck
	hst, err := resolvedHost(t)
	if err == nil || errors.Is(err, ErrHostRequired) {
		t.Fatalf("got %q, %v; want a read error", hst, err)
	}
}

func TestOnlyTheFileStoreFromResolveOptionsRecords(t *testing.T) {
	h := home(t)
	s := &FileTokenStore{Dir: filepath.Join(h, "elsewhere")}
	if err := s.Save(&Token{BaseURL: "https://trunk.mimiry.com", Fingerprint: "SHA256:x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(h, "hosts")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a store without HostsDir recorded a host: %v", err)
	}
}
