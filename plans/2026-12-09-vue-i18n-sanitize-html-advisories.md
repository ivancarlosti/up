# Plan - vue-i18n `sanitizeTranslatedHtml` advisories and Dependabot PR #9

> Task: close the two open `vue-i18n` advisories that GitHub reports against
> `web/package-lock.json` (six Dependabot alerts, because the same two advisories
> hit `vue-i18n`, `@intlify/core-base` and `@intlify/shared`) and resolve the
> open Dependabot pull request #9 for the same dependency family, in one batch.

## 1. Context

Re-running the Dependabot alert API on 2026-12-09 reported six open alerts, all
propagation of two root advisories published after the 2026-10-29 patch round:

| Alerts | Package | Advisory | Severity | Affected | First patched |
|---|---|---|---|---|---|
| 6, 8, 10 | `@intlify/core-base`, `@intlify/shared`, `vue-i18n` | `GHSA-9qc3-h48f-7h96` (`CVE-2026-144408`) | HIGH 7.2 | `>=11.1.10, <11.4.19` | 11.4.19 |
| 7, 9, 11 | `@intlify/core-base`, `@intlify/shared`, `vue-i18n` | `GHSA-786j-gfwp-vhm5` (`CVE-2026-144406`) | MODERATE 5.4 | `>=11.1.10, <11.4.22` | 11.4.22 |

- `CVE-2026-144408`: `sanitizeTranslatedHtml()` rewrites `javascript:` URLs to
  `about:blank` only for attributes it can recognise, and both recognition
  passes require a well-formed attribute (the quoted pass needs the closing
  quote, the unquoted pass rejects a leading quote). A message that opens an
  attribute value and never closes it keeps the URL verbatim; on SSR the
  unterminated value continues into the rest of the page until the next `"` in
  the application's markup.
- `CVE-2026-144406`: the sanitizer tokenises tags like a browser but does not
  follow how elements open and close, so an element left open (`<template>`,
  `<select>`, `<form>`, `<object><svg>`, `<table><svg>`, `<math><mi><svg>`) or an
  end tag closing an element the translation did not open changes how the rest
  of an SSR page is parsed.
- Both are fixed in the v11 line (11.4.19 and 11.4.22) and in the v12 alpha
  line; v9/v10 are unsupported. `12.0.0-alpha.18` is alpha-only, so v11 is the
  supported line for this SPA.

Dependabot PR #9 (`dependabot/npm_and_yarn/web/npm_and_yarn-ecdc233d4a`) proposes
the same family at 11.4.26. Its branch also carries the
`chore(release): bump version to 10.14.1 [skip ci]` and keepalive commits that
the release pipeline pushed while this round was being prepared, so against the
current `main` the only change it still brings is a bump one patch below
`latest`.

### Exposure of this application

- `web/src/i18n.ts` calls `createI18n()` **without `escapeParameter`**, so the
  sanitizer these CVEs live in is never invoked.
- No component renders a translation as HTML: `v-html`, `innerHTML` and
  `<i18n-t>` do not appear in `web/src`. Every translated string is a text node,
  including the help strings that embed a literal `<token>` / `<id>` placeholder
  (`check:i18n` logs "Detected HTML in message" for them; Vue escapes them).
- The SPA is rendered client-side by `web/src/main.ts`, not SSR, so the
  "rest of the page" effect the advisories describe does not apply.
- `vue-i18n` is nevertheless compiled into `web/dist` and embedded in the Go
  binary, so scanners flag the shipped artifact. Not exploitable, still patched.

## 2. Goal

Move `vue-i18n` and the `@intlify/*` packages it pins to the **latest stable**
release, not merely the first patched one, confirm `npm audit` is clean, and
retire PR #9 - its remaining change was a strictly lower version of the same
bump, and the release/keepalive commits it once carried had already landed on
`main` from the pipeline.

### Why the latest patch and not the first patched version

`11.4.22` is the highest "first patched version" among the open alerts, and it
would have been the wrong target: `GHSA-c5hr-7299-fgvf` (HIGH 7.2, no CVE, a
repository advisory that is not in the reviewed database, so it produced no
Dependabot alert) affects `>=11.4.22, <11.4.26`. It is a defect introduced by the
`GHSA-786j` fix itself - `sanitizeTranslatedHtml()` dropped the end tag of a
self-closing `<style/>` inside SVG/MathML content, so a translation could run
script on the client even with `escapeParameter` on. `11.4.26` fixes it and
`11.4.27` contains `11.4.26`, which is why the bump goes to `latest`.

## 3. Steps

1. `web/package.json`: `vue-i18n` `^11.4.16` -> `^11.4.27`.
2. `cd web && npm install` - moves `vue-i18n` and `@intlify/{core-base,
   devtools-types,message-compiler,shared}` to 11.4.27 in
   `web/package-lock.json`. No `overrides` entry: `vue-i18n` pins the
   `@intlify/*` packages to its own exact version, so bumping the parent moves
   all five.
