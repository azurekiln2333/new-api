"""Behavioral regressions for CI scope selection and trusted proof reuse."""

import importlib.util
import json
import os
from pathlib import Path
import re
import tempfile
import unittest
from unittest.mock import patch


SPEC = importlib.util.spec_from_file_location("ci_plan", Path(__file__).with_name("ci-plan.py"))
ci_plan = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(ci_plan)


class ScopeTests(unittest.TestCase):
    def test_scope_preserves_backend_and_browser_boundaries(self):
        cases = [
            (["web/src/features/home.tsx"], {"frontend", "e2e_web"}),
            (["e2e/web/tests/channel.spec.ts"], {"e2e_web"}),
            (["e2e/go/server_test.go"], {"backend"}),
            (["docs/setup.md", ".trellis/tasks/task/prd.md", "README.md", "web/AGENTS.md", "plugins/tasks/foo/README.md"], set()),
            ([".github/workflows/ci.yml"], set(ci_plan.JOBS)),
            (["unknown-build-input.json"], set(ci_plan.JOBS)),
            (["controller/user.go"], {"backend", "e2e_web", "db"}),
            (["service/mihomo_real_engine_test.go"], {"backend", "e2e_web", "db", "mihomo_real_engine"}),
            (["Dockerfile"], {"backend", "mihomo_real_engine"}),
            (["service/mihomo_process.go"], {"backend", "e2e_web", "db", "mihomo_real_engine"}),
            (["service/mihomo_reason.go"], {"backend", "e2e_web", "db", "mihomo_real_engine"}),
            (["service/proxy_mihomo.go"], {"backend", "e2e_web", "db", "mihomo_real_engine"}),
            (["service/proxy_mihomo_local.go"], {"backend", "e2e_web", "db", "mihomo_real_engine"}),
            (["service/proxy_cluster.go"], {"backend", "e2e_web", "db", "mihomo_real_engine"}),
            (["service/proxy_clash.go"], {"backend", "e2e_web", "db", "mihomo_real_engine"}),
            (["model/proxy_mihomo.go"], {"backend", "e2e_web", "db", "mihomo_real_engine"}),
            (["go.mod"], {"backend", "e2e_web", "db", "mihomo_real_engine"}),
            (["go.sum"], {"backend", "e2e_web", "db", "mihomo_real_engine"}),
            (["service/user.go"], {"backend", "e2e_web", "db"}),
        ]
        for files, expected in cases:
            with self.subTest(files=files):
                result = ci_plan.classify(files)
                self.assertEqual({key for key in ci_plan.JOBS if result[key]}, expected)

    def test_backend_messages_keep_frontend_locale_validation(self):
        scope = ci_plan.classify(["controller/user.go"], backend_messages_changed=True)
        self.assertTrue(scope["frontend"])

    def test_missing_validation_workflow_changes_contract_without_aborting(self):
        with patch.object(ci_plan.subprocess, "run", return_value=type("Result", (), {"returncode": 1, "stdout": ""})()):
            contract = ci_plan.contract("a" * 40)
        self.assertEqual(len(contract), 64)

    def test_independent_module_changes_skip_database_matrix_only_when_isolated(self):
        tokenkit = ci_plan.classify(["tokenkit/text.go"])
        self.assertFalse(tokenkit["db"])
        combined = ci_plan.classify(["tokenkit/text.go", "controller/user.go"])
        self.assertTrue(combined["db"])
        self.assertEqual(combined["db_packages"], ["./controller"])

    def test_database_consumers_and_shared_schema_use_conservative_scope(self):
        self.assertEqual(ci_plan.classify(["controller/user.go"])["db_packages"], ["./controller"])
        self.assertEqual(ci_plan.classify(["service/user.go"])["db_packages"], ["./controller", "./service"])
        authz = ci_plan.classify(["service/authz/policy.go"])
        self.assertEqual(authz["db_packages"], ["./controller", "./service", "./service/authz"])
        shared = ci_plan.classify(["model/user.go"])
        self.assertEqual(shared["db_packages"], ci_plan.DB_PACKAGES)
        self.assertTrue(shared["db_full"])
        limiter = ci_plan.classify(["common/limiter/redis.go"])
        self.assertEqual(limiter["db_packages"], ["./common", "./common/limiter", "./controller", "./model", "./service"])
        relay = ci_plan.classify(["relay/channel/openai/relay.go"])
        self.assertEqual(relay["db_packages"], ["./controller", "./relay", "./relay/channel", "./relay/channel/openai", "./relay/helper", "./relay/requestplugin", "./service"])
        self.assertTrue(relay["db"])

    def test_changed_paths_keeps_both_sides_of_code_to_docs_rename(self):
        with patch.object(
            ci_plan.subprocess,
            "check_output",
            return_value=b"controller/removed.go\0docs/replacement.md\0",
        ) as git_diff:
            paths = ci_plan.changed_paths("base", "target")
        self.assertEqual(paths, ["controller/removed.go", "docs/replacement.md"])
        self.assertIn("--no-renames", git_diff.call_args.args[0])
        scope = ci_plan.classify(paths)
        self.assertTrue(scope["backend"])
        self.assertTrue(scope["db"])


