#!/usr/bin/env python3
"""Checks the commands, settings and names in the published documentation.

    python3 hack/docs-commands.py                 # every hand-written page
    python3 hack/docs-commands.py docs/deploy     # only these files or directories

The generated references (docs-site/content/reference, `make docs-gen`) say
what exists, and this program compares the pages with them:

- each `kudurru` and `kudurru-agent` command, in a code block or in the text:
  the subcommand, its flags, and the number of arguments;
- `make` targets, and `--set` keys and YAML blocks of the Helm chart;
- YAML blocks of kudurru.yaml (settings, and the fields of their list and map
  items) and of kudurru objects (CRD fields). A block with an unknown
  top-level key is an error; FRAGMENTS and OTHER_PROGRAMS list the exceptions;
- KUDURRU_* environment variables, `/api/v1` routes, and paths of files in
  the repository;
- the shell syntax of each `sh` block (`bash -n`).

It does not run the commands. Standard library only.
"""
import re
import shlex
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
REF = ROOT / "docs-site" / "content" / "reference"
PAGES = [ROOT / "docs", ROOT / "docs-site" / "content"]

FENCE_RE = re.compile(r"^([ \t]*)(`{3,}|~{3,})([\w-]*)[^\n]*\n(.*?)^[ \t]*\2[ \t]*$", re.S | re.M)
SHELL = {"sh", "bash", "shell", "console"}
# A block that shows only a part of kudurru.yaml, and the section it belongs to.
FRAGMENTS = {"failoverServers": "dhcp"}
# Top-level keys, or keys of a `spec:` part, of files that are not kudurru's.
OTHER_PROGRAMS = {"services", "scrape_configs", "spec.containers"}
SEPARATORS = {"|", "||", "&&", ";", "&", "(", ")", "|&"}


def pages(args):
    out = []
    for p in [Path(a).resolve() for a in args] or PAGES:
        out += [p] if p.is_file() else sorted(p.rglob("*.md"))
    return [p for p in out if REF not in p.parents]


# --- what exists -----------------------------------------------------------


class Command:
    def __init__(self, path):
        self.path, self.flags, self.short, self.usage = path, {}, {}, ""


def load_cli(program, page):
    """The command tree from the reference page of a program (cli.md,
    agent-cli.md): {("cluster", "join"): Command}."""
    text = (REF / page).read_text(encoding="utf-8")
    root = Command(())
    commands, current, block, aliases = {(): root}, root, None, {}
    for line in text.splitlines():
        m = re.match(rf"^#{{2,6}} ({program} .+|Global flags)$", line)
        if m and block is None:
            path = () if m.group(1) == "Global flags" else tuple(m.group(1).split()[1:])
            current = commands.setdefault(path, Command(path))
            continue
        if line.startswith("```"):
            block = None if block is not None else line[3:]
            continue
        if line.startswith("Aliases: ") and block is None:
            for a in re.findall(r"`([^`]+)`", line):
                aliases[current.path[:-1] + (a,)] = current.path
            continue
        if block == "text" and not current.usage and current.path and line.startswith(f"{program} " + " ".join(current.path)):
            current.usage = line
        f = re.match(r"^ {2,8}(?:-(\w), )?--([\w-]+)(\[=[^\]]*\])?(?: (\S+))?", line)
        if f and block is not None:
            current.flags[f.group(2)] = f.group(4) is not None  # the flag takes a value
            if f.group(1):
                current.short[f.group(1)] = f.group(2)
    root.flags.setdefault("help", False)
    root.short.setdefault("h", "help")
    # Commands that cobra adds or that the reference folds into their parent.
    commands.setdefault(("help",), Command(("help",)))
    return commands, aliases


def split_flow(text, separator):
    """Splits at a separator that is outside quotes, brackets and braces."""
    out, depth, quote, current = [], 0, None, ""
    for c in text:
        if quote:
            quote = None if c == quote else quote
        elif c in "\"'":
            quote = c
        elif c in "[{(":
            depth += 1
        elif c in "]})":
            depth -= 1
        elif c == separator and depth == 0:
            out.append(current)
            current = ""
            continue
        current += c
    return out + [current]


