#!/usr/bin/env python3
"""模型广场后端契约测试：直接打 HTTP，不经浏览器。"""
import json
import sys
import urllib.error
import urllib.request

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:3000"
passed = 0
failed = []


def check(name, condition, detail=""):
    global passed
    if condition:
        passed += 1
        print(f"  ok   {name}")
    else:
        failed.append(f"{name} {detail}".strip())
        print(f"  FAIL {name} {detail}".strip())


def get(path, expect=200):
    req = urllib.request.Request(BASE + path, headers={"accept": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=15) as r:
            return r.status, json.loads(r.read() or b"{}")
    except urllib.error.HTTPError as e:
        try:
            return e.code, json.loads(e.read() or b"{}")
        except Exception:
            return e.code, {}
    except Exception as e:
        return 0, {"error": str(e)}


print("== 基础可用性 ==")
status, body = get("/api/status")
check("status 200", status == 200, f"got {status}")
check("status success", body.get("success") is True)

print("== GET /api/models 契约 ==")
status, catalog = get("/api/models")
check("catalog 200", status == 200, f"got {status}")
check("catalog success", catalog.get("success") is True)
rows = catalog.get("data")
check("data 是数组", isinstance(rows, list), f"got {type(rows).__name__}")

required = {"model_name", "status", "enable_groups", "supported_endpoint_types"}
optional = {
    "description", "icon", "tags", "vendor_id", "vendor_name",
    "context_length", "max_output_tokens", "input_modalities",
    "output_modalities", "capabilities", "release_date", "alias_of",
    "price_changed_at", "price_change_percent", "kind",
}
all_keys = set()
if isinstance(rows, list) and rows:
    for row in rows:
        all_keys |= set(row)
    check("必填字段齐全", required <= all_keys, f"missing {required - all_keys}")
    check("无未声明字段", all_keys <= required | optional, f"extra {all_keys - required - optional}")
    check("model_name 非空", all(row.get("model_name") for row in rows))
    check("status 全为 1", all(row.get("status") == 1 for row in rows))
    check(
        "kind 只有 model/tool/file",
        all(row.get("kind") in (None, "model", "tool", "file") for row in rows),
        f"got {sorted({row.get('kind') for row in rows})}",
    )
    check(
        "模态为数组",
        all(
            isinstance(row.get(k, []), list)
            for row in rows
            for k in ("input_modalities", "output_modalities", "capabilities")
        ),
    )
    check(
        "catalog 不含渠道身份",
        not any(k in all_keys for k in ("channel_id", "channel_name", "channel_type")),
    )
else:
    print("  (catalog 为空，跳过字段断言)")

print("== GET /api/pricing 契约 ==")
status, pricing = get("/api/pricing")
check("pricing 200", status == 200, f"got {status}")
price_rows = pricing.get("data") or []
check("pricing 有模型", len(price_rows) > 0, f"got {len(price_rows)}")
check("pricing 带 vendors", isinstance(pricing.get("vendors"), list))
check("pricing 带 endpoint 表", isinstance(pricing.get("supported_endpoint"), dict))

print("== 两个接口的一致性 ==")
if isinstance(rows, list) and price_rows:
    catalog_names = {r["model_name"] for r in rows}
    pricing_names = {r["model_name"] for r in price_rows}
    check(
        "catalog 是 pricing 的子集",
        catalog_names <= pricing_names,
        f"多出 {sorted(catalog_names - pricing_names)[:5]}",
    )
    check(
        "别名指向存在的主模型",
        all(r.get("alias_of") in pricing_names for r in rows if r.get("alias_of")),
    )
    check(
        "不含内部能力名（@ 前缀）",
        not any(r["model_name"].startswith("@") for r in rows),
        f"多出 {[r['model_name'] for r in rows if r['model_name'].startswith('@')][:3]}",
    )
    changed = [r for r in rows if r.get("price_change_percent") is not None]
    check("价格变动字段成对出现", all("price_changed_at" in r for r in changed))
    check("变动比例在合理区间", all(-1 < r["price_change_percent"] < 5 for r in changed))

print("== 鉴权 ==")
status, body = get("/api/models/backfill")
check("backfill 未登录被拒", status in (401, 403), f"got {status}")

print("== 不存在的路由 ==")
status, _ = get("/api/models/does-not-exist")
# 未鉴权时未知路径由中间件挡成 401，鉴权后才轮到 404；两者都不能是 200。
check("GET /api/models/:name 不返回数据", status in (401, 403, 404), f"got {status}")

print()
print(f"通过 {passed}，失败 {len(failed)}")
if failed:
    for item in failed:
        print("  - " + item)
    sys.exit(1)
