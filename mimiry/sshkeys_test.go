package mimiry

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// fakeRegistrar plays the platform's registration routes as api-auth serves
// them (handlers/sshkey_register.go): the registration ID as the bearer, the
// state machine, a 404 for a registration it does not know, and the
// ownership proof checked by `ssh-keygen -Y verify` in the
// mimiry-key-registration namespace, against the key submitted.
type fakeRegistrar struct {
	t *testing.T

	mu         sync.Mutex
	regs       map[string]*fakeReg
	added      map[string]bool
	addAfter   int // sign-ins refused after the key was added, as the add is async
	signIns    int
	lastInit   map[string]string
	namespaceT string // the namespace submit-key announces
}

type fakeReg struct {
	state     RegistrationState
	email     string
	code      string // the confirmation code the portal showed (RC-492)
	tries     int
	pub       string
	challenge []byte
}

// testCode is the confirmation code portalConfirms shows.
const testCode = "ABCD-EF23"

func newFakeRegistrar(t *testing.T) (*fakeRegistrar, *httptest.Server) {
	f := &fakeRegistrar{t: t, regs: map[string]*fakeReg{}, added: map[string]bool{}, namespaceT: registrationNamespace}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeRegistrar) reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func (f *fakeRegistrar) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	const base = "/api/auth/v1/ssh-keys/register/"
	switch {
	case r.URL.Path == "/api/auth/v1/token":
		f.signIns++
		fp := r.Header.Get("X-SSH-Fingerprint")
		if !f.added[fp] || f.signIns <= f.addAfter {
			f.reply(w, 401, map[string]string{"error": "SSH signature verification failed"})
			return
		}
		f.reply(w, 200, map[string]any{"access_token": "tok", "expires_in": 300, "user_id": "u-1", "email": "user@example.com"})
		return
	case r.URL.Path == base+"init" && r.Method == http.MethodPost:
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		f.lastInit = body
		id := "reg-" + strings.Repeat("a", len(f.regs)+1)
		f.regs[id] = &fakeReg{state: RegistrationInitiated}
		f.reply(w, 201, map[string]any{"registration_id": id, "verify_url": "https://portal.test/verify/" + id,
			"expires_at": time.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339)})
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, base)
	id, action, _ := strings.Cut(rest, "/")
	if r.Header.Get("Authorization") != "Bearer "+id {
		f.reply(w, 401, map[string]string{"error": "invalid registration bearer"})
		return
	}
	reg := f.regs[id]
	if reg == nil {
		f.reply(w, 404, map[string]string{"error": "registration not found"})
		return
	}
	switch {
	case action == "status":
		resp := map[string]any{"registration_id": id, "state": reg.state,
			"expires_at": time.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339)}
		if reg.state != RegistrationInitiated && reg.email != "" {
			resp["verified_user_id"], resp["verified_user_email"] = "u-1", reg.email
		}
		f.reply(w, 200, resp)
	case action == "submit-key":
		if reg.state != RegistrationPortalVerified {
			f.reply(w, 409, map[string]any{"error": "registration must be portal_verified", "state": reg.state})
			return
		}
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		if body["confirmation_code"] == "" {
			f.reply(w, 400, map[string]string{"error": "confirmation_code is required"})
			return
		}
		if body["confirmation_code"] != reg.code {
			reg.tries++
			left := 5 - reg.tries
			if left <= 0 {
				reg.state = RegistrationFailed
				left = 0
			}
			f.reply(w, 403, map[string]any{"error": "the code does not match the one the portal shows", "attempts_left": left})
			return
		}
		if _, _, _, _, err := ssh.ParseAuthorizedKey([]byte(body["public_key"])); err != nil {
			f.reply(w, 400, map[string]string{"error": err.Error()})
			return
		}
		reg.pub = body["public_key"]
		reg.challenge = []byte("challenge-bytes-0123456789abcdef")
		reg.state = RegistrationChallenge
		f.reply(w, 200, map[string]string{"challenge": base64.StdEncoding.EncodeToString(reg.challenge), "algorithm": f.namespaceT})
	case action == "prove-ownership":
		if reg.state != RegistrationChallenge {
			f.reply(w, 409, map[string]any{"error": "registration must be challenge_issued", "state": reg.state})
			return
		}
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		if err := f.verify(reg, body["signature"]); err != nil {
			f.t.Logf("ownership proof refused: %v", err)
			f.reply(w, 400, map[string]any{"error": "signature invalid", "attempts": 1, "max_attempts": 3})
			return
		}
		pub, _, _, _, _ := ssh.ParseAuthorizedKey([]byte(reg.pub))
		f.added[ssh.FingerprintSHA256(pub)] = true
		f.signIns = 0
		reg.state = RegistrationCompleted
		f.reply(w, 200, map[string]string{"state": "completed", "ssh_key_request_id": "req-1"})
	case action == "" && r.Method == http.MethodDelete:
		delete(f.regs, id)
		f.reply(w, 200, map[string]string{"state": "cancelled"})
	default:
		f.reply(w, 404, map[string]string{"error": "no route"})
	}
}

