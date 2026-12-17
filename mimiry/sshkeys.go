package mimiry

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/mimiry-com/mimiry-sdk/internal/sshsig"
)

// registrationNamespace binds the ownership proof to SSH-key registration;
// the server refuses a signature made for any other purpose (sign-in's
// "mimiry-auth" included).
const registrationNamespace = "mimiry-key-registration"

// SSHKeysService registers SSH keys on the account.
//
// Registration is a device flow, because the key being registered is often
// the caller's first credential: nothing here needs a token.
//
//  1. StartRegistration. The answer carries a verify URL, unless the
//     registration was paired with the portal by the code it shows.
//  2. The person confirms it in the portal, signed in, with their two-factor
//     code or an emailed code. WaitRegistrationVerified waits for that.
//  3. CompleteRegistration submits the client's key and proves it holds the
//     private half, by signing the server's challenge.
//  4. WaitKeyUsable signs in with the new key, which works once the platform
//     has added it.
//
// The registration ID is the only credential for steps 1 to 3. It expires
// 10 minutes after it was created, or after the portal confirmed it.
type SSHKeysService struct{ c *Client }

// SSHKeys registers SSH keys on the account. CompleteRegistration and
// WaitKeyUsable use the client's key, which is the key being registered.
func (c *Client) SSHKeys() *SSHKeysService { return &SSHKeysService{c: c} }

// RegistrationState is where a registration is.
type RegistrationState string

const (
	RegistrationInitiated      RegistrationState = "initiated"       // waiting for the portal
	RegistrationPortalVerified RegistrationState = "portal_verified" // confirmed; the key may be submitted
	RegistrationKeySubmitted   RegistrationState = "key_submitted"
	RegistrationChallenge      RegistrationState = "challenge_issued"
	RegistrationKeyProven      RegistrationState = "key_ownership_proven"
	RegistrationCompleted      RegistrationState = "completed"
	RegistrationExpired        RegistrationState = "expired"
	RegistrationCancelled      RegistrationState = "cancelled"
	RegistrationFailed         RegistrationState = "failed"
)

// StartRegistrationRequest starts a registration.
type StartRegistrationRequest struct {
	// Title names the key on the account ("Laptop 2026").
	Title string `json:"title"`
	// PairingCode is the code the portal shows when the registration is
	// started from there. With it, only the person who asked the portal for
	// the code can confirm this registration, there, and no verify URL is used.
	PairingCode string `json:"pairing_code,omitempty"`
	// ClientHint says what is registering, for the portal's confirmation.
	// Empty means this library's name and version.
	ClientHint string `json:"client_hint,omitempty"`
}

// Registration is a started registration.
type Registration struct {
	ID string `json:"registration_id"`
	// VerifyURL is where the person confirms it. Not used when paired.
	VerifyURL string    `json:"verify_url"`
	ExpiresAt time.Time `json:"expires_at"`
	// StatusURL is the path RegistrationStatus reads.
	StatusURL string `json:"status_url"`
	// Paired reports that it was started with a pairing code: the person
	// confirms it in the portal tab that showed the code.
	Paired bool `json:"paired"`
}

// RegistrationStatus is a registration as read.
type RegistrationStatus struct {
	ID         string            `json:"registration_id"`
	State      RegistrationState `json:"state"`
	ExpiresAt  time.Time         `json:"expires_at"`
	NextAction string            `json:"next_action,omitempty"`
	// VerifiedUserID and VerifiedUserEmail are the account the portal
	// confirmed it for, once it has. The key will be added to that account.
	VerifiedUserID    string `json:"verified_user_id,omitempty"`
	VerifiedUserEmail string `json:"verified_user_email,omitempty"`
	// Title and ClientHint are what the client gave when it started the
	// registration; the portal shows them to the person confirming.
	Title      string `json:"title,omitempty"`
	ClientHint string `json:"client_hint,omitempty"`
	// KeyFingerprint is the submitted key's, once the client has submitted it.
	KeyFingerprint string `json:"key_fingerprint,omitempty"`
}

