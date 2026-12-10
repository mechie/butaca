# Security policy

## Supported versions

Only the latest release (the newest `v*` tag and its image on GHCR) gets
fixes. Update to it before reporting.

## Reporting a vulnerability

Please don't open a public issue. Use GitHub's private reporting: the
repository's **Security** tab, then **Report a vulnerability**
(<https://github.com/mechie/butaca/security/advisories/new>). Include
the version, what an attacker needs (a tailnet login, a login on the
allow list, access to the host), the steps to reproduce, and what they
gain.

Expect an answer within a week. Fixes ship as a new patch release, and
the advisory is published once that release is out.

## Scope

Butaca's threat model is in [docs/security.md](docs/security.md): it
trusts the `Tailscale-User-Login` header and must be reachable only
through Tailscale Serve. Reports that need that setup broken first
(publishing the port, exposing the socket) are out of scope; anything
that lets one login read or change another login's data, or lets a
request without a valid login through, is in scope. So is remote MCP,
when turned on: its public endpoint (Funnel) and OAuth server, anything
that gets a token without consent, keeps one working after revocation,
or reads beyond the read-only tools.

## How the scope is tested

- Every route is called as a second user with the first one's IDs, in
  the path and in forms (`internal/web/sweep_test.go`); a new route
  can't be added without a line in `sweep_routes_test.go`.
- Remote MCP's OAuth flow is tested end to end (`internal/remote`), and
  its endpoints, the MCP message handler and the parsers of outside
  input are fuzzed nightly (`make fuzz`, `.github/workflows/fuzz.yml`).
- CodeQL scans the Go, the JavaScript and the workflows on every pull
  request and push to `main` (`.github/workflows/codeql.yml`).

## How dependencies are watched

- Dependabot opens security updates as soon as an advisory affects a Go
  module, a GitHub Action or a container image used here, and proposes
  version updates daily, weekly for the compose files' sidecar images
  (`.github/dependabot.yml`).
- CI runs `govulncheck` on every push and pull request, and
  `.github/workflows/security.yml` runs it again daily, so advisories
  published between pushes still fail a run.
- A pull request that adds a dependency with a known advisory fails its
  dependency review.
- Actions and base images are pinned by commit SHA or digest, and
  OpenSSF Scorecard checks that and the rest of the repo's supply-chain
  practices weekly.
- Release images and binaries carry build provenance attestations;
  `docs/self-hosting.md` shows how to verify them.
