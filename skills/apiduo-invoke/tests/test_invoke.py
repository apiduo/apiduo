#!/usr/bin/env python3
"""Offline unit tests for apiduo-invoke Skill (zero network, zero billing)."""

from __future__ import annotations

import base64
import json
import os
import sys
import tempfile
import unittest
from typing import Any

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "scripts"))

from apiduo_invoke.catalog import CatalogClient, pick_operation  # noqa: E402
from apiduo_invoke.errors import SkillError, redact  # noqa: E402
from apiduo_invoke.runner import InvocationRunner  # noqa: E402
from apiduo_invoke.tasks import find_artifact, poll_task  # noqa: E402
from apiduo_invoke.transport import Transport  # noqa: E402
from apiduo_invoke.validate import preflight_fixes, validate_request  # noqa: E402


IMAGE_SYNC_OP = {
    "operation": "images.generate",
    "method": "POST",
    "path": "/v1/images/generations",
    "async": False,
    "model_selector": "body",
    "required": ["model", "prompt"],
    "params": {
        "model": {"type": "string", "required": True},
        "prompt": {"type": "string", "required": True, "max_chars": 100},
        "n": {"type": "integer", "min": 1, "max": 1},
        "size": {"type": "string", "enum": ["1K", "2K"], "enum_open": True, "pattern": "^[1-9]\\d{2,4}x[1-9]\\d{2,4}$"},
        "quality": {"type": "string", "enum": ["low", "high"]},
        "temperature": {"type": "number", "min": 0, "max": 2},
    },
    "conditional": ["temperature"],
    "source": "contract",
    "response": {"artifact_paths": ["data[].url"], "task_id_paths": ["task_id", "id"]},
}

IMAGE_ASYNC_OP = {
    **IMAGE_SYNC_OP,
    "async": True,
    "path": "/async/v1/images/generations",
    "async_operation": {"method": "POST", "path": "/async/v1/images/generations", "poll": {"method": "GET", "path": "/async/v1/images/generations/{id}"}},
    "params": {**IMAGE_SYNC_OP["params"], "n": {"type": "integer", "min": 1, "max": 1}},
    "execution_policy": {"poll_interval_ms": 1000, "status_vocabulary": {"succeeded": ["succeeded"], "failure": ["failure"], "running": ["in_progress"], "queued": ["queued"]}},
}

VIDEO_OP = {
    "operation": "video.ark.create",
    "method": "POST",
    "path": "/v1/contents/generations/tasks",
    "async": True,
    "model_selector": "body",
    "response_kind": "task",
    "required": ["model", "content"],
    "params": {
        "model": {"type": "string", "required": True},
        "content": {"type": "array", "item_type": "object", "min_items": 1, "required": True},
        "duration": {"type": "integer", "min": 1, "max": 10},
        "ratio": {"type": "string", "value_format": "ratio"},
    },
    "async_operation": {"poll": {"method": "GET", "path": "/v1/contents/generations/tasks/{id}"}},
    "response": {"task_id_paths": ["id", "task_id"], "artifact_paths": ["content.video_url"]},
    "execution_policy": {"poll_interval_ms": 1000, "status_vocabulary": {"succeeded": ["succeeded"], "failure": ["failed"], "running": ["running"]}},
}

SEARCH_OP = {
    "operation": "tools.search",
    "method": "POST",
    "path": "/v1/tools/search",
    "async": False,
    "model_selector": "none",
    "required": ["query"],
    "params": {"query": {"type": "string", "required": True}, "count": {"type": "integer", "min": 1}},
}

SPEECH_OP = {
    "operation": "audio.speech",
    "method": "POST",
    "path": "/v1/audio/speech",
    "async": False,
    "model_selector": "body",
    "required": ["model", "input", "voice"],
    "params": {"input": {"type": "string", "required": True}, "voice": {"type": "string", "required": True}, "response_format": {"type": "string", "enum": ["mp3", "wav"]}},
}


