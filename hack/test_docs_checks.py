#!/usr/bin/env python3
"""Tests of docs-lint.py and docs-commands.py: the mistakes that they must find."""
import importlib.util
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent


def load(name):
    spec = importlib.util.spec_from_file_location(name.replace("-", "_"), HERE / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


commands, lint = load("docs-commands"), load("docs-lint")


def page_errors(body):
    with tempfile.TemporaryDirectory() as d:
        page = Path(d) / "page.md"
        page.write_text(f"# Page\n\n{body}\n", encoding="utf-8")
        checker = commands.Checker()
        checker.page(page)
        return checker.errors


def yaml_errors(body):
    return page_errors(f"```yaml\n{body}\n```")


class YAMLBlocks(unittest.TestCase):
    def assert_error(self, body, *names):
        errors = yaml_errors(body)
        self.assertEqual(1, len(errors), errors)
        for name in names:
            self.assertIn(name, errors[0])

    def test_unknown_top_level_key(self):
        self.assert_error("upstreamz:\n  groups:\n    default: { mode: recursive }", "upstreamz")
        self.assert_error("upstreams: {}\nbogus: 1", "bogus")

    def test_unknown_field_of_a_list_item(self):
        self.assert_error("tsigKeys:\n  - name: a\n    algoritm: x\n    bogus: y", "algoritm", "bogus")
        self.assert_error("tsigKeys:\n  - {name: a, algoritm: x}", "algoritm")
        self.assert_error("tsigKeys: [{name: a, algoritm: x}]", "algoritm")

    def test_unknown_nested_field(self):
        self.assert_error("rbac:\n  bindings:\n    - role: admin\n      subjects: [{kind: User, nam: x}]", "nam")
        self.assert_error("querylog:\n  sinks:\n    - name: a\n      loki: {passwordRef: {fil: /x}}", "fil")

    def test_unknown_field_of_a_map_value(self):
        self.assert_error("upstreams:\n  groups:\n    default: { mod: recursive }", "mod")

    def test_parts_of_files(self):
        self.assert_error("failoverServers:\n  - {nodeId: a, address: 192.0.2.1}", "nodeId")
        self.assert_error("spec:\n  webhook:\n    endpont: https://example.com", "endpont")

    def test_correct_blocks(self):
        for body in (
            "tsigKeys:\n  - name: a\n    algorithm: hmac-sha256\n    secretFile: /run/a",
            "rbac:\n  bindings:\n    - role: admin\n      subjects:\n        - {kind: User, name: x}",
            'upstreams:\n  groups:\n    default: {servers: ["1.1.1.1:53"], timeout: 2s}\n'
            '  conditional: { "[/lan/1.168.192.in-addr.arpa/]": default }',
            "failoverServers:\n  - {nodeID: a, address: 192.0.2.1}",
            "tracing:\n  headers: {X-Scope-OrgID: home}",
        ):
            self.assertEqual([], yaml_errors(body), body)


class AgentCommands(unittest.TestCase):
    """`kudurru-agent` has its own reference, agent-cli.md."""

    def test_mistakes(self):
        for command, name in {
            "sudo kudurru-agent enrol -": "enrol",
            "kudurru-agent status --bundle a.zip": "--bundle",
            "sudo /opt/kudurru-agent/bin/kudurru-agent uninstall now": "now",
            "sudo kudurru-agent restore --code": "--code",
        }.items():
            errors = page_errors(f"```sh\n{command}\n```")
            self.assertEqual(1, len(errors), (command, errors))
            self.assertIn(name, errors[0])
        self.assertIn("--forever", page_errors("Run `kudurru-agent pause --forever`.")[0])

    def test_correct_commands(self):
        for command in (
            "sudo kudurru-agent enroll - --replace",
            "sudo kudurru-agent enroll @link.txt --yes --name reception",
            "kudurru-agent pause 5 --code 7GUGX-TWQQM",
            "sudo '/Library/Kudurru Agent/kudurru-agent' uninstall",
            "sudo systemctl start kudurru-agent",
        ):
            self.assertEqual([], page_errors(f"```sh\n{command}\n```"), command)


class Redirects(unittest.TestCase):
    def errors(self, line):
        with tempfile.TemporaryDirectory() as d:
            path = Path(d) / "_redirects"
            path.write_text(line + "\n", encoding="utf-8")
            linter = lint.Linter(False)
            linter.check_redirects(path)
            return linter.errors

    def test_target(self):
        self.assertEqual([], self.errors("/old/ /deploy/integrations/#grant-the-credentials 301"))
        self.assertIn("anchor not found", self.errors("/old/ /deploy/integrations/#no-such-heading 301")[0])
        self.assertIn("not in nav.yaml", self.errors("/old/ /deploy/no-such-page/ 301")[0])


if __name__ == "__main__":
    unittest.main()
