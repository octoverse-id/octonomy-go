# Development

## Setup

```bash
git clone https://github.com/octoverse-id/octonomy-go.git
cd octonomy-go
go build ./...
make test
```

**This branch is the Go 1.13 line** (`support/go1.13`, module
`github.com/octoverse-id/octonomy-go`, `v1.x`). It takes security fixes, bug fixes, and ports of what
`main` already has, and never a change that would need a major — see [versioning.md](versioning.md),
and [AGENTS.md](../AGENTS.md) for the porting rules. Day-to-day work uses whatever modern toolchain
you have; the section below is the part that is not optional.

There are **no runtime dependencies** — keep `go.mod` free of a runtime `require` block.

## Quality gates

```bash
make fmt-check      # gofmt -l . (no output = clean)
make vet            # go vet ./...
make lint           # golangci-lint on every module (if installed)
make test           # go test -race -cover ./...
make cover          # prints total coverage
make examples       # compile-check every example; fails if examples/ holds none
make compat-guard      # assert go.mod still matches this release line
make compat-guard-test # the guard's own fixture tests (release-PR and tag paths)
make tools-check       # fail unless golangci-lint and govulncheck are installed
make check             # fmt-check + vet + build + guard + guard tests (pre-push)
make release-check     # the full modern-toolchain pre-release gate
make test-go113     # THE gate: build + vet + test -race on a real go1.13 toolchain
make smoke          # integration smoke test against a booted server
make test-integration # namespace isolation suite against a booted server
make contract-check    # the contract gate: what this client sends and decodes vs the vendored specs
make contract-test     # the gate's own tests -- proves it can still fail
make contract-identity # the gate's shared files are main's, byte for byte, at the pinned commit
make contract-report   # advisory: how the gate's other files differ from main's at the pin
make compat-diff       # this line's API vs main's at the pin (as COMPAT.md lists) and vs every release
make compat-md         # regenerate COMPAT.md (writes only when both checks pass)
make compat-diff-test  # the parity checks' own tests -- proves each can still fail
```

## The Go 1.13 floor (read before touching code)

A modern toolchain enforces the **language** version from `go.mod` but **not** the **stdlib**
version. With `go 1.13` declared, Go 1.25 rejects generics — and happily compiles `io.ReadAll`, which
needs Go 1.16. Verified: `go build`, `go vet`, `go vet -stdversion`, and `staticcheck` all pass a
stdlib-floor violation. **`make test` passing means nothing about whether this line still works.**

So: run `make test-go113` before you push. Get a real toolchain either way:

```bash
# option 1 -- the official version wrapper (matches the Makefile's default)
go install golang.org/dl/go1.13.15@latest
go1.13.15 download
make test-go113

# option 2 -- an unpacked tarball, no wrapper
curl -sSLo /tmp/go1.13.15.tar.gz https://go.dev/dl/go1.13.15.linux-amd64.tar.gz
tar -C /tmp -xzf /tmp/go1.13.15.tar.gz
GO113=/tmp/go/bin/go make test-go113
```

What the floor rules out, and what to write instead:

| Do not use | Needs | Use instead |
| ---------- | ----- | ----------- |
| generics (`List[T]`, type params) | 1.18 | a concrete type per resource (`TagList`, `VocabularyList`) |
| `any` | 1.18 | `interface{}` |
| `io.ReadAll` | 1.16 | `ioutil.ReadAll` (`io/ioutil`) |
| `os.ReadFile`, `os.WriteFile` | 1.16 | `ioutil.ReadFile`, `ioutil.WriteFile` |
| `t.Cleanup` | 1.14 | return a cleanup func and `defer` it at the call site |
| `http.Header.Values` | 1.14 | `h[http.CanonicalHeaderKey(name)]` |
| `url.Values.Has` | 1.17 | `_, ok := q[key]` |
| `errors.Join`, `min`/`max`, `for range int`, `strings.CutPrefix` | 1.20+ | spell it out |
| two `%w` in one `fmt.Errorf` | 1.20 | a wrapper type with `Unwrap()` and `Is()` — this one **compiles and vets clean** on go1.13 and returns an error with no `Unwrap` at all |
| `//go:build` **alone** | 1.17 | keep a matching `// +build` line beneath it |

[`porting-checklist.md`](porting-checklist.md) is the full set of rewrites a port from `main` makes,
each marked by whether go1.13.15 catches a miss — and, for the ones it does not, what does.

