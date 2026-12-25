#!/usr/bin/env python3
"""Run the race suite, bounding the large command package by test inventory.

A few timing tests of the command package assert their strict bound only
without the race detector, which slows publication about tenfold. They run a
second time, without it, after the race batches (NORACE_TESTS).

The security package includes 4,113 real IAM create/delete cycles. Run it in
its own race process so other packages do not compete for its timeout budget.
Its inventory, race instrumentation and per-process timeout stay unchanged.

CI splits the commands, packages and e2e suites across runners with
--shard=I/N. Every shard takes the same compiled inventory and computes the
same division, heaviest name first onto the lightest shard, by the seconds in
go-test-times.json; a name not listed there counts as its suite's default. The
seconds decide only which runner a test lands on, never whether it runs, so a
stale file makes the shards uneven and nothing else. To refresh it, take the
durations from the log of a run with --verbose.
"""

import argparse
import json
import math
import os
from pathlib import Path
import re
import subprocess
import sys


COMMAND_PACKAGE = "github.com/robertherbaugh/kudurru/cmd/kudurru"
SECURITY_PACKAGE = "github.com/robertherbaugh/kudurru/internal/auth/security"
TEST_NAME = re.compile(r"(?:Test|Example|Fuzz)\w*\Z")
MAX_BATCH_NAMES = 100
SUITES = ("all", "commands", "security", "packages", "e2e")
SHARDED_SUITES = ("commands", "packages", "e2e")
E2E_PACKAGES = ("github.com/robertherbaugh/kudurru/test/e2e",
                "github.com/robertherbaugh/kudurru/test/interop")
TIMES = Path(__file__).with_name("go-test-times.json")
# Command tests whose strict timing assertion is compiled in only without the
# race detector (cmd/kudurru/norace_test.go). Each must be in the inventory.
NORACE_TESTS = ("TestRunServeSQLiteLongApplyKeepsServingDNSAndReads",
                "TestRunServeSQLiteZonesAnswerAcrossCommits",
                "TestRunServeSQLitePrimaryParentAndChildZones",
                "TestRunServeCommandsNotRefusedAsSupersededUnderSteadyUpdates")


def inventory(output, package):
    """Accept names from Go's compiled test discovery, including fuzz seeds."""
    names = []
    passed = False
    for line in output.splitlines():
        event = json.loads(line)
        if event.get("Package") != package:
            continue
        if event.get("Action") == "pass" and "Test" not in event:
            passed = True
        if event.get("Action") != "output":
            continue
        value = event["Output"].rstrip("\n")
        if TEST_NAME.fullmatch(value):
            names.append(value)
        elif not re.fullmatch(r"ok\s+" + re.escape(package) + r"\s+.+", value):
            raise ValueError("unexpected compiled test inventory output")
    if not passed or not names or len(set(names)) != len(names):
        raise ValueError("incomplete, empty or duplicate compiled test inventory")
    return sorted(names)


def batches(names):
    """Spread sorted names across bounded batches; select every name once."""
    if not names or len(set(names)) != len(names):
        raise ValueError("test inventory must be nonempty and unique")
    count = math.ceil(len(names) / MAX_BATCH_NAMES)
    return [names[index::count] for index in range(count)]


def parse_shard(value):
    if not re.fullmatch(r"[1-9][0-9]*/[1-9][0-9]*", value):
        raise ValueError("shard must be I/N with 1 <= I <= N")
    index, count = map(int, value.split("/"))
    if index > count:
        raise ValueError("shard must be I/N with 1 <= I <= N")
    return index, count


def partition(names, count, times, first=0):
    """Divide names over count shards by time; select every name once.

    first is the time shard 1 spends on work that is not in names.
    """
    if not names or len(set(names)) != len(names):
        raise ValueError("test inventory must be nonempty and unique")
    seconds = {name: times["seconds"].get(name, times["default"]) for name in names}
    loads = [first] + [0] * (count - 1)
    shards = [[] for _ in range(count)]
    for name in sorted(names, key=lambda name: (-seconds[name], name)):
        lightest = loads.index(min(loads))
        shards[lightest].append(name)
        loads[lightest] += seconds[name]
    return [sorted(shard) for shard in shards]


def selection(names):
    # Go identifiers contain no regexp metacharacters; anchored whole
    # top-level names also retain every nested subtest and fuzz seed.
    return "-run=^(" + "|".join(names) + ")$"


def execute_e2e(timeout, shard):
    """Run one shard of the end-to-end packages, or all of them.

    The packages run beside each other, as in `make e2e`, so each is divided
    on its own.
    """
    flags = ["go", "test", "-race", "-count=1", "-timeout=" + timeout]
    env = dict(os.environ, CGO_ENABLED="1")
    # Without KUDURRU_E2E the packages list their tests without building the
    # kudurru binary first.
    listing = {key: value for key, value in env.items() if key != "KUDURRU_E2E"}
    times = json.loads(TIMES.read_text())["e2e"]
    seen, packages, names = set(), [], []
    for package in E2E_PACKAGES:
        discovery = subprocess.run(
            [*flags, "-json", "-list=^(Test|Example|Fuzz)", package],
            env=listing, text=True, stdout=subprocess.PIPE, check=True,
        )
        found = inventory(discovery.stdout, package)
        # One -run pattern selects from both packages.
        if both := sorted(seen.intersection(found)):
            raise ValueError("test names in both end-to-end packages: " + ", ".join(both))
        seen.update(found)
        share = partition(found, shard[1], times)[shard[0] - 1] if shard else found
        print(f"{package}: {len(share)} of {len(found)} tests: " + ", ".join(share), flush=True)
        if share:
            packages.append(package)
            names += share
    if not packages:
        raise ValueError("the shard has no end-to-end tests: use fewer shards")
    result = subprocess.run([*flags, "-v", selection(names), *packages],
                            env=dict(env, KUDURRU_E2E="1"), check=False)
    return int(result.returncode != 0)