def flow_paths(path, value):
    """The (path, value) pairs inside a flow value: {a: 1, b: [{c: 2}]}."""
    value, out = value.strip(), []
    if value.startswith("{") and value.endswith("}"):
        for part in split_flow(value[1:-1], ","):
            m = re.match(r"""^\s*("[^"]*"|'[^']*'|[^\s:"']+)\s*:(?:\s+(.*)|$)""", part, re.S)
            if m:
                key = f"{path}.{m.group(1).strip(chr(34) + chr(39)).replace('.', '·')}".lstrip(".")
                out.append((key, (m.group(2) or "").strip()))
                out += flow_paths(key, m.group(2) or "")
    elif value.startswith("[") and value.endswith("]"):
        for part in split_flow(value[1:-1], ","):
            out += flow_paths(path + "[]", part)
    return out


def yaml_paths(text):
    """Key paths of a YAML document; list items add '[]', and a dot inside a
    key is '·'. Returns (path, value) pairs. Enough for the examples in the
    documentation."""
    out, stack, literal = [], [], None
    for raw in text.splitlines():
        if not raw.strip() or raw.strip().startswith("#"):
            continue
        indent = len(raw) - len(raw.lstrip(" "))
        if literal is not None:
            if indent > literal:
                continue
            literal = None
        body = raw.strip()
        if body in ("---", "..."):
            stack = []
            out.append((None, None))
            continue
        while body.startswith("- ") or body == "-":
            stack = [s for s in stack if s[0] < indent or (s[0] == indent and s[1] != "[]" and not s[2])]
            stack.append((indent, "[]", True))
            rest = body[1:]
            indent += 1 + len(rest) - len(rest.lstrip(" "))
            body = rest.strip()
            if not body:
                break
        if body.startswith(("{", "[")):
            path = ".".join(s[1] for s in stack if s[0] < indent).replace(".[]", "[]")
            out += flow_paths(path, re.sub(r"\s+#.*$", "", body))
            continue
        m = re.match(r"""^("[^"]+"|'[^']+'|[^\s:{\[#"'][^:#]*?)\s*:(?:\s+(.*))?$""", body)
        if not m:
            continue
        stack = [s for s in stack if s[0] < indent]
        key, value = m.group(1).strip("\"'").replace(".", "·"), (m.group(2) or "").strip()
        stack.append((indent, key, False))
        value = re.sub(r"\s+#.*$", "", value)
        path = ".".join(s[1] for s in stack).replace(".[]", "[]")
        out.append((path, value))
        if re.match(r"^[|>][+-]?\d*$", value):
            literal = indent
        out += flow_paths(path, value)
    return out


def item_type(text):
    """The type in the notation of the settings reference (nested() in
    internal/config/shape.go): a dict of fields, ("each", type) for the items
    of a list or the values of a map, "open" when the reference lists no
    fields, or "scalar"."""
    text = text.strip()
    if text.startswith("{"):
        fields = {}
        for part in split_flow(text[1:text.rindex("}")], ";"):
            name, _, kind = part.partition(":")
            fields[name.replace("(required)", "").strip()] = item_type(kind)
        return fields
    m = re.match(r"^(?:list of|map of \S+ to) (.*)$", text, re.S)
    if m:
        return ("each", item_type(m.group(1)))
    return "open" if re.match(r"^(object|list|map)\b", text) else "scalar"


def has_field(kind, rest):
    """Whether the keys `rest` exist in a value of this type."""
    if not rest or kind == "open":
        return True
    if isinstance(kind, dict):
        return rest[0] in kind and has_field(kind[rest[0]], rest[1:])
    return kind != "scalar" and has_field(kind[1], rest[1:])


def load_settings():
    """The type of each setting, and the type of its list items or map values."""
    kinds, text = {}, (REF / "configuration.md").read_text(encoding="utf-8")
    for key, kind in re.findall(r'<a id="[^"]+"></a>`([^`]+)` \| `([^`]+)`', text):
        kinds[key] = kind
    members = {}
    for line in text.splitlines():
        m = re.match(r'\| <a id="[^"]+"></a>`([^`]+)`.*?<br>Allowed: (?:keys: [^;]*; )?(?:items|values): (.*?)\.<br>', line)
        if m:
            members[m.group(1)] = ("each", item_type(m.group(2)))
    return kinds, members