`ioutil` is correct here and must not be "modernized". `staticcheck` stays silent (SA1019 keys off the
declared language version, and the deprecation postdates `go 1.13`), but golangci-lint's `govet`
`inline` analyzer does object — it is disabled in `.golangci.yml` with that reasoning recorded.

CI enforces the floor with a real-`go1.13` job — the only check that can, and the reason this line
has CI at all. `scripts/compat-guard.sh` blocks a `go.mod` whose `go` directive drifts
off `1.13` — the one mistake with no toolchain backstop, because
a `v1.x` tag cut from a drifted `go.mod` keeps the same module path and resolves fine.

Which of those checks mechanically blocks a merge is branch-protection state, and no file in this
repository can observe it — so none of them claims to. Ask the API:

```console
$ gh api 'repos/{owner}/{repo}/branches/support%2Fgo1.13/protection' \
    --jq '.required_status_checks.contexts'
```

Optional local tools (CI installs them automatically):

```bash
# linter
go install github.com/golangci/golangci-lint/cmd/golangci-lint@latest
# vulnerability scanner
GOTOOLCHAIN=auto go install golang.org/x/vuln/cmd/govulncheck@latest
```

`GOTOOLCHAIN=auto` on that second line is load-bearing whenever the scanner's own minimum Go has
moved ahead of yours — x/vuln v1.8.0 requires go 1.26, so on a go1.25 toolchain the plain form fails
with `requires go >= 1.26.0`. It lets the go command fetch the toolchain needed to **build** the
tool; the binary still analyses this module with your own Go, which is what you want, since the
standard-library advisories it reports are the ones affecting the version you build with.

