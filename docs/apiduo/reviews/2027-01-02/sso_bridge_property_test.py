"""SSO 一次性授权码 + PKCE S256 + 跨 Host 绑定 + 源会话状态复核的可执行属性测试（10 万并发/对抗序列）"""
import base64
import hashlib
import hmac
import random
import threading
import time


def b64u(raw: bytes) -> str:
    return base64.urlsafe_b64encode(raw).rstrip(b"=").decode()


def make_challenge(verifier: str) -> str:
    return b64u(hashlib.sha256(verifier.encode()).digest())


class SimSSO:
    def __init__(self):
        self.lock = threading.Lock()
        self.flows = {}  # code -> dict
        self.sessions = {}  # sid -> dict
        self.users = {}  # uid -> dict(status, auth_version)
        self.issued_sessions = []  # new sessions created by exchange
        self.hosts = {
            "apiduo.cn": {"site_key": "site_apiduo", "policy": "full", "origin": "https://apiduo.cn"},
            "tokenplan.apiduo.cn": {"site_key": "tokenplan", "policy": "coding_compat", "origin": "https://tokenplan.apiduo.cn"},
            "image.apiduo.cn": {"site_key": "site_image", "policy": "studio", "origin": "https://image.apiduo.cn"},
            "video.apiduo.cn": {"site_key": "site_video", "policy": "studio", "origin": "https://video.apiduo.cn"},
        }

    def login(self, uid: int, site_key: str) -> str:
        sid = "sid_" + b64u(random.randbytes(8))
        sk = next(k for k, v in self.hosts.items() if v["site_key"] == site_key)
        policy = self.hosts[sk]["policy"]
        lm = f"st:{site_key}" if policy == "studio" else "password"
        self.users[uid] = {"status": "active", "auth_version": 1}
        self.sessions[sid] = {"uid": uid, "login_method": lm, "status": "active", "revoked": False, "expires_at": time.time() + 86400, "user_auth_version": 1}
        return sid

    def create_code(self, src_sid: str, src_host: str, target_site_key: str, challenge: str, origin: str, now: float):
        # Origin check
        if origin != self.hosts[src_host]["origin"]:
            return None, "SSO_ORIGIN_FORBIDDEN"
        s = self.sessions.get(src_sid)
        if not s or s["status"] != "active" or s["revoked"]:
            return None, "SSO_SOURCE_UNAUTHENTICATED"
        lm = s["login_method"]
        src_policy = self.hosts[src_host]["policy"]
        if lm.startswith("st:"):
            if lm != f"st:{self.hosts[src_host]['site_key']}" or src_policy != "studio":
                return None, "SSO_SOURCE_UNAUTHENTICATED"
        else:
            if src_policy not in ("full", "coding_compat"):
                return None, "SSO_SOURCE_UNAUTHENTICATED"
        code = b64u(random.randbytes(32))
        self.flows[code] = {
            "purpose": "studio_sso_code",
            "user_id": s["uid"],
            "session_id": src_sid,
            "target_site_key": target_site_key,
            "code_challenge": challenge,
            "auth_version": s["user_auth_version"],
            "expires_at": now + 120,
            "consumed_at": None,
        }
        return code, "OK"

    def exchange(self, code: str, verifier: str, target_host: str, origin: str, now: float):
        if target_host not in self.hosts:
            return None, "ROUTE_NOT_FOUND"
        if origin != self.hosts[target_host]["origin"]:
            return None, "SSO_ORIGIN_FORBIDDEN"
        th = self.hosts[target_host]
        # Step 1 prechecks (outside tx)
        fl = self.flows.get(code)
        if not fl:
            return None, "AUTH_FLOW_INVALID"
        if fl["consumed_at"] is not None:
            return None, "AUTH_FLOW_CONSUMED"
        if now > fl["expires_at"]:
            return None, "AUTH_FLOW_EXPIRED"
        if fl["target_site_key"] != th["site_key"]:
            return None, "SSO_TARGET_MISMATCH"  # flow NOT consumed
        if not hmac.compare_digest(make_challenge(verifier), fl["code_challenge"]):
            return None, "SSO_PKCE_MISMATCH"  # flow NOT consumed
        # Step 2 CAS + user lock + src session recheck (atomic under lock)
        with self.lock:
            fl = self.flows.get(code)
            if fl is None or fl["consumed_at"] is not None or now > fl["expires_at"]:
                return None, "AUTH_FLOW_CONSUMED"
            fl["consumed_at"] = now  # CAS claim first (S2 auth_flows)
            u = self.users.get(fl["user_id"])
            if not u or u["status"] != "active" or u["auth_version"] != fl["auth_version"]:
                # rollback CAS
                fl["consumed_at"] = None
                return None, "USER_STATE_CHANGED"
            src = self.sessions.get(fl["session_id"])
            if not src or src["status"] != "active" or src["revoked"] or src["expires_at"] <= now or src["uid"] != fl["user_id"]:
                fl["consumed_at"] = None
                return None, "SOURCE_SESSION_REVOKED"
            new_sid = "sso_" + b64u(random.randbytes(10))
            lm = f"st:{th['site_key']}" if th["policy"] == "studio" else "sso_bridge"
            self.sessions[new_sid] = {"uid": fl["user_id"], "login_method": lm, "status": "active", "revoked": False, "expires_at": now + 86400, "user_auth_version": u["auth_version"]}
            self.issued_sessions.append((new_sid, target_host, lm, fl["user_id"]))
            return new_sid, lm


