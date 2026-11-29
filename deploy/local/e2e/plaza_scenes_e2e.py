import json, http.cookiejar, urllib.request, urllib.error, sys

import sys
BASE = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:3101"
jar = http.cookiejar.CookieJar()
opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))
TOKEN = None
passed, failed = 0, []

def call(method, path, body=None, auth=True):
    data = json.dumps(body).encode() if body is not None else None
    headers = {"Content-Type": "application/json", "Accept": "application/json"}
    if auth and TOKEN:
        headers["Authorization"] = "Bearer " + TOKEN
    req = urllib.request.Request(BASE + path, data=data, method=method, headers=headers)
    try:
        with opener.open(req, timeout=30) as r:
            return r.status, json.loads(r.read() or b"{}")
    except urllib.error.HTTPError as e:
        try:
            return e.code, json.loads(e.read() or b"{}")
        except Exception:
            return e.code, {}

def check(name, ok, detail=""):
    global passed
    if ok:
        passed += 1
        print("  PASS", name)
    else:
        failed.append(name)
        print("  FAIL", name, detail)

print("== 0. 鉴权 ==")
st, body = call("GET", "/api/models/scenes", auth=False)
check("匿名访问被拒", st == 401 and body.get("success") is False, f"{st} {body}")

st, body = call("POST", "/api/user/login", {"username": "root", "password": "E2eTest123!"}, auth=False)
check("root 登录", st == 200 and body.get("success"), f"{st} {body}")
TOKEN = (body.get("data") or {}).get("access_token")
check("拿到 access token", bool(TOKEN))

print("== 1. 目录下发 ==")
st, catalog = call("GET", "/api/models")
data = catalog.get("data") or []
check("GET /api/models", st == 200 and catalog.get("success"))
check("目录非空", len(data) > 0, str(len(data)))
check("带 scenes 字段", "scenes" in catalog, str(list(catalog.keys())[:8]))
check("带 scene_order 字段", "scene_order" in catalog)

print("== 2. 场景读取 ==")
st, body = call("GET", "/api/models/scenes")
d = body.get("data") or {}
scenes = d.get("scenes") or []
check("GET scenes", st == 200 and body.get("success"), str(body)[:120])
check("内置 11 个", len([s for s in scenes if s.get("builtin")]) >= 11, str(len(scenes)))
check("含 matched", all("matched" in s for s in scenes))
check("含 raw", isinstance(d.get("raw"), dict) and "scenes" in d["raw"])
check("含 limits", (d.get("limits") or {}).get("scenes") == 12, str(d.get("limits")))

st, body = call("GET", "/api/models/scenes/schema")
d = body.get("data") or {}
check("GET schema", st == 200 and body.get("success"))
check("8 个条件字段", len(d.get("fields") or []) == 8, str(len(d.get("fields") or [])))
check("11 个内置定义", len(d.get("builtin_scenes") or []) == 11)
check("图标白名单", "grid" in (d.get("icons") or []))

# 备份原配置
st, opts = call("GET", "/api/option/")
backup = next((o.get("value") for o in (opts.get("data") or []) if o.get("key") == "console_setting.plaza_scenes"), None)
check("备份原始配置", backup is not None)
print("  backup:", (backup or "")[:120])

print("== 3. 写：隐藏内置 + 目录联动 ==")
st, body = call("PATCH", "/api/models/scenes/audio", {"enabled": False})
scene = (body.get("data") or {}).get("scene") or {}
check("PATCH audio", st == 200 and body.get("success") and scene.get("enabled") is False, str(body)[:160])
check("返回命中数", isinstance(scene.get("matched"), int), str(scene.get("matched")))
st, catalog = call("GET", "/api/models")
rows = catalog.get("scenes") or []
check("目录 scenes 反映隐藏", any(r.get("id") == "audio" and r.get("enabled") is False for r in rows), str(rows)[:160])

print("== 4. 写：新建自定义 ==")
st, body = call("POST", "/api/models/scenes", {
    "id": "e2e-open", "label": "E2E 开源", "icon": "sparkles",
    "conditions": [{"field": "license", "op": "eq", "value": "open"}],
})
created = (body.get("data") or {}).get("scene") or {}
check("POST 自定义", st == 200 and body.get("success") and created.get("id") == "e2e-open", str(body)[:160])
check("自定义有命中", created.get("matched", 0) > 0, str(created.get("matched")))
st, body = call("POST", "/api/models/scenes", {"id": "code", "label": "dup"})
check("拒绝内置 id", body.get("success") is False and "built-in" in (body.get("message") or ""), str(body)[:120])

print("== 5. 顺序 ==")
st, body = call("PUT", "/api/models/scenes/order", {"order": ["tool", "all", "e2e-open"]})
order = (body.get("data") or {}).get("order") or []
check("PUT order", st == 200 and body.get("success"), str(body)[:120])
check("顺序前三位", order[:3] == ["tool", "all", "e2e-open"], str(order[:5]))
st, body = call("GET", "/api/models/scenes")
check("读取顺序一致", [s["id"] for s in (body.get("data") or {}).get("scenes", [])][:3] == ["tool", "all", "e2e-open"])

print("== 6. 批量 ==")
st, body = call("POST", "/api/models/scenes/batch", {"items": [
    {"id": "chat", "patch": {"label": "对话"}},
    {"id": "code", "patch": {"enabled": False}},
    {"id": "nope", "patch": {"enabled": False}},
]})
d = body.get("data") or {}
check("batch 返回", st == 200 and body.get("success"), str(body)[:120])
check("batch 成功项", sorted(d.get("updated") or []) == ["chat", "code"], str(d.get("updated")))
check("batch 失败项", len(d.get("failed") or []) == 1 and d["failed"][0].get("id") == "nope", str(d.get("failed")))

print("== 7. 删除 ==")
st, body = call("DELETE", "/api/models/scenes/e2e-open")
check("删自定义", st == 200 and (body.get("data") or {}).get("deleted") is True, str(body)[:120])
st, body = call("DELETE", "/api/models/scenes/audio")
check("删内置=隐藏", st == 200 and (body.get("data") or {}).get("hidden") is True, str(body)[:120])
st, body = call("GET", "/api/models/scenes")
check("自定义已消失", all(s["id"] != "e2e-open" for s in (body.get("data") or {}).get("scenes", [])))

print("== 8. 恢复 ==")
st, body = call("PUT", "/api/option/", {"key": "console_setting.plaza_scenes", "value": backup})
check("恢复配置", st == 200 and body.get("success"), str(body)[:120])
st, opts = call("GET", "/api/option/")
now = next((o.get("value") for o in (opts.get("data") or []) if o.get("key") == "console_setting.plaza_scenes"), None)
check("值与备份一致", now == backup)

print(f"\n{passed} passed, {len(failed)} failed")
if failed:
    print("FAILED:", failed)
    sys.exit(1)
