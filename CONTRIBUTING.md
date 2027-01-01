# Contributing to kudurru

Thank you for helping build kudurru. This file covers the rules that are easy to get wrong; how the code fits together is in the [architecture notes](dev-docs/architecture/README.md), and the design and its decision log are in the [design record](dev-docs/design-record.md).

## Licensing rule (read this first)

The core uses the [Kudurru Community License](LICENSE); enterprise code and documentation have their own notices in [ee/LICENSE.md](ee/LICENSE.md) and [docs-site/LICENSE.md](docs-site/LICENSE.md). Isolated development and contributions are permitted under the community terms, including for businesses and governments. Changes to the website and license server require prior written authorization and separate contribution terms under [website/LICENSE.md](website/LICENSE.md) and [license-server/LICENSE.md](license-server/LICENSE.md).

Because the project is not open source and its owner also offers commercial licenses, no GPL, EUPL or other copyleft code can ever be part of it. Several of the projects it learns from are **GPL or EUPL**: Gravity (GPL-3.0), Technitium (GPL-3.0), AdGuard Home and urlfilter (GPL-3.0), Pi-hole (EUPL-1.2), dnsdist and keepalived (GPL-2.0). Code, markup, and data from those projects must never be copied, translated, or "ported" into this repository. Reading their docs and describing their behavior is fine; the research notes under `dev-docs/research/` do exactly that. Reimplement from the specification or from a permissively licensed reference (blocky, dnsproxy, CoreDNS, external-dns; see [NOTICE](NOTICE)).

dnsdist and keepalived are run as separate programs in their own images under `images/`. They are never linked, vendored, or patched.

CI runs `go-licenses` with a deny list for GPL and EUPL modules. Embedded data (the starter blocklist) must come from permissively licensed sources with a provenance file.

## Contributor agreement

For community contributions to the core, enterprise materials and documentation, accept the following contributor agreement separately by stating "I accept the contributor agreement in CONTRIBUTING.md" in your pull request:

You grant Robert Herbaugh, the project owner, a perpetual, worldwide,
non-exclusive, royalty-free, irrevocable license to use, reproduce, modify,
sublicense and distribute your contribution under any terms, including
community, commercial and proprietary terms. You keep your copyright.
Submitting a pull request alone does not transfer ownership or grant these rights.

