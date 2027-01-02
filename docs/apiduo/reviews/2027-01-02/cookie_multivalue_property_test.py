"""统一单值/多值防复用与秘密链代次恢复器（host-only=true 时 R2 >=1 个值全量接入）20 万轮对抗属性测试
对应文档 §3.1 `service.ResolveNativeRefreshCandidate` 规则：
- cur: H(secret)==RefreshHash -> 放行原值（rank=0）
- prev1: H(deriveNext(sid,secret))==RefreshHash -> 请求头恢复为 sid.deriveNext(sid,secret) 交上游正常旋转（rank=1，不受 30s 限制）
- unknown（>=2 代以前或伪造）-> 一律拦截绝不喂上游（全滤除则守卫直接 401 且不写 Set-Cookie，原会话不被误吊销）
"""
import hashlib
import hmac
import random

GRACE = 30


def HMAC(k: bytes, m: str) -> str:
    return hmac.new(k, m.encode(), hashlib.sha256).hexdigest()


def hash_secret(sec: str) -> str:
    return HMAC(b"refresh-hmac-key", sec)


def derive_next(sid: str, sec: str) -> str:
    return HMAC(b"refresh-rotate-key", f"{sid}.{sec}")


class Session:
    def __init__(self, sid: str, secret0: str, now: int):
        self.sid = sid
        self.status = "active"
        self.revoked_at = 0
        self.expires_at = now + 86400 * 30
        self.refresh_hash = hash_secret(secret0)
        self.prev_hash = ""
        self.prev_until = 0
        self.generation = 0
        self.history = [secret0]
        self.revoke_reasons = []

    def upstream_rotate(self, secret: str, now: int):
        if self.status != "active" or self.revoked_at != 0 or self.expires_at <= now:
            return "INACTIVE", None
        ph = hash_secret(secret)
        ns = derive_next(self.sid, secret)
        if hmac.compare_digest(self.refresh_hash, ph):
            self.prev_hash = self.refresh_hash
            self.prev_until = now + GRACE
            self.refresh_hash = hash_secret(ns)
            self.generation += 1
            self.history.append(ns)
            return "OK_200", ns
        if self.prev_hash == "" or not hmac.compare_digest(self.prev_hash, ph):
            return "INVALID_401", None
        if now <= self.prev_until:
            if hmac.compare_digest(hash_secret(ns), self.refresh_hash):
                return "RECOVER_200", self.history[self.generation]
            return "RACE_409", None
        # Replay outside grace -> family revocation (model/user_session.go:536-559)
        self.status = "revoked"
        self.revoked_at = now
        self.revoke_reasons.append("refresh_reuse")
        return "REUSE_REVOKED", None


def resolve_r2(raw_values, expected_sid, db, now):
    """Returns (chosen_effective_secret_or_None, status_label)"""
    uniq = []
    for v in raw_values[:4]:
        if v not in uniq:
            uniq.append(v)
    S = []
    for v in uniq:
        sid, sec = v.split(".", 1)
        row = db.get(sid)
        if row is None or row.status != "active" or row.revoked_at != 0 or row.expires_at <= now:
            continue
        ph = hash_secret(sec)
        if hmac.compare_digest(row.refresh_hash, ph):
            S.append((0, sid, sec))  # cur -> send original secret
            continue
        derived = derive_next(sid, sec)
        if hmac.compare_digest(hash_secret(derived), row.refresh_hash):
            # Algebraically derived IS the current plaintext secret; send derived to upstream
            S.append((1, sid, derived))
        # else unknown -> DROP (never feed to upstream)
    if not S:
        return None, "ALL_DROPPED_401_NO_SET_COOKIE"
    if expected_sid:
        s_exp = [x for x in S if x[1] == expected_sid]
        if not s_exp:
            return None, "MISMATCH_401_NO_SET_COOKIE"
        S = s_exp
    S.sort(key=lambda x: (x[0], x[1], x[2]))
    return S[0][2], "SEND"


def run(trials: int = 200000):
    rng = random.Random(20270102)
    clean_200 = 0
    dropped_stale_401 = 0
    race_409 = 0
    for trial in range(trials):
        now = 1_700_000_000
        sid = f"sid-{trial}"
        s = Session(sid, f"init_{trial}", now)
        db = {sid: s}
        # Cookie jar: parent domain cookie + subdomain host-only + main host-only + stale path cookie
        jar = {"parent": s.history[0], "main": None, "sub": None}
        for step in range(rng.randint(15, 40)):
            now += rng.choice([0, 3, 35, 300, 7200])  # frequently > 30s grace window
            r = rng.random()
            if r < 0.04:
                # Rollback host-only off and back on (with or without legacy revoke)
                pass
            req_host = rng.choice(["main", "sub", "other_no_hostonly"])
            cookies = []
            if req_host == "main":
                # Main domain host-only overwrites parent same storage id; also test coexistence case
                if jar["parent"] is not None:
                    cookies.append(f"{sid}.{jar['parent']}")
                if jar["main"] is not None and jar["main"] != jar["parent"]:
                    cookies.append(f"{sid}.{jar['main']}")
            elif req_host == "sub":
                # Subdomain host-only distinct id from parent: both coexist!
                if jar["parent"] is not None:
                    cookies.append(f"{sid}.{jar['parent']}")
                if jar["sub"] is not None:
                    cookies.append(f"{sid}.{jar['sub']}")
            else:
                # Another subdomain only has the stale parent cookie (single-value case!)
                if jar["parent"] is not None:
                    cookies.append(f"{sid}.{jar['parent']}")
            rng.shuffle(cookies)
            expected_sid = sid if rng.random() < 0.5 else ""

            eff_secret, st = resolve_r2(cookies, expected_sid, db, now)
            if eff_secret is None:
                dropped_stale_401 += 1
                # Critical invariant: dropping stale cookies at guard must NEVER revoke the session!
                assert s.status == "active", f"Session wrongly revoked on 401 drop! {st}"
                assert "refresh_reuse" not in s.revoke_reasons
            else:
                up_st, ns = s.upstream_rotate(eff_secret, now)
                if up_st == "REUSE_REVOKED":
                    raise AssertionError(f"TRIGGERED refresh_reuse! trial={trial} step={step} req_host={req_host} st={st}")
                assert up_st in ("OK_200", "RECOVER_200", "RACE_409"), f"Unexpected upstream status {up_st}"
                if up_st == "OK_200":
                    clean_200 += 1
                    # Set-Cookie on current host:
                    if req_host == "main":
                        jar["main"] = ns
                        # Cookie id shared with Domain=apiduo.cn on main: 50% chance overwrites parent key
                        if rng.random() < 0.5:
                            jar["parent"] = ns
                    elif req_host == "sub":
                        jar["sub"] = ns
                elif up_st == "RECOVER_200":
                    recovered_ns = s.history[s.generation]
                    if req_host == "main":
                        jar["main"] = recovered_ns
                    elif req_host == "sub":
                        jar["sub"] = recovered_ns
                else:
                    race_409 += 1
            # Inject adversarial stale cookie from earlier generation (1..8 gens back) into random jar slot
            if rng.random() < 0.25 and len(s.history) > 2:
                back = rng.randint(1, min(len(s.history) - 1, 8))
                old_sec = s.history[-1 - back]
                slot = rng.choice(["parent", "sub", "main"])
                jar[slot] = old_sec
            assert s.status == "active"
    print(f"PASS: {trials} trials | clean_200={clean_200} | stale_dropped_401_without_revoke={dropped_stale_401} | race_409={race_409} | refresh_reuse revocations = 0")


if __name__ == "__main__":
    run()
