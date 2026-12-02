package rpc

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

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
