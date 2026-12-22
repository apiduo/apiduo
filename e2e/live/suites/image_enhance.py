#!/usr/bin/env python3
"""图片增强编排整链端到端：真网关 + 记录式假上游。

链路口径（docs/apiduo/image-enhance-pipeline.md）：
- 客户端只请求基座模型（公开名）；网关按渠道 enhance.steps 依次调用步骤模型；
- 步骤模型可以有自己的 model_mapping：发到上游 body.model 必须是映射后的名字
  （图片协议 planner 丢映射的回归就在这里）；
- 每一步的 image 是上一步的产物引用，客户端最终只拿到最后一步的一张图；
- 整链路只结算一次、只写一条消费日志；
- 某步失败必须 502 + skip-retry：基座不重放、基座渠道不被禁用、错误不回传内部模型名。

断言全部落在假上游实际收到的路径与 JSON body 上，外加管理面日志与响应体。
"""

import json
import os
import time
import urllib.error
import urllib.request

BASE = os.environ.get("E2E_BASE", "http://127.0.0.1:39420")
RELAY = os.environ.get("E2E_RELAY_KEY", "")
ADMIN = (os.environ.get("E2E_ADMIN", "admin"), os.environ.get("E2E_ADMIN_PW", "apiduo-test-2026"))
UPSTREAM = os.environ.get("E2E_UPSTREAM", "http://127.0.0.1:39403")
LOG = os.environ.get("E2E_IMAGE_LOG", "/tmp/apiduo-e2e/image.log")
DEAD = "http://127.0.0.1:39498"  # 没有监听：连接被拒，用来模拟步骤上游故障

OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}))
rows = []


def check(name, ok, detail=""):
    rows.append((ok, name, detail))
    print(("PASS " if ok else "FAIL ") + name + ((" | " + detail) if detail else ""))


def call(method, path, body=None, token=None, timeout=60):
    data = json.dumps(body).encode() if body is not None else None
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(BASE + path, data=data, headers=headers, method=method)
    try:
        with OPENER.open(req, timeout=timeout) as resp:
            status, raw = resp.status, resp.read()
    except urllib.error.HTTPError as err:
        status, raw = err.code, err.read()
    try:
        parsed = json.loads(raw or b"{}")
    except Exception:
        parsed = raw.decode("utf-8", "replace")
    return status, parsed


def admin():
    st, res = call("POST", "/api/user/login", {"username": ADMIN[0], "password": ADMIN[1]})
    if st != 200 or not isinstance(res, dict) or not res.get("success"):
        raise SystemExit(f"admin login failed: HTTP {st} {res}")
    return res["data"]["access_token"]


def relay(method, path, body):
    return call(method, path, body, token=RELAY, timeout=120)


def log_rows():
    with open(LOG, encoding="utf-8") as fh:
        return [json.loads(line) for line in fh if line.strip()]


def channels(token):
    st, res = call("GET", "/api/channel/?p=0&page_size=100", token=token)
    return ((res.get("data") or {}).get("items")) or []


def stored(token, name):
    for item in channels(token):
        if item.get("name") == name:
            return json.loads(item["settings"])
    raise SystemExit(f"channel {name} not found")


def drop(token, prefix="e2e-enh-"):
    for item in channels(token):
        if str(item.get("name", "")).startswith(prefix):
            call("DELETE", f"/api/channel/{item['id']}", token=token)


def create(token, name, model, mapping, settings, base_url=UPSTREAM):
    channel = {"name": name, "type": 58, "key": "sk-e2e", "base_url": base_url,
               "models": model, "group": "default", "priority": 0, "weight": 0, "status": 1,
               "model_mapping": json.dumps(mapping, ensure_ascii=False),
               "settings": json.dumps(settings, ensure_ascii=False)}
    return call("POST", "/api/channel/", {"mode": "single", "channel": channel}, token=token)


def wait_visible(token, model, timeout=20):
    """渠道创建后等内存能力表同步（SYNC_FREQUENCY=1s），再让保存期校验能查到步骤渠道。"""
    deadline = time.time() + timeout
    while time.time() < deadline:
        for item in channels(token):
            names = [m.strip() for m in (item.get("models") or "").split(",")]
            if model in names:
                time.sleep(2)
                return True
        time.sleep(1)
    return False


def admin_rows(token, n=20):
    st, res = call("GET", f"/api/log/?p=0&page_size={n}&type=2", token=token)
    data = res.get("data") if isinstance(res, dict) else None
    if isinstance(data, dict):
        return data.get("items") or []
    return data or []