// RegistrationResult is a completed registration. The key is added to the
// account asynchronously; WaitKeyUsable says when it can sign in.
type RegistrationResult struct {
	State     RegistrationState `json:"state"`
	RequestID string            `json:"ssh_key_request_id"`
	// StatusURL is where a signed-in caller can follow the add.
	StatusURL   string `json:"ssh_key_status_url,omitempty"`
	Fingerprint string `json:"fingerprint"`
	// AuthorizedKey is the registered public key, in authorized_keys form.
	AuthorizedKey string `json:"authorized_key"`
}

// ErrRegistrationGone is returned when the server no longer knows the
// registration: it expired, was cancelled, or never existed.
var ErrRegistrationGone = errors.New("mimiry: the registration expired or was cancelled; start a new one")

// RegistrationEndedError is returned when a registration reached a state
// from which it cannot be completed.
type RegistrationEndedError struct {
	Status *RegistrationStatus
}

func (e *RegistrationEndedError) Error() string {
	switch e.Status.State {
	case RegistrationExpired:
		return "mimiry: the registration expired before it was confirmed in the portal; start a new one"
	case RegistrationCancelled:
		return "mimiry: the registration was cancelled"
	case RegistrationFailed:
		return "mimiry: the registration failed (the portal refused it, or the key's proof failed too often); start a new one"
	}
	return fmt.Sprintf("mimiry: the registration ended in state %s", e.Status.State)
}

// StartRegistration starts registering a key. It needs no key or token.
func (s *SSHKeysService) StartRegistration(ctx context.Context, req StartRegistrationRequest) (*Registration, error) {
	if req.Title == "" {
		return nil, errors.New("mimiry: a registration needs a title for the key")
	}
	hint := req.ClientHint
	if hint == "" {
		hint = "mimiry-sdk-go/" + Version
	}
	body := map[string]string{"title": req.Title, "client_hint": hint}
	if req.PairingCode != "" {
		body["tmp_pub"] = req.PairingCode
	}
	var r Registration
	if err := s.c.send(ctx, http.MethodPost, "/api/auth/v1/ssh-keys/register/init", nil, body, nil, &r); err != nil {
		if IsNotFound(err) && req.PairingCode != "" {
			return nil, fmt.Errorf("mimiry: the portal does not know that pairing code, or it expired (it lasts 10 minutes); ask the portal for a new one: %w", err)
		}
		return nil, err
	}
	if r.ID == "" {
		return nil, errors.New("mimiry: the server started a registration without an ID")
	}
	r.Paired = req.PairingCode != ""
	return &r, nil
}

// RegistrationStatus reads a registration.
func (s *SSHKeysService) RegistrationStatus(ctx context.Context, id string) (*RegistrationStatus, error) {
	var st RegistrationStatus
	if err := s.registrationCall(ctx, http.MethodGet, id, "/status", nil, &st); err != nil {
		return nil, err
	}
	if st.State == "" {
		return nil, errors.New("mimiry: the registration's status has no state")
	}
	return &st, nil
}

// WaitRegistrationVerified polls until the portal has confirmed the
// registration, and returns it with the account it was confirmed for.
//
// It returns *RegistrationEndedError when the registration expired, was
// cancelled or failed, and ErrRegistrationGone when the server no longer
// knows it. A 5xx or a network failure is ridden out; the wait ends with ctx.
func (s *SSHKeysService) WaitRegistrationVerified(ctx context.Context, id string, o WaitOptions) (*RegistrationStatus, error) {
	interval := o.Interval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	for {
		st, err := s.RegistrationStatus(ctx, id)
		switch {
		case err == nil:
			if o.OnPoll != nil {
				o.OnPoll(st, nil)
			}
			switch st.State {
			case RegistrationInitiated:
			case RegistrationExpired, RegistrationCancelled, RegistrationFailed:
				return st, &RegistrationEndedError{Status: st}
			default:
				// portal_verified, or further along: the portal has bound
				// the account.
				return st, nil
			}
		case transientWaitError(err):
			if o.OnPoll != nil {
				o.OnPoll(nil, err)
			}
		default:
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(interval):
		}
	}
}

