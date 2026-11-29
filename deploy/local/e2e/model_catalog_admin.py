#!/usr/bin/env python3
"""模型广场管理端端到端测试。

覆盖公开目录接口之外的另一半：管理端写入、字段校验、回填幂等、价格快照。
这些路径在 UI 上点不到（需要 root 会话），但它们决定了广场上的数据对不对。

前置：
  1. 本地后端已起（默认 http://127.0.0.1:3000）
  2. 有可登录的 root 账号（脚本用 E2E_ROOT_USER / E2E_ROOT_PASSWORD）
  3. 可选：能 docker exec 到 apiduo-local-mysql，用于断言价格历史表；
     没有的话相关用例标记 SKIP，不算通过也不算失败。

用法：
  python3 model_catalog_admin.py [base_url]
  E2E_ROOT_USER=root E2E_ROOT_PASSWORD=... python3 model_catalog_admin.py
"""

from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

BASE = (sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:3000").rstrip("/")
ROOT_USER = os.environ.get("E2E_ROOT_USER", "root")
ROOT_PASSWORD = os.environ.get("E2E_ROOT_PASSWORD", "E2eTest123!")

MYSQL_CONTAINER = os.environ.get("E2E_MYSQL_CONTAINER", "apiduo-local-mysql")
MYSQL_DB = os.environ.get("E2E_MYSQL_DB", "apiduo_local")
ENV_FILE = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", ".env")

# 测试用的模型名。选 acme-* 是因为它们是本地种子数据，生产不存在。
MAIN_MODEL = "acme-pro"
ALIAS_MODEL = "acme-filter"

results: list[tuple[bool, str, str]] = []
skips: list[str] = []


def check(name: str, ok: bool, detail: str = "") -> bool:
    results.append((ok, name, detail))
    print(("PASS " if ok else "FAIL ") + name + (f"  [{detail}]" if detail and not ok else ""))
    return ok


def skip(name: str, why: str) -> None:
    skips.append(f"{name}（{why}）")
    print(f"SKIP {name}  [{why}]")


def request(method: str, path: str, body=None, token: str | None = None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(BASE + path, data=data, method=method)
    req.add_header("Accept", "application/json")
    if data is not None:
        req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", f"Bearer {token}")
    try:
        with urllib.request.urlopen(req, timeout=20) as resp:
            raw = resp.read().decode("utf-8", "replace")
            try:
                return resp.status, json.loads(raw), dict(resp.headers)
            except json.JSONDecodeError:
                return resp.status, {"raw": raw}, dict(resp.headers)
    except urllib.error.HTTPError as exc:
        raw = exc.read().decode("utf-8", "replace")
        try:
            return exc.code, json.loads(raw), dict(exc.headers)
        except json.JSONDecodeError:
            return exc.code, {"raw": raw}, dict(exc.headers)
    except Exception as exc:  # noqa: BLE001 - 网络故障要能报出来而不是崩掉
        return 0, {"error": str(exc)}, {}


def mysql_password() -> str | None:
    try:
        with open(ENV_FILE, encoding="utf-8") as fh:
            for line in fh:
                if line.startswith("MYSQL_ROOT_PASSWORD="):
                    return line.split("=", 1)[1].strip()
    except OSError:
        return None
    return None


def db(sql: str) -> list[list[str]] | None:
    """跑一条 SQL，返回按 tab 切分的行。环境不具备时返回 None。"""
    if not shutil.which("docker"):
        return None
    pwd = mysql_password()
    if not pwd:
        return None
    proc = subprocess.run(
        [
            "docker", "exec", "-i", MYSQL_CONTAINER,
            "mysql", "--default-character-set=utf8mb4",
            "-uroot", f"-p{pwd}", "-N", "-B", MYSQL_DB, "-e", sql,
        ],
        capture_output=True, text=True, timeout=60,
    )
    if proc.returncode != 0:
        return None
    return [line.split("\t") for line in proc.stdout.strip().splitlines() if line]


def db_available() -> bool:
    rows = db("SELECT 1;")
    return bool(rows and rows[0][0] == "1")


def login() -> str | None:
    status, payload, _ = request(
        "POST", "/api/user/login", {"username": ROOT_USER, "password": ROOT_PASSWORD}
    )
    if status != 200 or not payload.get("success"):
        return None
    token = (payload.get("data") or {}).get("access_token")
    return token or None


def find_admin_row(token: str, model_name: str) -> dict | None:
    status, payload, _ = request(
        "GET",
        "/api/models/search?page_size=100&keyword=" + urllib.parse.quote(model_name),
        token=token,
    )
    if status != 200:
        return None
    data = payload.get("data")
    items = data.get("items") if isinstance(data, dict) else data
    for item in items or []:
        if item.get("model_name") == model_name:
            return item
    return None


def catalog_names() -> list[str]:
    status, payload, _ = request("GET", "/api/models")
    if status != 200:
        return []
    data = payload.get("data")
    if not isinstance(data, list):
        return []
    return [entry.get("model_name", "") for entry in data]


def catalog_entry(model_name: str) -> dict | None:
    status, payload, _ = request("GET", "/api/models")
    if status != 200:
        return None
    for entry in payload.get("data") or []:
        if entry.get("model_name") == model_name:
            return entry
    return None


def main() -> int:
    print(f"base={BASE}  mysql={'yes' if db_available() else 'no'}\n")

    token = login()
    if not check("root 登录取得会话", token is not None):
        print("无法登录，后续管理用例全部无法执行。")
        return 1

    # ---------------------------------------------------------------- 路由与凭证
    print("\n== 路由边界与凭证 ==")
    status, payload, headers = request("GET", "/api/models")
    rows = payload.get("data") if isinstance(payload.get("data"), list) else None
    check("匿名 GET /api/models 返回目录", status == 200 and rows is not None,
          f"status={status} type={type(payload.get('data')).__name__}")
    check("目录每行都有 model_name", bool(rows) and all(r.get("model_name") for r in rows))

    status_anon, payload_anon, _ = request("GET", "/api/models/")
    check("匿名 GET /api/models/ 被鉴权拦下", status_anon in (401, 403), f"got {status_anon}")

    status_admin, payload_admin, _ = request("GET", "/api/models/?page_size=1000", token=token)
    admin_items = (payload_admin.get("data") or {}).get("items") if status_admin == 200 else None
    check("会话 GET /api/models/ 返回管理分页", status_admin == 200 and isinstance(admin_items, list),
          f"status={status_admin}")

    # 这条是「同名不同路由」的实际后果：客户端多打一个斜杠就换了语义。
    check(
        "斜杠差异产生两种响应形状（契约风险）",
        status_anon in (401, 403) and status_admin == 200,
        "带斜杠 = 管理分页，不带 = 公开目录",
    )
    public_names = {r.get("model_name") for r in rows or []}
    admin_names = {i.get("model_name") for i in admin_items or []}
    # 目录按「有没有渠道」定集合，管理端按「有没有元数据行」定集合，两者本来
    # 不等：有渠道没元数据的模型只在目录，有元数据没渠道的只在管理端。
    if db_available():
        ability_rows = db("SELECT DISTINCT model FROM abilities WHERE enabled = 1;") or []
        ability_names = {row[0] for row in ability_rows if row and not row[0].startswith("@")}
        check("目录集合等于可售集合", public_names == ability_names,
              f"仅目录有={sorted(public_names - ability_names)[:3]} "
              f"仅渠道有={sorted(ability_names - public_names)[:3]}")
    else:
        skip("目录集合等于可售集合", "无法连接本地 MySQL")
    check("管理端包含所有可能被目录引用的模型",
          len(admin_names) >= len(public_names),
          f"admin={len(admin_names)} public={len(public_names)}")

    status_anon_put, _, _ = request("PUT", "/api/models/", {"Id": 1})
    check("匿名 PUT 被拒", status_anon_put in (401, 403), f"got {status_anon_put}")

    status_anon_bf, _, _ = request("POST", "/api/models/backfill", {})
    check("匿名回填被拒", status_anon_bf in (401, 403), f"got {status_anon_bf}")

    cache_control = (headers.get("Cache-Control") or "").lower()
    check(
        "目录响应禁止缓存",
        "no-cache" in cache_control or "no-store" in cache_control,
        f"Cache-Control={cache_control!r}",
    )

    # ---------------------------------------------------------------- 写入可见性
    print("\n== 写入到可见的时延 ==")
    original = find_admin_row(token, MAIN_MODEL)
    if not check(f"取到 {MAIN_MODEL} 的管理行", original is not None):
        return 1

    snapshot_fields = ("description", "capabilities", "input_modalities",
                       "output_modalities", "context_length", "alias_of")
    saved = {k: original.get(k) for k in snapshot_fields}
    marker = f"E2E 写入可见性 {int(time.time())}"
    body = dict(original)
    body["description"] = marker

    status, payload, _ = request("PUT", "/api/models/", body, token=token)
    check("PUT 更新描述成功", status == 200 and payload.get("success") is not False,
          f"status={status} msg={payload.get('message')}")

    started = time.time()
    seen = False
    while time.time() - started < 3:
        entry = catalog_entry(MAIN_MODEL)
        if entry and entry.get("description") == marker:
            seen = True
            break
        time.sleep(0.2)
    check("目录接口立即反映新描述（≤3s）", seen,
          f"用 {time.time() - started:.2f}s")

    entry = catalog_entry(MAIN_MODEL)

    def norm_csv(value) -> str:
        """管理端下发 CSV 字符串，目录下发数组；按集合比较。"""
        if isinstance(value, list):
            items = value
        else:
            items = str(value or "").split(",")
        return ",".join(sorted(x.strip() for x in items if x.strip()))

    check("其它字段未被整体更新清空",
          entry is not None
          and norm_csv(entry.get("capabilities")) == norm_csv(saved["capabilities"])
          and entry.get("context_length") == saved["context_length"],
          f"capabilities={entry.get('capabilities') if entry else None}")

    # ---------------------------------------------------------------- 字段校验
    print("\n== 字段校验 ==")

    def put_and_expect_reject(field, value, label, model=MAIN_MODEL):
        row = find_admin_row(token, model)
        if row is None:
            skip(label, f"{model} 不存在")
            return
        payload_body = dict(row)
        payload_body[field] = value
        st, pl, _ = request("PUT", "/api/models/", payload_body, token=token)
        rejected = st >= 400 or pl.get("success") is False
        after = find_admin_row(token, model) or {}
        unchanged = after.get(field) == row.get(field)
        check(label, rejected and unchanged,
              f"status={st} rejected={rejected} unchanged={unchanged}")

    put_and_expect_reject("capabilities", "not_a_capability", "非法 capability 被拒且不落库")
    put_and_expect_reject("input_modalities", "hologram", "非法模态被拒且不落库")
    put_and_expect_reject("output_modalities", "smell", "非法输出模态被拒且不落库")
    put_and_expect_reject("alias_of", MAIN_MODEL, "alias_of 自指被拒")
    put_and_expect_reject("alias_of", ALIAS_MODEL, "alias_of 指向别名（链式）被拒")

    # 指向不存在的模型是允许的：主模型可能还没建，前端只是不折叠。
    ghost = f"ghost-{int(time.time())}"
    row = find_admin_row(token, MAIN_MODEL)
    if row is not None:
        payload_body = dict(row)
        payload_body["alias_of"] = ghost
        st, pl, _ = request("PUT", "/api/models/", payload_body, token=token)
        check("alias_of 指向不存在的模型被接受", st == 200 and pl.get("success") is not False,
              f"status={st}")
        entry = catalog_entry(MAIN_MODEL)
        check("目录仍下发该 alias_of（前端据此判断是否折叠）",
              entry is not None and entry.get("alias_of") == ghost,
              f"alias_of={entry.get('alias_of') if entry else None}")

    # 恢复
    row = find_admin_row(token, MAIN_MODEL)
    if row is not None:
        restore = dict(row)
        restore["description"] = saved["description"] or ""
        restore["alias_of"] = saved["alias_of"] or ""
        request("PUT", "/api/models/", restore, token=token)
        back = catalog_entry(MAIN_MODEL) or {}
        check("恢复原值", back.get("description") == (saved["description"] or "")
              and (back.get("alias_of") or "") == (saved["alias_of"] or ""),
              f"desc={back.get('description')!r} alias={back.get('alias_of')!r}")

    # ---------------------------------------------------------------- 回填幂等
    print("\n== 元数据回填幂等 ==")
    st1, pl1, _ = request("POST", "/api/models/backfill", {}, token=token)
    d1 = pl1.get("data") or {}
    check("首次回填成功", st1 == 200 and pl1.get("success") is True, f"status={st1}")
    check("已存在的模型不重复创建", int(d1.get("created", -1)) == 0,
          f"created={d1.get('created')} skipped={d1.get('skipped')}")
    st2, pl2, _ = request("POST", "/api/models/backfill", {}, token=token)
    d2 = pl2.get("data") or {}
    check("重复回填结果相同", st2 == 200 and d2.get("created") == d1.get("created")
          and d2.get("skipped") == d1.get("skipped"),
          f"{d1} -> {d2}")

    # ---------------------------------------------------------------- 价格快照
    print("\n== 价格快照 ==")
    if not db_available():
        skip("价格快照用例", "无法连接本地 MySQL")
    else:
        history_rows = db(
            "SELECT COUNT(*) FROM model_price_histories;"
        )
        base_rows = int(history_rows[0][0]) if history_rows else 0

        st, opts, _ = request("GET", "/api/option/", token=token)
        option_list = opts.get("data") if isinstance(opts.get("data"), list) else []
        ratio_opt = next((o for o in option_list if o.get("key") == "ModelRatio"), None)
        check("取到 ModelRatio 配置", ratio_opt is not None, f"status={st}")

        if ratio_opt is not None:
            original_value = ratio_opt.get("value")
            ratios = json.loads(original_value)
            # 选目录里存在的模型，否则快照任务不会为它取到价格行。
            target = MAIN_MODEL if MAIN_MODEL in ratios else next(
                (n for n in catalog_names() if n in ratios), None
            )
            check("选到可改价的目录模型", target is not None, f"target={target}")

            if target is not None:
                before = ratios[target]

                def save_ratio(new_value: float) -> tuple[int, dict]:
                    updated = dict(ratios)
                    updated[target] = new_value
                    return request(
                        "PUT", "/api/option/",
                        {"key": "ModelRatio", "value": json.dumps(updated)},
                        token=token,
                    )[:2]

                def newest_hash(name: str) -> str:
                    out = db(
                        f"SELECT price_hash, comparable FROM model_price_histories "
                        f"WHERE model_name = '{name}' ORDER BY effective_at DESC, id DESC LIMIT 1;"
                    )
                    return f"{out[0][0]}:{out[0][1]}" if out else ""

                hash_before = newest_hash(target)
                new_ratio = round(before * 0.5 + 0.01, 6)
                st, pl = save_ratio(new_ratio)
                check("保存 ModelRatio 成功", st == 200 and pl.get("success") is not False,
                      f"status={st} msg={pl.get('message')}")

                hash_after = newest_hash(target)
                # 行数不是判据：单模型最多 4 行，到达上限后插入不改变总数。
                check("价格变动写入历史（最新指纹变化）",
                      bool(hash_after) and hash_after != hash_before,
                      f"{hash_before} -> {hash_after}")
                check("历史记录的可比价是新价",
                      hash_after.split(":")[-1].startswith(str(round(new_ratio * 2, 3))[:5]),
                      f"comparable={hash_after.split(':')[-1]} 期望≈{new_ratio * 2:.4f}")

                # 快照写入与 /api/models 的读取之间有一个可观测量级的窗口；
                # 断言「最终可见」而不是「立刻可见」，否则测的是调度运气。
                deadline = time.time() + 8
                entry: dict = {}
                while time.time() - deadline < 0:
                    entry = catalog_entry(target) or {}
                    if isinstance(entry.get("price_change_percent"), (int, float)):
                        break
                    time.sleep(0.2)
                pct = entry.get("price_change_percent")
                check("目录最终下发价格变动幅度",
                      isinstance(pct, (int, float)) and pct != 0,
                      f"price_change_percent={pct}")
                check("变动方向为降价", isinstance(pct, (int, float)) and pct < 0,
                      f"price_change_percent={pct}")
                check("变动带时间戳", int(entry.get("price_changed_at") or 0) > 0,
                      f"price_changed_at={entry.get('price_changed_at')}")

                # 同值再存：指纹相同，不该产生新行
                rows_before_same = db(
                    f"SELECT COUNT(*) FROM model_price_histories WHERE model_name = '{target}';"
                )
                st, pl = save_ratio(new_ratio)
                rows_after_same = db(
                    f"SELECT COUNT(*) FROM model_price_histories WHERE model_name = '{target}';"
                )
                check("相同价格重复保存不写历史",
                      st == 200 and rows_before_same[0][0] == rows_after_same[0][0],
                      f"{rows_before_same[0][0]} -> {rows_after_same[0][0]}")

                # 连续改价 5 次，验证每模型最多 4 行
                for i in range(5):
                    save_ratio(round(before * (0.3 + i * 0.1) + 0.001, 6))
                keep_rows = db(
                    f"SELECT COUNT(*) FROM model_price_histories WHERE model_name = '{target}';"
                )
                check("单模型历史保留不超过 4 行",
                      keep_rows is not None and int(keep_rows[0][0]) <= 4,
                      f"rows={keep_rows[0][0] if keep_rows else '?'}")

                # 非价格 key 不该触发快照
                rows_before_site = db("SELECT COUNT(*) FROM model_price_histories;")
                request("PUT", "/api/option/",
                        {"key": "SystemName", "value": "APIDUO E2E"}, token=token)
                rows_after_site = db("SELECT COUNT(*) FROM model_price_histories;")
                check("非价格配置不写历史",
                      rows_before_site[0][0] == rows_after_site[0][0],
                      f"{rows_before_site[0][0]} -> {rows_after_site[0][0]}")

                # 恢复原倍率
                save_ratio(before)
                restored = json.loads(
                    next(
                        (o.get("value") for o in (request("GET", "/api/option/", token=token)[1].get("data") or [])
                         if o.get("key") == "ModelRatio"),
                        "{}",
                    )
                )
                check("恢复原倍率", abs(float(restored.get(target, 0)) - before) < 1e-9,
                      f"{restored.get(target)} vs {before}")

    # ---------------------------------------------------------------- 汇总
    passed = sum(1 for ok, _, _ in results if ok)
    failed = len(results) - passed
    print(f"\n{'=' * 60}")
    print(f"通过 {passed} / {len(results)}    失败 {failed}    跳过 {len(skips)}")
    for why in skips:
        print("  SKIP", why)
    if failed:
        print("\n失败项：")
        for ok, name, detail in results:
            if not ok:
                print(f"  - {name}  [{detail}]")
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