def newest_log_id(token):
    items = admin_rows(token, 1)
    return int(items[0].get("id") or 0) if items else 0


def wait_log_after(token, prev_id, timeout=8.0):
    deadline = time.time() + timeout
    while time.time() < deadline:
        items = admin_rows(token, 5)
        for item in items:
            if int(item.get("id") or 0) > int(prev_id or 0):
                return item
        time.sleep(0.2)
    return None


def main():
    if not RELAY:
        raise SystemExit("E2E_RELAY_KEY is required (run via run_all.sh)")
    at = admin()
    call("PUT", "/api/option/", {"key": "performance_setting.monitor_disk_threshold", "value": "99"}, token=at)
    drop(at)

    # ---------- S1：保存期校验：步骤模型在任何分组都没有渠道时必须被拒 ----------
    st, res = create(at, "e2e-enh-missing", "e2e-enh-missing",
                     {"e2e-enh-missing": "e2e-vendor-missing"},
                     {"primary_endpoint": "/v1/images/enh-missing",
                      "image_protocol": {"enabled": True, "upstream": "ark",
                                         "enhance": {"enabled": True,
                                                     "steps": [{"model": "e2e-enh-ghost"}]}}})
    message = json.dumps(res, ensure_ascii=False)
    check("S1 步骤模型无渠道的渠道被保存期拒绝",
          st == 200 and not res.get("success") and "e2e-enh-ghost" in message,
          f"HTTP {st} {message[:160]}")
    check("S1 被拒渠道未落库",
          not any(it.get("name") == "e2e-enh-missing" for it in channels(at)))

    # ---------- 建步骤渠道（先步骤、后基座；基座保存期会检查步骤渠道存在） ----------
    ark = {"enabled": True, "upstream": "ark"}
    # 注意：① settings 故意不带 advanced_custom —— 图片协议渠道的五个入口默认
    # 接管，保存期必须把空配置归一落库（{"advanced_routes": []}），否则保存能过、
    # 第一次出图才 500 advanced_custom is required。
    # ② 主端点必须是含 /images/ 的图片路径（WithChannelPrimary 的判据），否则
    # 会被当成非图片路径忽略、回落到默认 /v1/images/generations。
    steps = [
        ("e2e-enh-sr1", "e2e-vendor-sr1",
         {"primary_endpoint": "/v1/images/enh-sr1", "image_protocol": ark}, UPSTREAM),
        ("e2e-enh-sr2", "e2e-vendor-sr2",
         {"primary_endpoint": "/v1/images/enh-sr2", "image_protocol": ark}, UPSTREAM),
        ("e2e-enh-bad", "e2e-vendor-bad",
         {"primary_endpoint": "/v1/images/enh-bad", "image_protocol": ark}, DEAD),
    ]
    for name, vendor, settings, base_url in steps:
        st, res = create(at, name, name, {name: vendor}, settings, base_url)
        check(f"建步骤渠道 {name}", st == 200 and res.get("success"),
              f"HTTP {st} {json.dumps(res, ensure_ascii=False)[:140]}")
        check(f"步骤渠道 {name} 生效", wait_visible(at, name))

    chain_settings = {
        "primary_endpoint": "/v1/images/enh-base",
        "image_protocol": {
            "enabled": True, "upstream": "ark",
            "enhance": {
                "enabled": True, "max_output": 4096, "timeout_seconds": 60,
                "steps": [
                    {"model": "e2e-enh-sr1", "size": "none", "prompt": "none"},
                    {"model": "e2e-enh-sr2", "size": "target", "prompt": "fixed", "prompt_value": "sharpen"},
                ],
            },
        },
    }
    st, res = create(at, "e2e-enh-base", "e2e-enh-base", {"e2e-enh-base": "e2e-vendor-base"}, chain_settings)
    check("建增强编排基座渠道通过保存期校验", st == 200 and res.get("success"),
          f"HTTP {st} {json.dumps(res, ensure_ascii=False)[:200]}")
    check("基座渠道生效", wait_visible(at, "e2e-enh-base"))
    base_stored = stored(at, "e2e-enh-base")
    check("E0 省略 advanced_custom 保存时补空归一落库",
          base_stored.get("advanced_custom") == {"advanced_routes": []},
          repr(base_stored.get("advanced_custom")))
    step_stored = stored(at, "e2e-enh-sr1")
    check("E0 步骤渠道同样归一",
          step_stored.get("advanced_custom") == {"advanced_routes": []},
          repr(step_stored.get("advanced_custom")))

    # 更新路径（PUT /api/channel/）走同一校验：把已存 settings 的 advanced_custom
    # 删掉再保存，必须同样补空归一落库。
    base_item = next(it for it in channels(at) if it.get("name") == "e2e-enh-base")
    update_settings = {k: v for k, v in stored(at, "e2e-enh-base").items() if k != "advanced_custom"}
    update_body = {k: base_item[k] for k in ("id", "name", "type", "key", "base_url", "models", "group", "priority", "weight")}
    update_body["settings"] = json.dumps(update_settings, ensure_ascii=False)
    st, res = call("PUT", "/api/channel/", update_body, token=at)
    upd_stored = stored(at, "e2e-enh-base")
    check("E0 更新渠道同样补空归一",
          st == 200 and res.get("success")
          and upd_stored.get("advanced_custom") == {"advanced_routes": []},
          f"HTTP {st} {json.dumps(res, ensure_ascii=False)[:140]} adv={upd_stored.get('advanced_custom')!r}")
    check("E0 更新后渠道仍生效", wait_visible(at, "e2e-enh-base"))

    fail_settings = {
        "primary_endpoint": "/v1/images/enh-fail-base",
        "image_protocol": {
            "enabled": True, "upstream": "ark",
            "enhance": {"enabled": True, "timeout_seconds": 60,
                        "steps": [{"model": "e2e-enh-sr1"}, {"model": "e2e-enh-bad"}]},
        },
    }
    st, res = create(at, "e2e-enh-fail", "e2e-enh-fail", {"e2e-enh-fail": "e2e-vendor-fail"}, fail_settings)
    check("建故障链基座渠道通过保存期校验", st == 200 and res.get("success"),
          f"HTTP {st} {json.dumps(res, ensure_ascii=False)[:160]}")
    check("故障链基座渠道生效", wait_visible(at, "e2e-enh-fail"))

    # ---------- E1：images 入口两步整链（基座与步骤都带 model_mapping） ----------
    prev_log = newest_log_id(at)
    before = len(log_rows())
    st, res = relay("POST", "/v1/images/generations",
                    {"model": "e2e-enh-base", "prompt": "base-prompt", "size": "2048x1024"})
    new = log_rows()[before:]
    body = res if isinstance(res, dict) else {}
    raw = json.dumps(body, ensure_ascii=False)
    data = body.get("data") or []
    final_url = f"https://cdn.example.com/mock-{new[2]['seq']}.png" if len(new) >= 3 else ""
    check("E1 整链请求 200", st == 200, f"HTTP {st} {raw[:200]}")
    check("E1 回包只有一张图且是最后一步产物",
          len(data) == 1 and final_url != "" and data[0].get("url") == final_url,
          f"url={(data[0].get('url') if data else None)} want={final_url}")
    check("E1 回包不泄露上游/步骤模型名",
          all(x not in raw for x in ("e2e-vendor-", "e2e-enh-sr", "e2e-enh-base")), raw[:200])
    check("E1 上游恰好收到 3 次调用（基座 + 两步）", len(new) == 3,
          json.dumps([(e.get("path"), (e.get("json") or {}).get("model")) for e in new], ensure_ascii=False))
    paths = [e.get("path") for e in new]
    check("E1 调用顺序：基座 → sr1 → sr2",
          paths == ["/v1/images/enh-base", "/v1/images/enh-sr1", "/v1/images/enh-sr2"], repr(paths))
    models = [(e.get("json") or {}).get("model") for e in new]
    check("E1 三步 body.model 都是映射后的上游名",
          models == ["e2e-vendor-base", "e2e-vendor-sr1", "e2e-vendor-sr2"], repr(models))

    base_json = (new[0].get("json") or {}) if len(new) > 0 else {}
    sr1_json = (new[1].get("json") or {}) if len(new) > 1 else {}
    sr2_json = (new[2].get("json") or {}) if len(new) > 2 else {}
    base_out = f"https://cdn.example.com/mock-{new[0]['seq']}.png" if len(new) > 0 else ""
    sr1_out = f"https://cdn.example.com/mock-{new[1]['seq']}.png" if len(new) > 1 else ""
    check("E1 基座收到客户端 prompt/目标 size、无输入图",
          base_json.get("prompt") == "base-prompt" and base_json.get("size") == "2048x1024"
          and base_json.get("image_count") == 0,
          json.dumps({k: base_json.get(k) for k in ("prompt", "size", "image_count")}, ensure_ascii=False))
    check("E1 sr1 的 image 是基座产物、prompt/size 均不透传",
          sr1_json.get("image_first") == base_out
          and sr1_json.get("image_count") == 1 and not sr1_json.get("prompt") and not sr1_json.get("size"),
          json.dumps({k: sr1_json.get(k) for k in ("image_first", "prompt", "size", "image_count")}, ensure_ascii=False)[:200])
    check("E1 sr2 的 image 是 sr1 产物、prompt=fixed、size=target",
          sr2_json.get("image_first") == sr1_out
          and sr2_json.get("image_count") == 1
          and sr2_json.get("prompt") == "sharpen" and sr2_json.get("size") == "2048x1024",
          json.dumps({k: sr2_json.get(k) for k in ("image_first", "prompt", "size", "image_count")}, ensure_ascii=False)[:200])

    log_row = wait_log_after(at, prev_log)
    time.sleep(0.5)
    new_logs = [r for r in admin_rows(at, 20) if int(r.get("id") or 0) > int(prev_log or 0)]
    check("E1 只写一条消费日志（基座公开名）",
          log_row is not None and log_row.get("model_name") == "e2e-enh-base",
          json.dumps(log_row, ensure_ascii=False)[:200] if log_row else "no new row")
    check("E1 步骤不单独计费/记日志", len(new_logs) == 1,
          f"new_rows={len(new_logs)} models={[r.get('model_name') for r in new_logs]}")

    # ---------- E2：chat 入口同样走完整编排链 ----------
    before = len(log_rows())
    st, res = relay("POST", "/v1/chat/completions",
                    {"model": "e2e-enh-base", "messages": [{"role": "user", "content": "chat-enh"}]})
    new = log_rows()[before:]
    raw = json.dumps(res, ensure_ascii=False)
    content = ""
    try:
        content = res["choices"][0]["message"]["content"]
    except Exception:
        pass
    chat_final = f"https://cdn.example.com/mock-{new[2]['seq']}.png" if len(new) >= 3 else ""
    check("E2 chat 入口整链 200", st == 200, f"HTTP {st} {raw[:200]}")
    check("E2 chat 回包交付最后一步产物",
          isinstance(content, str) and chat_final != ""
          and f"![image]({chat_final})" in content, repr(content)[:200])
    check("E2 chat 回包不泄露上游模型名", "e2e-vendor-" not in raw, raw[:200])
    chat_paths = [e.get("path") for e in new]
    chat_models = [(e.get("json") or {}).get("model") for e in new]
    chat_prompts = [(e.get("json") or {}).get("prompt") for e in new]
    check("E2 chat 整链同样 3 次、映射与 prompt 来源一致",
          chat_paths == ["/v1/images/enh-base", "/v1/images/enh-sr1", "/v1/images/enh-sr2"]
          and chat_models == ["e2e-vendor-base", "e2e-vendor-sr1", "e2e-vendor-sr2"]
          and chat_prompts == ["chat-enh", "", "sharpen"],
          f"paths={chat_paths} models={chat_models} prompts={chat_prompts}")

    # ---------- E3：步骤失败隔离（502、基座不重放、渠道不禁用、不泄露内部名） ----------
    before = len(log_rows())
    st, res = relay("POST", "/v1/images/generations", {"model": "e2e-enh-fail", "prompt": "fail-chain"})
    new = log_rows()[before:]
    raw = json.dumps(res, ensure_ascii=False)
    check("E3 步骤失败整链 502", st == 502, f"HTTP {st} {raw[:200]}")
    check("E3 错误不回传内部步骤模型/渠道地址",
          all(x not in raw for x in ("e2e-enh-sr1", "e2e-enh-bad", "e2e-vendor-", "39498", "127.0.0.1")),
          raw[:200])
    fail_paths = [e.get("path") for e in new]
    fail_models = [(e.get("json") or {}).get("model") for e in new]
    check("E3 基座不重放：基座 1 次、sr1 1 次，故障步骤零出站",
          fail_paths == ["/v1/images/enh-fail-base", "/v1/images/enh-sr1"]
          and fail_models == ["e2e-vendor-fail", "e2e-vendor-sr1"],
          f"paths={fail_paths} models={fail_models}")
    table = {it.get("name"): it for it in channels(at)}
    check("E3 编排失败不禁用基座与已成功步骤渠道",
          (table.get("e2e-enh-fail") or {}).get("status") == 1
          and (table.get("e2e-enh-sr1") or {}).get("status") == 1,
          f"fail={((table.get('e2e-enh-fail') or {}).get('status'))} sr1={((table.get('e2e-enh-sr1') or {}).get('status'))}")

    drop(at)

    failed = [r for r in rows if not r[0]]
    print(f"\n共 {len(rows)} 项，失败 {len(failed)}")
    return 1 if failed else 0


if __name__ == "__main__":
    raise SystemExit(main())
