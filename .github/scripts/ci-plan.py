#!/usr/bin/env python3
"""Classify changes and reuse completed, source-bound CI evidence."""

from __future__ import annotations

import argparse
import hashlib
import io
import json
import os
from pathlib import Path, PurePosixPath
import re
import subprocess
import sys
import time
import zipfile


JOBS = {
    "backend": "Backend vet, build, and test",
    "frontend": "Frontend typecheck, test, and build",
    "e2e_web": "End-to-end (Playwright)",
    "db": "Relay policy, request logs, and database integration",
    "mihomo_real_engine": "Real mihomo engine verification",
}
DB_PACKAGES = ["./common", "./controller", "./model", "./service"]
CONTRACT_FILES = [
    ".github/workflows/ci.yml",
    ".github/workflows/docker-fork.yml",
    ".github/workflows/fork-release-assets.yml",
    ".github/workflows/fork-release-macos.yaml",
    ".github/workflows/sync-release-to-gitcode.yml",
    ".github/workflows/release.yml",
    ".github/workflows/electron-build.yml",
    ".github/workflows/locale-artifact.yml",
    ".github/workflows/long-context-performance.yml",
    ".github/workflows/channel-selection-performance.yml",
    ".github/scripts/check-scope.sh",
    ".github/scripts/ci-plan.py",
    ".github/scripts/test_ci_plan.py",
    ".github/scripts/released_migration_probe.go",
]
PROOF_PREFIX = "ci-validation-proof-"
PROOF_LOOKUP_DEADLINE = 0.0


def git(*arguments: str) -> str:
    return subprocess.check_output(["git", *arguments], text=True).strip()


def is_mihomo_real_engine_path(path: PurePosixPath) -> bool:
    """Changes to the managed kernel, its configuration or the pinned release
    must rerun the real-engine verification. The list mirrors the source files
    that feed the generated config and the proxy chain it installs."""
    if path.suffix != ".go":
        return False
    return any(path.match(pattern) for pattern in (
        "service/mihomo*.go",
        "service/proxy_mihomo*.go",
        "service/proxy_cluster*.go",
        "service/proxy_clash*.go",
        "model/proxy_mihomo*.go",
    ))


def classify(paths: list[str], backend_messages_changed: bool = False) -> dict:
    result = dict.fromkeys(JOBS, False)
    packages = set()
    full_database_matrix = False
    for filename in paths:
        path = PurePosixPath(filename)
        if filename.startswith(("docs/", ".trellis/")):
            continue
        if path.suffix.lower() == ".md":
            continue
        if filename.startswith((".github/workflows/", ".github/scripts/")):
            result = dict.fromkeys(JOBS, True)
            packages.update(DB_PACKAGES)
            full_database_matrix = True
        elif filename == "Dockerfile":
            # The pinned upstream kernel tag lives here; changing it must rerun
            # the real-engine check against the matching binary. The Dockerfile
            # is part of the contract, so a version bump invalidates reuse too.
            result["mihomo_real_engine"] = True
            result.update(backend=True)
        elif is_mihomo_real_engine_path(path):
            # The real-kernel tests download and run the upstream binary, so
            # every change that shapes the generated config or the installed
            # listeners reruns them alongside the normal backend checks.
            result.update(backend=True, e2e_web=True, mihomo_real_engine=True)
            top = path.parts[0]
            if top == "service":
                result["db"] = True
                packages.update(("./" + "/".join(path.parts[:-1]), "./controller", "./service"))
            elif top == "model":
                result["db"] = True
                packages.update(DB_PACKAGES)
                packages.add("./" + "/".join(path.parts[:-1]))
                full_database_matrix = True
        elif filename.startswith("web/"):
            result.update(frontend=True, e2e_web=True)
        elif filename.startswith("e2e/web/"):
            result["e2e_web"] = True
        elif filename.startswith("e2e/go/"):
            result["backend"] = True
        elif path.name in {"go.mod", "go.sum", "go.work", "go.work.sum"}:
            result.update(backend=True, e2e_web=True, db=True, mihomo_real_engine=True)
            packages.update(DB_PACKAGES)
            full_database_matrix = True
        elif path.suffix == ".go":
            result.update(backend=True, e2e_web=True)
            top = path.parts[0]
            # Dependencies shared by database packages retain their full matrix.
            # A leaf controller/service change runs that package and its consumers.
            if top == "controller":
                result["db"] = True
                packages.add("./controller")
            elif top == "service":
                result["db"] = True
                package = "./" + "/".join(path.parts[:-1])
                packages.update((package, "./controller", "./service"))
            elif top in {"relaykit", "tokenkit"}:
                continue
            elif top == "common" or top == "model":
                result["db"] = True
                packages.update(DB_PACKAGES)
                package = "./" + "/".join(path.parts[:-1])
                packages.add(package)
                full_database_matrix = True
            elif top == "relay":
                result["db"] = True
                package = "./" + "/".join(path.parts[:-1])
                packages.update((package, "./relay", "./relay/channel", "./relay/helper", "./relay/requestplugin", "./controller", "./service"))
            elif top in {"router", "setting", "middleware"}:
                result["db"] = True
                package = "./" + "/".join(path.parts[:-1])
                packages.update((package, "./controller", "./service"))
            else:
                result["db"] = True
                packages.update(DB_PACKAGES)
                full_database_matrix = True
        else:
            # Unclassified build/configuration inputs always take the full path.
            result = dict.fromkeys(JOBS, True)
            packages.update(DB_PACKAGES)
            full_database_matrix = True
    if backend_messages_changed:
        result["frontend"] = True
    result["db_packages"] = sorted(packages)
    result["db_full"] = full_database_matrix
    return result