class FakeTransport(Transport):
    def __init__(self, routes: list[tuple[str, str, Any]], api_key: str = "sk-testfake00000000000000000000000001"):
        super().__init__("https://fake.local", api_key, sleep=lambda s: None, max_429_retries=3, max_5xx_retries=2)
        # routes: list of (METHOD, path_prefix, response_or_callable) matched in FIFO queue per method+prefix
        self.routes = list(routes)
        self.calls: list[tuple[str, str, Any]] = []

    def request(self, method: str, url: str, *, body=None, api_key=None, extra_headers=None, timeout=None, allow_retry=False, **kw):
        self.calls.append((method.upper(), url, body))
        path = url.replace(self.base_url, "")
        idx = next((i for i, (m, pref, _) in enumerate(self.routes) if m == method.upper() and path.startswith(pref)), None)
        if idx is None:
            raise AssertionError(f"Unexpected unmocked HTTP call in unit test: {method} {path} body={body!r}")
        m, pref, resp = self.routes[idx]
        remaining_same = any(m2 == m and p2 == pref for (m2, p2, _) in self.routes[idx + 1:])
        if remaining_same:
            self.routes.pop(idx)
        out = resp(body) if callable(resp) else resp
        if isinstance(out, tuple) and len(out) == 3:
            return out[0], out[1], out[2]
        if isinstance(out, tuple) and len(out) == 2:
            return out[0], out[1], {}
        return 200, out, {}


class FakeCatalog(CatalogClient):
    def __init__(self, items: list[dict[str, Any]]):
        self._items = {i["model_name"]: i for i in items}

    def get_item(self, model_name: str, *, force_refresh: bool = False):
        if model_name not in self._items:
            raise SkillError("MODEL_NOT_IN_CATALOG", "not found", exit_code=4)
        return self._items[model_name]


def make_item(name: str, ops: list[dict[str, Any]]) -> dict[str, Any]:
    return {"model_name": name, "kind": "model", "operations": ops}


class CredentialTests(unittest.TestCase):
    def test_admin_pat_hard_rejected(self):
        t = Transport("https://fake.local", "nap_adminsecret123456789")
        with self.assertRaises(SkillError) as ctx:
            t.validate_credential()
        self.assertEqual(ctx.exception.code, "ADMIN_PAT_FORBIDDEN")

    def test_missing_key_rejected_for_inference(self):
        t = Transport("https://fake.local", "")
        with self.assertRaises(SkillError) as ctx:
            t.validate_credential(required=True)
        self.assertEqual(ctx.exception.code, "MISSING_API_KEY")

    def test_redact_masks_keys(self):
        s = "failed for Bearer sk-abcdefghijklmnop123456789 and nap_zzzzzzzzzz99999"
        r = redact(s)
        self.assertNotIn("sk-abcdefghijklmnop", r)
        self.assertNotIn("zzzzzzzzzz", r)