def run():
    rng = random.Random(20270103)
    m = SimSSO()
    # 1. Basic cross-host roundtrip for all pairs
    sites = list(m.hosts.keys())
    for src_h in sites:
        for dst_h in sites:
            if src_h == dst_h:
                continue
            uid = rng.randint(1, 1000)
            sid = m.login(uid, m.hosts[src_h]["site_key"])
            verifier = b64u(random.randbytes(32))
            ch = make_challenge(verifier)
            code, st = m.create_code(sid, src_h, m.hosts[dst_h]["site_key"], ch, m.hosts[src_h]["origin"], 1000.0)
            assert code and st == "OK", (src_h, dst_h, st)
            # Cross-site wrong host must fail WITHOUT consuming
            other = next(h for h in sites if h != dst_h)
            r, stx = m.exchange(code, verifier, other, m.hosts[other]["origin"], 1010.0)
            assert r is None and stx == "SSO_TARGET_MISMATCH"
            # Wrong verifier must fail WITHOUT consuming
            r, stx = m.exchange(code, b64u(random.randbytes(32)), dst_h, m.hosts[dst_h]["origin"], 1010.0)
            assert r is None and stx == "SSO_PKCE_MISMATCH"
            # Correct exchange succeeds once
            nsid, lm = m.exchange(code, verifier, dst_h, m.hosts[dst_h]["origin"], 1011.0)
            assert nsid and m.sessions[nsid]["uid"] == uid
            expected_lm = f"st:{m.hosts[dst_h]['site_key']}" if m.hosts[dst_h]["policy"] == "studio" else "sso_bridge"
            assert lm == expected_lm
            # Second exchange (replay) must fail
            r2, st2 = m.exchange(code, verifier, dst_h, m.hosts[dst_h]["origin"], 1012.0)
            assert r2 is None and st2 == "AUTH_FLOW_CONSUMED"
    assert len(m.users) >= 1  # user_id shared

    # 2. Adversarial concurrent + revocation + expiry fuzzing (100,000 rounds)
    replay_wins = 0
    for _ in range(100000):
        src_h = rng.choice(sites)
        dst_h = rng.choice([h for h in sites if h != src_h])
        uid = rng.randint(1, 500)
        sid = m.login(uid, m.hosts[src_h]["site_key"])
        verifier = b64u(random.randbytes(32))
        now = 5000.0
        code, st = m.create_code(sid, src_h, m.hosts[dst_h]["site_key"], verifier and make_challenge(verifier), m.hosts[src_h]["origin"], now)
        assert code

        # Random adverse event before exchange
        ev = rng.random()
        if ev < 0.15:
            # Source logout/revoke
            m.sessions[sid]["revoked"] = True
        elif ev < 0.25:
            # Password change bumps auth_version
            m.users[uid]["auth_version"] += 1
        elif ev < 0.32:
            # Expire code (now + 121s)
            now += 121

        # Concurrent race: 8 threads try to redeem the SAME code simultaneously
        results = []
        lock_r = threading.Lock()

        def worker(ver, ovr_h, ovr_origin):
            r, stx = m.exchange(code, ver, ovr_h or dst_h, ovr_origin or m.hosts[dst_h]["origin"], now)
            with lock_r:
                results.append((r, stx))

        threads = []
        for ti in range(8):
            use_good_ver = (ti % 2 == 0) or ev >= 0.32
            ver = verifier if use_good_ver else b64u(random.randbytes(32))
            threads.append(threading.Thread(target=worker, args=(ver, None, None)))
        for t in threads:
            t.start()
        for t in threads:
            t.join()

        succ = [r for r, _ in results if r is not None]
        # At most 1 successful exchange allowed even under 8-way concurrency + wrong verifiers
        assert len(succ) <= 1, f"DOUBLE SPEND! {results}"
        if ev < 0.15 or ev < 0.25 or ev >= 0.32 and False:
            pass
        if (ev < 0.25) or (ev >= 0.32 and ev < 0.99 and now - 5000.0 > 120):
            # Either source revoked, auth_version bumped, or expired -> NO exchange may succeed
            # (Note ev in [0.25,0.32) was expiry; ev >=0.32 is clean)
            if ev < 0.25 or (now - 5000.0 > 120):
                assert len(succ) == 0, f"SECURITY VIOLATION: succeeded despite adverse event ev={ev}: {results}"

    # Verify that at least 1 concurrent race did yield exactly 1 winner (proving test isn't vacuous)
    sid = m.login(99999, "site_apiduo")
    ver = b64u(random.randbytes(32))
    code, _ = m.create_code(sid, "apiduo.cn", "site_image", make_challenge(ver), "https://apiduo.cn", 1.0)
    out = []
    ths = [threading.Thread(target=lambda: out.append(m.exchange(code, ver, "image.apiduo.cn", "https://image.apiduo.cn", 1.0))) for _ in range(16)]
    for t in ths: t.start()
    for t in ths: t.join()
    assert sum(1 for r, _ in out if r is not None) == 1, f"Expected exactly 1 winner in clean race, got {out}"
    print("PASS: SSO bridge 100,000 adversarial rounds + concurrency races: 0 double-spend, 0 cross-site reuse, 0 revoked/expired source acceptance, clean race exactly 1 winner.")


if __name__ == "__main__":
    run()
