package cli

// `ssh register`: adding an SSH key to the account from a terminal (RC-453).
// The person confirms it in the portal; this command proves it holds the
// key, and then signs in with it.

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/term"

	"github.com/mimiry-com/mimiry-sdk/mimiry"
)

func init() {
	groups["ssh"] = &group{summary: "SSH keys on your account", cmds: map[string]*command{
		"register": {
			summary: "Add an SSH key to your account, confirmed in the portal",
			usage:   "--title <name> (--key <path> | --generate <path>)",
			help:    sshRegisterHelp,
			flags: func(fs *flag.FlagSet) {
				fs.String("title", "", "the key's name on your account")
				fs.String("generate", "", "create a new Ed25519 key at this path, and register it")
				fs.String("pairing-code", "", "the code the portal shows, when you started from the portal")
				fs.Bool("yes", false, "do not ask to check the account that approved (for scripts)")
				fs.Duration("timeout", 10*time.Minute, "give up waiting for the portal after this long")
			},
			run: runSSHRegister,
		},
	}}
}

const sshRegisterHelp = `
The key is the one --key names (a private key, or its .pub when ssh-agent
holds it), or a new one --generate creates. --generate refuses a path that
exists, and writes the private key readable only by you.

Without --pairing-code, this prints a link: open it, sign in, and approve
with your two-factor code (or a code sent by email). Then come back here: the
command shows which account approved, and asks you to check it is yours before
the key goes to it. Anyone signed in can open the link, so this is where
you would notice someone else's account.

With --pairing-code, it pairs with the portal tab that showed the code, and
you confirm there.

Once added, the key signs in, and it becomes this host's key for the next
commands, unless one is set already.

  mimiry ssh register --title "Laptop" --generate ~/.ssh/mimiry_laptop
  mimiry --key ~/.ssh/id_ed25519 ssh register --title "Laptop"`

// noticeRule sets apart a line the user must act on.
const noticeRule = "------------------------------------------------------------"

// keyUsableWait bounds the wait for a registered key to sign in: the
// platform adds it asynchronously, normally within seconds.
const keyUsableWait = 90 * time.Second