def changed_paths(base: str, target: str) -> list[str]:
    changed = subprocess.check_output(
        ["git", "diff", "--name-only", "--no-renames", "-z", base, target]
    ).decode().split("\0")
    return [path for path in changed if path]


def classify_diff(base: str, target: str) -> dict:
    patch = subprocess.run(
        ["git", "diff", "--unified=0", base, target, "--", "*.go"],
        check=True,
        capture_output=True,
        text=True,
    ).stdout
    backend_messages_changed = bool(
        re.search(r"common\.(?:NewMessage|ApiErrorT|ApiSuccessT)|i18n\.(?:T|Translate)\s*\(", patch)
    )
    return classify(changed_paths(base, target), backend_messages_changed)


def contract(source: str) -> str:
    # The complete validation workflow and its executable scripts are the cache
    # version. Toolchain/action changes therefore invalidate every old proof.
    entries = []
    for path in CONTRACT_FILES:
        result = subprocess.run(
            ["git", "rev-parse", "--verify", f"{source}:{path}"],
            capture_output=True,
            text=True,
        )
        blob = result.stdout.strip() if result.returncode == 0 else "missing"
        entries.append(f"{path}:{blob}")
    return hashlib.sha256("\n".join(entries).encode()).hexdigest()


def api(endpoint: str) -> dict:
    timeout = 30.0
    if PROOF_LOOKUP_DEADLINE:
        timeout = min(timeout, PROOF_LOOKUP_DEADLINE - time.monotonic())
        if timeout <= 0:
            raise subprocess.TimeoutExpired(["gh", "api", endpoint], 120)
    return json.loads(subprocess.check_output(["gh", "api", endpoint], timeout=timeout))


def matching_job(jobs: list[dict], expected: str) -> dict | None:
    matches = [job for job in jobs if job["name"] == expected or job["name"].endswith(" / " + expected)]
    if len(matches) != 1:
        return None
    job = matches[0]
    if job.get("status") != "completed" or job.get("conclusion") != "success":
        return None
    return job