def execute(patterns, timeout, *, suite="all", shard=None, verbose=False):
    if suite not in SUITES or (shard is not None and suite not in SHARDED_SUITES):
        raise ValueError("a shard requires one of the suites " + ", ".join(SHARDED_SUITES))
    if shard is not None and (len(shard) != 2 or not 1 <= shard[0] <= shard[1]):
        raise ValueError("shard must satisfy 1 <= I <= N")
    if suite == "e2e":
        return execute_e2e(timeout, shard)
    times = json.loads(TIMES.read_text())
    env = dict(os.environ, CGO_ENABLED="1")
    listed = subprocess.run(
        ["go", "list", *patterns], env=env, text=True, stdout=subprocess.PIPE,
        check=True,
    )
    packages = listed.stdout.splitlines()
    if not packages or len(set(packages)) != len(packages):
        raise ValueError("package inventory must be nonempty and unique")
    if suite != "all":
        required = [COMMAND_PACKAGE] if suite == "commands" else [SECURITY_PACKAGE]
        if suite == "packages":
            required = [COMMAND_PACKAGE, SECURITY_PACKAGE]
        if any(package not in packages for package in required):
            raise ValueError("CI suite requires the complete project package inventory")
        if suite == "commands":
            packages = [COMMAND_PACKAGE]
        elif suite == "security":
            packages = [SECURITY_PACKAGE]
        else:
            packages = [package for package in packages
                        if package not in (COMMAND_PACKAGE, SECURITY_PACKAGE)]
            if shard is not None:
                packages = partition(packages, shard[1], times["packages"])[shard[0] - 1]
                if not packages:
                    raise ValueError("the shard has no packages: use fewer shards")
    flags = ["go", "test", "-race", "-count=1", "-timeout=" + timeout]
    chatty = ["-v"] if verbose else []
    failed = False
    if COMMAND_PACKAGE in packages:
        discovery = subprocess.run(
            [*flags, "-json", "-list=^(Test|Example|Fuzz)", COMMAND_PACKAGE],
            env=env, text=True, stdout=subprocess.PIPE, check=True,
        )
        names = inventory(discovery.stdout, COMMAND_PACKAGE)
        missing = sorted(set(NORACE_TESTS) - set(names))
        if missing:
            raise ValueError("timing tests not in the command inventory: "
                             + ", ".join(missing))
        share = names
        if shard is not None:
            share = partition(names, shard[1], times["commands"],
                              first=times["commands"]["norace"])[shard[0] - 1]
        groups = batches(share) if share else []
        print(f"{COMMAND_PACKAGE}: {len(share)} of {len(names)} compiled tests/examples/fuzz "
              f"targets in {len(groups)} disjoint batches", flush=True)
        for number, group in enumerate(groups, 1):
            print(f"Command batch {number}/{len(groups)}: " + ", ".join(group),
                  flush=True)
            result = subprocess.run(
                [*flags, *chatty, selection(group), COMMAND_PACKAGE], env=env,
                check=False,
            )
            failed = failed or result.returncode != 0
        if shard is None or shard[0] == 1:
            print("Command timing tests without the race detector: "
                  + ", ".join(NORACE_TESTS), flush=True)
            result = subprocess.run(
                ["go", "test", "-count=1", "-timeout=" + timeout,
                 selection(NORACE_TESTS), COMMAND_PACKAGE],
                env=env, check=False,
            )
            failed = failed or result.returncode != 0
        packages.remove(COMMAND_PACKAGE)
    if SECURITY_PACKAGE in packages:
        print(SECURITY_PACKAGE + ": isolated race process for the complete "
              "IAM churn regression", flush=True)
        result = subprocess.run([*flags, SECURITY_PACKAGE], env=env, check=False)
        failed = failed or result.returncode != 0
        packages.remove(SECURITY_PACKAGE)
    if packages:
        result = subprocess.run([*flags, *packages], env=env, check=False)
        failed = failed or result.returncode != 0
    return int(failed)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--timeout", default="30m")
    parser.add_argument("--suite", choices=SUITES, default="all")
    parser.add_argument("--shard", default="", help="I/N: one of N parts of the suite")
    parser.add_argument("--verbose", action="store_true",
                        help="log the duration of every command test")
    parser.add_argument("packages", nargs="*", default=["./..."])
    args = parser.parse_args()
    try:
        shard = parse_shard(args.shard) if args.shard else None
        return execute(args.packages, args.timeout, suite=args.suite, shard=shard,
                       verbose=args.verbose)
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        print(f"Go test inventory/execution failed: {error}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