class LocalContractValidationTests(unittest.TestCase):
    def test_open_enum_allows_wxh_but_rejects_bad_enum(self):
        ok_body = {"model": "m", "prompt": "cat", "size": "2048x2048", "n": 1}
        self.assertEqual(validate_request(IMAGE_SYNC_OP, ok_body), [])
        bad = dict(ok_body, size="bogus-tier")
        issues = validate_request(IMAGE_SYNC_OP, bad)
        self.assertTrue(any(i["code"] == "PARAM_OUT_OF_RANGE" for i in issues))

    def test_closed_enum_and_type_strictness(self):
        bad = {"model": "m", "prompt": "cat", "quality": "ultra", "n": True}
        issues = validate_request(IMAGE_SYNC_OP, bad)
        fields = {i["field"] for i in issues}
        self.assertIn("params.quality", fields)
        self.assertIn("params.n", fields)  # bool True must not pass integer check

    def test_async_n_gt_1_rejected_even_in_off_mode(self):
        bad = {"model": "m", "prompt": "cat", "n": 2}
        issues = validate_request(IMAGE_ASYNC_OP, bad)
        self.assertTrue(any(i["code"] == "async_image_n_must_be_1" for i in issues))

    def test_model_selector_none_forbids_model(self):
        body, notes = preflight_fixes(SEARCH_OP, {"model": "deepseek-search", "query": "koi"})
        self.assertNotIn("model", body)
        self.assertTrue(notes)
        issues = validate_request(SEARCH_OP, body)
        self.assertEqual(issues, [])
        raw_issues = validate_request(SEARCH_OP, {"model": "x", "query": "koi"})
        self.assertTrue(any(i["code"] == "MODEL_FORBIDDEN" for i in raw_issues))

    def test_out_of_contract_n_rejected_locally_without_network(self):
        t = FakeTransport([], api_key="sk-testfake00000000000000000000000001")
        r = InvocationRunner(t, FakeCatalog([make_item("m", [IMAGE_SYNC_OP])]))
        with self.assertRaises(SkillError) as ctx:
            r.call_operation("m", "images.generate", {"prompt": "cat", "n": 5})
        self.assertEqual(ctx.exception.code, "CONTRACT_VALIDATION_FAILED")
        self.assertEqual(len(t.calls), 0, "must not send any network request when local contract check fails")


class AsyncPollingTests(unittest.TestCase):
    def test_async_image_poll_http200_failure_is_terminal(self):
        t = FakeTransport([
            ("GET", "/async/v1/images/generations/t1", (202, {"status": "in_progress"})),
            ("GET", "/async/v1/images/generations/t1", (200, {"status": "failure", "error": {"message": "upstream busy", "code": "task_failed"}})),
        ])
        with self.assertRaises(SkillError) as ctx:
            poll_task(t, IMAGE_ASYNC_OP, "t1")
        self.assertEqual(ctx.exception.code, "TASK_TERMINAL_FAILURE")
        # Verify it stopped polling after failure and did not POST
        methods = [m for (m, _, _) in t.calls]
        self.assertEqual(methods, ["GET", "GET"])

    def test_async_image_poll_succeeded_extracts_urls(self):
        t = FakeTransport([
            ("GET", "/async/v1/images/generations/t2", (202, {"status": "queued"})),
            ("GET", "/async/v1/images/generations/t2", (200, {"status": "succeeded", "data": [{"url": "https://cdn/x.png"}]})),
        ])
        out = poll_task(t, IMAGE_ASYNC_OP, "t2")
        self.assertEqual(out["status"], "succeeded")
        self.assertEqual(out["artifacts"], ["https://cdn/x.png"])

    def test_poll_timeout_never_resubmits(self):
        # 4 polls * interval (sleep noop) -> never terminal -> budget expires
        t = FakeTransport([
            ("GET", "/async/v1/images/generations/t3", (202, {"status": "running", "progress": "10%"})),
            ("GET", "/async/v1/images/generations/t3", (202, {"status": "running", "progress": "20%"})),
        ] * 50)
        # Make time advance via sleep so budget loop terminates deterministically
        import time as time_mod
        fake_now = [1000.0]
        orig_time_fn = time_mod.time
        time_mod.time = lambda: fake_now[0]
        t.sleep = lambda s: fake_now.__setitem__(0, fake_now[0] + max(s, 1.0))
        try:
            with self.assertRaises(SkillError) as ctx:
                poll_task(t, IMAGE_ASYNC_OP, "t3", budget=10.0)
        finally:
            time_mod.time = orig_time_fn
        self.assertEqual(ctx.exception.code, "TASK_POLL_TIMEOUT")
        self.assertTrue(all(m == "GET" for (m, _, _) in t.calls), "poll timeout must NEVER issue a new POST")