def valid_proof(proof: dict, run: dict, jobs: list[dict], repository: str) -> bool:
    if not isinstance(proof, dict) or not isinstance(proof.get("jobs"), dict):
        return False
    if any(not isinstance(coverage, dict) for coverage in proof["jobs"].values()):
        return False
    database = proof["jobs"].get("db")
    if database is not None and (
        not isinstance(database.get("packages"), list)
        or any(not isinstance(package, str) for package in database["packages"])
        or not isinstance(database.get("full"), bool)
    ):
        return False
    if proof.get("version") != 1 or proof.get("repository") != repository:
        return False
    if str(proof.get("run_id")) != str(run["id"]):
        return False
    if proof.get("run_attempt") != run.get("run_attempt"):
        return False
    if run.get("status") != "completed" or run.get("conclusion") != "success":
        return False
    if (run.get("head_repository") or {}).get("full_name") != repository:
        return False
    workflow_path = run.get("path", "").split("@", 1)[0]
    if workflow_path not in {".github/workflows/ci.yml", ".github/workflows/docker-fork.yml"}:
        return False
    source = proof.get("source_sha", "")
    if len(source) != 40 or any(character not in "0123456789abcdef" for character in source):
        return False
    if run.get("event") != "pull_request" and source != run.get("head_sha"):
        return False
    # A PR API run may identify its head SHA although checkout tested the merge
    # SHA. Match that merge to the immutable head recorded in this run.
    if run.get("event") == "pull_request":
        commit = api(f"repos/{repository}/git/commits/{source}")
        if source != run.get("head_sha") and run.get("head_sha") not in [parent["sha"] for parent in commit["parents"]]:
            return False
    for key in proof.get("jobs", {}):
        if key not in JOBS or matching_job(jobs, JOBS[key]) is None:
            return False
    return True


def proofs(repository: str):
    # Search all retained proof artifacts. Missing/expired evidence is a miss.
    artifacts = []
    page = 1
    while True:
        batch = api(f"repos/{repository}/actions/artifacts?per_page=100&page={page}")["artifacts"]
        artifacts.extend(batch)
        if len(batch) < 100:
            break
        page += 1
    for artifact in artifacts:
        if artifact.get("expired") or not artifact["name"].startswith(PROOF_PREFIX):
            continue
        run_id = artifact["workflow_run"]["id"]
        if str(run_id) == os.environ["GITHUB_RUN_ID"]:
            continue
        run = api(f"repos/{repository}/actions/runs/{run_id}")
        if run.get("status") != "completed" or run.get("conclusion") != "success":
            continue
        workflow_path = run.get("path", "").split("@", 1)[0]
        if workflow_path not in {".github/workflows/ci.yml", ".github/workflows/docker-fork.yml"}:
            continue
        data = subprocess.check_output(["gh", "api", f"repos/{repository}/actions/artifacts/{artifact['id']}/zip"], timeout=30)
        if len(data) > 100_000:
            continue
        with zipfile.ZipFile(io.BytesIO(data)) as archive:
            info = archive.getinfo("proof.json")
            if info.file_size > 50_000:
                continue
            proof = json.loads(archive.read(info))
        jobs = api(f"repos/{repository}/actions/runs/{run_id}/attempts/{run['run_attempt']}/jobs?per_page=100")["jobs"]
        if valid_proof(proof, run, jobs, repository):
            yield proof, run


def choose_reuse(scope: dict, proof: dict, tree: str, current_contract: str, delta: dict | None) -> set[str]:
    if proof.get("contract") != current_contract:
        return set()
    exact = proof.get("tree") == tree
    if not exact and delta is None:
        return set()
    reusable = set()
    for key in JOBS:
        if key == "mihomo_real_engine":
            # Real-kernel verification is never reused from another run: its
            # proof is bound to the pinned binary plus the exact tree, and a
            # new kernel tag in the Dockerfile has to re-run it.
            continue
        if not scope[key] or key not in proof.get("jobs", {}):
            continue
        if not exact and delta[key]:
            continue
        if key == "db":
            if not set(scope["db_packages"]).issubset(proof["jobs"][key].get("packages", [])):
                continue
            if scope["db_full"] and not proof["jobs"][key].get("full", False):
                continue
        reusable.add(key)
    return reusable