Every commit must also carry a `Signed-off-by: Name <email>` line
(`git commit -s`), certifying the
[Developer Certificate of Origin 1.1](https://developercertificate.org/).
The DCO sign-off does not replace acceptance of the contributor agreement.
Pull requests without both are not merged.

## Ownership and review

Changes to the license server, website, licensing terms and
enforcement, and branding require review from `@robertherbaugh` under
[CODEOWNERS](.github/CODEOWNERS). The ownership rules also cover CI and
release publishing. The repository's branch rules require code-owner
approval on `main` and the release branches; a CODEOWNERS file must be
present on the pull request's base branch for GitHub to apply it.

Original artwork, exported assets and color tokens live in
[branding/](branding/README.md). Update that source and regenerate app
copies with the documented export scripts.

## Building

```sh
make build        # bin/kudurru
make test         # unit tests with -race
make lint         # golangci-lint, go vet, generated-file drift
make generate     # controller-gen: deepcopy, CRDs, RBAC
make sast         # Semgrep (Docker); make vulncheck, make trivy-fs, make trivy-images
```

`make test` discovers the compiled command package's tests, examples and fuzz
targets and runs them in disjoint batches of at most 100 top-level names. Every
subtest and fuzz seed remains selected, with race detection and the same
30-minute process timeout. Other packages keep their ordinary race invocation;
a failed batch fails the suite without replaying it or omitting later batches.
CI divides the command tests across seven runners and the other packages across
two, and runs the complete IAM security package on its own. The four additional
timing cases without the race detector run once on the first command runner.
Plain `make test` still runs the complete suite locally; `TEST_SUITE` and
`TEST_SHARD` select the same CI parts, and `make e2e E2E_SHARD=1/3` a part of
the end-to-end tests.

`hack/go-test.py` divides by the durations in `hack/go-test-times.json`. A test
that is not listed still runs, counted at a default. When one shard takes much
longer than the others, add the slow test: `TEST_VERBOSE=1` logs the duration
of each command test.

The security scans (`.github/workflows/security.yml`, and publish.yml's scan of a release candidate's pushed images, `make trivy-published`) fail on a finding. Fix it, or, for a false positive, add a `// nosemgrep: <rule> -- <reason>` comment above the line or an entry with its reason to `.trivyignore.yaml`.

Two optional targets run tests against real servers in Docker. `make
test-postgres` runs the central-database tests against PostgreSQL
(`KUDURRU_TEST_POSTGRES_DSN`). `make test-sinks` runs the `TestLive*` tests
of `internal/querylog/sinks` against ClickHouse and Loki
(`CLICKHOUSE_IMAGE` and `LOKI_IMAGE` choose the images). Without Docker,
point the tests at servers of your own with `KUDURRU_TEST_CLICKHOUSE_URL`
(and `KUDURRU_TEST_CLICKHOUSE_USER`, `KUDURRU_TEST_CLICKHOUSE_PASSWORD` for
a user that may create a database) and `KUDURRU_TEST_LOKI_URL`. The tests
skip when a URL is empty; `KUDURRU_REQUIRE_SINK_SERVERS=1` makes that a
failure. On code changes, the required `sinks` CI job uses this flag
with digest-pinned ClickHouse 25.8 and Loki 3.7.9 and reports the actual
server versions. If either server is unavailable, the job and `ci-ok` fail.

[Managed devices and the Kudurru Agent](dev-docs/architecture/devices.md) have two sides,
and a change of the protocol needs both. The specification is
[dev-docs/device-agent.md](dev-docs/device-agent.md); code cites its sections.

```sh
make agent-test                    # the agent, the protocol and the import boundaries
make agent-size                    # all agent programs for all systems, and their size budget
hack/agent-server-e2e.sh           # the real agent with the real server (Docker, about 8 minutes)
hack/agent-server-e2e.sh TestHome  # one of its tests
hack/agent-linux-e2e.sh            # the agent with systemd-resolved, resolv.conf and systemd
test/e2e/devices-container.sh      # the server's side with curl, as Docker runs it
go test -timeout 30m -run 'Device|Kube' ./cmd/kudurru/   # the server's side in one process
```

The scripts need Docker and change nothing on the machine that runs them. The tests of
`ee/agent/systemtest` install the agent for real; they run on Windows and macOS, on a
machine that can be thrown away. `KUDURRU_DEVICES_SCALE=10000` turns on the measurements
of `TestDevicesScale`.

`make dashboard-e2e` can fail with `net::ERR_NETWORK_CHANGED`. Chromium says so when a
network interface of the machine comes or goes, for example that of a container that
starts at the same time. It is no defect of the page: run the suite without other
Docker work beside it.

Go 1.27 is required. `CGO_ENABLED=0` is a release requirement; do not add cgo dependencies.

Module downloads go through `hack/go-modules.sh`, which retries a transient
network or proxy error (an HTTP/2 stream reset, a 5xx from proxy.golang.org),
with three attempts in all, and fails a checksum mismatch, an unknown revision or a
missing module on the first. Every CI job that compiles Go runs
`hack/go-modules.sh download` once after setup-go; the Dockerfile and the
goreleaser before hook do the same and then build with `GOPROXY=off`, so a
build never fetches a module outside the retry. The Makefile's Go tools
(controller-gen, setup-envtest, oapi-codegen, htmltest, govulncheck,
golangci-lint, kubeconform, kustomize) install through it too, and a tool
pinned to a version is kept in `bin/go-tools/`. Add new module downloads
(a `go install`, a `go run pkg@version`, a Dockerfile build stage) the same way.

### What CI runs, and when

`hack/ci-changes.sh` decides from the changed files, and any change to it runs
everything. The jobs run on GitHub's free runners for public repositories,
which limit how many run at once (`ci.yml`, "Runners").

| When | What |
|---|---|
| Every pull request into `main` | `ci`, `compose`, `security` and the `dev-image` build for product changes; changes to the docs, website, branding or license portal run only their own checks, and a dashboard change without Go files skips the Go jobs |
| A merge to `main` | The same, unless the pull request already passed on the same code (`hack/ci-tested.sh`): then only the `docs` check and the other workflows whose paths changed |
| Daily on `main` | `ci`, `compose` and `security` in full, and the daily suites: `fuzz` and PostgreSQL 18 (`ci`), `kind`, `packages` and `pinned-interop`; `released-version-scan` scans the published release |
| A pull request into `release-candidate` or `release` | Everything for the changed areas, and every daily suite, except what the pull request before it already passed on the same code (`hack/ci-tested.sh`). `security` always runs |

A pull request into `main` that changes a daily suite's own files (its script,
tests or packaging) runs that suite too. A pull request into another branch (a
stack) runs what its changes and those of the branches below it need. To run a
suite early on any branch: `gh workflow run kind.yml --ref <branch>` (or `ci.yml`, `packages.yml`,
`interop.yml`). A failed daily run is mailed by GitHub; fix it on `main`
before the next promotion, which runs the same suites.

### Pinned DNS interoperability

The separate `pinned-interop` workflow is informational, not part of `ci-ok`.
On a disposable Linux host with the Docker programs, passwordless `sudo`, `jq`, and a C
compiler for the dnsdist race tests, reproduce the suites one at a time. The script
refuses while the bridge `docker0` exists, because its own daemon would delete it: stop
the Docker of the host and remove the bridge first (`sudo ip link del docker0`).

