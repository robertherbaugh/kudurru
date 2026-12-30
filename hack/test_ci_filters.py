"""The gates of the workflows' `changes` jobs: hack/ci-changes.sh and
hack/ci-tested.sh, run against a scratch repository and a stub of `gh`."""

import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


HACK = Path(__file__).resolve().parent


class Repo(unittest.TestCase):
    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.scratch = Path(scratch.name)
        self.repo = self.scratch / "repo"
        self.repo.mkdir()
        (self.scratch / "bin").mkdir()
        identity = {f"GIT_{who}_{what}": "ci@example.invalid" for who in ("AUTHOR", "COMMITTER") for what in ("NAME", "EMAIL")}
        self.env = {
            "PATH": f"{self.scratch / 'bin'}:{os.environ['PATH']}",
            "HOME": str(self.scratch),
            "GIT_CONFIG_NOSYSTEM": "1",
            **identity,
        }
        self.git("init", "-q", "-b", "main")
        self.base = self.commit("README.md")

    def git(self, *args):
        done = subprocess.run(["git", *args], cwd=self.repo, env=self.env, check=True, capture_output=True, text=True)
        return done.stdout.strip()

    def commit(self, *paths):
        for path in paths:
            file = self.repo / path
            file.parent.mkdir(parents=True, exist_ok=True)
            with file.open("a") as f:
                f.write("line\n")
        self.git("add", "-A")
        self.git("commit", "-q", "-m", "change")
        return self.git("rev-parse", "HEAD")

    def outputs(self, script, *args, **env):
        done = subprocess.run(
            [HACK / script, *args], cwd=self.repo, env={**self.env, **env}, check=True, capture_output=True, text=True
        )
        return dict(line.split("=", 1) for line in done.stdout.splitlines())


