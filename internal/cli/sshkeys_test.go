package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/mimiry-com/mimiry-sdk/mimiry"
)

// registrar answers the registration routes as api-auth does, confirming
// every registration at once (the portal step), and accepts a sign-in from
// any key it has added. The ownership proof itself is checked in the
// library's tests; here it must only be present.
type registrar struct {
	mu        sync.Mutex
	submitted string // the public key submitted
	added     map[string]bool
	cancelled []string
	paired    string // the tmp_pub sent, if any
}

func newRegistrar(t *testing.T) (*registrar, string) {
	t.Helper()
	t.Setenv("MIMIRY_HOME", t.TempDir())
	t.Setenv("MIMIRY_HOST", "")
	t.Setenv("MIMIRY_SSH_KEY", "")
	f := &registrar{added: map[string]bool{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		const base = "/api/auth/v1/ssh-keys/register/"
		switch p := r.URL.Path; {
		case p == "/api/auth/v1/token":
			if !f.added[r.Header.Get("X-SSH-Fingerprint")] {
				w.WriteHeader(401)
				io.WriteString(w, `{"error":"invalid_signature"}`)
				return
			}
			io.WriteString(w, `{"access_token":"tok","expires_in":300,"user_id":"u-1","email":"user@example.com"}`)
		case p == base+"init":
			f.paired = body["tmp_pub"]
			w.WriteHeader(201)
			io.WriteString(w, `{"registration_id":"reg-1","verify_url":"https://portal.test/verify/reg-1","expires_at":"2030-01-01T00:00:00Z"}`)
		case p == base+"reg-1/status":
			io.WriteString(w, `{"registration_id":"reg-1","state":"portal_verified","expires_at":"2030-01-01T00:00:00Z","verified_user_id":"u-1","verified_user_email":"user@example.com"}`)
		case p == base+"reg-1/submit-key":
			f.submitted = body["public_key"]
			io.WriteString(w, `{"challenge":"`+base64.StdEncoding.EncodeToString([]byte("nonce"))+`","algorithm":"mimiry-key-registration"}`)
		case p == base+"reg-1/prove-ownership":
			if body["signature"] == "" {
				w.WriteHeader(400)
				return
			}
			pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(f.submitted))
			if err != nil {
				w.WriteHeader(400)
				return
			}
			f.added[ssh.FingerprintSHA256(pub)] = true
			io.WriteString(w, `{"state":"completed","ssh_key_request_id":"req-1"}`)
		case p == base+"reg-1" && r.Method == http.MethodDelete:
			f.cancelled = append(f.cancelled, "reg-1")
			io.WriteString(w, `{"state":"cancelled"}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func runCLI(args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := Run(context.Background(), args, strings.NewReader(""), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestSSHRegisterGeneratesAKeyRegistersItAndRemembersIt(t *testing.T) {
	f, host := newRegistrar(t)
	keyPath := filepath.Join(t.TempDir(), "keys", "mimiry_laptop")

	code, out, errOut := runCLI("--host", host, "ssh", "register", "--title", "Laptop",
		"--generate", keyPath, "--pairing-code", "ABCD-EFGH")
	if code != 0 {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	if f.paired != "ABCD-EFGH" {
		t.Fatalf("the pairing code was not sent: %q", f.paired)
	}
	if !strings.Contains(out, `Added "Laptop" to user@example.com`) || !strings.Contains(out, "now this host's key") {
		t.Fatalf("stdout: %s", out)
	}

	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("the private key is %v, want 0600", info.Mode().Perm())
	}
	pubData, err := os.ReadFile(keyPath + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(pubData), strings.TrimSpace(f.submitted)) {
		t.Fatalf("the key submitted is not the key written:\n%s\n%s", f.submitted, pubData)
	}

	cfg, err := mimiry.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Keys[host] != keyPath {
		t.Fatalf("the key was not remembered for the host: %v", cfg.Keys)
	}

	// A second key does not replace the one already remembered, and an
	// existing key file is never overwritten.
	code, _, errOut = runCLI("--host", host, "ssh", "register", "--title", "Laptop",
		"--generate", keyPath, "--pairing-code", "ABCD-EFGH")
	if code == 0 || !strings.Contains(errOut, "never overwritten") {
		t.Fatalf("an existing key file was not refused: exit %d, %s", code, errOut)
	}
	second := filepath.Join(t.TempDir(), "second")
	code, out, errOut = runCLI("--host", host, "ssh", "register", "--title", "Desktop",
		"--generate", second, "--pairing-code", "ABCD-EFGH")
	if code != 0 || !strings.Contains(out, "A default host key is already set!") || !strings.Contains(out, "  mimiry --key "+second+" auth\n") {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	cfg, _ = mimiry.LoadConfig()
	if cfg.Keys[host] != keyPath {
		t.Fatalf("registering a second key replaced the remembered one: %v", cfg.Keys)
	}
}

func TestSSHRegisterAsksBeforeAddingToTheAccountThatConfirmed(t *testing.T) {
	f, host := newRegistrar(t)
	keyPath := filepath.Join(t.TempDir(), "k")

	// Not paired, no terminal, no --yes: the account is shown, nothing is
	// added, and the registration is cancelled.
	code, out, errOut := runCLI("--host", host, "ssh", "register", "--title", "Laptop", "--generate", keyPath)
	if code == 0 {
		t.Fatalf("a link-confirmed key was added without asking\nstdout: %s", out)
	}
	if !strings.Contains(errOut, "https://portal.test/verify/reg-1") || !strings.Contains(errOut, "Approved in the portal by user@example.com") ||
		!strings.Contains(errOut, "come back here") {
		t.Fatalf("stderr: %s", errOut)
	}
	if !strings.Contains(errOut, "--yes") || !strings.Contains(errOut, "is not on your account") {
		t.Fatalf("stderr does not say what to do, or that the new key is unregistered: %s", errOut)
	}
	if f.submitted != "" || len(f.cancelled) != 1 {
		t.Fatalf("submitted %q, cancelled %v", f.submitted, f.cancelled)
	}

	// --yes adds it, to the account named.
	code, out, errOut = runCLI("--host", host, "--key", keyPath, "ssh", "register", "--title", "Laptop", "--yes")
	if code != 0 {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
}

func TestSSHRegisterUsage(t *testing.T) {
	_, host := newRegistrar(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"ssh", "register", "--generate", "/tmp/x"}, "--title"},
		{[]string{"ssh", "register", "--title", "<your key title>", "--generate", "/tmp/x"}, "placeholder"},
		{[]string{"ssh", "register", "--title", "Laptop"}, "--key <path>"},
		{[]string{"--key", "/tmp/k", "ssh", "register", "--title", "Laptop", "--generate", "/tmp/x"}, "not both"},
		{[]string{"ssh", "register", "--title", "Laptop", "--generate", "/tmp/x.pub"}, "private key"},
	} {
		code, _, errOut := runCLI(append([]string{"--host", host}, tc.args...)...)
		if code == 0 || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: exit %d, stderr %q, want it to mention %q", tc.args, code, errOut, tc.want)
		}
	}
}