// CompleteRegistration submits the client's public key to a confirmed
// registration and proves the client holds its private half, by signing the
// server's challenge. On success the key is being added to the account.
func (s *SSHKeysService) CompleteRegistration(ctx context.Context, id string) (*RegistrationResult, error) {
	signer := s.c.signer
	if signer == nil {
		return nil, ErrNoKey
	}
	authorizedKey := string(ssh.MarshalAuthorizedKey(signer.PublicKey()))
	authorizedKey = authorizedKey[:len(authorizedKey)-1] // MarshalAuthorizedKey ends in "\n"

	var challenge struct {
		Challenge string `json:"challenge"`
		Algorithm string `json:"algorithm"`
	}
	if err := s.registrationCall(ctx, http.MethodPost, id, "/submit-key", map[string]string{"public_key": authorizedKey}, &challenge); err != nil {
		if hasStatus(err, http.StatusConflict) {
			return nil, fmt.Errorf("mimiry: the server refused the key for this registration (already on the account, or the registration is not confirmed): %w", err)
		}
		return nil, err
	}
	if challenge.Challenge == "" {
		return nil, errors.New("mimiry: the server issued no challenge for the key")
	}
	if challenge.Algorithm != "" && challenge.Algorithm != registrationNamespace {
		// Signing in a namespace the server chose would let a server sign
		// anything in our name; only the registration namespace is signed.
		return nil, fmt.Errorf("mimiry: the server asked for a signature in namespace %q; only %q is signed", challenge.Algorithm, registrationNamespace)
	}
	nonce, err := base64.StdEncoding.DecodeString(challenge.Challenge)
	if err != nil {
		return nil, fmt.Errorf("mimiry: the server's challenge is not base64: %w", err)
	}
	sig, err := sshsig.Sign(signer, registrationNamespace, nonce, sshsig.SHA512)
	if err != nil {
		return nil, fmt.Errorf("mimiry: sign the registration challenge: %w", err)
	}

	var res RegistrationResult
	body := map[string]string{"signature": base64.StdEncoding.EncodeToString(sig)}
	if err := s.registrationCall(ctx, http.MethodPost, id, "/prove-ownership", body, &res); err != nil {
		return nil, err
	}
	res.Fingerprint = ssh.FingerprintSHA256(signer.PublicKey())
	res.AuthorizedKey = authorizedKey
	if res.State == "" {
		res.State = RegistrationCompleted
	}
	return &res, nil
}

// CancelRegistration ends a registration. Cancelling one the server no longer
// knows is not an error.
func (s *SSHKeysService) CancelRegistration(ctx context.Context, id string) error {
	err := s.registrationCall(ctx, http.MethodDelete, id, "", nil, nil)
	if errors.Is(err, ErrRegistrationGone) {
		return nil
	}
	return err
}

// WaitKeyUsable signs in with the client's key until the platform accepts it,
// which it does once a completed registration's key has been added. It returns
// the new token. A refusal (401) is ridden out until ctx ends: the key is
// added asynchronously, so the first attempts are expected to fail.
func (s *SSHKeysService) WaitKeyUsable(ctx context.Context, o WaitOptions) (*Token, error) {
	interval := o.Interval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	for {
		t, err := s.c.SignIn(ctx)
		if err == nil {
			return t, nil
		}
		if !hasStatus(err, http.StatusUnauthorized) && !transientWaitError(err) {
			return nil, err
		}
		if o.OnPoll != nil {
			o.OnPoll(nil, err)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("mimiry: the key is registered, but the platform has not accepted it for sign-in yet: %w", ctx.Err())
		case <-time.After(interval):
		}
	}
}

// registrationCall sends one of the registration's own calls, with its ID as
// the bearer. A 404 is ErrRegistrationGone.
func (s *SSHKeysService) registrationCall(ctx context.Context, method, id, suffix string, body, out any) error {
	if id == "" {
		return errors.New("mimiry: no registration ID")
	}
	path := "/api/auth/v1/ssh-keys/register/" + url.PathEscape(id) + suffix
	headers := http.Header{"Authorization": {"Bearer " + id}}
	err := s.c.send(ctx, method, path, nil, body, headers, out)
	if IsNotFound(err) {
		return fmt.Errorf("%w (%w)", ErrRegistrationGone, err)
	}
	return err
}

// transientWaitError is a failure a wait rides out: a 5xx, a 429, or no answer.
func transientWaitError(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode >= 500 || apiErr.StatusCode == http.StatusTooManyRequests
	}
	var t *TransportError
	return errors.As(err, &t)
}
