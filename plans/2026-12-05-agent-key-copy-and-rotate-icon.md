# Copy the agent KEY without a line break and fix the rotated-token icon

## Context

Two defects in the systems UI, both reported while creating a machine and while
rotating its token:

1. **The copy button of the agent KEY copies a trailing newline.** `HostPublicKey`
   (`internal/beszel/keys.go`) rendered the key with
   `string(ssh.MarshalAuthorizedKey(...))`, which always terminates the line with
   `"\n"` - the right shape for an `authorized_keys` file, the wrong one for a
   value assigned to an environment variable. The newline was part of the API
   payload (`GET /api/systems/agent-key` -> `services.HostKeyInfo.Key`), so the
   clipboard received it, and it also landed inside the quoted `-e KEY="..."` of
   the generated `docker run` line, visibly splitting it in two.
2. **The copy button of a freshly rotated token drew the rotate icon.** In
   `web/src/views/SystemsView.vue` the button whose handler is `copyRotated` (and
   whose `aria-label` is `common.copy`) rendered `<RotateCcw>` - a leftover from
   the action button next to it. `RotateCcw` was imported only for that spot.

## Goal

* Copying the agent KEY puts exactly `ssh-ed25519 AAAA...` on the clipboard: one
  line, no trailing whitespace, and the install command stays a single logical
  line inside `KEY="..."`.
* The rotate dialog's copy button shows the copy symbol, matching every other
  copy affordance in the dashboard.

## Steps

1. `internal/beszel/keys.go`: `HostPublicKey` returns
   `strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))`, with
   a comment saying why the terminator is dropped. This fixes the API payload,
   the copy button and the install command in one place; nothing reads the KEY
   for an exact string comparison (the agent verifies the hub's signature, not
   the text).
2. `internal/beszel/hostkey_test.go`: add `TestHostPublicKeyIsASingleLine`,
   asserting the rendered key has no `\r`/`\n` and no surrounding padding.
3. `web/src/components/systems/SystemDialog.vue`: the KEY copy handler passes
   `agentKey.key.trim()`, so the clipboard never inherits server-side padding.
4. `web/src/views/SystemsView.vue`: import `Copy` from `lucide-vue-next`, drop the
   now-unused `RotateCcw`, and render `<Copy>` in the rotated-token button. The
   rotate action itself (footer `KeyRound`, table action) is unchanged.
5. Validate: `go test ./internal/beszel/`, `npm run typecheck` and
   `npm run check:i18n` under `web/`.

## Risks

* **API shape change (intentional).** `agent_key` and `HostKeyInfo.key` lose
  their trailing `"\n"`. No in-repo consumer depends on it, the field is stripped
  from the public API (`internal/handlers/publicapi_systems.go`), and it is a one
  time payload, not a persisted credential.
* **Icon-only change in the view.** `RotateCcw` is no longer imported in
  `SystemsView.vue`; the table's rotate button lives in `SystemTable.vue` with
  its own import and keeps its icon.
* No i18n keys, routes or stored data change; `CHANGELOG.md` and
  `manifest.json` stay with semantic-release.
