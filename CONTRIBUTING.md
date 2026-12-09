# Contributing to octonomy-go

Thanks for contributing! This is the official Go SDK for the Octonomy taxonomy service. It is a
hand-written, dependency-free client; please keep it that way.

## Getting started

```bash
git clone https://github.com/octoverse-id/octonomy-go.git
cd octonomy-go
go build ./...
make test
```

**This branch is the Go 1.13 compat line** (`support/go1.13`, module
`github.com/octoverse-id/octonomy-go`, `v1.x`). It takes security fixes, bug fixes, and **ports of
what `main` already has** — capability parity with the `/v2` line, tracked by
[epic #88](https://github.com/octoverse-id/octonomy-go/issues/88) — and has a published sunset date;
see [SECURITY.md](SECURITY.md) and [docs/versioning.md](docs/versioning.md). A new capability
belongs on `main` first, which is the `/v2` module on a far newer Go than this line's — see
[`main`'s README](https://github.com/octoverse-id/octonomy-go/blob/main/README.md) for its floor.
Two things never come here: a webhook receiver, and a breaking change (as
[docs/versioning.md](docs/versioning.md) defines one), since this line can never publish a major. [AGENTS.md](AGENTS.md) has the porting rules.

Requires Go **1.13**. Note what that means in practice: a modern toolchain enforces the language
version from `go.mod` but **not** the stdlib version, so `go build` passing tells you nothing here.
Run `make test-go113` against a real go1.13 toolchain before pushing —
[docs/development.md](docs/development.md) has the floor table (no generics, no `any`, no
`io.ReadAll`, no `t.Cleanup`) and two ways to fetch the toolchain.

The SDK has **no runtime dependencies** — `go.mod` must stay free of a `require` block for runtime
packages. Dev tools (`golangci-lint`, `govulncheck`) are installed separately.

## Quality gates

Run these before opening a PR; CI runs the same checks and must pass before merge:

```bash
make fmt-check   # gofmt -l . (no output = clean)
make vet         # go vet ./...
make lint        # golangci-lint run (if installed)
make test        # go test -race -cover ./...
make examples    # compile-check every example; fails if there are none
```

`make check` bundles fmt-check + vet + build; `make release-check` runs the full pre-release gate.

## Coding conventions

These mirror [AGENTS.md](AGENTS.md):

- **Standard library only.** No third-party runtime dependencies.
- **One file per resource** (`tags.go`, `vocabularies.go`, …), each exposing a `*Service` reached
  from a field on `Client`.
- Methods take `context.Context` first and `...RequestOption` last.
- List methods return a per-resource envelope (`*TagList`, `*VocabularyList`) and decode
  `{data, pagination}`. This line has no `List[T]` — type parameters need Go 1.18.
- Pick the transport helper by response shape: `client.doData` for a single resource (the server
  wraps it in `{"data": {...}}`), `client.doList` for a list, `client.do` where there is no payload
  (DELETE's 204). The wrong one compiles and returns a zero-valued struct with a nil error.
- Non-2xx responses become `*APIError`; add `Is<Code>` helpers for common codes.
- Write structs use pointer fields with `omitempty` so PATCH sends only what is set, and keep them
  when a `main` struct is ported — `main`'s `Optional[T]` would change a published field's type.
  Server read-only fields are decode-only.
- The library never panics, exits, or logs — it returns wrapped errors (`octonomy:` prefix, `%w`).
- Keep types faithful to the vendored contracts — `docs/openapi.yaml` (`/api/v1`, the default surface
  on this line) and `docs/openapi-v2.yaml` (`/api/v2`, opt-in with `APIV2`), both at server 3.2.2. Document any
  deliberate divergence from the spec, and keep `docs/contract-coverage.yaml` naming the method (or
  the reason there is none) for every operation they publish. `make contract-check` holds both:
  it calls each method through its driver in `tools/contractdrift/drivers.go` and compares what
  went on the wire with the contract, so a new method or field needs its driver too.
- Every exported symbol has a doc comment.

## Testing expectations

- Table-driven tests with `net/http/httptest`. Assert request method/path/headers/query/body on the
  server side (`t.Errorf` in handlers) and decoded values on the client side.
- Cover success, the list envelope, and error decoding (`IsNotFound`/`IsConflict`/`IsValidation`).
- Run with `-race`. Keep new code covered.

## Branches, commits, and PRs

- Branch names follow [Conventional Branch](https://conventional-branch.github.io/):
  `<type>/<description>`, types `feature|feat|bugfix|fix|hotfix|release|chore`.
- For planned work tracked by an issue, use `<type>/<issue-number>-<description>` and put
  `Closes #<n>` in the PR body.
- Commits follow [Conventional Commits](https://www.conventionalcommits.org/) (e.g.
  `feat: add assignments client`).
- Fill out the PR checklist (gofmt, vet, lint, `go test -race`, examples build, docs, CHANGELOG).

## Changelog and versioning

- Add a bullet under `## [Unreleased]` in [CHANGELOG.md](CHANGELOG.md) for any user-facing change
  ([Keep a Changelog](https://keepachangelog.com/) format).
- **Do not** bump the version in feature/fix PRs. Version bumps happen only in a dedicated
  `release/<version>` PR — see [docs/versioning.md](docs/versioning.md) and
  [docs/release.md](docs/release.md).

## Security

Please report vulnerabilities privately — see [SECURITY.md](SECURITY.md). Do not open a public issue
for security problems.