class ChangesTest(Repo):
    def filters(self, *paths, **env):
        head = self.commit(*paths)
        return self.outputs("ci-changes.sh", "code", "portal", "portal-scan", BASE=self.base, HEAD=head, **env)

    def test_docs_only(self):
        self.assertEqual(self.filters("docs/a.md"), {"code": "false", "portal": "false", "portal-scan": "false"})

    def test_product_code(self):
        self.assertEqual(self.filters("internal/dns/a.go"), {"code": "true", "portal": "false", "portal-scan": "false"})

    def test_go(self):
        for paths, want in {
            ("dashboard/src/a.tsx", "dashboard/bun.lock", "dashboard/e2e/a.spec.ts"): "false",
            ("dashboard/src/b.tsx", "docs/a.md", "website/a.ts", "license-server/a.ts"): "false",
            ("docs/b.md",): "false",
            ("dashboard/embed.go",): "true",
            ("dashboard/src/c.tsx", "internal/dns/a.go"): "true",
            ("api/openapi.yaml",): "true",
            ("Dockerfile",): "true",
            ("go.mod",): "true",
        }.items():
            with self.subTest(paths=paths):
                base = self.git("rev-parse", "HEAD")
                out = self.outputs("ci-changes.sh", "go", BASE=base, HEAD=self.commit(*paths))
                self.assertEqual(out, {"go": want})

    def test_go_in_a_long_list(self):
        paths = [f"a{n:04}/{'long' * 40}.go" for n in range(1500)]
        self.assertEqual(self.outputs("ci-changes.sh", "go", BASE=self.base, HEAD=self.commit(*paths)), {"go": "true"})

    def test_portal(self):
        self.assertEqual(self.filters("license-server/a.ts"), {"code": "false", "portal": "true", "portal-scan": "true"})

    def test_agent(self):
        for path, want in {
            "ee/agent/engine/engine.go": "true",
            "internal/deviceproto/config.go": "true",
            "hack/agent-linux-e2e.sh": "true",
            ".github/workflows/agent.yml": "true",
            "go.sum": "true",
            "ee/devices/enroll.go": "false",
            "internal/dnsserver/server.go": "false",
            "docs/guide/devices/README.md": "false",
        }.items():
            with self.subTest(path=path):
                base = self.git("rev-parse", "HEAD")
                out = self.outputs("ci-changes.sh", "agent", BASE=base, HEAD=self.commit(path))
                self.assertEqual(out, {"agent": want})

    def test_a_change_to_the_filters_runs_everything(self):
        self.assertEqual(set(self.filters("hack/ci-changes.sh").values()), {"true"})

    def test_an_unknown_base_runs_everything(self):
        self.assertEqual(set(self.outputs("ci-changes.sh", "code", "portal", BASE="", HEAD="HEAD").values()), {"true"})

    def test_the_daily_suites_follow_their_own_files(self):
        suites = ("fuzz", "postgres", "kind", "packages", "interop")
        for path, due in {
            "internal/dns/a.go": set(),
            "internal/zone/testdata/fuzz/FuzzImportBIND/a": {"fuzz"},
            "internal/central/migrations/2.sql": {"postgres"},
            "deploy/helm/kudurru/values.yaml": {"kind"},
            "deploy/systemd/postinstall.sh": {"packages"},
            "ee/agent/packaging/linux/postinstall.sh": {"packages"},
            "ee/agent/engine/engine.go": set(),
            "test/interop/named_test.go": {"interop"},
            ".github/workflows/ci.yml": {"fuzz", "postgres"},
        }.items():
            with self.subTest(path=path):
                base = self.git("rev-parse", "HEAD")
                out = self.outputs("ci-changes.sh", *suites, BASE=base, HEAD=self.commit(path))
                self.assertEqual({f for f in suites if out[f] == "true"}, due)

    def test_fuzz_targets_anywhere_run_fuzz(self):
        target = self.repo / "internal/zone/bind_test.go"
        target.parent.mkdir(parents=True)
        target.write_text("package zone\n\nfunc FuzzImportBIND(f *testing.F) {}\n")
        added = self.commit("README.md")
        for paths, want in {
            ("internal/zone/bind_test.go",): "true",
            ("internal/zone/other_test.go", "internal/zone/bind.go"): "false",
        }.items():
            with self.subTest(paths=paths):
                base = self.git("rev-parse", "HEAD")
                self.assertEqual(self.outputs("ci-changes.sh", "fuzz", BASE=base, HEAD=self.commit(*paths)), {"fuzz": want})
        self.assertEqual(self.outputs("ci-changes.sh", "fuzz", BASE=self.base, HEAD=added), {"fuzz": "true"})

    def test_a_stacked_pull_request_counts_the_branch_below(self):
        self.git("checkout", "-q", "-b", "below")
        below = self.commit("internal/dns/a.go")
        head = self.commit("docs/a.md")
        event = self.scratch / "event.json"

        def filters(into):
            event.write_text(json.dumps({"pull_request": {
                "base": {"sha": below, "ref": into}, "head": {"sha": head}}}))
            return self.outputs("ci-changes.sh", "go", "portal", "kind",
                                GITHUB_EVENT_NAME="pull_request", GITHUB_EVENT_PATH=str(event))

        self.assertEqual(filters("main"), {"go": "false", "portal": "false", "kind": "false"})
        self.assertEqual(set(filters("below").values()), {"true"})  # no origin/main
        self.git("update-ref", "refs/remotes/origin/main", self.base)
        self.assertEqual(filters("below"), {"go": "true", "portal": "false", "kind": "false"})

    def test_a_promotion_runs_the_daily_suites(self):
        head = self.commit("internal/dns/a.go")
        for into, want in {"main": "false", "release-candidate": "true", "release": "true"}.items():
            with self.subTest(into=into):
                event = self.scratch / "event.json"
                event.write_text(json.dumps({"pull_request": {
                    "base": {"sha": self.base, "ref": into}, "head": {"sha": head}}}))
                out = self.outputs("ci-changes.sh", "fuzz", "kind",
                                   GITHUB_EVENT_NAME="pull_request", GITHUB_EVENT_PATH=str(event))
                self.assertEqual(out, {"fuzz": want, "kind": want})

    def test_a_tested_merge_runs_nothing(self):
        self.assertEqual(set(self.filters("hack/ci-changes.sh", "main.go", TESTED="true").values()), {"false"})

    def test_an_untested_merge_is_filtered(self):
        self.assertEqual(self.filters("main.go", TESTED="false")["code"], "true")


