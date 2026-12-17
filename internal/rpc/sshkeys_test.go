package rpc

import (
	"crypto/ed25519"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/mimiry-com/mimiry-sdk/mimiry"
)

// A registration that ended answers kind "registration", with the reason as
// the code, so a caller can say "start again" without parsing a message.
func TestRegistrationErrorsHaveTheirOwnKind(t *testing.T) {
	state := "failed"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth/v1/ssh-keys/register/reg-ended/status":
			io.WriteString(w, `{"registration_id":"reg-ended","state":"`+state+`","expires_at":"2030-01-01T00:00:00Z"}`)
		default:
			w.WriteHeader(404)
			io.WriteString(w, `{"error":"registration not found"}`)
		}
	}))
	t.Cleanup(srv.Close)
	factory := func(string, string) (*mimiry.Client, error) { return mimiry.New(mimiry.Options{Host: srv.URL}) }

	_, lines := serve(t, factory, `{"v":2,"op":"ssh_keys.register_status","params":{"id":"reg-gone"}}`)
	if e := errOf(t, last(lines)); e["kind"] != "registration" || e["code"] != "gone" {
		t.Fatalf("a registration the server does not know: %v", e)
	}

	_, lines = serve(t, factory, `{"v":2,"op":"ssh_keys.register_wait_verified","params":{"id":"reg-ended"}}`)
	e := errOf(t, last(lines))
	if e["kind"] != "registration" || e["code"] != "failed" || e["resource"] == nil {
		t.Fatalf("a registration that failed: %v", e)
	}

	_, lines = serve(t, factory, `{"v":2,"op":"ssh_keys.register_start","params":{}}`)
	if e := errOf(t, last(lines)); e["kind"] != "usage" {
		t.Fatalf("a start without a title: %v", e)
	}
}

// RC-492: register_complete needs the confirmation code, and a wrong one is
// its own code with the tries left, so a caller can ask again.
func TestRegisterCompleteNeedsTheConfirmationCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/v1/ssh-keys/register/reg-1/submit-key" {
			w.WriteHeader(403)
			io.WriteString(w, `{"error":"the code does not match the one the portal shows","attempts_left":3}`)
			return
		}
		w.WriteHeader(404)
	}))
	t.Cleanup(srv.Close)
	_, key, _ := ed25519.GenerateKey(nil)
	signer, _ := ssh.NewSignerFromKey(key)
	factory := func(string, string) (*mimiry.Client, error) {
		return mimiry.New(mimiry.Options{Host: srv.URL, Signer: signer})
	}

	_, lines := serve(t, factory, `{"v":2,"op":"ssh_keys.register_complete","params":{"id":"reg-1"}}`)
	if e := errOf(t, last(lines)); e["kind"] != "usage" {
		t.Fatalf("no code: %v", e)
	}
	_, lines = serve(t, factory, `{"v":2,"op":"ssh_keys.register_complete","params":{"id":"reg-1","confirmation_code":"ZZZZ-ZZZZ"}}`)
	e := errOf(t, last(lines))
	d, _ := e["details"].(map[string]any)
	if e["kind"] != "registration" || e["code"] != "wrong_confirmation_code" || d["attempts_left"] != float64(3) {
		t.Fatalf("a wrong code: %v", e)
	}
}