def load_values():
    text = (ROOT / "deploy/helm/kudurru/values.yaml").read_text(encoding="utf-8")
    # A commented example of a value counts: "# key: value" below a real key.
    values = {p: v for p, v in yaml_paths(text) if p}
    return values, text


def load_crds():
    kinds = {}
    for f in (REF / "crds").glob("*.md"):
        text = f.read_text(encoding="utf-8")
        m = re.search(r"^\| Kind \| `(\w+)` \|", text, re.M)
        if m:
            fields = dict(re.findall(r"^\| `((?:spec|status|data)[^`]*)` \| `([^`]+)`", text, re.M))
            kinds[m.group(1)] = fields
    return kinds


def load_routes():
    text = (REF / "api/endpoints.md").read_text(encoding="utf-8")
    return [(m, re.sub(r"\{[^}]+\}", "{}", p)) for m, p in re.findall(r"^\| (\w+) \| `(/[^`]+)`", text, re.M)]


def git(*args):
    return subprocess.run(["git", *args], cwd=ROOT, capture_output=True, text=True, check=False).stdout


class Checker:
    def __init__(self):
        self.errors, self.count, self.others = [], 0, 0
        self.cli = {"kudurru": load_cli("kudurru", "cli.md"), "kudurru-agent": load_cli("kudurru-agent", "agent-cli.md")}
        self.settings, self.members = load_settings()
        self.values, self.values_text = load_values()
        self.crds = load_crds()
        self.routes = load_routes()
        self.make = set(re.findall(r"^([A-Za-z][\w-]*(?: [\w-]+)*)\s*:(?!=)", (ROOT / "Makefile").read_text(), re.M))
        self.make = {t for group in self.make for t in group.split()}
        self.files = set(git("ls-files", "--cached", "--others", "--exclude-standard").split("\n"))
        self.dirs = {str(d) for f in self.files if f for d in Path(f).parents}
        found = git("grep", "-ohE", "KUDURRU_[A-Z0-9_]+[A-Z0-9]", "--", ":!docs", ":!docs-site", ":!dev-docs", ":!CHANGELOG.md")
        self.env = set(found.split())
        for k in self.settings:
            name = "KUDURRU_" + k.replace(".", "__").upper()
            self.env |= {name, name + "_FILE"}

    def err(self, page, line, message):
        try:
            page = page.relative_to(ROOT)
        except ValueError:
            pass
        self.errors.append(f"{page}:{line}: {message}")

    # --- commands ---

    def program(self, name, words, inline):
        """The first problem in the words after the program `name`, or None."""
        commands, aliases = self.cli[name]
        path, rest = (), list(words)
        flags, short = dict(commands[()].flags), dict(commands[()].short)
        positional, i, ended = [], 0, False
        while i < len(rest):
            w = rest[i]
            i += 1
            if w == "--" and not ended:
                ended = True
                continue
            if not ended and w.startswith("--"):
                flag, eq, _ = w[2:].partition("=")
                if flag not in flags:
                    return f"`{name} {' '.join(path)}` has no flag --{flag}"
                if flags[flag] and not eq:
                    if i >= len(rest) and not inline:
                        return f"flag --{flag} needs a value"
                    i += 1
                continue
            if not ended and re.match(r"^-\w", w):
                flag = short.get(w[1])
                if flag is None:
                    return f"`{name} {' '.join(path)}` has no flag -{w[1]}"
                if flags[flag] and len(w) == 2:
                    i += 1
                continue
            nxt = path + (w,)
            nxt = aliases.get(nxt, nxt)
            if not positional and nxt in commands:
                path = nxt
                flags.update(commands[path].flags)
                short.update(commands[path].short)
                continue
            positional.append(w)
        if path == ("help",):
            return None
        command = commands[path]
        has_children = any(len(p) == len(path) + 1 and p[: len(path)] == path for p in commands)
        if positional and (not path or (has_children and not re.search(r"[<\[]|\||[A-Z]{2,}", command.usage.replace("[flags]", "")))):
            if positional[0] in ("...", "…"):
                return None
            return f"no command `{name} {' '.join(path + (positional[0],))}`"
        if inline or not command.usage:
            return None
        spec = command.usage.split(" ".join((name,) + path), 1)[1]
        spec = re.sub(r"\[flags\]", "", spec)
        spec = re.sub(r"\[[^\]]*--[^\]]*\]|--[\w-]+ \S+", "", spec).strip()
        if not spec and positional:
            return f"`{name} {' '.join(path)}` takes no argument: {positional[0]!r}"
        need = re.sub(r"\[[^\]]*\]", "", spec)
        if re.match(r"^<[^>|]+>", need) and "|" not in need and not positional:
            return f"`{name} {' '.join(path)}` needs an argument: {spec}"
        return None

    def shell_words(self, line):
        lexer = shlex.shlex(line, posix=True, punctuation_chars="();<>|&")
        lexer.whitespace_split = True
        lexer.commenters = "#"
        return list(lexer)

    def simple_commands(self, line):
        """Splits a shell line at |, && and ; and drops redirections."""
        try:
            words = self.shell_words(line)
        except ValueError:
            return
        current, skip = [], False
        for w in words:
            if skip:
                skip = False
                continue
            if w in SEPARATORS:
                if current:
                    yield current
                current = []
            elif re.match(r"^[<>]+&?$", w):
                if current and re.match(r"^\d$", current[-1]):
                    current.pop()
                skip = True
            else:
                current.append(w)
        if current:
            yield current

    def command_line(self, page, line, text, inline=False):
        for words in self.simple_commands(text):
            while words and (re.match(r"^\w+=", words[0]) or words[0] in ("sudo", "exec", "time", "env")):
                words = words[1:]
            if not words:
                continue
            for i, w in enumerate(words):
                if re.match(r"^((/usr/(local/)?)?s?bin/|\./)?kudurru$", w):
                    after = words[i + 1:]
                    before = words[i - 1] if i else ""
                    # A container, a user, a release or an image name, not the program.
                    if before in ("-u", "-n", "-c", "--name", "--user", "--group", "-g", "--container", "--network", "-r", "--release"):
                        continue
                    if after and after[0] == "kudurru":
                        continue
                    if i and words[0] in ("docker", "podman") and "exec" not in words and "run" not in words:
                        continue
                    if i and words[0] in ("helm", "systemctl", "journalctl", "chown", "install", "useradd", "chgrp", "sed", "grep", "ls", "cd", "mkdir", "cosign", "apt", "dnf", "apk", "tar", "cp", "rm", "cat"):
                        continue
                    if i and words[0] == "kubectl" and before != "--":
                        continue
                    self.count += 1
                    problem = self.program("kudurru", after, inline)
                    if problem:
                        self.err(page, line, problem)
                    break
                if words[0] in ("docker", "podman") and re.search(r"/kudurru:[\w.$<>{}-]+$", w) and "run" in words:
                    self.count += 1
                    problem = self.program("kudurru", words[i + 1:], inline)
                    if problem:
                        self.err(page, line, problem)
                    break
            if re.search(r"(^|/)kudurru-agent$", words[0]):
                self.count += 1
                problem = self.program("kudurru-agent", words[1:], inline)
                if problem:
                    self.err(page, line, problem)
            if words[0] == "make":
                self.count += 1
                for w in words[1:]:
                    if not w.startswith("-") and "=" not in w and w not in self.make and not re.search(r"[<.…]", w):
                        self.err(page, line, f"no make target {w!r}")
            if words[0] == "helm" and any("kudurru" in w for w in words) and not any("kudurru-crds" in w for w in words):
                for i, w in enumerate(words):
                    if w in ("--set", "--set-string", "--set-file", "--set-json") and i + 1 < len(words):
                        self.count += 1
                        for key in re.findall(r"(?:^|,)([A-Za-z][^=,]*)=", words[i + 1]):
                            if not self.value_known(re.sub(r"\[\d+\]", "[]", key.replace("\\.", "·"))):
                                self.err(page, line, f"the Helm chart has no value {key!r}")

    # --- YAML ---

    def value_known(self, key):
        """A Helm value: a key of values.yaml, or a member of an open map/list.
        config.node and config.settings hold kudurru.yaml settings."""
        m = re.match(r"^config\.(?:node|settings)\.(.+)$", key)
        if m:
            return self.setting_known(m.group(1).replace("·", "."))
        while key:
            if key in self.values:
                return True
            parent = key.rpartition(".")[0]
            if key.endswith("[]"):
                parent = key[:-2]
            if parent in self.values:
                v = self.values[parent]
                leaf = not any(p.startswith(parent + ".") or p.startswith(parent + "[]") for p in self.values)
                return parent and (v in ("{}", "[]", "", '""') or v.startswith(("{", "["))) and leaf \
                    or re.search(rf"^\s*#\s*-?\s*{re.escape(key.rpartition('.')[2])}:", self.values_text, re.M) is not None
            key = parent
        return False

    def setting_known(self, key):
        if key in self.settings or any(k.startswith(key + ".") for k in self.settings):
            return True
        parts = key.replace("[]", ".[]").split(".")
        for n in range(len(parts) - 1, 0, -1):
            parent = ".".join(parts[:n])
            if parent in self.settings:
                if self.settings[parent] not in ("list", "map", "object"):
                    return False
                return has_field(self.members.get(parent, "open"), parts[n:])
        return False

    def object_unknown(self, kind, paths):
        """The spec fields in paths that this kind does not have."""
        fields, out = self.crds[kind], []
        for p in paths:
            if not p.startswith("spec.") or p in fields:
                continue
            q, open_map = p, False
            while "." in q:
                q = q.rpartition(".")[0]
                t = fields.get(q) or fields.get(re.sub(r"\[\]$", "", q)) or ""
                if t.startswith("map") or (t == "object" and not any(f.startswith(q + ".") for f in fields)):
                    open_map = True
                    break
            if not open_map:
                out.append(p)
        return out

    def yaml_block(self, page, line, text):
        documents, current = [], []
        for path, value in yaml_paths(text):
            if path is None:
                documents.append(current)
                current = []
            else:
                current.append((path, value))
        documents.append(current)
        for doc in documents:
            if not doc:
                continue
            top = {p.split(".")[0].replace("[]", "") for p, _ in doc}
            kind = next((v.strip("\"'") for p, v in doc if p == "kind"), None)
            api = next((v for p, v in doc if p == "apiVersion"), "")
            if kind and "kudurru.io" in api:
                self.count += 1
                if kind not in self.crds:
                    self.err(page, line, f"no kind {kind}")
                    continue
                for p in self.object_unknown(kind, [p for p, _ in doc]):
                    self.err(page, line, f"{kind} has no field {p}")
                continue
            if kind or api or OTHER_PROGRAMS & {p.replace("[]", "") for p, _ in doc}:
                self.others += 1
                continue
            if top == {"spec"}:  # a part of an object: some kind has all the fields
                self.count += 1
                unknown = min((self.object_unknown(k, [p for p, _ in doc]) for k in self.crds), key=len)
                if unknown:
                    self.err(page, line, f"no kind has all these fields; unknown: {', '.join(unknown[:4])}")
                continue
            if len(top) == 1 and top <= FRAGMENTS.keys():
                doc = [(f"{FRAGMENTS[next(iter(top))]}.{p}", v) for p, v in doc]
                top = {p.split(".")[0] for p, _ in doc}
            sections = {k.split(".")[0] for k in self.settings}
            value_top = {k.split(".")[0] for k in self.values}
            self.count += 1
            if top - sections - value_top:
                self.err(page, line, f"no setting or Helm value {', '.join(sorted(top - sections - value_top))}")
                continue
            as_settings = [p for p, _ in doc if not self.setting_known(p)]
            as_values = [p for p, _ in doc if not self.value_known(p)]
            if as_settings and as_values:
                fewer, what = min((as_settings, "setting"), (as_values, "Helm value"), key=lambda x: len(x[0]))
                self.err(page, line, f"no {what} {', '.join(fewer[:4])}")

    # --- text ---

    def names(self, page, text):
        lines = text.split("\n")
        for n, l in enumerate(lines, 1):
            for name in re.findall(r"KUDURRU_[A-Z0-9_]+[A-Z0-9]", l):
                if name not in self.env and not re.search(re.escape(name) + r"(_?[<*…]|_\.\.\.)", l):
                    self.err(page, n, f"no environment variable {name}")
            for m in re.finditer(r"(?:\b(GET|POST|PUT|PATCH|DELETE) )?(?:https?://[^\s/`]+)?(/api/v1/[^\s`\"'?)|,;\\]*)", l):
                method, route = m.group(1), m.group(2).rstrip(".:/")
                if route in ("/api/v1", "/api/v1/docs", "/api/v1/openapi.json") or "*" in route or "{kind}:" in route or "/loki/api" in l or "…" in route or "..." in route:
                    continue
                self.count += 1
                route = re.sub(r"\{[^}/]*(\\\\|$)", "{}", route)
                parts = route.split("/")
                hits = [x for x in self.routes if self.route_match(parts, x[1].split("/"))]
                if not hits:
                    prefix = [x for x in self.routes if x[1].startswith(route + "/")]
                    if not prefix or method:
                        self.err(page, n, f"no API route {route}")
                elif method and method not in {x[0] for x in hits}:
                    self.err(page, n, f"route {route} has no method {method}")
            for path in re.findall(r"`((?:deploy|hack|images|cmd|ee|api|docs|internal)/[\w./-]*\w)/?`", l):
                if path not in self.files and path not in self.dirs and not re.search(r"\.\.\.", path):
                    if re.match(r"^(deploy|ee|api)/[\w-]+$", path):
                        continue  # kubectl's deploy/<name>, an API path
                    self.err(page, n, f"no file {path} in the repository")

    @staticmethod
    def route_match(have, want):
        if len(have) != len(want) and not (want[-1] == "{}" and len(have) > len(want)):
            return False
        return all(w == "{}" or h == w for h, w in zip(have, want))

    def page(self, page):
        text = page.read_text(encoding="utf-8")
        for m in FENCE_RE.finditer(text):
            line = text.count("\n", 0, m.start()) + 2
            lang, body = m.group(3), m.group(4)
            body = "\n".join(l[len(m.group(1)):] if l.startswith(m.group(1)) else l for l in body.split("\n"))
            if lang in SHELL:
                plain = re.sub(r"^\$ ", "", body, flags=re.M)
                check = re.sub(r"<([A-Za-z][\w .-]*)>", r"\1", plain)
                r = subprocess.run(["bash", "-n"], input=check, capture_output=True, text=True, check=False)
                if r.returncode:
                    self.err(page, line, "shell syntax: " + r.stderr.strip().split("\n")[0])
                heredoc, start, buffer = None, 0, ""
                for i, l in enumerate(check.split("\n")):
                    if heredoc:
                        heredoc = None if l.strip() == heredoc else heredoc
                        continue
                    if not buffer:
                        start = i
                    if l.endswith("\\"):
                        buffer += l[:-1] + " "
                        continue
                    buffer += l
                    # A quote that closes on a later line belongs to this command.
                    try:
                        shlex.split(buffer, comments=True)
                    except ValueError:
                        buffer += "\n"
                        continue
                    h = re.search(r"<<-?\s*['\"]?(\w+)", buffer)
                    heredoc = h.group(1) if h else None
                    self.command_line(page, line + start, buffer)
                    buffer = ""
            elif lang in ("yaml", "yml"):
                self.yaml_block(page, line, body)
        prose = FENCE_RE.sub(lambda m: "\n" * m.group(0).count("\n"), text)
        for m in re.finditer(r"`((?:docker exec \S+ )?kudurru [a-z-][^`]*|(?:sudo )?kudurru-agent [a-z-][^`]*|make [a-z][^`]*)`", prose):
            command = re.sub(r"<([^<>]*)>", lambda g: g.group(1).replace(" ", "-").replace("|", "-") or "x", m.group(1).replace("\n", " "))
            self.command_line(page, prose.count("\n", 0, m.start()) + 1, command.replace("\\|", "-"), inline=True)
        self.names(page, text)


def main():
    checker = Checker()
    todo = pages(sys.argv[1:])
    for p in todo:
        checker.page(p)
    for e in checker.errors:
        print(e)
    print(f"{len(todo)} pages, {checker.count} commands, blocks and routes checked, "
          f"{checker.others} YAML documents of other programs not checked, {len(checker.errors)} errors")
    return 1 if checker.errors else 0


if __name__ == "__main__":
    sys.exit(main())