```sh
hack/lab-dockerd.sh knot .context/interop-knot
CGO_ENABLED=1 hack/lab-dockerd.sh dnsdist .context/interop-dnsdist
```

Each job uses its own Docker daemon and records the checked-out commit,
registry digests, image IDs, program versions, and per-suite Go JSON results.
A missing or skipped test fails the job. The dnsdist client-ID suite still
expects the [dnsdist 2.1.4 standalone empty QUIC FIN limitation](docs/deploy/client-identity.md).

## Branches and releases

Open pull requests against `main`; each push to one builds `ghcr.io/robertherbaugh/kudurru:dev-<PR number>` for trying the branch. Releases are cut by merging `main` into `release-candidate` (tags `v<VERSION>-rc.<N>`, a GitHub pre-release) and `release-candidate` into `release` (tags `v<VERSION>`, moves `latest`), where `VERSION` is the file in the repository root. Never push release tags by hand. The steps and the checks around them are in [dev-docs/release-checklist.md](dev-docs/release-checklist.md#release-pipeline).

After editing `VERSION`, run `make version-sync`. To set it and synchronize in
one command, run `python3 hack/sync-version.py --version 0.3.0` (substitute the
next version). `make version-check` reports drift without writing; CI runs it.
These commands need Python 3.9+, Git, Go and Helm on `PATH` in a Git checkout.

The script updates both charts, supervisor version defaults from their
Dockerfiles, generated Kustomize manifests, Compose images, and current install
references in the README and deployment/start guides. It adds a missing
changelog section marked unreleased. Release notes, dates, feature claims and
historical links still need editorial review; API/CRD versions, dependency
versions, digest pins and development tags have independent lifecycles.
Rendering finishes in a temporary directory before tracked files change.

GoReleaser stages manifests and the Compose bundle with the exact GA or RC tag
in `bin/release`, preserving tracked source. To inspect an RC bundle locally,
run `make release-manifests RELEASE_ARTIFACT_VERSION=0.3.0-rc.1` with a base
matching `VERSION`; this installs pinned kustomize if needed and publishes
nothing. Only tracked deployment files enter the bundle, excluding local
Compose secrets and data.

## Layout and seams

- `api/v1alpha1/` holds the Go types for every kind. The same structs are the CRDs, what the SQLite driver persists, and what the REST API, CLI and UI exchange. Change the type, run `make generate`, and all three follow.
- `internal/store` is the persistence seam. Serving code never reads the store on the query path; it reads snapshots materialised by `zonecache`.
- `internal/pipeline` defines the fixed stage chain. Stage order is code, not configuration.
- `ee/integration` is the only way to add outbound sinks (Cloudflare) or inbound sources (UniFi). Integrations never run on the query path.
- `internal/rbac/permissions.yaml` is the single source for roles, Kubernetes ClusterRoles and the docs table. Every API route declares its permission; a lint fails the build otherwise.
- Every API operation also has a line in two reviewed tables in `internal/api`: `followerOperations` (`follower.go`: what an enrolled follower does with a mutation) and `operationRefusals` (`refusals.go`: the `501`/`503` key it answers on each deployment shape). Every such key has a row in `refusalKeys` that names its anchor in [docs/deploy/capabilities.md](docs/deploy/capabilities.md). `TestRefusalInventoryNamesEveryOperation` fails for a new route without a line, and the refusal inventory walks (`TestRunServeRefusalInventory*` and `TestRootMemberRefusalInventoryClosedMembers` in `cmd/kudurru`, the enrolled process tests in `test/e2e`) send every operation to each shape and fail for an answer the tables do not declare, a refusal without a hint, or a durable refusal with `Retry-After`. For the refusals a probe does not reach, `TestRefusalEmittersExplainThemselves` reads `internal/api` and fails for each `501` or `503` without a hint that `hintlessRefusals` (`refusal_emitters_test.go`) does not list with its number of call sites; list only an internal fault there, and give a deployment limit a hint.
- `internal/deviceproto` and `internal/devicecred` are the only packages that the server and the Kudurru Agent share (`internal/version` aside). `internal/boundary` holds that, the modules the agent may link, and that the query path of devices needs no license. A new module of the agent gets its line there and in [NOTICE](NOTICE).
- `internal/config/schema.go` describes every settings key. Keys flagged `hostOnly` can never be set through the API.

Deferred features have seams documented in [design-record.md §13.1](dev-docs/design-record.md#131-v010--stone). Land a deferred feature by filling its seam, not by adding a parallel path.

## Decisions

Architecture changes go through the decision log in [design-record.md §16](dev-docs/design-record.md#16-decision-log): add a row with the topic, the decision, why, and the alternatives rejected. Open questions live in [dev-docs/open-questions.md](dev-docs/open-questions.md).

## Commit messages

Conventional commits (`feat(blocking): ...`, `fix(store/sqlite): ...`, `docs: ...`). Keep the subject under 72 characters.