class InvocationFlowTests(unittest.TestCase):
    def test_sync_bridge_202_turns_into_poll_without_repost(self):
        t = FakeTransport([
            ("POST", "/v1/images/generations", (202, {"task_id": "task_sync_1", "status": "in_progress"})),
            ("GET", "/v1/images/generations/task_sync_1", (200, {"status": "succeeded", "task_id": "task_sync_1", "data": [{"url": "https://cdn/a.png"}]})),
        ])
        r = InvocationRunner(t, FakeCatalog([make_item("m", [IMAGE_SYNC_OP])]))
        with tempfile.TemporaryDirectory() as td:
            res = r.image_generate("m", "a cat", n=1, out_dir=td)
        posts = [c for c in t.calls if c[0] == "POST"]
        self.assertEqual(len(posts), 1, "202 must NEVER trigger a second POST")
        self.assertEqual(res["status"], "succeeded")
        self.assertEqual(res["task_id"], "task_sync_1")
        self.assertIn("https://cdn/a.png", res["urls"])

    def test_async_image_fanout_submits_multiple_n1_tasks(self):
        counter = [0]
        records = []

        class Ft:
            base_url = "https://fake.local"
            api_key = "sk-testfake00000000000000000000000001"
            timeout = 30.0

            def sleep(self, s):
                pass

            def validate_credential(self, *, required=True):
                pass

            def request(self, method, url, body=None, **kw):
                records.append((method, url, body))
                if method == "POST":
                    assert body["n"] == 1
                    counter[0] += 1
                    return 202, {"task_id": f"task_{counter[0]}", "status": "queued"}, {}
                tid = url.rsplit("/", 1)[1]
                return 200, {"task_id": tid, "status": "succeeded", "data": [{"url": f"https://cdn/{tid}.png"}]}, {}

        ft = Ft()
        r = InvocationRunner(ft, FakeCatalog([make_item("m", [IMAGE_ASYNC_OP])]))
        with tempfile.TemporaryDirectory() as td:
            res = r.image_generate("m", "cat", n=3, out_dir=td)
        self.assertEqual(res["status"], "succeeded")
        self.assertEqual(res["batch"]["submitted_tasks"], 3)
        self.assertEqual(res["batch"]["succeeded_tasks"], 3)
        self.assertEqual(len(res["urls"]), 3)
        self.assertTrue(all(b.get("n") == 1 for (m, _, b) in records if m == "POST"))


    def test_sync_batch_split_respects_n_max_2_for_n_5(self):
        op2 = {**IMAGE_SYNC_OP, "params": {**IMAGE_SYNC_OP["params"], "n": {"type": "integer", "min": 1, "max": 2}}}
        batch_bodies = []

        def handler(body):
            batch_bodies.append(dict(body))
            k = int(body.get("n", 1))
            return (200, {"data": [{"url": f"https://cdn/{len(batch_bodies)}_{j}.png"} for j in range(k)]})

        t = FakeTransport([("POST", "/v1/images/generations", handler)])
        r = InvocationRunner(t, FakeCatalog([make_item("m", [op2])]))
        with tempfile.TemporaryDirectory() as td:
            res = r.image_generate("m", "cat", n=5, out_dir=td)
        sizes = sorted(b["n"] for b in batch_bodies)
        self.assertEqual(sizes, [1, 2, 2], f"expected batches summing to 5 within cap=2, got {sizes}")
        self.assertEqual(res["batch"]["batch_sizes"], [2, 2, 1])
        self.assertEqual(sum(b["n"] for b in batch_bodies), 5)

    def test_b64_image_saved_to_file(self):
        b64 = base64.b64encode(b"\x89PNG\r\n\x1a\nFAKEDATA").decode()
        t = FakeTransport([("POST", "/v1/images/generations", (200, {"created": 1, "data": [{"b64_json": b64}]}))])
        r = InvocationRunner(t, FakeCatalog([make_item("m", [IMAGE_SYNC_OP])]))
        with tempfile.TemporaryDirectory() as td:
            res = r.image_generate("m", "logo", response_format="b64_json", out_dir=td)
            files = [a["path"] for a in res["artifacts"] if a.get("kind") == "file"]
            self.assertEqual(len(files), 1)
            self.assertTrue(os.path.isfile(files[0]))
            self.assertEqual(os.path.getsize(files[0]), len(base64.b64decode(b64)))

    def test_video_generation_polls_to_video_url(self):
        t = FakeTransport([
            ("POST", "/v1/contents/generations/tasks", (200, {"id": "cgt_123", "status": "queued"})),
            ("GET", "/v1/contents/generations/tasks/cgt_123", (200, {"id": "cgt_123", "status": "running"})),
            ("GET", "/v1/contents/generations/tasks/cgt_123", (200, {"id": "cgt_123", "status": "succeeded", "content": {"video_url": "https://cdn/v.mp4"}})),
        ])
        r = InvocationRunner(t, FakeCatalog([make_item("vid", [VIDEO_OP])]))
        with tempfile.TemporaryDirectory() as td:
            res = r.video_generate("vid", "boat on lake", duration=5, ratio="16:9", out_dir=td)
        self.assertEqual(res["status"], "succeeded")
        self.assertEqual(res["task_id"], "cgt_123")
        self.assertIn("https://cdn/v.mp4", res["urls"])

    def test_conditional_param_removed_once_on_400(self):
        calls = []

        def handler(body):
            calls.append(dict(body))
            if "temperature" in body:
                return (400, {"error": {"message": "temperature unsupported", "code": "bad_param"}})
            return (200, {"data": [{"url": "https://cdn/ok.png"}]})

        t = FakeTransport([("POST", "/v1/images/generations", handler)])
        r = InvocationRunner(t, FakeCatalog([make_item("m", [IMAGE_SYNC_OP])]))
        with tempfile.TemporaryDirectory() as td:
            res = r.call_operation("m", "images.generate", {"prompt": "cat", "n": 1, "temperature": 0.5}, out_dir=td)
        self.assertEqual(res["status"], "succeeded")
        self.assertEqual(len(calls), 2)
        self.assertIn("temperature", calls[0])
        self.assertNotIn("temperature", calls[1])

    def test_5xx_on_post_never_auto_retried(self):
        posts = []

        def handler(body):
            posts.append(body)
            return (502, {"error": {"message": "upstream timeout", "code": "upstream_error"}})

        # Patch base Transport.request behavior by running real Transport.request over mocked _once
        t = Transport("https://fake.local", "sk-testfake00000000000000000000000001", sleep=lambda s: None)
        t._once = lambda method, url, data, headers, timeout: (502, {"error": {"message": "bad gateway"}}, {})  # type: ignore
        r = InvocationRunner(t, FakeCatalog([make_item("m", [IMAGE_SYNC_OP])]))
        with self.assertRaises(SkillError) as ctx:
            r.call_operation("m", "images.generate", {"prompt": "cat", "n": 1})
        self.assertEqual(ctx.exception.code, "GATEWAY_SERVER_ERROR")


