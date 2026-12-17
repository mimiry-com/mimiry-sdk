package rpc

import "github.com/mimiry-com/mimiry-sdk/mimiry"

// The SSH-key registration ops (RC-453, RC-492). Registration is a device
// flow, so these are steps, each its own call: the caller shows the verify
// URL, waits for the approval, and completes with the confirmation code the
// portal showed the person who approved. The request's
// key is the key being registered; only register_complete and
// ssh_keys.wait_usable use it.
func init() {
	ops["ssh_keys.register_start"] = func(cl *call) (any, error) {
		var p mimiry.StartRegistrationRequest
		if err := cl.decode(&p); err != nil {
			return nil, err
		}
		if p.Title == "" {
			return nil, &usageError{"params: title is required"}
		}
		return cl.c.SSHKeys().StartRegistration(cl.ctx, p)
	}
	ops["ssh_keys.register_status"] = registrationOp(func(cl *call, id string) (any, error) {
		return cl.c.SSHKeys().RegistrationStatus(cl.ctx, id)
	})
	ops["ssh_keys.register_wait_verified"] = func(cl *call) (any, error) {
		var p waitParams
		if err := cl.decodeID(&p, &p.ID); err != nil {
			return nil, err
		}
		return cl.c.SSHKeys().WaitRegistrationVerified(cl.ctx, p.ID, p.options(cl))
	}
	ops["ssh_keys.register_complete"] = func(cl *call) (any, error) {
		var p struct {
			ID               string `json:"id"`
			ConfirmationCode string `json:"confirmation_code"`
		}
		if err := cl.decodeID(&p, &p.ID); err != nil {
			return nil, err
		}
		if p.ConfirmationCode == "" {
			return nil, &usageError{"params: confirmation_code is required (the code the portal shows after the person approves)"}
		}
		return cl.c.SSHKeys().CompleteRegistration(cl.ctx, p.ID, p.ConfirmationCode)
	}
	ops["ssh_keys.register_cancel"] = registrationOp(func(cl *call, id string) (any, error) {
		return struct{}{}, cl.c.SSHKeys().CancelRegistration(cl.ctx, id)
	})
	ops["ssh_keys.wait_usable"] = func(cl *call) (any, error) {
		var p struct {
			IntervalSeconds float64 `json:"interval_seconds,omitzero"`
		}
		if err := cl.decode(&p); err != nil {
			return nil, err
		}
		t, err := cl.c.SSHKeys().WaitKeyUsable(cl.ctx, mimiry.WaitOptions{Interval: seconds(p.IntervalSeconds), OnPoll: cl.progress})
		if err != nil {
			return nil, err
		}
		return tokenResult{AccessToken: t.AccessToken, ExpiresAt: t.ExpiresAt, UserID: t.UserID, Email: t.Email,
			BaseURL: t.BaseURL, Fingerprint: t.Fingerprint, AuthorizedKey: cl.c.AuthorizedKey()}, nil
	}
}

// registrationOp is an op whose only parameter is the registration's ID.
func registrationOp(f func(cl *call, id string) (any, error)) func(*call) (any, error) {
	return func(cl *call) (any, error) {
		var p struct {
			ID string `json:"id"`
		}
		if err := cl.decodeID(&p, &p.ID); err != nil {
			return nil, err
		}
		return f(cl, p.ID)
	}
}