def plan(base: str) -> None:
    global PROOF_LOOKUP_DEADLINE
    source = git("rev-parse", "HEAD")
    tree = git("rev-parse", "HEAD^{tree}")
    event = os.environ.get("GITHUB_EVENT_NAME", "")
    action = os.environ.get("GITHUB_EVENT_ACTION", "")
    is_pr = event == "pull_request" and action != "closed"
    if is_pr:
        scope = classify_diff(base, source)
    else:
        scope = {**dict.fromkeys(JOBS, True), "db_packages": DB_PACKAGES, "db_full": True}
    current_contract = contract(source)
    reuse = {}
    # Leave time for scope outputs even when the API is slow or has many pages.
    PROOF_LOOKUP_DEADLINE = time.monotonic() + 120
    try:
        if event != "schedule":
            for proof, run in proofs(os.environ["GITHUB_REPOSITORY"]):
                if proof.get("contract") != current_contract:
                    continue
                tested = proof["source_sha"]
                subprocess.run(["git", "fetch", "--no-tags", "origin", tested], check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=30)
                if contract(tested) != current_contract:
                    continue
                delta = None
                if proof.get("tree") != tree and not is_pr:
                    # Compare actual commit trees with the same classifier. A
                    # missing/deleted PR merge ref is simply non-reusable.
                    delta = classify_diff(tested, source)
                actual_tree = api(f"repos/{os.environ['GITHUB_REPOSITORY']}/git/commits/{proof['source_sha']}")["tree"]["sha"]
                if actual_tree != proof.get("tree"):
                    continue
                for key in choose_reuse(scope, proof, tree, current_contract, delta):
                    reuse.setdefault(key, f"{run['id']}|{run['html_url']}")
                if all(not scope[key] or key in reuse for key in JOBS):
                    break
    except (subprocess.CalledProcessError, subprocess.TimeoutExpired, KeyError, ValueError, TypeError, AttributeError, OSError, zipfile.BadZipFile) as error:
        print(f"Proof lookup stopped; unmatched checks will run: {error}", file=sys.stderr)
    values = {
        **{key: str(scope[key]).lower() for key in JOBS},
        **{f"run_{key}": str(scope[key] and key not in reuse).lower() for key in JOBS},
        **{f"reuse_{key}": str(key in reuse).lower() for key in JOBS},
        **{f"proof_{key}": reuse.get(key, "") for key in JOBS},
        "db_packages": json.dumps(scope["db_packages"], separators=(",", ":")),
        "db_full": str(scope["db_full"]).lower(),
        "diff_base": os.environ.get("CI_DIFF_BASE", base),
        "source_sha": source,
        "tree": tree,
        "contract": current_contract,
    }
    with open(os.environ["GITHUB_OUTPUT"], "a", encoding="utf-8") as target:
        for key, value in values.items():
            target.write(f"{key}={value}\n")
    with open(os.environ["GITHUB_STEP_SUMMARY"], "a", encoding="utf-8") as summary:
        summary.write(f"CI tree: {tree}\n\n")
        for key in JOBS:
            reason = f"reused {reuse[key]}" if key in reuse else "run" if scope[key] else "no affected files"
            summary.write(f"- {JOBS[key]}: {reason}\n")


def record() -> None:
    needs = json.loads(os.environ["CI_NEEDS"])
    mapping = {"backend": "backend", "frontend": "frontend", "e2e_web": "e2e_web", "db": "relay_policy_integration", "mihomo_real_engine": "mihomo_real_engine"}
    planner = needs["scope"]["outputs"]
    completed = {}
    for key, job in mapping.items():
        if needs.get(job, {}).get("result") == "success" and planner[key] == "true":
            completed[key] = {
                "packages": json.loads(planner["db_packages"]) if key == "db" else [],
                "full": planner["db_full"] == "true" if key == "db" else True,
            }
    proof = {
        "version": 1,
        "repository": os.environ["GITHUB_REPOSITORY"],
        "run_id": os.environ["GITHUB_RUN_ID"],
        "run_attempt": int(os.environ["GITHUB_RUN_ATTEMPT"]),
        "source_sha": planner["source_sha"],
        "tree": planner["tree"],
        "contract": planner["contract"],
        "jobs": completed,
    }
    destination = Path(os.environ["RUNNER_TEMP"]) / "ci-validation-proof"
    destination.mkdir(exist_ok=True)
    (destination / "proof.json").write_text(json.dumps(proof, indent=2) + "\n", encoding="utf-8")


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("command", choices=("plan", "record"))
    parser.add_argument("base", nargs="?")
    arguments = parser.parse_args()
    if arguments.command == "plan":
        plan(arguments.base)
    else:
        record()