3. Rebuild `web/dist` (`npm run build`); `web/dist/index.html` is the only
   tracked build artefact, so its asset hashes change.
4. Docs: new patch-round table in `docs/security.md` §10 and the CVE list in
   `docs/i18n.md` §3.
5. Close Dependabot PR #9 with a comment pointing at the newer bump, instead of
   merging a branch that stops at 11.4.26 and whose remaining unique change is a
   lower version of the same two dependency files this commit updates.
6. Validate: `npm audit`, `npm ls`, `npm run typecheck`, `npm run check:i18n`,
   `npm run build`, `npm run smoke`, and re-read the Dependabot alerts after
   the push.
7. One `fix(deps):` commit for the whole batch (semantic-release only releases
   on `feat`/`fix`/`perf`/`BREAKING`, and this is a security patch release),
   plus one `chore(docs):` follow-up carrying the `GHSA-c5hr-7299-fgvf` note -
   `chore` does not cut a second release.

## 4. Risks

- **Behaviour change between 11.4.16 and 11.4.27.** Ten patch releases: the
  sanitizer was rewritten to follow HTML tokenizer rules, and the message
  compiler gained extra handling for messages it cannot compile. Up uses
  neither `escapeParameter` nor pre-compiled-only builds, and the locale bundle
  is compiled at runtime in the browser, so the risk is low - but the build,
  `check:i18n` (8554 messages, 7 locales) and the smoke test are the guard
  rails and must stay green.
- **`engines` floor.** `vue-i18n@11.4.27` requires Node `>= 22`; the project
  already requires `>= 22.12.0` (`web/package.json`, `docs/development.md`), so
  no change is needed.
- **Not exploitable today, flagged anyway.** The scanners inspect the shipped
  bundle, so leaving 11.4.16 in place keeps the alerts open even though
  `escapeParameter` is off.
- **`check:i18n` prints "Detected HTML in message" warnings** for the help
  strings containing `<token>` / `<id>`. These are message-compiler warnings,
  not errors, and they predate this change; the strings are rendered through
  `{{ }}` (text nodes), never as HTML.
- **No Trivy re-scan in this round.** The image was rebuilt from the patched
  lockfile by `build.yml` (successful), but no `trivy image` pass was run - the
  last full scan was 2026-10-24 (0 HIGH/CRITICAL). The npm side is covered by
  `npm audit`, which is the source of the advisories being closed here.
- **v12 is alpha.** Moving to `12.0.0-alpha.18` would clear the alerts but ship
  an unstable major; the v11 line is the supported stable line and receives the
  same fixes.

## 5. Verification

| check | result |
|---|---|
| `npm install` | `changed 5 packages, and audited 106 packages`, **0 vulnerabilities** |
| `npm ls vue-i18n @intlify/core-base @intlify/message-compiler @intlify/shared @intlify/devtools-types` | all **11.4.27** |
| `npm audit` | **0 vulnerabilities** |
| `npm run typecheck` | clean (no output) |
| `npm run check:i18n` | `ok 8554 messages compiled`, 61 error codes and 1043 used keys checked in all 7 locales |
| `npm run build` | `built in 2.35s`; `dist/index.html` regenerated (`i18n-CVbkQvAV.js`, `index-DpCiLCyv.js`) |
| `npm run smoke` | `ok smoke test passed` - `#app` rendered (11 elements), 0 console errors |
| `npm ci` (post-push, from the committed lockfile) | `found 0 vulnerabilities`; `vue-i18n@11.4.27`, `@intlify/shared@11.4.27` |
| `npm run build` reproducibility | a second build left `git status` clean - identical asset hashes (`i18n-CVbkQvAV.js`, `index-DpCiLCyv.js`) |
| GitHub Actions - 🚀 Semantic Release | success; tag `v10.14.2` cut from the `fix(deps)` commit; the `chore(docs)` follow-up produced no extra tag |
| GitHub Actions - CodeQL (3 runs) | success |
| GitHub Actions - 🐳 Build Artifacts | success - the ZIP and the multi-arch image for `v10.14.2` were built from the new lockfile (`npm ci` + `npm run build` inside the image) |
| Dependabot alerts after the push | alerts 6-11 (`vue-i18n`, `@intlify/core-base`, `@intlify/shared`) **fixed**; **0 open** |
| Code scanning alerts after the push | **0 open** (the 8 historical alerts stay `fixed`) |
| Dependabot PRs open | **0** - PR #9 closed with a comment explaining the superseding bump |
| `go build` / `go vet` / `go test` | not run in this round: no Go file or Go module was touched, and the Go toolchain is not installed in the work environment |
