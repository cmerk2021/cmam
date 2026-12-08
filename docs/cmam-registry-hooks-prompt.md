# Task: add lifecycle-hook support to the cmam-registry repo

You are working in the **cmam-registry** repo (`cmerk2021/cmam-registry`). It holds one TOML manifest per app in `apps/`, a stdlib-only validator/generator at `tools/genindex/main.go`, and a workflow `.github/workflows/index.yml` that runs `go run ./tools/genindex` on push to `main` and commits the generated `index.json`. The `cmam` CLI downloads `index.json` and installs apps from it.

The cmam client has just gained support for **per-app lifecycle hooks**: shell commands, declared in an app's manifest, that cmam runs before/after install, update and uninstall. Typical use: a GUI app's `post_install` writes a `.desktop` file and its `post_uninstall` removes it. Your job is to make the registry accept, validate and publish these hooks, and to document them. The client side is already done; do not change cmam itself. (If your repo layout differs from the above, adapt; the contract below is what matters.)

## The contract (must match the client exactly)

Six optional top-level string keys in `apps/<name>.toml`:

| Key | Runs |
| --- | --- |
| `pre_install` | before a fresh install's binary is placed |
| `post_install` | after a fresh install is recorded |
| `pre_update` | before an installed app is moved to a different version |
| `post_update` | after that update is recorded |
| `pre_uninstall` | before the binary is removed |
| `post_uninstall` | after the binary and state are removed |

- Each value is **one string**: a single command line that the client runs with `sh -c`. Several commands: chain with `&&`/`;`, or use `\n` escapes inside the TOML basic string.
- Keys are **lowercase snake_case** in both the TOML manifest and the generated `index.json`. In `index.json` they are flat fields on the app object (next to `name`, `description`, `repo`) and are **omitted when empty** (`omitempty`). Do not nest them in a `hooks` object.
- Validation (mirror the client): each hook must be at most **4096 bytes** and must not contain a NUL byte. Empty/absent is fine. Any other key stays ignored, as today.
- Hooks are never required, and existing manifests without them must keep producing byte-identical `index.json` entries.

### Runtime semantics (for documentation; the client implements these)

- Install of a not-installed app → `pre_install`/`post_install`. Moving an installed app to a different version (`cmam update`, or `cmam install app@ver`) → `pre_update`/`post_update`. `cmam uninstall` → `pre_uninstall`/`post_uninstall` (the hooks recorded at install time are used, so uninstall works offline).
- Pre hooks run after download and checksum verification, right before the binary is swapped in. A failing pre hook aborts the action and changes nothing. A failing post hook only prints a warning.
- Runs in `$HOME`, no stdin, 5 minute timeout, with the user's privileges. Output is shown after the step.
- Environment variables provided: `CMAM_ACTION` (`install|update|uninstall`), `CMAM_HOOK` (the key name), `CMAM_APP`, `CMAM_VERSION` (target version; the installed version on uninstall), `CMAM_PREVIOUS_VERSION` (update only), `CMAM_BIN_DIR`, `CMAM_BIN_PATH` (`$CMAM_BIN_DIR/<app>`; absent before `pre_install` and after uninstall).
- Users can skip all hooks with `--no-hooks`; `cmam info <app>` lists an app's hooks.

## Changes to make

1. **`tools/genindex/main.go`**
   - Add the six fields to the `manifest` struct with `json:"pre_install,omitempty"` etc. (flat, in the order above, after `Repo`).
   - In `parseFile`'s `switch match[1]`, assign the six keys.
   - After the existing field checks, validate each hook: length ≤ 4096 and no NUL byte, returning a clear error such as `post_install is too long (5000 > 4096 bytes)`.
   - The line parser only accepts `key = "string"` on one line, so hooks are single-line basic strings; values are decoded with `strconv.Unquote`, so `\n`, `\"`, `\\` work. Don't change that restriction (the tool must stay stdlib-only with no `go.sum`). Update the package doc comment to mention the hook keys.
   - Keep `example` excluded from the index and keep sorting by name.

2. **`apps/example.toml` (the manifest template)** — add the six hooks as **commented-out** examples with a short explanation, including the env vars above, so copying the template stays valid. Include a realistic GUI-app pair, e.g.:
   ```toml
   # post_install   = "mkdir -p ~/.local/share/applications && printf '[Desktop Entry]\\nType=Application\\nName=Foo\\nExec=%s\\n' \"$CMAM_BIN_PATH\" > ~/.local/share/applications/foo.desktop"
   # post_uninstall = "rm -f ~/.local/share/applications/foo.desktop"
   ```
   (Mind the escaping: inside a TOML basic string `\\n` is a literal backslash-n that `printf` turns into a newline, and `\"` is a quote.)

3. **`.github/workflows/index.yml`** — the generate step needs no new logic, but make sure that:
   - validation failure still fails the job and leaves `index.json` untouched (already the case; don't regress it);
   - add a trigger for PRs that touch `apps/**` or `tools/**` (`pull_request`) which runs `go run ./tools/genindex` and `go vet ./...` **without** committing, so bad hooks are caught before merge. Gate the commit/push step to `push` on `main` only.
   - Add a small test file `tools/genindex/main_test.go` (stdlib `testing`) and run `go test ./...` in the workflow. Tests: a manifest with hooks round-trips into the JSON with the right keys; a manifest without hooks emits no hook keys; a hook over 4096 bytes is rejected; a hook with an escaped newline decodes to a real newline; an unknown key is still ignored.

4. **`README.md`** — add a "Lifecycle hooks" section: the key table, the semantics and environment variables above, the GUI/.desktop example, the failure behaviour, and a clear **trust note**: hooks run arbitrary shell as the installing user, so registry PRs adding or changing hooks deserve the same scrutiny as code; keep them small, idempotent, and make `post_uninstall` undo what `post_install` did. Mention single-line limitation and the `\n` escape. Update the "Rules" list under *Adding an app* accordingly ("Keep values as simple `key = \"string\"` pairs" still holds).

5. If the repo has a PR template or CODEOWNERS, add a checklist item / review requirement for changes to hook keys. Skip if neither exists.

## Acceptance checks

- `go vet ./... && go test ./...` pass; `go run ./tools/genindex` succeeds on the current `apps/` and the resulting `index.json` is unchanged for apps without hooks.
- A throwaway `apps/foo.toml` with `post_install = "echo hi"` yields `"post_install": "echo hi"` in `index.json`; a 5000-byte hook fails with a clear message and exit code 1. Delete the throwaway file afterwards.
- Do not add hooks to any real app manifest as part of this task, and do not hand-edit `index.json`.

Report what you changed and anything in the repo that differed from the layout described above.