class ProofTests(unittest.TestCase):
    def setUp(self):
        self.repository = "azurekiln2333/new-api"
        self.source = "a" * 40
        self.run = {
            "id": 42,
            "run_attempt": 1,
            "head_sha": self.source,
            "head_repository": {"full_name": self.repository},
            "event": "push",
            "status": "completed",
            "conclusion": "success",
            "path": ".github/workflows/ci.yml@refs/heads/main",
        }
        self.proof = {
            "version": 1,
            "repository": self.repository,
            "run_id": "42",
            "run_attempt": 1,
            "source_sha": self.source,
            "tree": "tree",
            "contract": "contract",
            "jobs": {key: {"packages": ci_plan.DB_PACKAGES, "full": True} for key in ci_plan.JOBS},
        }
        self.jobs = [
            {"name": name, "status": "completed", "conclusion": "success"}
            for name in ci_plan.JOBS.values()
        ]
        self.scope = {**dict.fromkeys(ci_plan.JOBS, True), "db_packages": ci_plan.DB_PACKAGES, "db_full": True}

    def test_only_completed_correct_repository_workflow_and_job_are_proof(self):
        self.assertTrue(ci_plan.valid_proof(self.proof, self.run, self.jobs, self.repository))
        changes = [
            ("status", "in_progress"),
            ("conclusion", "failure"),
            ("path", ".github/workflows/unrelated.yml"),
            ("head_repository", {"full_name": "external/fork"}),
            ("run_attempt", 2),
        ]
        for key, value in changes:
            with self.subTest(key=key):
                self.assertFalse(ci_plan.valid_proof(self.proof, {**self.run, key: value}, self.jobs, self.repository))
        skipped = [{**job, "conclusion": "skipped"} for job in self.jobs]
        self.assertFalse(ci_plan.valid_proof(self.proof, self.run, skipped, self.repository))

    def test_pr_merge_source_must_contain_the_recorded_head(self):
        run = {**self.run, "event": "pull_request", "head_sha": "b" * 40}
        with patch.object(ci_plan, "api", return_value={"parents": [{"sha": "b" * 40}]}):
            self.assertTrue(ci_plan.valid_proof(self.proof, run, self.jobs, self.repository))
        with patch.object(ci_plan, "api", return_value={"parents": [{"sha": "c" * 40}]}):
            self.assertFalse(ci_plan.valid_proof(self.proof, run, self.jobs, self.repository))

    def test_malformed_proof_cannot_skip_validation(self):
        for proof in (
            [],
            {**self.proof, "jobs": []},
            {**self.proof, "jobs": {"db": []}},
            {**self.proof, "jobs": {"db": {"packages": "./controller", "full": True}}},
            {**self.proof, "jobs": {"db": {"packages": ["./controller"], "full": "false"}}},
        ):
            with self.subTest(proof=proof):
                self.assertFalse(ci_plan.valid_proof(proof, self.run, self.jobs, self.repository))

    def test_exact_tree_reuse_requires_current_validation_contract(self):
        reusable = set(ci_plan.JOBS) - {"mihomo_real_engine"}
        self.assertEqual(ci_plan.choose_reuse(self.scope, self.proof, "tree", "contract", None), reusable)
        self.assertEqual(ci_plan.choose_reuse(self.scope, self.proof, "tree", "changed-contract", None), set())
        self.assertEqual(ci_plan.choose_reuse(self.scope, self.proof, "different-tree", "contract", None), set())

    def test_changed_release_tree_reuses_only_unaffected_jobs(self):
        delta = ci_plan.classify(["web/src/home.tsx"])
        reused = ci_plan.choose_reuse(self.scope, self.proof, "different-tree", "contract", delta)
        self.assertEqual(reused, {"backend", "db"})

    def test_real_engine_verification_is_never_reused(self):
        delta = ci_plan.classify(["web/src/home.tsx"])
        self.assertNotIn("mihomo_real_engine", ci_plan.choose_reuse(self.scope, self.proof, "tree", "contract", None))
        self.assertNotIn("mihomo_real_engine", ci_plan.choose_reuse(self.scope, self.proof, "different-tree", "contract", delta))

    def test_partial_database_run_cannot_prove_main_full_matrix(self):
        partial = {**self.proof, "jobs": {"db": {"packages": ["./controller"], "full": False}}}
        self.assertEqual(ci_plan.choose_reuse(self.scope, partial, "tree", "contract", None), set())
        full_packages_without_full_matrix = {**self.proof, "jobs": {"db": {"packages": ci_plan.DB_PACKAGES, "full": False}}}
        self.assertEqual(ci_plan.choose_reuse(self.scope, full_packages_without_full_matrix, "tree", "contract", None), set())

    def test_db_integration_shards_gate_through_canonical_aggregator_job(self):
        workflow_path = Path(__file__).resolve().parents[1] / "workflows" / "ci.yml"
        workflow = workflow_path.read_text(encoding="utf-8")
        shard_ids = re.findall(r"^  (db_integration_[a-z0-9_]+):$", workflow, flags=re.MULTILINE)
        self.assertGreaterEqual(len(shard_ids), 2)
        self.assertEqual(len(shard_ids), len(set(shard_ids)))
        exact_db_job_names = re.findall(
            rf"^    name: {re.escape(ci_plan.JOBS['db'])}$",
            workflow,
            flags=re.MULTILINE,
        )
        self.assertEqual(len(exact_db_job_names), 1)
        gate_match = re.search(
            r"^  relay_policy_integration:\n(.*?)(?=^  [a-z0-9_]+:|\Z)",
            workflow,
            flags=re.MULTILINE | re.DOTALL,
        )
        self.assertIsNotNone(gate_match)
        gate_block = gate_match.group(1)
        self.assertIn("always()", gate_block)
        for shard_id in shard_ids:
            self.assertIn(f"- {shard_id}", gate_block)
            self.assertIn(f"needs.{shard_id}.result", gate_block)

    def test_pr_queue_does_not_cancel_runs_or_serialize_image_builds(self):
        workflow = (Path(__file__).resolve().parents[1] / "workflows/ci.yml").read_text(encoding="utf-8")
        queue = workflow.split("\nconcurrency:\n", 1)[1].split("\n\n", 1)[0]
        self.assertIn("group: ci-${{ github.event_name == 'pull_request' && 'pull-requests' || github.run_id }}", queue)
        self.assertIn("cancel-in-progress: false", queue)
        self.assertIn("queue: max", queue)

    def test_playwright_proof_requires_both_shards(self):
        workflow = (Path(__file__).resolve().parents[1] / "workflows/ci.yml").read_text(encoding="utf-8")
        jobs = dict(re.findall(r"^  (\w+):\n(.*?)(?=^  \w+:|\Z)", workflow.split("\njobs:\n")[1], re.M | re.S))
        self.assertIn("e2e_web_shards", list(jobs))
        shards = jobs["e2e_web_shards"]
        self.assertIn("shard: [1, 2]", shards)
        self.assertIn("fail-fast: false", shards)
        self.assertIn("bun run test --shard=${{ matrix.shard }}/2", shards)
        self.assertIn("playwright-report-${{ github.sha }}-${{ matrix.shard }}", shards)
        gate = jobs["e2e_web"]
        self.assertIn(f"name: {ci_plan.JOBS['e2e_web']}\n", gate)
        self.assertIn("needs: [scope, e2e_web_shards]", gate)
        self.assertIn("always()", gate)
        self.assertIn("test '${{ needs.e2e_web_shards.result }}' = success", gate)

    def test_ci_triggers_avoid_duplicate_merge_runs(self):
        workflow_path = Path(__file__).resolve().parents[1] / "workflows" / "ci.yml"
        workflow = workflow_path.read_text(encoding="utf-8")
        on_match = re.search(r"^on:\n(.*?)(?=^permissions:|\Z)", workflow, flags=re.MULTILINE | re.DOTALL)
        self.assertIsNotNone(on_match)
        on_lines = [line for line in on_match.group(1).splitlines() if not line.lstrip().startswith("#")]
        on_block = "\n".join(on_lines)
        self.assertIn("workflow_call:", on_block)
        types_match = re.search(r"types:\s*\[([^\]]*)\]", on_block)
        self.assertIsNotNone(types_match)
        pr_types = [t.strip() for t in types_match.group(1).split(",") if t.strip()]
        self.assertNotIn("closed", pr_types)
        branches_match = re.search(r"branches:\s*\[([^\]]*)\]", on_block)
        self.assertIsNotNone(branches_match)
        branches = [b.strip() for b in branches_match.group(1).split(",") if b.strip()]
        self.assertNotIn("main", branches)

    def test_record_omits_db_when_aggregator_fails_or_skips(self):
        planner_outputs = {
            "backend": "true",
            "frontend": "false",
            "e2e_web": "false",
            "db": "true",
            "mihomo_real_engine": "false",
            "db_packages": json.dumps(ci_plan.DB_PACKAGES),
            "db_full": "true",
            "source_sha": self.source,
            "tree": "tree",
            "contract": "contract",
        }
        for db_result, expect_db in (("success", True), ("failure", False), ("skipped", False)):
            with self.subTest(db_result=db_result), tempfile.TemporaryDirectory() as tmpdir:
                needs = {
                    "scope": {"outputs": planner_outputs},
                    "backend": {"result": "success"},
                    "frontend": {"result": "skipped"},
                    "e2e_web": {"result": "skipped"},
                    "relay_policy_integration": {"result": db_result},
                }
                env = {
                    **os.environ,
                    "CI_NEEDS": json.dumps(needs),
                    "GITHUB_REPOSITORY": self.repository,
                    "GITHUB_RUN_ID": "42",
                    "GITHUB_RUN_ATTEMPT": "1",
                    "RUNNER_TEMP": tmpdir,
                }
                with patch.dict(os.environ, env, clear=True):
                    ci_plan.record()
                proof = json.loads((Path(tmpdir) / "ci-validation-proof" / "proof.json").read_text(encoding="utf-8"))
                self.assertEqual("db" in proof["jobs"], expect_db)
                self.assertIn("backend", proof["jobs"])
    def test_record_omits_mihomo_when_real_engine_job_fails_or_skips(self):
        planner_outputs = {
            "backend": "true",
            "frontend": "false",
            "e2e_web": "false",
            "db": "false",
            "mihomo_real_engine": "true",
            "db_packages": json.dumps(ci_plan.DB_PACKAGES),
            "db_full": "false",
            "source_sha": self.source,
            "tree": "tree",
            "contract": "contract",
        }
        for real_result, expect_real in (("success", True), ("failure", False), ("skipped", False)):
            with self.subTest(real_result=real_result), tempfile.TemporaryDirectory() as tmpdir:
                needs = {
                    "scope": {"outputs": planner_outputs},
                    "backend": {"result": "success"},
                    "frontend": {"result": "skipped"},
                    "e2e_web": {"result": "skipped"},
                    "relay_policy_integration": {"result": "skipped"},
                    "mihomo_real_engine": {"result": real_result},
                }
                env = {
                    **os.environ,
                    "CI_NEEDS": json.dumps(needs),
                    "GITHUB_REPOSITORY": self.repository,
                    "GITHUB_RUN_ID": "42",
                    "GITHUB_RUN_ATTEMPT": "1",
                    "RUNNER_TEMP": tmpdir,
                }
                with patch.dict(os.environ, env, clear=True):
                    ci_plan.record()
                proof = json.loads((Path(tmpdir) / "ci-validation-proof" / "proof.json").read_text(encoding="utf-8"))
                self.assertEqual("mihomo_real_engine" in proof["jobs"], expect_real)


if __name__ == "__main__":
    unittest.main()