class CatalogBehaviorTests(unittest.TestCase):
    def test_sk_coding_uses_anonymous_for_catalog_only(self):
        seen_keys = []

        class T:
            base_url = "https://fake.local"

            def request(self, method, url, *, api_key=None, extra_headers=None, timeout=None):
                seen_keys.append(api_key)
                return 200, {"success": True, "catalog_revision": "r1", "items": [{"model_name": "gpt-x", "operations": []}]}, {}

        cc = CatalogClient(T(), "sk-coding-abcdefghijklmnopqrstuvwxyz0123456789")
        # isolate cache by using temp cache dir
        with tempfile.TemporaryDirectory() as td:
            os.environ["APIDUO_CACHE_DIR"] = td
            try:
                cc.get_item("gpt-x")
            finally:
                os.environ.pop("APIDUO_CACHE_DIR", None)
        self.assertEqual(seen_keys, [""], "sk-coding key must not be sent as Bearer to model-catalog")

    def test_regular_sk_key_sent_to_catalog(self):
        seen_keys = []

        class T:
            base_url = "https://fake.local"

            def request(self, method, url, *, api_key=None, extra_headers=None, timeout=None):
                seen_keys.append(api_key)
                return 200, {"success": True, "items": [{"model_name": "gpt-x", "operations": []}]}, {}

        cc = CatalogClient(T(), "sk-normalkey1234567890")
        with tempfile.TemporaryDirectory() as td:
            os.environ["APIDUO_CACHE_DIR"] = td
            try:
                cc.get_item("gpt-x")
            finally:
                os.environ.pop("APIDUO_CACHE_DIR", None)
        self.assertEqual(seen_keys, ["sk-normalkey1234567890"])

    def test_pick_operation_rejects_unsupported(self):
        with self.assertRaises(SkillError) as ctx:
            pick_operation(make_item("m", [IMAGE_SYNC_OP]), "video.ark.create")
        self.assertEqual(ctx.exception.code, "OPERATION_NOT_SUPPORTED")