func runSSHRegister(e *env, fs *flag.FlagSet, args []string) (err error) {
	if len(args) != 0 {
		return usage("ssh register takes no arguments")
	}
	title := strings.TrimSpace(fs.Lookup("title").Value.String())
	generate := fs.Lookup("generate").Value.String()
	pairing := strings.TrimSpace(fs.Lookup("pairing-code").Value.String())
	yes := boolFlag(fs, "yes")
	timeout := durationFlag(fs, "timeout")

	switch {
	case title == "":
		return usage("ssh register needs --title <name>")
	case strings.ContainsAny(title, "<>"):
		// The portal shows the command with a placeholder title.
		return usage("replace the placeholder in --title with a name for the key, such as --title \"Laptop\"")
	case generate == "" && e.key == "":
		return usage("name the key to register: --key <path> for one you have, or --generate <path> for a new one")
	case generate != "" && e.key != "":
		return usage("give --key or --generate, not both")
	}

	if generate != "" {
		path, gerr := generateKey(generate, title)
		if gerr != nil {
			return gerr
		}
		fmt.Fprintf(e.stderr, "Created a new key: %s (and %s.pub)\n", path, path)
		e.key = path
		defer func() {
			if err != nil {
				fmt.Fprintf(e.stderr, "The new key at %s is not on your account. Register it with --key %s, or delete it.\n", path, path)
			}
		}()
	}

	c, err := e.client()
	if err != nil {
		return err
	}
	keys := c.SSHKeys()

	reg, err := keys.StartRegistration(e.ctx, mimiry.StartRegistrationRequest{
		Title:       title,
		PairingCode: pairing,
		ClientHint:  fmt.Sprintf("mimiry %s (%s)", mimiry.Version, runtime.GOOS),
	})
	if err != nil {
		return err
	}
	// Whatever ends this command before the key is proven, the registration
	// goes with it. Best effort: the server also forgets it after 10 minutes.
	done := false
	defer func() {
		if !done {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			keys.CancelRegistration(ctx, reg.ID) //nolint:errcheck // best effort; it expires anyway
		}
	}()

	if reg.Paired {
		fmt.Fprintf(e.stderr, "\nPaired with the portal. Confirm there, in the tab that showed the code.\nWaiting…\n")
	} else {
		fmt.Fprintf(e.stderr, "\nOpen this link, sign in, and approve with your two-factor code:\n\n  %s\n\nThen come back here to check the account. Waiting…\n", reg.VerifyURL)
	}

	wctx, cancel := contextWithTimeout(e.ctx, timeout)
	defer cancel()
	st, err := keys.WaitRegistrationVerified(wctx, reg.ID, mimiry.WaitOptions{})
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("the portal did not confirm the registration within %s; run the command again", timeout)
	}
	if err != nil {
		return err
	}

	// A paired registration was confirmed by whoever asked the portal for the
	// code, so the account is already the one meant. A link can be opened by
	// anyone signed in: say which account confirmed, and ask.
	if !reg.Paired {
		who := st.VerifiedUserEmail
		if who == "" {
			return errors.New("the server did not say which account confirmed the registration; the key was not added")
		}
		fmt.Fprintf(e.stderr, "\nApproved in the portal by %s.\n", who)
		if !yes {
			if !term.IsTerminal(int(os.Stdin.Fd())) {
				return errors.New("there is no terminal to ask on: pass --yes to add the key to " + who)
			}
			// RC-453 (owner, 12-16): the code in the portal is the account's
			// consent; this asks the person at the terminal a different
			// question, whether that account is theirs. A key added to
			// someone else's account signs this terminal in to it.
			fmt.Fprintf(e.stderr, "Is %s your account? The key goes to it. [y/N] ", who)
			answer, _ := bufio.NewReader(e.stdin).ReadString('\n')
			if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
				return errors.New("cancelled; the key was not added. If that is not your account, someone else opened your link: run the command again, and keep the new link to yourself")
			}
		}
	}

	res, err := keys.CompleteRegistration(e.ctx, reg.ID)
	if err != nil {
		return err
	}
	done = true

	uctx, ucancel := context.WithTimeout(e.ctx, keyUsableWait)
	defer ucancel()
	tok, err := keys.WaitKeyUsable(uctx, mimiry.WaitOptions{})
	if err != nil {
		return fmt.Errorf("%w. Check Settings → SSH Keys in the portal; if it is listed, `mimiry --key %s auth` signs in with it", err, e.key)
	}

	saved, err := rememberKeyIfNone(c.BaseURL(), e.key)
	if err != nil {
		return err
	}

	if e.json {
		return e.printJSON(map[string]any{
			"fingerprint": res.Fingerprint, "authorized_key": res.AuthorizedKey, "title": title,
			"key_path": absPath(e.key), "email": tok.Email, "user_id": tok.UserID, "saved_as_host_key": saved,
		})
	}
	who := tok.Email
	if who == "" {
		who = st.VerifiedUserEmail
	}
	fmt.Fprintf(e.stdout, "Added %q to %s\nKey %s\n", title, who, res.Fingerprint)
	if saved {
		fmt.Fprintf(e.stdout, "It is now this host's key for the next commands.\n")
	} else {
		// Owner, 12-17: easy to miss as one line, so it stands apart.
		fmt.Fprintf(e.stdout, "\n%s\nA default host key is already set! To change default to the new key, use:\n\n  mimiry --key %s auth\n%s\n",
			noticeRule, e.key, noticeRule)
	}
	return nil
}

// rememberKeyIfNone saves path as the key for the host, unless one is saved
// already: registering a second key must not change which key the user's
// other commands use.
func rememberKeyIfNone(baseURL, path string) (bool, error) {
	cfg, err := mimiry.LoadConfig()
	if err != nil {
		return false, err
	}
	if cfg.Keys[baseURL] != "" {
		return false, nil
	}
	if cfg.Keys == nil {
		cfg.Keys = map[string]string{}
	}
	cfg.Keys[baseURL] = absPath(path)
	return true, cfg.Save()
}

// generateKey writes a new Ed25519 key pair at path and path.pub. Neither may
// exist: a key file is never overwritten. The private key is 0600, and its
// directory is created 0700 when missing.
func generateKey(path, comment string) (string, error) {
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, path[2:])
	}
	if strings.HasSuffix(path, ".pub") {
		return "", usage("--generate names the private key; the public key is written next to it, with .pub added")
	}
	for _, p := range []string{path, path + ".pub"} {
		if _, err := os.Lstat(p); err == nil {
			return "", fmt.Errorf("%s exists; a key file is never overwritten. Name another path, or register that key with --key", p)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", fmt.Errorf("generate a key: %w", err)
	}
	block, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return "", fmt.Errorf("encode the key: %w", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return "", err
	}
	pubLine := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))) + " " + comment + "\n"

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if err := writeNew(path, pem.EncodeToMemory(block), 0o600); err != nil {
		return "", err
	}
	if err := writeNew(path+".pub", []byte(pubLine), 0o644); err != nil {
		os.Remove(path) //nolint:errcheck // undo the half-written pair
		return "", err
	}
	return path, nil
}

// writeNew creates a file that must not exist, so a race with another writer
// fails instead of overwriting.
func writeNew(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(path) //nolint:errcheck // nothing half-written is left
		return err
	}
	return f.Close()
}