That makes a local `make vuln` — and so `make release-check` — a verdict about **your** Go. On a
release upstream no longer patches it cannot pass: since 2026-10-09 go1.25.14 carries nine
standard-library advisories fixed only in go1.26.9 (#121), and no 1.25.x will follow. CI's `vuln`
job scans with `oldstable`, which setup-go resolves at run time to the latest patch of the older of
the two releases still patched — so it moves with every patch release and every new minor. To get
its verdict on a laptop, look the release up rather than writing one down; a pinned patch goes stale
at the next security release, and then reports advisories CI no longer sees:

```bash
v=$(curl -fsS 'https://go.dev/dl/?mode=json' | grep -o '"go1\.[0-9.]*"' | sort -u | head -1 | tr -d '"')
GOTOOLCHAIN=$v+auto go install golang.org/x/vuln/cmd/govulncheck@latest
GOTOOLCHAIN=$v make vuln
```

go.dev lists exactly the two supported releases, and the older is the one `oldstable` names. In the
hours after a release it can be a patch ahead of the manifest setup-go reads; the record is the
`vuln` job's `Scanner and the Go it analyzes with` step, which prints `Go: go1.X.Y`. The second line
matters as much as the third: a govulncheck built by an older Go than the one it scans cannot
type-check that standard library (go1.26's build fails to load go1.27's packages rather than
scanning), and `$v+auto` builds it with `$v`, or with a newer Go if x/vuln requires one.

## Testing approach

Tests use `net/http/httptest` to stand up a fake Octonomy and assert the wire contract:

- **Server side** (inside the handler, with `t.Errorf` — handlers run on another goroutine): request
  method, path, `Authorization` and `X-Tenant-ID` headers, query params, and request body.
- **Client side** (in the test goroutine): the decoded return value, the `{data, pagination}` envelope,
  and error decoding via `IsNotFound`/`IsConflict`/`IsValidation`.

`newTestClient(t, handler)` in `octonomy_test.go` is the shared helper. It returns
`(*Client, func())` and the caller **must** `defer cleanup()` — `t.Cleanup` needs Go 1.14, and a
`defer srv.Close()` inside the helper would close the server before the test ever used it. The full
replacement model, for a test body and for a teardown that has to outlive its helper, is in
[`compat-test-disposition.md`](compat-test-disposition.md), with what became of each of `main`'s test
files. Keep new code covered and run with `-race`.

`newVersionedTestClient(t, version, handler)` (`scope_test.go`) pins the API version, and
`newUnreachableClient` fails the test if a request is sent at all — use it for any guard that promises
to refuse before sending. The JSON nesting guards' unguarded cases hang or kill the process, so
`jsondepth_test.go` runs them in a **child process**: the test re-executes its own binary with
`OCTONOMY_JSONDEPTH_CHILD` set and a deadline, and the parent reads the outcome from the exit status
and output. Follow that pattern for any guard whose failure would take the test binary with it.

Canned single-resource responses go through `writeData`, which wraps the body in the server's
`{"data": {...}}` envelope. Handlers that returned the bare object matched the vendored spec rather
than the server, and that mismatch hid a real defect: every `Create`/`Get`/`Update` decoded to a
zero-valued struct with a nil error against a real server. Use `writeJSON` only for bodies you mean
to send verbatim — list envelopes and error envelopes.

### Integration smoke test

`integration_test.go` (build tag `integration`) is one of the two tests that talk to a real server
(the other is the isolation suite below). It is a smoke test, not a suite: its `TestSmoke_` functions check that the client still decodes what a real
server sends — both envelopes, every response type, a real error envelope, the health probes and the
namespace pair on `/api/v2`. It gates on `OCTONOMY_TEST_BASE_URL` and skips when that is empty, so
`go test ./...` stays hermetic.

Its coverage is checked without a server. `TestEveryResponseTypeHasASmokeProbe`
(`smokeprobes_test.go`) reads the smoke file as source and fails when a response type has no
`TestSmoke_` function calling a method that decodes it; add the call in the change that adds the
type. The two runners that execute it — `make smoke` and the CI smoke job — are pinned in the same
file, so a change to either is made deliberately, re-checked against a real server, and recorded in
the pin.

```bash
make dev-server   # boots a real Octonomy, writes .octonomy-harness.env
make smoke        # sources the env file and runs the smoke test
make dev-server-down
```

CI runs it on the **go1.13** toolchain against the pinned container image, with
`OCTONOMY_SMOKE_REQUIRED=1` so a missing base URL fails instead of skipping — a skip would be a green
job that asserted nothing. That combination — this line's client, on its own toolchain, against
the current server — is the only one that proves this line still works, and it is what caught the
single-resource envelope defect.

### Namespace isolation suite

`integration_suite_test.go` (build tag `integration`, #97) asks the question `/api/v2` exists to
answer: can a merchant-A client see a merchant-B row? Every authenticated read method is a probe in `readProbes` — the two unauthenticated health probes are argued exclusions —
and two tests ask each probe a matrix of questions against rows seeded in two merchant namespaces and
the global one — `TestIntegration_NamespaceIsolation` (the namespace filter, under an exact grant and
under the wildcard, and the 403 a merchant-A token gets asking for merchant B) and
`TestIntegration_IncludeGlobalFailsClosed` (an exact grant that opts into the global rows still sees
none). Each probe declares how its endpoint declines a row out of scope — an empty page, a 404, or
resolution's 400 — and a filtered run must decline exactly that way: "it errored" is not isolation
when every non-2xx is an `*APIError`.

Which token a run uses is the test. The wildcard grant matches every partition, so under it
authorization never refuses and `include_global` always succeeds; the harness mints an exact grant
for each of two merchants (`OCTONOMY_TEST_NAMESPACE_A_*` / `_B_*`), and those are the only way to
reach the refusal path or the fail-closed branch.

Two guards keep it honest without a server. `TestEveryReadMethodHasANamespaceProbe`
(`readprobes_test.go`) fails on a read method with no probe or argued exclusion, and on a probe that
names or calls the wrong method; add the probe in the change that adds the read.
`TestTheIsolationSuiteRunsItsProbes` holds the suite to what makes it run — the `integration` tag,
the `TestIntegration_` prefix, one skip behind `OCTONOMY_SMOKE_REQUIRED` — and each isolation test to
every run in `isolationTests`, read as its grant, namespace, fixture, option and outcome.

```bash
make dev-server        # boots a real Octonomy, mints the three grants
make test-integration  # sources the env file and runs the isolation suite
make dev-server-down
```

CI runs it as a step of the required go1.13 smoke job, against the same harness and with
`OCTONOMY_SMOKE_REQUIRED=1`. Both `make test-integration` and that step are pinned
(`isolationRecipePin`, `smokeJobPin`), like the smoke runners.

## Running against a real Octonomy

`make dev-server` boots a complete, verified Octonomy in one command. It needs Docker and `curl`,
and nothing else:

```bash
make dev-server        # boot, verify, write .octonomy-harness.env, print the examples' exports  (~40s)
make dev-server-env    # reprint those exports without rebooting
make dev-server-logs   # dump container logs
make dev-server-down   # tear everything down
```

It starts Postgres 16 and the pinned `ghcr.io/octoverse-id/octonomy:3.2.2` image on a private Docker
network, applies migrations, mints three service tokens — a wildcard grant and an exact grant for
each of two merchant namespaces — waits for `/health/ready`, and then **proves the environment
actually works** before reporting success. Credentials land in `.octonomy-harness.env`
(git-ignored, mode 600):

| Variable | Meaning |
|---|---|
| `OCTONOMY_TEST_BASE_URL` | Server root. Integration suites gate on this — when it is empty they skip |
| `OCTONOMY_TEST_TOKEN` | Bearer token with `tags:read`, `tags:write`, `audit:read` |
| `OCTONOMY_TEST_TENANT_ID` | `X-Tenant-ID` for every request |
| `OCTONOMY_TEST_APPLICATION_ID` | Parent application. Required on namespaced requests |
| `OCTONOMY_TEST_NAMESPACE_TYPE` / `_ID` | The `X-Namespace-*` pair to scope v2 calls with |
| `OCTONOMY_TEST_NAMESPACE_A_ID` / `_A_TOKEN` | A merchant namespace, and a token with an EXACT grant for it alone |
| `OCTONOMY_TEST_NAMESPACE_B_ID` / `_B_TOKEN` | A second merchant, likewise. The isolation suite reads both pairs |

`make dev-server` ends by printing the export block the examples read, so running one is a
copy-paste and a `go run`. `make dev-server-env` reprints it — into a second terminal, or after the
first one scrolled away — without rebooting the container.

```bash
make dev-server          # boots, then prints the block below

export OCTONOMY_BASE_URL='http://127.0.0.1:8000'
export OCTONOMY_TOKEN='octo_...'
export OCTONOMY_TENANT_ID='harness-tenant'
export OCTONOMY_APPLICATION_ID='harness-app'
export OCTONOMY_NAMESPACE_TYPE='merchant'
export OCTONOMY_NAMESPACE_ID='harness-merchant'

go run ./examples/quickstart
go run ./examples/namespaces
```

The two variable sets are deliberately not one. The harness writes `OCTONOMY_TEST_*` because the
integration suites **gate** on those names — an empty `OCTONOMY_TEST_BASE_URL` is what makes them
skip rather than fail — while an example is a program a reader copies into their own service, where
the variables are `OCTONOMY_*`. `make dev-server-env` is the bridge, so neither set has to give up
its property. It prints a live token, to your own terminal: nothing in CI calls it.

**An example is run, not just compiled.** `make examples` proves each one builds, and the `go1.13`
job runs it under go1.13.15; neither proves a comment in one is true. Every example is executed
against a booted `make dev-server` before it is committed, and its output goes in the PR
(`AGENTS.md`, *Local Development*).

Everything is overridable — `OCTONOMY_HARNESS_PORT`, `OCTONOMY_HARNESS_PREFIX`,
`OCTONOMY_HARNESS_IMAGE`, `OCTONOMY_HARNESS_ENV_FILE` and friends — so two harnesses can run side by
side. See the header of [`scripts/octonomy-harness.sh`](../scripts/octonomy-harness.sh).

### Why it is a script and not `docker run`

`docker run` alone produces an environment that looks healthy and silently fails. Five things the
harness does that a naive bootstrap does not:

- **Migrations.** The image entrypoint runs `manage.py check`, never `migrate`. Without an explicit
  migrate step the server boots and `/health/ready` returns 200 — that probe runs `SELECT 1`, which
  reads no table — and the first authenticated API call dies on a missing relation.
- **`OCTONOMY_NAMESPACE_WRITE_ENABLED=true`.** It defaults to `false` on the server and is parsed
  strictly. Left off, every namespaced write returns `403 namespaced_writes_disabled`, and a suite
  that only checks for transport errors passes while testing nothing about the namespace axis.
- **`--namespace-wildcard` on the token.** A token minted the ordinary way carries a global-only
  grant, and *every* namespaced request 403s — including reads. This is the shape `seed_demo` mints,
  so it is an easy trap to copy.
- **A real write, asserted.** After readiness the harness POSTs a namespaced vocabulary and requires
  a `201` whose response actually carries `namespace_type`/`namespace_id`. A 201 with null namespace
  fields would mean the row persisted globally, and every downstream namespace assertion would be
  testing global behaviour under a namespaced name.
- **Exact grants, each proved in both directions.** Each merchant token must write in its own
  namespace (`201`) and be refused in the other merchant's (`403`) — both tokens, since a second
  wildcard minted as the merchant-B grant would pass a check of A alone. A token minted with the wrong grant shape would
  otherwise surface as dozens of 403s inside Go assertions that read as an SDK defect.

CI reaches it through the `.github/actions/octonomy-harness` composite action. The script on this
branch is **this line's own copy**: it cannot pick up an edit made on the other line, and the two
have already diverged. Read this one for what this line does, and do not assume a harness change
made elsewhere reached it — porting one is the same hand-port as any other file.

The harness pin and the vendored contract are two numbers, written in two places, and neither is
derived from the other. The pin is a floor for the server the smoke test proves this client against;
the contract is what the SDK is written against, recorded by the marker in
[versioning.md](versioning.md). #90 refreshed the contract and left the pin alone, and #136 moved the
pin to the same release, so they agree by decision, not by rule: read each from where it is written —
the image reference in the script above for the one, the marker for the other — never one off the
other.

### Troubleshooting

- `error getting credentials … docker-credential-desktop.exe: exec format error` — a Docker
  Desktop-on-WSL config problem, not a harness one. The image is public, so point Docker at a
  credential-free config for the run: `mkdir -p /tmp/dc && echo '{}' > /tmp/dc/config.json && export DOCKER_CONFIG=/tmp/dc`.
- Port 8000 already taken: `OCTONOMY_HARNESS_PORT=8100 make dev-server`.
- A failed boot prints container logs automatically and tears itself down. To inspect a *running*
  harness, use `make dev-server-logs`.

## Parity with `main` (`COMPAT.md`)

[`COMPAT.md`](../COMPAT.md) is every difference between this line's exported API and `main`'s, with
the reason for each — the parity epic's ([#88](https://github.com/octoverse-id/octonomy-go/issues/88))
acceptance artifact. `tools/compatdiff` writes it from two checks
([#100](https://github.com/octoverse-id/octonomy-go/issues/100)), and `make compat-diff` — in the
required `compat guard` job — runs both and fails when either finds something, or when the committed
`COMPAT.md` is not what they produce:

- **A — parity with `main`** at the commit
  [`tools/compatdiff/baselines.pin`](../tools/compatdiff/baselines.pin) names. Both trees' exported
  declarations are printed as *features* — the package's name, a constant with its type and value,
  a function or method with its signature (the method sets of `T` and `*T` both), a type with its
  kind and comparability, a struct field with its type and struct tag, an interface with its whole
  method set, and each of the package's types that satisfies one of its interfaces — compared by
  type identity, so `any` against `interface{}` is no difference, nor is a renamed type parameter
  (they print by position, `$0`), and a changed tag is one. Every difference must be listed in
  [`tools/compatdiff/carveouts.txt`](../tools/compatdiff/carveouts.txt), under the section that
  explains it, and every listed difference must still exist.
- **B — compatibility with this line's published releases**, each one the pin file names. Every
  feature a release exported must still be here unchanged, and so must the relative order of each
  struct's exported fields, which a caller converting the struct to one of the same fields relies on
  (an inserted field keeps every pair it found, so it is still an addition). Parity does not read
  field order: the two lines are different modules. There is no exception list: this line can
  never publish a major (`docs/versioning.md`), so a break has no version to ride.

It is a nested Go 1.24 module, like the contract gate and for a sharper reason: it type-checks
`main`'s source, which go1.13.15's parser cannot read. It reads `main` and the releases out of git,
so it needs the full history; a shallow clone is refused rather than guessed about. The work tree is
read as `git ls-files --cached --others --exclude-standard` lists it, so a new file is checked before
it is committed and an ignored one never is. It exits 1 on a finding and 2 when it could not compare.

**When it fails on a port.** A difference it reports is one of three things. Port what `main` has
and this line lacks. List a deliberate difference under its `carveout` or `dialect` section, copying
the feature line exactly as the check printed it. Or, for a capability nobody has ported yet, add a
`gap` section naming the issue that owns it. Then run `make compat-md` and commit `COMPAT.md`; it is
generated, so an edit made to it by hand fails the check. `TestTheCarveOutsAreTheEpicsDefinitionOfDone`
holds the carve-out file's sections to the epic's definition of done, so a new section is a change
to that test too — the place to say why.

**Advancing `main`'s pin** is a port: every difference the newer commit brings is ported or listed in
the same pull request. **A new release** adds a `release` line once its tag exists
([`release.md`](release.md), *Cutting a release*); a release's line is never removed, and every
`v1.*` tag in the clone must have one — `make compat-diff` fails on a tag the pin file does not
name, except in the CI run that pushing the tag starts, which checks the release itself.

**What it cannot see.** Behaviour behind an unchanged declaration — a default inside a function, an
error mapping, a guard — is invisible to both checks; a carve-out of that kind is prose in
`carveouts.txt` with no features under it, as current as the pull request that last edited it.
Unexported declarations are not compared, and neither is `Version`'s value, which changes on every
release by definition. An addition is never a Check B finding, although an added field or method
can make a selector ambiguous in a caller's struct that embeds the type beside another — no
addition is safe from that, so refusing it would refuse every minor release. Three shapes are refused
rather than compared, since no feature line would describe them: an exported declaration that hands
a caller a value of a type the caller cannot name (an unexported one, or one from an internal
package); a sealed interface (one with an unexported method) declared beside a generic type, since
whether a generic type satisfies it depends on the instantiation; and any file a build context
could add or remove — one with a build constraint, a GOOS or GOARCH file name suffix, or an import
of `"C"` — since every tree is read in one context and so would compare such a file in that one
only. A constraint of exactly `ignore` is the exception, the convention for a file no build is
meant to include: it is left out, and only the convention keeps it out of a build.

### Comments that describe `main`

A port brings `main`'s comments with its code, and a comment compiles whatever it says.
`TestNoCommentCarriesAMainOnlyToken` (`doccomment_test.go`, #100) reads every comment in every file
a consumer compiles — the package and the examples — and refuses a token only `main`'s dialect has:
`omitzero`, type-parameter syntax, `any` as a type (anywhere in a code example; in prose only where
the word cannot be English, as in `map[string]any`), the `/v2` module's path where a reader would
build with it, a Go version at `main`'s floor or later, an `octonomy.Name` this package does not
declare, and, in a code example, a standard-library name added after Go 1.13 (read from the running
toolchain's `$GOROOT/api`, so that rule has nothing to refuse under go1.13.15). It refuses the token
even where a sentence only contrasts `main` with this line; name `main`'s construct in words
instead. A signature written inline in a sentence is not read for `any`: put it in a code block.

## Keeping the contract current

`docs/openapi.yaml` (`/api/v1`) and `docs/openapi-v2.yaml` (`/api/v2`) are vendored from the Octonomy
server, both at release **3.2.2**. When targeting a new server contract, refresh **both** (the server
generates one per `--api-version` with `make openapi`; copy the files here), reconcile any type
changes, and update:

- the `<!-- contract-version: X.Y.Z -->` marker in [versioning.md](versioning.md), plus the prose
  around it;
- [`docs/contract-coverage.yaml`](contract-coverage.yaml) — a row per operation, each either naming
  the Go method that implements it or carrying a written reason it is not implemented;
- every other sentence that names the vendored contract.

`make test` fails until those agree. `contractbaseline_test.go` holds the specs to the marker and the
coverage file to the specs; `contractversion_test.go` holds the prose to the marker, and reports each
version it cannot classify by file and line. What neither can see is a sentence naming the contract
without a version number in it — "`openapi.yaml` is the contract" — so read for those by hand.

Neither of those calls a method. `make contract-check` does, and it is what fails when a refresh
lands without the client following it: a parameter the refreshed spec documents and no method sends,
a property no model decodes, a type the model can no longer read. See *Contract drift* below.

## Contract drift

[`tools/contractdrift`](../tools/contractdrift) is the contract gate, ported from
[`main`'s](https://github.com/octoverse-id/octonomy-go/tree/main/tools/contractdrift) by
[#98](https://github.com/octoverse-id/octonomy-go/issues/98). It **calls** every method
[`contract-coverage.yaml`](contract-coverage.yaml) names, through a driver per operation
(`tools/contractdrift/drivers.go`) that populates every input the method offers, against a recording
transport that answers with a body **built from the vendored schema** — and compares what went on
the wire and what came back with the contract. Nothing is inferred from reading the source.

```bash
make contract-check      # the gate itself: offline, deterministic, the pull-request check
make contract-test       # the gate's own tests, including acceptance_test.go's four broken copies
make contract-identity   # the shared files against main's at the pinned commit
make contract-report     # the other files' diffs against main's at the pin (advisory)
```

What a run compares, per operation and on **both** REST surfaces — a client configured for `/api/v1`
against `openapi.yaml`, one configured for `/api/v2` against `openapi-v2.yaml` — twice each, with
different path values and different response witnesses:

| | |
| --- | --- |
| **Inventory** | every operation either spec publishes has a row, every row names a published operation, and the two specs publish the same operations |
| **Routes** | the request line the method really issued, its `/api/<version>` prefix, and each path argument in its own placeholder |
| **Request shape** | query parameters, headers and request-body properties, **names and values**, in both directions: a documented input the client does not send, and an input it sends that nothing documents |
| **Response models** | every documented property survives decoding with its value, a `nullable` one round-trips as `null`, and the list envelope's pagination block comes back intact |
| **Model field names** | each response model's Go field against the property it decodes — the one defect a round trip cannot see |
| **Error envelope** | a 409 built from `ErrorResponse` comes back as an `*APIError` carrying its code, message, request id and details; each of the sixteen `Is*` helpers answers for its own code and no other; and the two paths that manufacture `CodeUnexpectedStatus` — a body that is not an envelope, a body that cannot be read — produce it |
| **Error codes** | the vendored registry in `contract-coverage.yaml` against the `Code*` constants, as sets and by name |
| **Recorded version** | both specs' `info.version` against the marker in [versioning.md](versioning.md) |

The mechanics, and why each check is shaped the way it is, are written up beside the checks
themselves, and the boundaries are the ones `main`'s gate had at 5e40964:

- **Only what the contract documents is driven.** `WithActor` / `Config.ActorID` (`X-Actor-ID`)
  and `WithRequestID` (`X-Request-ID`) put headers on the wire that no operation documents, and the
  gate reports any undocumented `X-` header — so they are not driven. The user-agent fields are not
  either, for a different reason: the recorder keeps only the `X-` headers and `Authorization` and
  drops `User-Agent` as transport decoration, so there would be nothing to compare.
  `WithGlobalNamespace` removes the namespace headers rather than sending any, and is not driven.
  A regression that stopped any of these reaching the wire is invisible to the gate; their unit
  tests (`transport_test.go`, `octonomy_test.go`, `health_test.go`, `scope_test.go`) hold them.
- **Exact comparison proves these executions**, not that the SDK propagates arbitrary values: a
  method that hard-codes a witness exactly, or a decoder hard-coded to the populated response,
  passes.
- **`required` is not exercised offline**, since the stub populates every property, and a property
  documented `integer` decoded into a `float64` still decodes.

The smoke and isolation suites are what exercise real values against a real server.

### What is different on this line

- **The gate is a Go 1.24 module.** The library is held to Go 1.13 because a consumer compiles it
  with Go 1.13; nobody compiles the gate but CI and a contributor, so it runs on the toolchain it
  was written for, behind its own `go.mod` with a `replace ../..` onto this checkout. The `go1.13`
  job's `go build ./...` and `go vet ./...` stop at that `go.mod` and never see it; the `test` job
  runs `make contract-test` and `make contract-check` on both of its Go versions, and `lint` and
  `vuln` cover the gate's module in steps of their own. A root test that walks the tree has to stop
  at a nested `go.mod`, or, if it walks into one on purpose, must not need this toolchain to parse
  what it finds there — see the porting checklist.
- **`drivers.go` is written against this line's surface**, not copied: the `*Update` structs keep
  their pointer fields, so a PATCH driver fills them as a create does; a list method returns its own
  envelope rather than `List[T]`; and every client the gate builds names its `APIVersion`, since
  this line's default surface is not `main`'s.
- **A gap row is held to its field's absence.** A documented input the client has no field to send
  goes under `unsent_inputs` in `contract-coverage.yaml`, with the reason. A row like that would
  hide a field ported and never driven, so `TestRecordedGapsStillHaveNoField` refuses a gap row
  that `recordedGaps` (`acceptance_test.go`) does not name — in the query, the body or a header,
  where a row is a gap unless its `carried_in` or its route says where the input goes instead. A
  named gap is held twice: to the absence of the struct field the entry names, and — since that
  trusts the entry's naming — to a call of the method `contract-coverage.yaml` names for the
  operation, with every fixed parameter filled and no option, through a transport that records
  the request. The test fails the moment the field exists or the request carries the input; the
  row comes out, and the gate reports the input as documented and unsent until the driver sets it.
  Neither is a proof the client cannot send it: an input a `RequestOption` carries is not a gap
  at all, and passes both, and one fully filled call cannot see a field sent only while another
  is unset — the comment on `recordedGaps` records both. A header gap names a `Config` field, since
  no params or write struct sets a header; one that only an option sends — a `RequestOption`, or
  the health client's `WithHealthUserAgent` — is held by neither witness. None is recorded now. The gate found one, `q` and `slug` on `GET /vocabularies`, and recorded it from
  #98 until #118 ported `VocabularyListParams.Query` and `.Slug` — which ran that sequence end to
  end.
- **What runs the gate is pinned from outside it.** `contractgate_test.go`, in the root package,
  pins the `test` and `compat-guard` jobs and ci.yml's `on:` block as text, and the `contract-*` and
  `release-check` recipes as make's own rule database resolves them under each real goal, each
  still phony. The adversarial-only limits it does not reach are recorded in the file. It sits
  in the root package so that `go test ./...` runs it in the required jobs without going through a
  make target it guards — overriding `contract-test` would otherwise stop the very test that refuses
  the override.
- **Only the offline half.** At 5e40964 `main` also runs the gate with `-upstream`, against a copy
  of the server's contracts it fetches from octoverse-id/octonomy, on a schedule
  ([`contract-drift.yml`](https://github.com/octoverse-id/octonomy-go/blob/main/.github/workflows/contract-drift.yml)).
  GitHub fires a schedule only on the default branch, so this line carries neither that workflow nor
  its fetch script, and `TestNoWorkflowRunsTheNetworkedHalf` keeps it that way. The mode is still in
  the binary: put the server's `docs/openapi.yaml`, `docs/openapi-v2.yaml` and
  `octonomy/core/errors.py` in a directory, build the tool, and run
  `contractdrift -repo . -upstream DIR` by hand. Nothing on this line does that on its own, so this
  line's `server_error_codes` meets the server's registry only when someone does.

### The pin, and what may differ from `main`

Six of the gate's files never name the SDK — `checks.go`, `coverage.go`, `gosdk.go`, `main.go`,
`sdk.go`, `spec.go` — so they are `main`'s, **byte for byte**, at the commit
[`tools/contractdrift/main.pin`](../tools/contractdrift/main.pin) names. `make contract-identity`
(the `compat guard` CI job runs it on every pull request) fails on any difference, on a pin that is
not one of `main`'s commits, and on a file on either side that the pin file does not classify. Which
files must match is **derived**, not declared: every Go file of `main`'s at the pin that imports no
SDK package has to be marked `identical`, so turning `identical` into `advisory` in the pin file does
not exempt one. Their comments are `main`'s too, describing `main`'s tooling where they mention it —
the scheduled networked half, its fetch script — which this line does not carry; correcting one is a
change to `main`.
Divergence is therefore impossible rather than discouraged, and a fix to one of those files has one
route: land it on `main`, then advance the pin here.

The pin is a commit and not `main`'s tip on purpose: fetching the tip would let an unchanged commit
here turn red because `main` merged something that morning, and a required check that goes red on
another branch's schedule is one people work around by editing the copy. **Advancing the pin** is
an ordinary pull request into this line: copy `main`'s files at the new commit, update the `pin`
line, and run `make contract-identity contract-test contract-check`.

Every other file is marked `advisory` (this line's version of a `main` file) or `own` (no `main`
counterpart). They differ by design — `drivers.go` is written against this line's surface, and the
tests and `conformance.go` name the SDK — so no machine can decide whether a difference is right.
`make contract-report` prints each one's diff against the pin, and the release runbook has a human
read it.

### Adding a method, a parameter, or a check

- **A new endpoint** needs the method, a row in `contract-coverage.yaml`, and a driver in
  `drivers.go`; the gate fails until all three exist.
- **A new parameter** needs its field set in the operation's driver, or the gate reports it as
  documented and unsent. If the client genuinely cannot send it, that is a finding: record it under
  `unsent_inputs` with the reason, never in a driver that quietly skips it.
- **A new check** belongs on `main` first if it lands in one of the shared files, and arrives
  here with the pin. Prove it can fail the way the existing tests do: mutate a staged copy of the real
  contract and assert the finding.