class RealTransportRetryTests(unittest.TestCase):
    def test_real_transport_429_backs_off_and_retries(self):
        calls = []
        sleeps = []

        t = Transport("https://fake.local", "sk-testfake00000000000000000000000001", sleep=lambda s: sleeps.append(s))
        seq = [
            (429, {"error": {"message": "rate limit"}}, {"Retry-After": "2"}),
            (429, {"error": {"message": "rate limit"}}, {}),
            (200, {"data": [{"url": "https://cdn/ok.png"}]}, {}),
        ]

        def once(method, url, data, headers, timeout):
            calls.append(method)
            return seq.pop(0)

        t._once = once  # type: ignore
        st, obj, _ = t.request("POST", "https://fake.local/v1/images/generations", body={"a": 1})
        self.assertEqual(st, 200)
        self.assertEqual(len(calls), 3)
        self.assertEqual(len(sleeps), 2)
        self.assertGreaterEqual(sleeps[0], 2.0, "first retry must honor Retry-After: 2")

    def test_real_transport_429_gives_up_after_max_retries(self):
        calls = []
        t = Transport("https://fake.local", "sk-testfake00000000000000000000000001", sleep=lambda s: None)
        t._once = lambda *a, **k: (calls.append(1) or (429, {"error": {"message": "rpm"}}, {}))  # type: ignore
        st, obj, _ = t.request("POST", "https://fake.local/v1/images/generations", body={"a": 1})
        self.assertEqual(st, 429)
        self.assertEqual(len(calls), 4, "initial attempt + max_429_retries(3) = 4 attempts")

    def test_real_transport_5xx_never_retries_post_even_when_allow_retry_true_not_passed(self):
        calls = []
        t = Transport("https://fake.local", "sk-testfake00000000000000000000000001", sleep=lambda s: None)
        t._once = lambda *a, **k: (calls.append(1) or (503, {"error": {"message": "unavailable"}}, {}))  # type: ignore
        st, obj, _ = t.request("POST", "https://fake.local/v1/images/generations", body={"a": 1})
        self.assertEqual(st, 503)
        self.assertEqual(len(calls), 1, "POST must never be retried on 5xx")

    def test_dry_run_failure_envelope_has_code_error_and_issues(self):
        import subprocess
        script = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "scripts", "invoke.py")
        env = {**os.environ, "APIDUO_SK_KEY": ""}
        p = subprocess.run(
            [sys.executable, script, "image", "--model", "doubao-seedream-5-0-flash-260915", "--prompt", "x", "--size", "BAD_SIZE", "--dry-run"],
            env=env, capture_output=True, text=True, timeout=30,
        )
        obj = json.loads(p.stdout.strip().splitlines()[-1])
        self.assertEqual(p.returncode, 4)
        self.assertEqual(obj["ok"], False)
        self.assertEqual(obj["code"], "CONTRACT_VALIDATION_FAILED")
        self.assertIn("error", obj)
        self.assertTrue(obj["issues"] and obj["detail"]["issues"] == obj["issues"])


if __name__ == "__main__":
    unittest.main(verbosity=2)
