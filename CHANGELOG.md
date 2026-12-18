# Changelog

Each release of the Go library and the `mimiry` command. Versions follow semver; before v1.0.0, a
minor release may change the Go functions, and says so here.

## v0.10.0

For platform API 1.5. **Registering a key needs the confirmation code** (RC-492): after you approve
in the portal, the page shows a code, and `mimiry ssh register` asks for it. Whoever only has the
link can no longer finish a registration. v0.9.0's `ssh register` stops working against API 1.5
(the platform asks it to update); everything else in v0.9.0 keeps working.

**Changed (breaking, Go):**
- `SSHKeysService.CompleteRegistration(ctx, id, confirmationCode)` takes the code; a wrong one is
  `*ConfirmationCodeError` with `AttemptsLeft`.
- `StartRegistrationRequest.PairingCode` and `Registration.Paired` are gone: pairing is retired,
  every registration is approved at its verify URL.

**Changed:**
- `mimiry ssh register` asks for the confirmation code (a wrong one is asked again, with the tries
  left) and no longer asks whether the approving account is yours. `--pairing-code` and `--yes`
  are gone.
- rpc: `ssh_keys.register_complete` takes `confirmation_code`; a wrong code is kind
  `registration`, code `wrong_confirmation_code`, with `details.attempts_left`.
  `ssh_keys.register_start` takes no `pairing_code`.
- When the host already has a key, the message saying how to make the new key the default stands
  apart, set off by rules, with the command on its own line. A command the CLI suggests names
  `--host` when this one named a host (by `--host` or `MIMIRY_HOST`), so it reaches the same host.

**Added:**
- `RegistrationStatus.Title`, `.ClientHint` and `.KeyFingerprint` (API 1.5).

## v0.9.0

For platform API 1.4 (`platform` runs it since 2026-12-16), which adds CPU machines chosen by
their properties, and 1.3, which documents SSH-key registration. Against a platform before 1.4,
`--max-gpus 0` and `--cpu-gen` are refused with a 400.

**Changed:**
- **`mimiry session create` no longer refuses a request for naming too few selectors**; the
  platform decides, so a request with only a vCPU or memory bound is sent rather than refused.
- **A machine with no GPU shows as one**: `mimiry session status` prints "none (CPU machine)"
  where it printed `CPU × 1`, and `Session.GPUCount` is always encoded, so `--json` keeps
  `gpu_count: 0`.

**Added:**
- **`mimiry ssh register`** adds an SSH key to your account from the terminal (RC-453): a key you
  name with `--key`, or a new Ed25519 key `--generate <path>` writes (never over an existing
  file; the private key 0600). You confirm it in the portal, at the link it prints, with your
  two-factor code or an emailed code; it shows which account confirmed and asks before adding
  the key (`--yes` without a terminal). With the portal's pairing code (`--pairing-code`), you
  confirm in that portal tab. It then signs in with the key, and remembers it for the host if no
  key is remembered there yet.
- **The library**: `Client.SSHKeys()` — `StartRegistration`, `RegistrationStatus`,
  `WaitRegistrationVerified`, `CompleteRegistration` (submits the client's key and signs the
  challenge in-process), `CancelRegistration`, `WaitKeyUsable`. `ErrRegistrationGone` and
  `*RegistrationEndedError` say a registration cannot be completed.
- **CPU machines, chosen like any other machine** (API 1.4): `mimiry availability --max-gpus 0`
  lists machines with no GPU, `--cpu-gen ROME|MILAN|GENOA|TURIN` narrows to a CPU generation, and
  `--include-cpu` lists them alongside GPU machines; the ARCH column shows a CPU machine's
  generation. `mimiry session create --max-gpus 0 --min-vcpus 16 --max-vcpus 16 --cpu-gen TURIN`
  starts one. `session create` also gains `--max-vcpus` and `--max-memory`.
- **The library**: `GPUSpec.CPUGeneration`; `GPUSpec.MaxGPUCount` pointing at 0 asks for a
  machine with no GPU; `AvailabilityOptions.MaxGPUCount` and `CPUGenerations`;
  `SKU.CPUGeneration`.
