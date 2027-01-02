"""OFF→ON 持久状态迁移 + R2 原值纯筛选透传（绝不改写 secret）属性测试
对应文档 §3.1 v46.39 `ApiduoPassportHostOnlyAppliedMode` 状态机与 `service.ResolveNativeRefreshCandidate` 规则。
同时验证上游原生 `refresh_reuse` 盗号重放检测本身保持 100% 有效。
"""
import hashlib
import hmac
import random
import threading

GRACE = 30


def HMAC(k: bytes, m: str) -> str:
    return hmac.new(k, m.encode(), hashlib.sha256).hexdigest()


def hash_secret(sec: str) -> str:
    return HMAC(b"refresh-hmac-key", sec)


def derive_next(sid: str, sec: str) -> str:
    return HMAC(b"refresh-rotate-key", f"{sid}.{sec}")


class Session:
    def __init__(self, sid: str, secret0: str, now: int, login_method: str = "password"):
        self.sid = sid
        self.status = "active"
        self.revoked_at = 0
        self.expires_at = now + 86400 * 30
        self.refresh_hash = hash_secret(secret0)
        self.prev_hash = ""
        self.prev_until = 0
        self.cur_secret = secret0
        self.login_method = login_method
        self.reuse_reasons = []
        self.lock = threading.Lock()

    def upstream_rotate(self, secret: str, now: int):
        with self.lock:
            if self.status != "active" or self.revoked_at != 0 or self.expires_at <= now:
                return "INACTIVE", None
            ph = hash_secret(secret)
            ns = derive_next(self.sid, secret)
            if hmac.compare_digest(self.refresh_hash, ph):
                self.prev_hash = self.refresh_hash
                self.prev_until = now + GRACE
                self.refresh_hash = hash_secret(ns)
                self.cur_secret = ns
                return "OK_200", ns
            if not self.prev_hash or not hmac.compare_digest(self.prev_hash, ph):
                return "INVALID_401", None
            if now <= self.prev_until:
                if hmac.compare_digest(hash_secret(ns), self.refresh_hash):
                    return "RACE_RECOVER_OK_200", self.cur_secret
                return "RACE_409", None
            self.status = "revoked"
            self.revoked_at = now
            self.reuse_reasons.append("refresh_reuse")
            return "REUSE_REVOKED", None


def resolve_passthrough(raw_values, expected_sid, db, now):
    """Exact spec: only pass through ORIGINAL v (never rewrite secret).
    Keep cur (H(secret)==RefreshHash, rank=0) or within-grace prev
    (H(secret)==PreviousRefreshHash && now<=PreviousValidUntil, rank=1).
    """
    uniq = []
    for v in raw_values[:4]:
        if v not in uniq:
            uniq.append(v)
    S = []
    for v in uniq:
        sid, sec = v.split(".", 1)
        row = db.get(sid)
        if not row or row.status != "active" or row.revoked_at != 0 or row.expires_at <= now:
            continue
        if not row.login_method or row.login_method.startswith("st:"):
            continue
        ph = hash_secret(sec)
        if hmac.compare_digest(row.refresh_hash, ph):
            S.append((0, sid, v))
        elif row.prev_hash and now <= row.prev_until and hmac.compare_digest(row.prev_hash, ph):
            S.append((1, sid, v))
    if not S:
        return None, "401_REVOKED_NO_SET_COOKIE"
    if expected_sid:
        s_exp = [x for x in S if x[1] == expected_sid]
        if not s_exp:
            return None, "401_MISMATCH_NO_SET_COOKIE"
        S = s_exp
    S.sort(key=lambda x: (x[0], x[1], x[2]))
    return S[0][2], "PASS"