// verify is the platform's check: the armored SSHSIG, base64 as sent, over
// the raw challenge, in the registration namespace, by the submitted key.
func (f *fakeRegistrar) verify(reg *fakeReg, sigB64 string) error {
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil {
		return err
	}
	dir := f.t.TempDir()
	sigPath, allowed := filepath.Join(dir, "sig"), filepath.Join(dir, "allowed")
	os.WriteFile(sigPath, sig, 0o600)
	os.WriteFile(allowed, []byte("k "+reg.pub+"\n"), 0o600)
	cmd := exec.Command("ssh-keygen", "-Y", "verify", "-f", allowed, "-I", "k", "-n", registrationNamespace, "-s", sigPath)
	cmd.Stdin = strings.NewReader(string(reg.challenge))
	if out, err := cmd.CombinedOutput(); err != nil {
		return errors.New(string(out))
	}
	return nil
}

// portalConfirms is the person confirming the registration in the portal.
func (f *fakeRegistrar) portalConfirms(id, email string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.regs[id].state, f.regs[id].email, f.regs[id].code = RegistrationPortalVerified, email, testCode
}

func TestRegistrationRegistersTheClientsKeyAndItSignsIn(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Fatalf("ssh-keygen is required as the test oracle: %v", err)
	}
	f, srv := newFakeRegistrar(t)
	f.addAfter = 2 // the add is asynchronous: two sign-ins are refused first
	key := genKey(t)
	c := newTestClient(t, srv, key, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	reg, err := c.SSHKeys().StartRegistration(ctx, StartRegistrationRequest{Title: "Laptop"})
	if err != nil {
		t.Fatal(err)
	}
	if reg.VerifyURL == "" {
		t.Fatalf("a registration has a verify URL: %+v", reg)
	}
	if f.lastInit["title"] != "Laptop" || !strings.HasPrefix(f.lastInit["client_hint"], "mimiry-sdk-go/") {
		t.Fatalf("init body = %v", f.lastInit)
	}

	go func() {
		time.Sleep(50 * time.Millisecond)
		f.portalConfirms(reg.ID, "user@example.com")
	}()
	st, err := c.SSHKeys().WaitRegistrationVerified(ctx, reg.ID, WaitOptions{Interval: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if st.VerifiedUserEmail != "user@example.com" {
		t.Fatalf("the confirmed account is not reported: %+v", st)
	}

	// RC-492: a wrong code is its own error, with the tries left, and the
	// right one still completes.
	_, err = c.SSHKeys().CompleteRegistration(ctx, reg.ID, "ZZZZ-ZZZZ")
	var wrong *ConfirmationCodeError
	if !errors.As(err, &wrong) || wrong.AttemptsLeft != 4 {
		t.Fatalf("a wrong code: err = %v", err)
	}
	res, err := c.SSHKeys().CompleteRegistration(ctx, reg.ID, testCode)
	if err != nil {
		t.Fatal(err)
	}
	if res.Fingerprint != c.Fingerprint() || res.RequestID != "req-1" || !strings.HasPrefix(res.AuthorizedKey, "ssh-ed25519 ") {
		t.Fatalf("result = %+v", res)
	}

	tok, err := c.SSHKeys().WaitKeyUsable(ctx, WaitOptions{Interval: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "tok" {
		t.Fatalf("token = %+v", tok)
	}
}

// RC-492: without the code there is nothing to send; at the last wrong code
// the registration has failed, and the error says so.
func TestCompleteNeedsTheConfirmationCode(t *testing.T) {
	f, srv := newFakeRegistrar(t)
	c := newTestClient(t, srv, genKey(t), nil)
	ctx := context.Background()
	reg, err := c.SSHKeys().StartRegistration(ctx, StartRegistrationRequest{Title: "Laptop"})
	if err != nil {
		t.Fatal(err)
	}
	f.portalConfirms(reg.ID, "user@example.com")
	if _, err := c.SSHKeys().CompleteRegistration(ctx, reg.ID, " "); err == nil || !strings.Contains(err.Error(), "confirmation code") {
		t.Fatalf("no code: err = %v", err)
	}
	var wrong *ConfirmationCodeError
	for i := 0; i < 5; i++ {
		_, err = c.SSHKeys().CompleteRegistration(ctx, reg.ID, "ZZZZ-ZZZZ")
	}
	if !errors.As(err, &wrong) || wrong.AttemptsLeft != 0 || !strings.Contains(err.Error(), "failed") {
		t.Fatalf("the last wrong code: err = %v", err)
	}
}

func TestAnEndedRegistrationStopsTheWait(t *testing.T) {
	f, srv := newFakeRegistrar(t)
	c := newTestClient(t, srv, genKey(t), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	reg, err := c.SSHKeys().StartRegistration(ctx, StartRegistrationRequest{Title: "Laptop"})
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.regs[reg.ID].state = RegistrationFailed
	f.mu.Unlock()
	_, err = c.SSHKeys().WaitRegistrationVerified(ctx, reg.ID, WaitOptions{Interval: 10 * time.Millisecond})
	var ended *RegistrationEndedError
	if !errors.As(err, &ended) || ended.Status.State != RegistrationFailed {
		t.Fatalf("err = %v", err)
	}

	// Gone from the server (expired by TTL, or cancelled): its own error.
	if err := c.SSHKeys().CancelRegistration(ctx, reg.ID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if err := c.SSHKeys().CancelRegistration(ctx, reg.ID); err != nil {
		t.Fatalf("cancelling a registration the server no longer knows is not an error: %v", err)
	}
	if _, err := c.SSHKeys().RegistrationStatus(ctx, reg.ID); !errors.Is(err, ErrRegistrationGone) {
		t.Fatalf("status of a gone registration: err = %v", err)
	}
}

func TestCompleteRefusesToSignInAnotherNamespace(t *testing.T) {
	f, srv := newFakeRegistrar(t)
	f.namespaceT = "mimiry-auth" // a server asking for a sign-in signature
	c := newTestClient(t, srv, genKey(t), nil)
	ctx := context.Background()

	reg, err := c.SSHKeys().StartRegistration(ctx, StartRegistrationRequest{Title: "Laptop"})
	if err != nil {
		t.Fatal(err)
	}
	f.portalConfirms(reg.ID, "user@example.com")
	_, err = c.SSHKeys().CompleteRegistration(ctx, reg.ID, testCode)
	if err == nil || !strings.Contains(err.Error(), "namespace") {
		t.Fatalf("a challenge in another namespace must not be signed: err = %v", err)
	}
}

func TestCompleteBeforeThePortalConfirmedIsRefused(t *testing.T) {
	_, srv := newFakeRegistrar(t)
	c := newTestClient(t, srv, genKey(t), nil)
	ctx := context.Background()
	reg, err := c.SSHKeys().StartRegistration(ctx, StartRegistrationRequest{Title: "Laptop"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.SSHKeys().CompleteRegistration(ctx, reg.ID, testCode); !hasStatus(err, http.StatusConflict) {
		t.Fatalf("err = %v", err)
	}
}

func TestCompleteNeedsAKey(t *testing.T) {
	_, srv := newFakeRegistrar(t)
	c, err := New(Options{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.SSHKeys().CompleteRegistration(context.Background(), "reg-a", testCode); !errors.Is(err, ErrNoKey) {
		t.Fatalf("err = %v", err)
	}
}

func TestStartNeedsATitle(t *testing.T) {
	_, srv := newFakeRegistrar(t)
	c := newTestClient(t, srv, genKey(t), nil)
	if _, err := c.SSHKeys().StartRegistration(context.Background(), StartRegistrationRequest{}); err == nil {
		t.Fatal("a registration without a title was started")
	}
}