- **Python** (`mimiry-sdk`): `Client.ssh_keys` binds the registration flow (`register_start`,
  `register_status`, `register_wait_verified`, `register_complete`, `register_cancel`,
  `wait_usable`) and `RegistrationError` its error kind; `gpus.availability` takes
  `max_gpu_count` and `cpu_generation`, and `gpu_family` / `form_factor` take lists (as strings
  the command refused them).
- **`mimiry rpc`**: `ssh_keys.register_start`, `register_status`, `register_wait_verified`,
  `register_complete`, `register_cancel` and `ssh_keys.wait_usable`, and the error kind
  `registration` (PROTOCOL.md).

## v0.8.0

**Changed:**
- **The host is `platform` unless you name another.** `pip install mimiry` (or the binary), then
  `mimiry auth --key ~/.ssh/id_ed25519` once: no `--host`, no `MIMIRY_HOST`, no `configure(host=)`
  in Python. The CLI, the Go library (`ResolveOptions`), Python and `mimiry-serverless` all follow
  it.
- **A machine that has signed in to any other host must name the host every time** (`--host`,
  `MIMIRY_HOST`, or the client's host option): it is refused otherwise, naming the other hosts it
  used, and never sent to the platform by default. Every host signed in to is recorded in
  `~/.mimiry/hosts/`; what earlier versions left (a saved default host, keys saved per host,
  cached tokens) counts too, so a machine already used with another host keeps needing one after
  the upgrade. In `rpc`, the refusal is `config` / `host_required` (PROTOCOL.md).
- **`mimiry auth` no longer saves a default host.** It still saves the key for the host it signed
  in to.

**Added:**
- **The CLI says which host it talks to**: `Host: platform.mimiry.com` as the first line on stderr,
  so piped output is unchanged. Not with `--json`, and not from `session proxy` (which runs inside
  ssh). `mimiry-serverless` names the host in its first line (`session … submitted on …`).

## v0.7.0

For platform API 1.2, as v0.6.0. Running commands and copying files need a platform with the
session gateway (`0.4.0-live.7` on). The Python packages of this release add `mimiry-serverless`:
`@function`, `.remote()`, `.map()` and `run()` on GPU sessions, built on what is added here.

**Added:**
- **Run commands and copy files in a session** (RC-473), through the session gateway over SSH,
  signed in with your key and checking the session's published host key:
  - Go: `Sessions().Dial` returns a `SessionSSH` with `Exec` (each argument passed literally, the
    exit status returned), `Upload`/`Download` (streams) and `UploadFile`/`DownloadFile`.
  - `mimiry session exec <id> -- <program> [args]`, `session upload`, `session download`. A
    downloaded file is created readable by you only and never replaces an existing file unless
    `--overwrite` is given.
  - `mimiry rpc`: `sessions.exec`, `sessions.upload`, `sessions.download`, and the error kinds
    `session` and `local` (PROTOCOL.md).
  A session started before the gateway (no published host key) is refused.
- **`auth.token` (rpc) answers `authorized_key`**, the signing key's public half: a program can
  start a session that lets the same key in, as `mimiry session create` does.

## v0.6.0

For platform API 1.2. Talks to platforms from `0.4.0-live.6` on; `mimiry session ssh` and
`session proxy` need a platform with the session gateway (API 1.2).

**Changed:**
- **Locations are location codes:** a country and a number, such as `FI-1`. They are what
  `mimiry availability` lists, and what `--location` takes on `availability`, `session create`
  and `volume create`. Codes from the platform's own vocabulary are refused.
- **`mimiry availability` has a STOCK column.** With `--all`, a row with no stock reads `none`.
- **An API error names the fields that failed.** `APIError.Error()` adds one line per field
  (`  image.uri: …`), so `mimiry` no longer stops at "Request validation failed".
- **`WaitReady` (and `--wait`) work for sessions reached through the session gateway.** They
  publish no machine address, only `ssh.host_key`; a running session with either is ready.
  Earlier releases wait for an address that never comes, so update before the platform stops
  publishing it.
- **Official Docker Hub images in short form work:** `mimiry session create ubuntu:22.04`. The
  platform used to refuse a name with no `/`.
- **`mimiry session status` shows `mimiry session ssh <id>`** for a session with a published host
  key, instead of an `ssh` command to the machine's address. A session started before that keeps
  its direct command.

**Deprecated:** `Provider` on `ProviderPrice`, `Listing` and `SessionBilling`, and
`Listing.InstanceType`, are no longer sent. `AvailabilityOptions.Provider` and `GPUSpec.Provider`
are refused by the platform.

**Added:** package **`cmdline`**, the command-line framework `mimiry` is built on: commands one or
two words deep, standard-library flags, help, and exit codes (0 done, 1 failed, 2 wrong command
line). Other Go programs can build on it. `mimiry`'s help and errors are unchanged.

**Added:** **tab completion** for bash, zsh and fish: `mimiry completion <shell>` prints the
script, and Homebrew installs it. It asks `mimiry` what to offer, so it never goes stale.

**Added:** **`mimiry session ssh <id>`** opens a shell on a running session through the Mimiry
gateway, with the session's published host key pinned: ssh checks it on the first connection
instead of trusting whatever key it is shown. Options and a command go after `--`
(`mimiry session ssh <id> -- -L 8888:localhost:8888`, `... -- nvidia-smi`), and ssh's exit status
is passed on. **`mimiry session proxy <id>`** is the same connection as an ssh `ProxyCommand`, for
your own ssh, scp or rsync. `mimiry session status` shows the host key's fingerprint.

**Added:** in Go, `Sessions().Connect` returns a `net.Conn` to a session's SSH server through the
gateway (`GatewayConn`, with `CloseWrite`), and `Sessions().GatewayTicket` the ticket it uses.
`SSHInfo.HostKey` is the key to check. `cmdline.ExitCode` ends a program with a given code.

**Fixed:** **`--` ends the flags.** An argument after it that looks like a flag is now passed as an
argument; it was parsed as a flag.

## v0.5.0

For platform API 1.0. Talks to platforms from `0.4.0-live.1` on.

**Breaking:**
- **Sign-in** uses `POST /api/auth/v1/token`.
- **`APIError.Code` is gone.** Every error is `{error, message}`: `ErrorCode` is a snake_case code
  to branch on, and `Message` is for people.
- **`Orgs().Members`** returns a page and takes `ListOptions`; `AllMembers` iterates every member.
- **`Quota`** has `MaxConcurrentSessions` and `CurrentSessions` (were `MaxConcurrentJobs` and
  `CurrentJobs`).
- **`Volumes().Extend`** sends `PATCH` with `size_gb`.
- **`Org.Settings` and `OrgSettings` are gone.** Neither setting did anything.
- **`mimiry rpc` speaks protocol 2:** `volumes.extend` takes `size_gb`, and `orgs.members` returns a
  page and takes `limit`, `offset` and `all`.

**Changed:** inviting posts to `/invitations`. Money in responses arrives rounded: amounts to the
cent, rates to 6 decimals.

**Fixed:** `--json` on a list command printed Go field names (`Items`, `TotalCount`). It now prints
the list shape `mimiry rpc` uses: `items`, `total_count`, `limit`, `offset`, `unavailable`.

## v0.1.0

The first public release.

- **The `mimiry` command:** sign in with an SSH key, then run GPU sessions, manage volumes,
  organisations, members and invitations, and read availability, balance, quota and
  transactions. `--json` prints the API's JSON. `mimiry --version` says which build you have.
- **The Go library** (`github.com/mimiry-com/mimiry-sdk/mimiry`) does the same from Go: host
  resolution, SSH-signature sign-in, token caching, the API calls and typed errors.
- **`mimiry rpc`**, a versioned JSON interface for other languages (protocol 1, `PROTOCOL.md`).
- Binaries for Linux and macOS, amd64 and arm64. Windows is not supported yet.