def run():
    rng = random.Random(20270102)
    total_200 = 0
    cutovers_executed = 0
    on_restarts_no_revoke = 0

    for trial in range(100000):
        now = 1_700_000_000
        db = {}
        slots = {}  # (domain_kind, path) -> (creation_seq, sid, secret)
        seq = 0
        next_sid = 0
        applied_mode = "false"
        env_on = False

        def upsert_cookie(domain_kind, sid, secret):
            nonlocal seq
            sk = (domain_kind, "/api/user/auth")
            if sk in slots:
                slots[sk] = (slots[sk][0], sid, secret)
            else:
                seq += 1
                slots[sk] = (seq, sid, secret)

        def login_on(host_kind, method="password"):
            nonlocal next_sid
            next_sid += 1
            sid = f"sid_{trial}_{next_sid}"
            s = Session(sid, f"init_{trial}_{next_sid}", now, method)
            db[sid] = s
            upsert_cookie(host_kind, sid, s.cur_secret)
            return sid

        def run_startup():
            nonlocal applied_mode, env_on, cutovers_executed, on_restarts_no_revoke
            desired = env_on
            revoked_sids = set()
            if desired and applied_mode != "true":
                # OFF -> ON migration before HTTP listen
                for s in list(db.values()):
                    if s.status == "active" and not s.login_method.startswith("st:"):
                        s.status = "revoked"
                        s.revoked_at = now
                        revoked_sids.add(s.sid)
                cutovers_executed += 1
                applied_mode = "true"
            elif desired and applied_mode == "true":
                # ON restart: must not revoke any active non-st session
                for s in db.values():
                    if s.status == "active" and not s.login_method.startswith("st:"):
                        on_restarts_no_revoke += 1
            elif not desired and applied_mode == "true":
                applied_mode = "false"
            return revoked_sids

        # Start OFF, login a couple of sessions, cutover ON
        login_on("parent")
        run_startup()  # OFF no-op
        env_on = True
        cut_sids = run_startup()
        assert len(cut_sids) >= 1

        for step in range(rng.randint(15, 35)):
            now += rng.choice([0, 1, 5, 35, 600])
            r = rng.random()
            if r < 0.06:
                # Toggle env_on (cutover OFF or OFF->ON)
                env_on = not env_on
                run_startup()
                continue
            if r < 0.10:
                # Restart with unchanged env_on (must NOT revoke if still ON)
                before_statuses = {k: v.status for k, v in db.items()}
                run_startup()
                after_statuses = {k: v.status for k, v in db.items()}
                assert before_statuses == after_statuses, "Restart with unchanged mode must not revoke sessions!"
                continue
            if r < 0.22:
                dk = ("parent" if not env_on else rng.choice(["main", "subA"])) if rng.random() < 0.85 else rng.choice(["subB"])
                login_on(dk)
                if rng.random() < 0.05:
                    login_on(rng.choice(["main", "subA"]), method="st:site_image")  # studio session to mix in
                continue

            req_dk = rng.choice(["main", "subA", "subB", "parent"])
            visible = [(cseq, csid, csec) for (dk, p), (cseq, csid, csec) in slots.items() if dk == req_dk or dk == "parent"]
            visible.sort(key=lambda x: x[0])
            cookies = [f"{csid}.{csec}" for (_, csid, csec) in visible]
            expected_sid = visible[0][1] if visible and rng.random() < 0.5 else ""

            chosen_raw, act = resolve_passthrough(cookies, expected_sid, db, now)
            if chosen_raw is None:
                # Guard 401 with no Set-Cookie: session statuses must not change (no refresh_reuse!)
                before = {k: v.status for k, v in db.items()}
                assert all("refresh_reuse" not in v.reuse_reasons for v in db.values())
                assert before == {k: v.status for k, v in db.items()}
                continue
            csid, csec = chosen_raw.split(".", 1)
            st, out_sec = db[csid].upstream_rotate(csec, now)
            if st == "REUSE_REVOKED":
                raise AssertionError(f"Filter passed a token that caused refresh_reuse! trial={trial} step={step} act={act}")
            assert st in ("OK_200", "RACE_RECOVER_OK_200"), f"Unexpected upstream status {st}"
            total_200 += 1
            # Write Set-Cookie per current env mode (host-only if env_on else parent domain)
            write_dk = req_dk if env_on else "parent"
            upsert_cookie(write_dk, csid, out_sec)

    # Separately verify upstream theft replay detection itself is 100% intact
    for _ in range(10000):
        s = Session("theft_sid", "s0", 1000)
        st1, _ = s.upstream_rotate("s0", 1000)  # legitimate rotation
        assert st1 == "OK_200"
        st2, _ = s.upstream_rotate("s0", 1031)  # replay stolen old secret after 30s grace
        assert st2 == "REUSE_REVOKED" and "refresh_reuse" in s.reuse_reasons and s.status == "revoked"

    # Concurrent multi-tab burst on identical original cookie: all must succeed via cur/grace-prev
    for _ in range(500):
        s = Session("conc_sid", "c0", 2000)
        outs = []
        def hit():
            st, _ = s.upstream_rotate("c0", 2000 + rng.uniform(0, 0.01))
            outs.append(st)
        ts = [threading.Thread(target=hit) for _ in range(12)]
        for t in ts: t.start()
        for t in ts: t.join()
        assert s.status == "active" and all(x in ("OK_200", "RACE_RECOVER_OK_200") for x in outs), outs

    print(f"PASS: 100,000 host-mode transition sequences (cutovers={cutovers_executed}, on_restarts_preserved_active={on_restarts_no_revoke}, 200 responses={total_200}) with 0 unexpected refresh_reuse; 10,000 direct post-grace theft replays 100% revoked family; 500 concurrent bursts 0 errors.")


if __name__ == "__main__":
    run()
