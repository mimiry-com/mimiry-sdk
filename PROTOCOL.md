# The `mimiry rpc` machine interface — protocol 2

`mimiry rpc` is how programs that are not written in Go use the library. The Python package is built
on it and nothing else. It never reads the human CLI's output, so that output can change freely.

## One call

- One JSON request on **stdin**.
- Zero or more progress lines on **stdout**, then exactly one response line.
- Every line is one JSON object.

```json
{"v": 2, "op": "sessions.list", "params": {"state": ["running"]}, "host": "platform"}
```

| Field | | |
|---|---|---|
| `v` | required | Protocol version. This binary speaks `2`. |
| `op` | required | The operation, see below. `describe` lists them. |
| `params` | | The operation's parameters. **Unknown fields are refused**: a misspelt filter that was silently ignored would match everything. |
| `host`, `key` | | Override `MIMIRY_HOST` / `MIMIRY_SSH_KEY` and the config `mimiry auth` saved, in that order. |
| `timeout_seconds` | | Bounds the whole call. If absent, there is no bound, so set it on waits. |
| `progress` | | `true` writes a progress line for every poll during a wait. |

Unknown fields in the request itself are refused too.

## The response

```json
{"v": 2, "ok": true, "result": { ... }}
{"v": 2, "ok": false, "error": {"kind": "api", "status": 402, "code": "insufficient_balance", "message": "...", "details": { ... }}}
```

**Exit code:**
- `0`: `ok` is true.
- `1`: an error response was written.
- `2`: the input was not a request at all.

A response is written in every case.

### Error kinds

Branch on `kind` first:

| `kind` | Meaning | Also carries |
|---|---|---|
| `usage` | The request is wrong: unknown op, bad params, unsupported `v`. | |
| `config` | No host, no key, a locked key, or a host that is not a host. With no host named, `platform` is used, unless this machine has signed in to another host: then `host_required`. | `code`: `no_host`, `host_required`, `no_key`, `key_locked`, `key_unavailable` or `invalid_host`. |
| `api` | The API answered with an error. | `status`, plus `code`, the API's own machine code (e.g. `gpu_unavailable`). Then `fields` / `errors` (validation), `retry_after_seconds`, and `details`, the API's whole error body. |
| `network` | No answer from the API at all. | |
| `timeout` | `timeout_seconds` ended the call. | |
| `failed` | A wait ended in failure. | `resource`: the session, volume or organisation operation as last read. |
| `session` | A session could not be used for `sessions.exec`, `upload` or `download`. | `code`: `not_reachable` (not running, started without SSH, or with no published host key), `not_connected` (its machine is not on the gateway yet: retry shortly) or `connection_lost` (the connection ended before the command's exit status: it may or may not have run). |
| `local` | A local file. | `code`: `file_exists` (a download without `overwrite`). |
| `registration` | An SSH-key registration cannot be completed: start a new one. | `code`: `gone` (expired, cancelled or unknown), `expired`, `cancelled` or `failed`; `resource`: the registration as last read, when there is one. |
| `internal` | Anything else, which is a bug. | |

A key that needs a passphrase cannot be unlocked here, because there is nobody to ask. It must be
loaded in ssh-agent.

## Progress lines

These are written during `sessions.wait_ready`, `volumes.wait_provisioned` and
`orgs.wait_operation` when `progress` is true:

```json
{"v": 2, "progress": { ...the session as read... }}
{"v": 2, "progress": null, "transient": "GET ...: HTTP 502 ..."}
```

## Operations

Params use the library's JSON names. Lists answer a page:
`{"items": [...], "total_count", "limit", "offset", "unavailable"}`.

**`unavailable`** counts entries the server could not read. When it is not 0, the list is
incomplete.

**`"all": true`** on a list fetches every page and answers them as one.

**Elevated rights.** Some ops need elevated rights in the organisation they act on. `describe`
lists them in `elevated`, and a tool built on this interface shows them to everyone, marked
"(requires elevated rights)". Without the right, the API refuses the call: kind `api`, status
`403`. There is no way to ask in advance; the call is the question.

**Organisation changes** are carried out asynchronously. Every `orgs.*` op that changes something
answers `{request_id, status, message, status_url, retry_after}` once the change is accepted.
Accepted is not done: some checks are made only when the change is processed, and a refusal then
ends the operation `failed`. `orgs.wait_operation` follows it to the outcome.

| Op | Params | Result |
|---|---|---|
| `describe` | | `{"protocol", "version", "ops", "elevated"}`. Needs no host or key. |
| `auth.token` | | A valid token, cached or new: `{access_token, expires_at, user_id, email, base_url, fingerprint, authorized_key}`; `authorized_key` is the signing key's public half, to start a session that lets it in (`ssh_public_key`). |
| `auth.sign_in` | | A new token, whatever is cached. |
| `auth.sign_out` | | Forgets the cached token. |
| `sessions.create` | The API's create-session body. | `{id, status, message, status_url}` |
| `sessions.list` | `state`, `state_not`, `operation`, `operation_not`, `org_id`, `updated_after`, `updated_before`, `limit`, `offset`, `all` | A page of sessions. |
| `sessions.get` | `id`, `events_tail` | A session. |
| `sessions.terminate` | `id` | `{id, status, message, status_url}` |
| `sessions.logs` | `id`, `tail`, `since` | `{session_id, logs, truncated, lines_requested}` |
| `sessions.wait_ready` | `id`, `interval_seconds`, `not_found_grace_seconds` | The ready or finished session; on failure, kind `failed`. |
| `sessions.exec` | `id`, `argv` (the program and its arguments, each passed literally; for a shell, `["sh","-c","…"]`), `stdin` (base64) | `{exit_status, stdout, stderr}`, both base64, at most 8 MiB each; `stdout_truncated` / `stderr_truncated` when cut. A non-zero exit status is a result, not an error. |
| `sessions.upload` | `id`, `local_path` (a regular file), `remote_path` | `{bytes}`. The file appears in the session whole, with the local file's permission bits. |
| `sessions.download` | `id`, `remote_path` (a regular file), `local_path`, `overwrite` | `{bytes}`. Created 0600; an existing file or link at `local_path` is refused unless `overwrite`, and then replaced, never written through. Nothing is left behind on failure. |
| `volumes.create` | The API's create-volume body. | `{id, status, ...}` |
| `volumes.list` | `org_id`, `state`, `state_not`, `operation`, `operation_not`, `attached`, `updated_after`, `updated_before`, `limit`, `offset`, `all` | A page of volumes. |
| `volumes.get` | `id` | A volume. |
| `volumes.delete` | `id` | `{id, status, ...}` |
| `volumes.extend` | `id`, `size_gb` | `{id, status, ...}` |
| `volumes.wait_provisioned` | `id`, `interval_seconds`, `not_found_grace_seconds` | The provisioned volume; on failure, kind `failed`. |
| `gpus.catalog` | | Every GPU model. Needs no key. |
| `gpus.availability` | `gpu_family`, `form_factor`, `min_vram_gb`, `min_gpu_count`, `location` (a location code, such as `FI-1`), `min_hourly_rate`, `max_hourly_rate`, `include_unavailable`, `full`, `include_cpu` | GPU models with prices and stock. Needs no key. `provider` is still read, and the platform refuses it. |
| `account.balance` | | The caller's billing account. |
| `account.org_balance` | `id_or_slug` | An organisation's balance. Elevated. |
| `account.transactions` | `created_after`, `created_before`, `type`, `resource_id`, `limit`, `offset`, `all` | A page of transactions. |
| `account.quota` | | The caller's limits. |
| `orgs.list` | `sort`, `dir`, `limit`, `offset`, `all` | A page of the caller's organisations. |
| `orgs.get` | `id_or_slug` | An organisation, with its members and settings. |
| `orgs.create` | `name`, `slug` | Accepted. On completion, `result.organization` is the new organisation. |
| `orgs.update` | `org_id`, `name`, `slug` | Accepted. Elevated. |
| `orgs.delete` | `org_id` | Accepted. Elevated. |
| `orgs.start_wind_down` | `org_id`, `readable_days`, `drain_sessions`, `volume_grace_days`, `reason` | Accepted. Elevated. |
| `orgs.cancel_wind_down` | `org_id` | Accepted. Elevated. |
| `orgs.transfer_ownership` | `org_id`, `new_owner_id` | Accepted. Elevated. |
| `orgs.members` | `org_id`, `limit`, `offset`, `all` | A page of the members, oldest first. |
| `orgs.invite` | `org_id`, `email` or `username`, `role` | Accepted. Elevated. |
| `orgs.set_member_role` | `org_id`, `user_id`, `role` | Accepted. Elevated. |
| `orgs.remove_member` | `org_id`, `user_id` | Accepted. Elevated. |
| `orgs.leave` | `org_id` | Accepted. Removes the caller. |
| `orgs.invitations` | `org_id`, `limit`, `offset`, `all` | A page of the invitations that can still be accepted. |
| `orgs.revoke_invitation` | `org_id`, `invitation_id` | Accepted. Elevated. |
| `orgs.invitation` | `token` | Whether the caller may accept it; the organisation only for the invitee. |
| `orgs.accept_invitation` | `token` | Accepted. |
| `orgs.operation` | `id` | `{request_id, status, result, error, created_at, updated_at}`. Kept for 15 minutes. |
| `orgs.wait_operation` | `id`, `interval_seconds`, `not_found_grace_seconds` | The completed operation; on failure, kind `failed`. |
| `ssh_keys.register_start` | `title`, `client_hint` | `{registration_id, verify_url, expires_at, status_url}`. Needs no key. Show `verify_url`: the person approves there, and the portal then shows them the confirmation code. |
| `ssh_keys.register_status` | `id` | `{registration_id, state, expires_at, next_action, verified_user_id, verified_user_email}`. Needs no key. |
| `ssh_keys.register_wait_verified` | `id`, `interval_seconds` | The registration once the portal confirmed it, naming the account; on an ended one, kind `registration`. Needs no key. Writes progress lines when asked. |
| `ssh_keys.register_complete` | `id`, `confirmation_code` | Submits the request's key with the code the person typed, and proves it holds the key: `{state, ssh_key_request_id, ssh_key_status_url, fingerprint, authorized_key}`. A wrong code: kind `registration`, code `wrong_confirmation_code`, `details.attempts_left`; ask again while it is above 0. |
| `ssh_keys.register_cancel` | `id` | `{}`. A registration already gone is not an error. |
| `ssh_keys.wait_usable` | `interval_seconds` | Signs in with the request's key until the platform accepts it (it adds a registered key asynchronously); answers as `auth.sign_in`. Set `timeout_seconds`. |

**SSH-key registration** is a device flow, so it is several calls: `register_start`, then
`register_wait_verified` while the person approves in the portal, then ask them for the
confirmation code the portal shows and `register_complete` with it, and
`ssh_keys.wait_usable` with `key` naming the key being registered. Only those two use the key, and
nothing here writes a key file.

`sessions.exec`, `upload` and `download` go through the Mimiry gateway over SSH, signed in with
the key and checking the session's published host key. Each call opens its own connection.

## Compatibility

- **`v` changes only on an incompatible change.** Adding an operation, a param or a result field
  does not change it.
- **Readers must ignore result fields they do not know.**
- **A caller can check that an operation exists** with `describe` before relying on it.
