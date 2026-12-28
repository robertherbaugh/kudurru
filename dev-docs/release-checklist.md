# Release checklist

How to cut a kudurru release. v0.1.0 ("stone") is dated 18 October 2026 in
the [changelog](../CHANGELOG.md). This is a reusable procedure: unchecked
boxes are tasks for each release, not a live status board for v0.1.0.
Record completed checks and deployment evidence in the release notes.

The pipeline is the branch workflows below plus
`.goreleaser.yaml` and `.github/workflows/publish.yml` (dev-docs/design-record.md
§12 and D139, docs/deploy/README.md); this file is the order of the manual
steps around it and the checks that need the project owner's hardware.

Version names: `VERSION` in the repository root holds `MAJOR.MINOR.PATCH`
(no `v`, no suffix) and is the only version maintained by hand. The git
tags are `v<version>-rc.<N>` for release candidates and `v<version>` for the
release; goreleaser, the images, the Helm charts and `kudurru version` use
the version without the `v`. A release candidate publishes a GitHub
pre-release and does not move the `latest` image tags (`prerelease: auto`).

## Licensing gates (before anything is public)

- [ ] The signing key in `internal/license/keys/` is the production key: its
      private half is in Infisical (not on a laptop, not in the
      repository), and a test key (`kudurru license verify`) issued with it
      is accepted by the release binary. See
      [docs/architecture/licensing.md](architecture/licensing.md#for-the-licensor).
- [ ] The contact address in `LICENSING.md` is monitored, and a way to request
      a free personal key exists.
- [ ] No release candidate image, chart or release made before the license
      change is still published (the history keeps its Apache-2.0 commits; the
      tags, releases and images must all carry the new license).

## Release pipeline

```
feature ──PR──▶ main ──PR──▶ release-candidate ──PR──▶ release
           dev-<PR>         v<VERSION>-rc.<N>           v<VERSION>
           image            pre-release, image         release, image + latest
```

Cut final production releases (`v<VERSION>`) only from `release`. Keep
`release-candidate` as the reviewed stage: it preserves `main`'s ancestry and
continues to publish `v<VERSION>-rc.<N>` pre-releases, not final releases.

| Step | Workflow | What it publishes |
|---|---|---|
| Push to a pull request against `main` (same repository, not Dependabot) | `dev-image.yml` | `ghcr.io/robertherbaugh/kudurru:dev-<PR number>` from the PR's head commit with the dashboard bundle, linux/amd64 and linux/arm64, unsigned. Every push overwrites the same tag; `kudurru version` reports `<VERSION>-dev.<PR>` and the commit. |
| Push to `release-candidate` (a merge from `main`) | `release-candidate.yml` | Tags `v<VERSION>-rc.<N>` (N is one more than the highest candidate of that VERSION), then `publish.yml`: the GitHub pre-release, images `<VERSION>-rc.<N>`, `<VERSION>-rc.<N>-debug` and `<VERSION>-rc.<N>-hostnetwork`, charts and supervisor images at that version, then Trivy on the pushed images. |
| Push to `release` (a merge from `release-candidate`) | `release.yml` | Tags `v<VERSION>`, then `publish.yml`: the GitHub release, images `<VERSION>`, `latest`, `<VERSION>-debug`, `latest-debug`, `<VERSION>-hostnetwork` and `latest-hostnetwork`, charts and supervisor images, The docs site is not part of this workflow: Cloudflare Workers Builds deploys it from the `release` branch (see below). |
| Pull request into `release-candidate` or `release` | `promotion.yml` | Nothing: fails unless the source branch is `main` (for `release-candidate`) or `release-candidate` (for `release`), and dry-runs the tag the merge would create. |

`hack/release-tag.sh rc|release` computes the tags and refuses:

- a VERSION that is not `MAJOR.MINOR.PATCH`;
- a candidate or release for a VERSION whose `v<VERSION>` tag already
  exists: bump `VERSION` on `main` after every release;
- a release with no `v<VERSION>-rc.<N>`, or whose tree differs from the
  latest candidate's: a release ships exactly what its last candidate
  shipped. If `release-candidate` was pushed again while the promotion PR
  was open, wait for the new candidate to be tagged, then re-run the
  `promotion` check (or the `release` workflow).

Re-running a workflow at the same commit reuses its tag. To republish an
existing tag by hand, run `publish` with `workflow_dispatch` and the tag: use
`release` for a final tag and `release-candidate` for a candidate tag.
Confirm this pairing before dispatching. The manual workflow checks the tag
format and the two allowed branch names separately; it does not enforce the
pairing. The branch is part of the signing identity checked in section 5.
This works only while the GitHub release is missing or a draft. A published one is
immutable: GoReleaser refuses it, and a fix needs a new candidate or version.

The workflows push the tags with `GITHUB_TOKEN`; such tags start no other
workflow, which is why the branch workflows call `publish.yml` themselves.
Pushing a `v*` tag by hand publishes nothing. The docs site
(docs.kudurru.io) is deployed by Cloudflare Workers Builds when `release`
moves; no GitHub workflow publishes it.

Repository settings the pipeline relies on (once):

- [ ] Branches `release-candidate` and `release` exist (created from `main`
      before the first promotion; creating a branch publishes nothing) and
      are protected by the `protect releases` ruleset (`24898698`): PRs only,
      no deletions or force pushes, and `ci-ok`, `security-ok`, and `promotion`
      required from GitHub Actions.
- [ ] The release ruleset allows merge commits only, not squash or rebase.
      `release-candidate` must keep `main`'s history, and `release` must keep
      `release-candidate`'s history.
- [ ] The ruleset requires at least one approval, code-owner review for owned
      paths, approval of the last reviewable push, stale-review dismissal, and
      resolved review threads. The `promotion` check runs the workflow and
      scripts from the PR, so review changes to those files carefully.
- [ ] Tag rulesets, if any, let GitHub Actions create `v*` tags.
- [ ] A branch ruleset refuses branches named `v*`. publish.yml checks out
      `refs/tags/<tag>`, so a branch named like the next tag can no longer
      stand in for it, but it would still confuse anyone checking out the
      bare name.
- [ ] The Workers Builds project `kudurru-docs` exists and builds the
      `release` branch (docs-site/README.md, "Publishing"); `docs.kudurru.io`
      answers with the released docs, its images load, and the website
      links into it resolve.
- [ ] The `ghcr.io/robertherbaugh/kudurru` package grants this repository
      write access (it does when the first image was pushed by a workflow
      of this repository).

**Release ruleset handoff ([#140](https://github.com/robertherbaugh/kudurru/issues/140)).**
On November 20, 2026, the owner confirmed merge commits only for promotions,
final production releases only from `release`, and retention of the repository
admin role's PR-only bypass. The [proposal](../.github/rulesets/protect-releases.json)
sets the merge method and retains the bypass; it does not change publishing
workflows. The bypass is an exception to the ruleset on a PR, not just a review
waiver or permission to push directly. It lets the sole code owner promote a PR
they cannot approve; record any use and the reason in the promotion PR.

Do not change candidate publishing without separate owner confirmation. Keep
the existing `release*` ruleset scope unless the owner decides otherwise:
`release-branch` remains protected, is not a publishing branch, and has no
normal `promotion` check because the workflow does not run there.

Before applying, run `python3 -B hack/release-protection-check.py --dry-run`
with authenticated `gh`. This compares the proposal to the current ruleset
using GET requests only. If it flags drift, review it before proceeding.
Only the authorized owner updates the existing ruleset in GitHub **Settings →
Rules → Rulesets**. Leave the default-branch ruleset and repository-wide merge
options unchanged.

- [ ] Before promoting or publishing, run
      `python3 -B hack/release-protection-check.py` and record a passing live
      check for both release branches (for v0.2.0, in the
      [release protection audit](milestones/v0.2/final-acceptance.md#release-protection-audit)).
      The live check compares every editable ruleset field to the reviewed
      proposal; a dry run does not count. If the detailed classic-protection
      API is inaccessible, record the access gap and have the owner confirm
      classic protection in Settings; `protected: true` alone does not
      distinguish rulesets from classic protection.

## 1. Prepare the release commit

- [ ] `main` is green: `make test` (race, envtest), `make lint`,
      `make check-generated`, `make helm-check` (kubeconform),
      `make dashboard-lint dashboard-test dashboard-build` and `go test ./dashboard/...` against the
      real bundle, `make size`. Do not commit the built `dashboard/dist/index.html`.
- [ ] Every row in dev-docs/followups.md targeted at this release is closed or
      explicitly moved to the next one.
- [ ] The [final v0.1 feature review](milestones/m5/features-v0.1.md) has no remaining
      product blocker, and its deployment acceptance checks have passed.
- [ ] Set `VERSION` to `MAJOR.MINOR.PATCH` and run `make version-sync`, or
      use `python3 hack/sync-version.py --version <version>` for both steps.
      This needs Python 3.9+, Git, Go and Helm. Review its chart versions,
      generated Kustomize manifests, Compose images, supervisor defaults and
      install examples, then run `make version-check` (read-only; also in CI).
      The Makefile uses a reachable tag for this version, falling back to
      `VERSION` when none exists. Run `make rbac-manifests` separately if
      `internal/rbac/permissions.yaml` changed.
- [ ] Review CHANGELOG.md's section for the version and add the date on the
      GA release. Synchronization adds a missing unreleased heading; release
      notes and feature/roadmap prose remain editorial, and historical links,
      API/CRD versions, dependencies, digest pins and development tags remain
      unchanged.
- [ ] Inspect exact-tag artifacts with `make release-manifests
      RELEASE_ARTIFACT_VERSION=<version>-rc.<N>`. GoReleaser passes its actual
      version to this target: both GA and RC manifests and Compose images
      match the published tag. Staging uses only tracked deployment files,
      writes `bin/release` and leaves source files unchanged. kustomize is
      installed at the Makefile's pinned version if needed.
- [ ] The distroless bases are pinned by digest (`tag@sha256:<index digest>`)
      in `.goreleaser.yaml` (the `base_image` fallbacks), images/base/Dockerfile,
      the Dockerfile and images/hostnetwork/Dockerfile, the same digests
      everywhere (`TestDockerfile`). To bump: `curl -sI -H 'Accept:
      application/vnd.oci.image.index.v1+json'
      https://gcr.io/v2/distroless/static/manifests/nonroot` (and
      `debug-nonroot`), take `docker-content-digest`.

## 2. Dry-run the pipeline locally

goreleaser v2 (a downloaded release binary, checksum verified, or
`go run github.com/goreleaser/goreleaser/v2@latest`):

- [ ] `goreleaser check` validates `.goreleaser.yaml`.
- [ ] `goreleaser build --snapshot --single-target --clean`, then
      `./dist/kudurru_linux_amd64_v1/kudurru version`. Without a tag the
      snapshot is `0.0.0-SNAPSHOT-<commit>`; with a reachable tag, its version
      prefixes `-SNAPSHOT-<commit>`. The before hook also runs
      `make release-manifests RELEASE_ARTIFACT_VERSION=<snapshot version>`
      (manifests and Compose into `bin/release/`).
- [ ] With Docker available: `goreleaser release --snapshot --clean
      --skip=publish,sign` (archives, deb/rpm/apk, SBOMs, ko images into the
      local daemon).
- [ ] The before hooks run `make dashboard-build`, so every goreleaser run needs
      Bun on `PATH`; `git checkout dashboard/dist/index.html` afterwards restores
      the committed placeholder.
- [ ] `rm -rf dist` afterwards.
- [ ] `hack/release-local-checks.sh --full-snapshot --live` runs the local
      checks of sections 1 to 3 that no pull request workflow runs
      (version-check and its unit tests, `hack/release-tag.sh rc`,
      `make check-generated`, `make release-manifests` with an image-tag
      inspection of `bin/release`, the real dashboard bundle with
      `go test ./dashboard/...` and `make size`, `goreleaser check`, the
      single-target and full snapshots, the live-internet checks) on a clean
      tree, writes one log per step and a `summary.txt` naming the commit,
      and restores the tree and removes `dist/` afterwards. With
      `--full-snapshot` it needs Docker, syft and a conservative estimated
      reserve of 14 GB free (cold builds can need more than a warm run),
      and `hack/snapshot-images.sh` fails the step unless both ko images
      that goreleaser loaded into the daemon
      (`goreleaser.ko.local:<snapshot version>` and `...-debug`) print the
      snapshot version from `dist/metadata.json`; it runs
      `hack/volume-check.sh` on them and removes the images the run
      created. Repeat it on the final release commit.

### v0.2 preparation dry run, November 15, 2026

The [current v0.2 follow-up acceptance](milestones/v0.2/final-acceptance.md)
records the later #94/TSIG source, packaged upgrade and rollback rehearsal,
artifact hashes, browser/live-service checks and remaining performance,
production-license and review gates. The historical dry run below accepts
only its named source; it does not qualify the follow-up or publish v0.2.0.

Source `21018c6c` passed all 20 local release steps, including the full
snapshot, live recursion and managed-root checks, and cleanup to a clean tree.
The commands match `hack/release-local-checks.sh --full-snapshot --live`, using
the checksum-verified GoReleaser 2.18.3 binary instead of installing it from
source and limiting full-snapshot parallelism to two. Syft was 1.54.1 and Go
was 1.27.3. Evidence is in
`.context/release-resume-20261115/local-release/`.

- Exact candidate manifests and all three distinct application/supervisor
  image references carry `0.2.0-rc.1`.
- The real dashboard bundle is embedded in the 85,639,328-byte binary, within
  the 100,000,000-byte budget.
- The full snapshot completed in 273 seconds: four cgo-free binaries for
  Linux/macOS amd64/arm64, five archives, six deb/rpm/apk packages, SBOMs and
  checksums. All 22 checksum entries and archive contents were checked.
- Both local ko images print the snapshot version and source commit. The
  snapshot version is `0.1.0-rc.5-SNAPSHOT-21018c6c`, derived from the reachable
  tag; `VERSION` remains `0.2.0` and candidate manifests use `0.2.0-rc.1`.
- Plain distroless snapshot bases have the documented nonfatal volume probe
  failure. The source's hosted
  [edge workflow](https://github.com/robertherbaugh/kudurru/actions/runs/43685572836)
  passes the fresh-volume checks on all three application images and both
  prepared release bases. Snapshot image versions and prepared-base volume
  ownership are distinct checks.
- Live checks pass IANA anchor validation, recursive resolution, bootstrap
  against all 13 reachable IPv4 root endpoints, authenticated answers,
  DNSSEC-bogus SERVFAIL with EDE 6, and checking-disabled resolution. The live
  node records 18 outgoing queries and zero timeouts.

This validates the named source and environment; repeat qualification for
changes to release code. It does not satisfy production licensing, publication
or the owner-deferred independent-VM and Windows gates.

Historical dry runs made during v0.1.0-rc.1 preparation:

- M5 sandbox, goreleaser 2.18.3: `check` and the single-target snapshot
  build succeeded (no Docker, no cosign identity).
- v0.1 fix round (2026-10-11, at a57eb73 plus the digest pin of 82f9b8e, Docker 25, goreleaser 2.18.3
  and syft 1.54.1, both checksum verified): `goreleaser check` validated the
  configuration; `goreleaser release --snapshot --clean --skip=publish,sign`
  succeeded in 39 s with a warm cache (5 min cold): 5 archives (linux and
  darwin amd64/arm64, compose), deb/rpm/apk for amd64 and arm64, SBOMs,
  checksums, and both ko images loaded into the daemon on the pinned
  distroless bases (`kudurru version` in each printed
  `0.0.0-SNAPSHOT-<commit>`). syft must be on `PATH` for the SBOM step.
  `dist/` removed afterwards. Signing is not exercised locally (keyless
  cosign needs the GitHub OIDC token).

## 3. Checks before GA (CI and the owner's hardware)

For the current v0.2 completion pass, the owner deferred independent two-VM
keepalived acceptance to follow-up on November 9, 2026 (D358). No VM pair is
available. The original hardware criteria below remain unpassed; the existing
container keepalived and kind/MetalLB results qualify only those environments.
The separate AD/Windows deferral is D353.

These gate the GA release (an rc may ship without them, listed as known
gaps in the notes).

- [ ] Complete and explicitly approve the [human UI acceptance matrix](milestones/v0.2/manual-acceptance.md#human-ui-acceptance-matrix)
      on the exact final artifacts, recording the full hashes, approver, and UTC
      date. An evidence PR can retain the explicit approval; merge is not acceptance.
- [ ] Owner: record authorized production issuance and retain applicable
      production trust/signing evidence separately from the expiry/grace result.
- [ ] Record expiry/grace evidence and identify the path used. Prefer the
      [issued-key disposable VM run](milestones/v0.2/manual-acceptance.md#production-key-expiry-and-grace)
      with the [checker](../hack/production-license-check.ts). If that run is
      not feasible, use the owner-agreed [synthetic fallback for expiry/grace only](milestones/v0.2/manual-acceptance.md#synthetic-fallback-for-expiry-and-grace-only).
      It does not satisfy the separate production issuance or trust/signing gate.

Checks on the CI runners (GitHub's `ubuntu-24.04`):

- [ ] **edge-check** (`edge` workflow, no `continue-on-error` since the v0.1
      fix round): `make edge-check` builds the kudurru image and both
      supervisor images (keepalived from source) and runs `dnsdist
      --check-config` on the 12 golden dnsdist files (the dynblocks-ebpf
      case as root with `--cap-add SYS_ADMIN`) and `keepalived -t` on the 4
      golden keepalived files. It passed locally from a clean clone with no
      build cache at a57eb73. Make the `edge` workflow a required check on
      `main` once it is green there.
- [ ] **kind** (spike f, `kind` workflow, `make kind-e2e`): a kind cluster
      of a control-plane node and three workers, MetalLB L2, `helm install
      kudurru-crds` and `kudurru` with three replicas and
      `vip.provider=metallb`. Without a database: the replicas on different
      nodes; every replica's API lists all replicas and the objects made
      through another; `service.dns.splitProtocols` both ways with `dig` of
      an authoritative and a forwarded name through the LoadBalancer over
      UDP and TCP; the query log of all nodes on every replica (#9); the
      audit log on every replica, also after the replica that made the
      change was replaced (#10); a rolling restart with no unanswered
      query. With the PostgreSQL database (docs/deploy/postgres.md): the
      query log and audit log read from it, including the rows of replicas
      that no longer exist; the database stopped for over a minute (DNS and
      readiness unaffected, changes still work, `CentralUnreachable`
      reported) and started again with nothing recorded meanwhile missing.
      Green on GitHub's runners since the v0.1 fix round for the single-node
      DNS part; the multi-node and database parts are new. Make it a
      required check once it has a record of green runs (it runs daily and on
      promotions, and skips the job elsewhere, which satisfies a required
      check). Still
      manual: the edge Deployment with EndpointSlice membership.
- [ ] **compose** (`compose` workflow, `make compose-e2e`): the
      `deploy/compose/single` and `single-edge` files as shipped, with the
      images built from the commit. single: healthy through its own
      healthcheck as uid 65532 with a read-only root and no capabilities;
      `dig` of an objects.d zone and a forwarded name over UDP and TCP; a
      zone and a settings change through the API (the change lands in
      `KUDURRU_SETTINGS_FILE`); the query and audit logs; `docker compose
      stop` exits 0 within `stop_grace_period`; the zone, setting, audit
      event and query log kept across `down` and `up`. single-edge: both
      containers healthy, `dig` over UDP, TCP, DoT and DoH through dnsdist,
      and the query log names the client rather than dnsdist's loopback
      (PROXYv2). It skips docs-only changes the way `ci` does; make it a
      required check once it has a record of green runs. Not covered: the
      three-host `ha/` files (host networking and a VIP).
- [ ] **packages** (`packages` workflow, `hack/package-lifecycle.sh`):
      install checksum-verified v0.1.0, start, run `kudurru doctor` over
      HTTPS using the generated local certificate, check loopback DNS over
      UDP and TCP, restart, and upgrade to the unsigned snapshot with edited
      config. Verify the snapshot serves a zone from `objects.d`, then
      remove it. DEB runs on the Ubuntu VM and also checks purge; RPM runs
      in a Rocky Linux systemd container
      and checks saved config after erase. Review the `package-lifecycle`
      artifact for both package hashes per format. Propose making the check
      required only after a record of green hosted runs (#167).

On the owner's hardware:

- [ ] **Client identity through the published DNS path.** From two devices
      with different addresses, send distinct query names to every DNS VIP
      over UDP and TCP. The cluster query log, Clients inventory and
      per-client chart must retain both addresses; confirm an exact-IP
      ClientGroup applies only to its device. Check the node scope and
      All nodes, including a central-database installation. Preserve
      source addresses before traffic reaches Kubernetes and use
      `service.dns.externalTrafficPolicy=Local`; with an edge, verify the
      Service selects dnsdist and the authenticated PROXYv2 hop preserves
      each device. See [the client-address runbook](../docs/deploy/runbooks.md#clients-show-only-the-gateway).
- [ ] **Two VMs with keepalived 2.4.3** (spike h), compose HA files or the
      chart's keepalived DaemonSet: (1) `kudurru lameduck` on the MASTER keeps
      the VIP and drains the node from dnsdist (D51); (2) `kudurru vip drain
      dns` moves the VIP within the `fall`/down timer; (3) powering off the
      MASTER moves the VIP; record failover times. `kudurru doctor` reports
      `vrrp: OK` (no `--legacy`).
- [x] dnsdist spike (a), console directives under YAML: dnsdist 2.1.3 passes
      the disposable [capability runner](../hack/labs/dnsdist-console/README.md),
      including live DNS, certificate rotation/refusal and unchanged PID.
      Existing DoT backend-selection limitations are recorded; production
      supervisor acceptance remains separate.
- [ ] dnsdist spike (b), PROXYv2 +
      chashed against a real dnsdist, with `kdig +quic/+tls/+https` through
      the edge.
- [ ] **Recursive groups against the real root servers** (D170):
      `KUDURRU_LIVE_DNS=1 go test -run TestLiveInternet ./internal/recursor`
      passes, and on a node with `upstreams.groups.default.mode: recursive`
      `dig +dnssec example.com` has the AD flag, `dig dnssec-failed.org`
      answers SERVFAIL with EDE 6 (`+cd` returns the data) and
      `kudurru_recursor_outgoing_queries_total{result="timeout"}` stays low
      (`hack/live-recursive-node.sh bin/kudurru` starts such a node on
      loopback ports with a scratch data directory and checks all four).
      The built-in trust anchors still match IANA's root-anchors.xml:
      `KUDURRU_LIVE_DNS=1 go test -run '^(TestLiveInternet|TestLiveIANATrustAnchors)$' ./internal/recursor`
      runs both (the anchor test fetches the file over HTTPS and compares
      the DS records valid today; it does not check the CMS signature).
      `hack/release-local-checks.sh` runs these with the other local checks.
- [ ] **Managed root anchors against the real root servers** (D398):
      `KUDURRU_LIVE_DNS=1 go test -count=1 -v -run TestLiveRootManagedBootstrap ./cmd/kudurru`
      passes: every reachable root address gives a reply the strict
      bootstrap parser accepts, and the log names the shipped seeds that
      authenticate the root DNSKEY set (November 13, 2026: 38696 on all 13
      IPv4 addresses; 20326 published but not signing). Record that line in
      the release notes, and check that the seed advice in
      docs/deploy/managed-root-anchors.md still matches it.
- [ ] **Managed root anchors against Knot DNS** (D398), with the pinned image
      on a private daemon: `hack/test-knot-managed-root.sh` passes unskipped
      (`TestKnotManagedRootBootstrap` and the generated
      `TestRFC5011RolloverFromKnotWires`).

### The Kudurru Agent

The agent ([device-agent.md](device-agent.md)) is released together with the server. Linux is
a full release. Windows and macOS are previews until the boxes below have a mark, and
nothing in the release says otherwise.

What a release holds, all made by the workflows:

| File | Made by | Checksums |
|---|---|---|
| `kudurru-agent_<version>_linux_<arch>.tar.gz`, `_darwin_<arch>.tar.gz`, `_windows_<arch>.zip` | GoReleaser in `publish.yml` | `checksums.txt` |
| `kudurru-agent` deb and rpm for amd64 and arm64 | GoReleaser in `publish.yml` | `checksums.txt` |
| `kudurru-agent_<version>_windows_x64_unsigned.msi` and `_arm64_unsigned.msi`; without `_unsigned` once signing is on | `agent-installers.yml`, while the release is a draft | `checksums-installers.txt` |

**Before the first release with devices**

- [ ] The [open questions](open-questions.md) 23 to 25 have an answer: device terms, publisher,
      order of the portal, the website and the release.
- [ ] `agent.yml` is green for the commit: `agent-linux`, `agent-lint`, `agent-msi`,
      `agent-windows` (windows-2025) and `agent-macos` (macos-15).
- [ ] `ci.yml` job `devices-e2e`, the `packages` workflow with `hack/agent-package-smoke.sh`,
      and the fuzz shards with the new targets are green.
- [ ] After that, make `agent-ok` a required check
      (`.github/rulesets/protect-releases.json`, `CHECKS` in
      `hack/release-protection-check.py`).

**Signing for Windows, once.** No secret and no certificate file exists. The workflow proves
its identity to Azure, and Azure signs for "Kudurru Security, LLC".

- [ ] GitHub, Settings, Environments: create `agent-signing`. Allow only the branches
      `release` and `release-candidate`, and require an approval.
- [ ] Azure: a signing account with a certificate profile for "Kudurru Security, LLC", which
      needs the validation of the company; an application with a federated credential for the
      subject `repo:robertherbaugh/kudurru:environment:agent-signing`; and for it the role that
      may sign with this one profile, nothing more.
- [ ] The environment has the five variables `AZURE_TENANT_ID`, `AZURE_CLIENT_ID`,
      `AZURE_SIGNING_ENDPOINT`, `AZURE_SIGNING_ACCOUNT` and `AZURE_SIGNING_PROFILE`. They are no
      secrets.
- [ ] In one pull request set `InstallersSigned` in `ee/devices/installers.go` to `true`, and
      when it reaches `release-candidate` set the repository variable `AGENT_SIGNING_ENABLED` to
      `true`. `publish.yml` stops a release in which the two differ. The dashboard takes the file
      name and its warning from the server, so nothing else changes.
- [ ] In the first candidate after that `windows-check` is green: Windows accepts installer and
      programs, the signer is `O="Kudurru Security, LLC"`, and there is a time stamp.
- [ ] macOS has neither a signature nor an installer. That needs an Apple developer account of the
      company and is part of the product, not of the preview (device-agent.md 14.2).

**What a person has to try on Windows.** `agent-windows` proves the rest on Windows Server
2025 (device-agent.md 16.4).

- [ ] Windows 10 (22H2) and Windows 11, and one of them on ARM: installation, `enroll`,
      upgrade, removal.
- [ ] A restart, and "Shut down" with fast startup: the volatile key is gone after the
      restart. In a closed group the permanent key stays.
- [ ] A computer in a domain: its rules count beside the agent, and `gpupdate /force` does
      not remove the agent's rule for longer than the repair takes.
- [ ] VPNs with a full tunnel, with "block outside DNS", and with rules of their own.
- [ ] Sleep and wake, more than one session.
- [ ] The window from the Start menu, from the icon and from a second start: it comes to the
      front. Each state of device-agent.md 11.3 in light and dark, at 100, 150 and 200 percent,
      with the keyboard only, with Narrator and with the largest text size. A notification appears.
      A minimized window whose state changes has the right size when it comes back.
- [ ] **Connect to a server…** (`enroll --clipboard`): the right link, no link, "No", and a
      person without administrator rights who enters the password of somebody else.
- [ ] ICE validation with the Windows SDK; the ADMX in the Group Policy editor and in Intune;
      SmartScreen and one virus scanner.

**And on macOS (preview).** `agent-macos` proves the rest on macOS 15.

- [ ] `networksetup` with the names and languages of a Mac that people use; Wi-Fi, Ethernet
      and USB; another network location; an Intel Mac and the newest macOS.
- [ ] Port 53 beside Internet Sharing; the notice about background items.
- [ ] A restart, sleep and wake; a VPN and iCloud Private Relay beside the agent; `pbpaste`
      behind `sudo`.
- [ ] The archive from a browser and from `curl`: what Gatekeeper says about both programs, and
      whether the steps of `docs/deploy/device-agent.md` are enough.
- [ ] The icon in the menu bar after `install`, and after a login, also with "Reopen windows when
      logging back in": one icon and no window. Two users who are logged in at once: after an
      `install` over an older version the second one can open the application. The name in
      System Settings, Login Items; the menu bar settings of macOS 26, which can hide it.
- [ ] **Kudurru Agent** in the Applications folder, also a second time: the window comes to the
      front, takes the keyboard, and Command-V works in the field for the removal code. Light
      and dark, VoiceOver.
- [ ] **Connect to a server…**: the question for the password names the agent, the link comes
      from the clipboard, the question about the server is in front, "No" and Escape change
      nothing, and a wrong link shows its error.
- [ ] An `install` over an older version while the window is open (App Management may ask), and
      `uninstall`: icon, application, link and login item are gone.

**Real machines, before a platform leaves preview** (device-agent.md 16.3). This holds for Linux as
well: containers and virtual machines have proven it, no laptop has.

- [ ] A laptop: sleep and wake, a reboot in an open and in a closed group, a power cut.
- [ ] A real home router with a forwarded port; a Wi-Fi with a sign-in page; a phone hotspot
      with IPv6 only.
- [ ] WireGuard, OpenVPN, Tailscale and one corporate VPN, started before and after the agent.
- [ ] A domain-joined Windows machine, one with Hyper-V, WSL and Docker Desktop, and one with
      another endpoint security program; an installation through device management.
- [ ] A Fedora machine with SELinux in enforcing mode; one arm64 machine.
- [ ] A Kubernetes cluster with an ingress controller and `agentIngress`; a rolling upgrade
      of a cluster while an agent is connected.

## 4. Promote and publish

- [ ] Release candidate: open a pull request from `main` into
      `release-candidate`, wait for `promotion` and CI, merge it with a merge
      commit. `release-candidate.yml` tags `v<VERSION>-rc.<N>`.
- [ ] Release: once the candidate passed section 3, open a pull request from
      `release-candidate` into `release` and merge it with a merge commit.
      `release.yml` tags `v<VERSION>`.
- [ ] `publish.yml` runs for the tag: `make test`, `make helm-check`, then
      `goreleaser release --clean` (its before hook builds the dashboard
      bundle into dashboard/dist), which makes a draft of the GitHub release with archives,
      deb/rpm/apk, `checksums.txt` (cosign keyless signature and
      certificate), SBOMs, `crds.yaml` and `install.yaml`, and pushes the ko
      images, built on `ghcr.io/robertherbaugh/kudurru-base:<version>` and
      `<version>-debug` (images/base, pushed and signed first and pinned by
      digest: the writable `/var/lib/kudurru` and `/run/kudurru`, D154;
      `hack/volume-check.sh` runs on the result), `ghcr.io/robertherbaugh/kudurru:<version>` and `<version>-debug`
      (linux/amd64, linux/arm64), plus `latest` and `latest-debug` for a
      release. Build provenance is attested for the
      archives, packages and checksums (public repository only, below).
- [ ] publish.yml's `test` jobs run `make test` on the tag, in the same parts
      as CI, and its `checks` job runs `make helm-check` (all with a read-only
      token and no Go cache) before the `release` job starts.
      A release does not repeat the tests: `release.yml` has just checked that
      its tree is the candidate's and that the candidate's run succeeded, so
      the `test` jobs pass with a notice (D456). A publish by hand, and a
      re-run of all jobs of `release`, run them.
      The tools are pinned: goreleaser v2.18.3, helm v4.3.0, cosign v2.6.5,
      syft v1.54.1 (goreleaser's SBOMs; the runner image has none), and
      every action by commit SHA (Dependabot, `.github/dependabot.yml`;
      `TestWorkflowActionsPinned`). While the repository is public, every
      image gets SLSA build provenance pushed next to it (`gh attestation
      verify oci://<image>@<digest> --owner robertherbaugh`); a private
      repository skips those steps, because artifact attestations there
      need GitHub Enterprise Cloud. The Dockerfile-built images (base,
      -hostnetwork, supervisors) also carry a BuildKit SBOM attestation, the
      ko images goreleaser's SPDX SBOM.
- [ ] The workflow packages both charts with `--version <version>
      --app-version <version>`, pushes them to
      `oci://ghcr.io/robertherbaugh/charts` and cosign-signs each chart digest.
- [ ] The `supervisor-images` job (after `release`) builds and pushes
      `ghcr.io/robertherbaugh/kudurru-dnsdist:2.1.4-k<version>` and
      `ghcr.io/robertherbaugh/kudurru-keepalived:2.4.3-k<version>` from
      `images/dnsdist` and `images/keepalived` with
      `KUDURRU_IMAGE=ghcr.io/robertherbaugh/kudurru:<version>` for
      linux/amd64 and linux/arm64, each natively on an x64 or arm64 runner
      and pushed by digest; `supervisor-manifests` joins the two platforms
      into the tagged index and cosign-signs its digest (the program
      versions come from the dnsdist FROM line and the keepalived ARG;
      `TestSupervisorVersions` checks the chart's defaults against them).
      Check all four builds and both manifest jobs succeeded; the image READMEs carry the GPL notices
      and source offer.
- [ ] The `hostnetwork-image` job (after `release`) builds and pushes
      `ghcr.io/robertherbaugh/kudurru:<version>-hostnetwork` (and
      `latest-hostnetwork` for a release) from `images/hostnetwork` with
      `KUDURRU_IMAGE=ghcr.io/robertherbaugh/kudurru:<version>`: the ko
      image's binary with `cap_net_bind_service=+ep`, for the chart's
      `hostNetwork.enabled`. It cosign-signs the digest.
- [ ] `agent-installers` adds the Windows installers to the draft, and
      `publish-release`, after the installers and all image jobs, publishes it
      (`hack/publish-release.sh`, which refuses a draft with missing files).
      Releases are immutable: nothing can be added or replaced afterward. When
      a job before it fails, the release stays a draft; re-run the failed jobs.
- [ ] Candidates only: the `scan` job (after the image jobs) runs Trivy on
      the images just pushed, pulled from ghcr.io
      (`make trivy-published PUBLISHED_TAG=v<VERSION>-rc.<N>`): kudurru,
      -debug, -hostnetwork and both supervisor images. A finding fails the
      run. A release ships its candidate's tree, so its publish does not
      scan again; `released-version-scan.yml` rescans the latest release (its
      tag's checkout and its images) every day.

A release refuses a candidate whose publish did not finish or whose scan
found something: promotion.yml (on the pull request into `release`) and
release.yml (before tagging) run `hack/candidate-published.sh
v<VERSION>-rc.<N>`, which needs the candidate's GitHub pre-release with
`checksums.txt` and a successful `release-candidate` run for the
candidate's commit. Re-run the failed jobs of that run (a hand-run
publish.yml does not change its result), or, for a scan finding, fix it on
`main` and cut a new candidate.

## 5. Verify what was published

- [ ] Checksums: for a final release, run `cosign verify-blob --certificate checksums.txt.pem
      --signature checksums.txt.sig --certificate-identity
      'https://github.com/robertherbaugh/kudurru/.github/workflows/publish.yml@refs/heads/release'
      --certificate-oidc-issuer https://token.actions.githubusercontent.com
      checksums.txt`, then `sha256sum -c checksums.txt` on the downloaded
      artifacts. For an `-rc.<N>` pre-release, use `refs/heads/release-candidate`
      in the identity instead. Use the exact workflow and branch identity for
      the artifact being verified.
- [ ] Installers of the agent: `checksums-installers.txt` has its own signature and
      certificate, made by another workflow. Use the identity
      `https://github.com/robertherbaugh/kudurru/.github/workflows/agent-installers.yml@refs/heads/release`
      (`release-candidate` for a candidate) with `checksums-installers.txt.pem` and
      `checksums-installers.txt.sig`. Then run the command that the dashboard shows after
      "Add device": it names a file that must exist in this release.
- [ ] Images: `cosign verify ghcr.io/robertherbaugh/kudurru:<version>` with the
      same identity flags (`publish.yml` already ran this for both ko
      images: `docker_signs` with `artifacts: manifests` signs the ko index
      digests), and `docker run --rm
      ghcr.io/robertherbaugh/kudurru:<version> version` prints `<version>`.
- [ ] Charts: `helm pull oci://ghcr.io/robertherbaugh/charts/kudurru --version
      <version>` and `cosign verify` on the chart reference; `helm install` on
      the kind cluster from section 3.
- [ ] CRDs: `kubectl apply --server-side -f crds.yaml` from the release assets.
- [ ] Packages: verify the release checksums and repeat the section 3 lifecycle
      with the published packages on disposable guests; retain their exact
      hashes separately. The `packages` workflow tests unsigned snapshots,
      not the published artifacts.
- [ ] Match the published asset and executable SHA256 to the
      [artifact-bound manual acceptance records](milestones/v0.2/manual-acceptance.md).
      If the bytes differ, verify the published bytes and repeat the affected
      artifact checks; do not carry over approval from a different artifact.
      Synthetic expiry/grace results identify test source, not tested release bytes.

## 6. After the release

- [ ] Announce with the CHANGELOG section and the known gaps.
- [ ] For a release candidate: collect issues, fix on `main`, merge `main`
      into `release-candidate` again for the next `-rc.<N>`, or promote the
      candidate to `release`. For the release: run
      `python3 hack/sync-version.py --version <next-version>` on `main` and
      review the synchronized files and new changelog heading;
      the next promotion into `release-candidate` fails until `VERSION` is
      bumped.