class Merges(Repo):
    def setUp(self):
        super().setUp()
        self.git("checkout", "-q", "-b", "feature")
        self.head = self.commit("main.go")
        self.git("checkout", "-q", "main")

    def merge(self):
        self.git("merge", "-q", "--no-ff", "-m", "merge", "feature")

    def runs(self, *conclusions, status=0, created="2100-01-01T00:00:00Z"):
        """Stub gh: the runs of the pull request's head, oldest first."""
        listed = [{"run_number": n, "conclusion": c, "created_at": created} for n, c in enumerate(conclusions)]
        (self.scratch / "runs.json").write_text(json.dumps({"workflow_runs": listed[::-1]}))
        gh = self.scratch / "bin/gh"
        gh.write_text(
            "#!/usr/bin/env bash\n"
            f'case "$*" in *"/workflows/ci.yml/runs"*"head_sha={self.head}"*"event=pull_request"*) ;; *) exit 9 ;; esac\n'
            f'jq -r "${{@: -1}}" {self.scratch}/runs.json\n'
            f"exit {status}\n"
        )
        gh.chmod(0o755)


class TestedTest(Merges):
    def tested(self, event="push", ref="refs/heads/main"):
        env = {"GITHUB_EVENT_NAME": event, "GITHUB_REF": ref, "GITHUB_REPOSITORY": "o/r"}
        return self.outputs("ci-tested.sh", "ci.yml", **env)["tested"]

    def test_passed_on_the_same_tree(self):
        self.merge()
        self.runs("success")
        self.assertEqual(self.tested(), "true")

    def test_the_latest_run_counts(self):
        self.merge()
        self.runs("failure", "success")
        self.assertEqual(self.tested(), "true")
        for last in ("failure", "cancelled", None):
            with self.subTest(last=last):
                self.runs("success", last)
                self.assertEqual(self.tested(), "false")

    def test_no_run(self):
        self.merge()
        self.runs()
        self.assertEqual(self.tested(), "false")

    def test_an_api_error(self):
        self.merge()
        self.runs("success", status=1)
        self.assertEqual(self.tested(), "false")

    def test_a_branch_behind_main(self):
        self.commit("other.go")
        self.merge()
        self.runs("success")
        self.assertEqual(self.tested(), "false")

    def test_a_merge_that_changed_the_tree(self):
        self.git("merge", "-q", "--no-ff", "--no-commit", "feature")
        self.commit("extra.go")
        self.assertEqual(len(self.git("show", "-s", "--format=%P").split()), 2)
        self.runs("success")
        self.assertEqual(self.tested(), "false")

    def test_a_squash_merge(self):
        self.git("merge", "-q", "--squash", "feature")
        self.git("commit", "-q", "-m", "squash")
        self.runs("success")
        self.assertEqual(self.tested(), "false")

    def test_other_events(self):
        self.merge()
        self.runs("success")
        self.assertEqual(self.tested(event="schedule"), "false")
        self.assertEqual(self.tested(event="pull_request"), "false")
        self.assertEqual(self.tested(ref="refs/tags/v1.0.0"), "false")


class PromotionTest(Merges):
    """main -> release-candidate -> release, each a pull request with a merge
    commit. HEAD is the merge that GitHub makes of the open one."""

    FILTERS = ("code", "go", "fuzz", "postgres")

    def setUp(self):
        super().setUp()
        for branch in ("release-candidate", "release"):
            self.git("branch", branch)

    def promote(self, source, into):
        """Merge source into the branch; its pull request's head is self.head."""
        self.head = self.git("rev-parse", source)
        self.git("checkout", "-q", into)
        self.git("merge", "-q", "--no-ff", "-m", "promote", source)

    def feature(self, *paths):
        """A pull request that is up to date with main, merged into main."""
        self.git("checkout", "-q", "-B", "feature", "main")
        self.head = self.commit(*paths)
        self.git("checkout", "-q", "main")
        self.merge()

    def open(self, source, into):
        """Check out GitHub's merge of the open pull request."""
        self.git("checkout", "-q", "--detach", into)
        self.git("merge", "-q", "--no-ff", "-m", "open", source)

    def promotion(self, into, *filters):
        env = {"GITHUB_EVENT_NAME": "pull_request", "GITHUB_REF": "refs/pull/1/merge",
               "GITHUB_BASE_REF": into, "GITHUB_REPOSITORY": "o/r"}
        return self.outputs("ci-tested.sh", "ci.yml", *(filters or self.FILTERS), **env)["tested"]

    def test_into_release_repeats_nothing(self):
        for _ in range(2):  # the second candidate's base is a merge main does not have
            self.feature("internal/a.go")
            self.promote("main", "release-candidate")
            self.open("release-candidate", "release")
            self.runs("success")
            self.assertEqual(self.promotion("release"), "code go fuzz postgres")

    def test_into_release_after_a_docs_only_candidate(self):
        self.feature("internal/a.go")
        self.promote("main", "release-candidate")
        self.feature("docs/a.md")
        self.promote("main", "release-candidate")
        self.open("release-candidate", "release")
        self.runs("success")
        self.assertEqual(self.promotion("release"), "fuzz postgres")

    def test_a_candidate_run_older_than_its_base(self):
        self.feature("internal/a.go")
        self.promote("main", "release-candidate")
        self.feature("internal/b.go")
        self.promote("main", "release-candidate")
        self.open("release-candidate", "release")
        self.runs("success", created="2001-01-01T00:00:00Z")
        self.assertEqual(self.promotion("release"), "false")

    def test_into_release_candidate_still_runs_the_daily_suites(self):
        self.feature("internal/a.go")
        self.open("main", "release-candidate")
        self.runs("success")
        self.assertEqual(self.promotion("release-candidate"), "code go")

    def test_into_release_candidate_runs_what_the_last_merge_skipped(self):
        self.feature("internal/a.go")
        for path, want in {"docs/a.md": "false", "dashboard/src/a.tsx": "code", "test/fuzz/a.go": "code go fuzz"}.items():
            with self.subTest(path=path):
                self.feature(path)
                self.open("main", "release-candidate")
                self.runs("success")
                self.assertEqual(self.promotion("release-candidate"), want)

    def test_a_promotion_that_did_not_pass(self):
        self.feature("internal/a.go")
        self.promote("main", "release-candidate")
        self.open("release-candidate", "release")
        for conclusions, status in ((("success", "failure"), 0), (("success", None), 0), ((), 0), (("success",), 1)):
            with self.subTest(conclusions=conclusions, status=status):
                self.runs(*conclusions, status=status)
                self.assertEqual(self.promotion("release"), "false")

    def test_a_promotion_with_another_tree(self):
        self.feature("internal/a.go")
        self.promote("main", "release-candidate")
        self.git("checkout", "-q", "release")
        self.commit("hotfix.go")
        self.open("release-candidate", "release")
        self.runs("success")
        self.assertEqual(self.promotion("release"), "false")

    def test_a_promotion_of_a_commit_that_is_no_merge(self):
        self.head = self.commit("internal/a.go")
        self.open("main", "release-candidate")
        self.runs("success")
        self.assertEqual(self.promotion("release-candidate"), "false")

    def test_a_stale_feature_branch(self):
        self.commit("other.go")
        self.merge()
        self.open("main", "release-candidate")
        self.runs("success")
        self.assertEqual(self.promotion("release-candidate"), "false")

    def test_no_filters_and_other_bases(self):
        self.feature("internal/a.go")
        self.open("main", "release-candidate")
        self.runs("success")
        env = {"GITHUB_EVENT_NAME": "pull_request", "GITHUB_BASE_REF": "release-candidate", "GITHUB_REPOSITORY": "o/r"}
        self.assertEqual(self.outputs("ci-tested.sh", "ci.yml", **env)["tested"], "false")
        for into in ("main", "below"):
            self.assertEqual(self.promotion(into), "false")

    def test_the_listed_filters_do_not_run(self):
        out = self.outputs("ci-changes.sh", *self.FILTERS, BASE="", HEAD="HEAD", TESTED="code go")
        self.assertEqual(out, {"code": "false", "go": "false", "fuzz": "true", "postgres": "true"})



if __name__ == "__main__":
    unittest.main()
