"""第一性原理属性测试：多值 Cookie 代次分级规范化 vs 上游 RotateUserSessionRefresh 真实状态机"""
import hmac
import hashlib
import random

GRACE = 30

def H(s):
    return hashlib.sha256(s.encode()).hexdigest()

def next_secret(sid, sec):
    return H("rotate:" + sid + "." + sec)

class Session:
    def __init__(self, sid, now):
        self.sid = sid
        self.status = "active"
        self.revoked_at = 0
        self.expires_at = now + 3600 * 24
        self.secret0 = "sec_0"
        self.refresh_hash = H(self.secret0)
        self.prev_hash = ""
        self.prev_until = 0
        self.history = [self.secret0]  # issued secrets in order

    def rotate(self, presented_secret, now):
        """Exact model.RotateUserSessionRefresh semantics (model/user_session.go:473-564)."""
        if self.status != "active" or self.revoked_at != 0 or self.expires_at <= now:
            return ("INACTIVE", None)
        ph = H(presented_secret)
        ns = next_secret(self.sid, presented_secret)
        nph = H(ns)
        if hmac.compare_digest(self.refresh_hash, ph):
            self.prev_hash = self.refresh_hash
            self.prev_until = now + GRACE
            self.refresh_hash = nph
            self.history.append(ns)
            return ("OK_ROTATED", ns)
        if self.prev_hash == "" or not hmac.compare_digest(self.prev_hash, ph):
            return ("INVALID", None)
        if now <= self.prev_until:
            # Race branch in RefreshLoginSession: only succeeds when hash(deriveNext(sid, presented)) == current RefreshHash
            if hmac.compare_digest(nph, self.refresh_hash):
                return ("OK_RECOVERED", presented_secret)
            return ("RACE_409", None)
        # Replay outside grace: revoke entire family!
        self.status = "revoked"
        self.revoked_at = now
        return ("REUSE_REVOKED", None)


def resolve_candidate(candidates, expected_sid, db_sessions, now, secret_map):
    uniq = []
    for v in candidates[:4]:
        if v not in uniq:
            uniq.append(v)
    if len(uniq) <= 1:
        return uniq[0] if uniq else None, "passthrough"
    S = []
    for v in uniq:
        sid, sec = secret_map[v]
        row = db_sessions.get(sid)
        if row is None:
            continue
        if row.status != "active" or row.revoked_at != 0 or row.expires_at <= now:
            continue
        ph = H(sec)
        if hmac.compare_digest(row.refresh_hash, ph):
            tier = 0
        elif row.prev_hash != "" and now <= row.prev_until and hmac.compare_digest(row.prev_hash, ph) and \
                hmac.compare_digest(H(next_secret(sid, sec)), row.refresh_hash):
            tier = 1
        else:
            continue
        S.append((tier, sid, v, sec))
    if not S:
        return None, "empty_401"
    if expected_sid != "":
        S_exp = [x for x in S if x[1] == expected_sid]
        if not S_exp:
            return None, "mismatch_401"
        S = S_exp
    S.sort(key=lambda x: (x[0], x[1], x[2]))
    return S[0][2], ("chosen", S[0][0], S[0][1], S[0][3])


def run_sim(trials=100000):
    rng = random.Random(20270102)
    stats = {"reuse_revoked": 0, "normal_success": 0, "loops": 0}
    for _ in range(trials):
        now = 1_800_000_000
        # Two domains: main (host-only after switch) and sub (host-only). Browser cookie jar per (host_kind, path)
        s = Session("sid_" + str(rng.randint(1, 9999)), now)
        db = {s.sid: s}
        # Browser holds: parent cookie, sub host-only cookie, main host-only cookie, stale path cookie
        jar = {}
        # Initially session created before cutover -> parent domain cookie has current secret
        cur_secret = s.secret0
        jar[("parent", "/api/user/auth")] = cur_secret
        # Simulate sequence of browser events: refreshes from random hosts, cutover toggles, rollbacks, stale cookies
        cutover_on = rng.choice([True, False])
        events = rng.randint(10, 40)
        for step in range(events):
            now += rng.choice([0, 1, 5, 35, 120])
            # Occasional login / revoke / rollback-re-enable of host-only switch
            ev = rng.random()
            if ev < 0.04:
                cutover_on = not cutover_on
            elif ev < 0.08:
                # Re-login creates a new session or reuses? Re-login creates new SID; here simulate new session for same browser
                s = Session("sid_" + str(rng.randint(10000, 999999)), now)
                s.history = [s.secret0]
                db[s.sid] = s
                if cutover_on:
                    # Write host-only on current host; old parent cookie may survive!
                    h = rng.choice(["main", "sub"])
                    jar[(h, "/api/user/auth")] = s.secret0
                else:
                    jar[("parent", "/api/user/auth")] = s.secret0
                continue
            # Build browser request Cookie header to host h
            h = rng.choice(["main", "sub"])
            expected_sid = s.sid if rng.random() < 0.6 else ""
            # Browser sends matching domain cookies sorted by Path length desc, Creation asc (simulate order via random shuffle of matching)
            matching = []
            for (kind, path), sec_val in jar.items():
                if h == "main" and kind == "sub":
                    continue
                if h == "sub" and kind == "main":
                    continue
                matching.append((f"{s.sid if False else ''}", path, sec_val))
            # To track which SID a cookie belongs to, store sid in cookie tuple!
            break
        # Rewrite simulation loop with (sid, secret) pairs stored in jar
        jar = {}
        sid_counter = 1
        s = Session(f"sid_{sid_counter}", now)
        s.history = [s.secret0]
        db = {s.sid: s}
        jar[("parent", "/api/user/auth")] = (s.sid, s.secret0, 0)
        creation_seq = 1
        cookies_ordered = [("parent", "/api/user/auth", creation_seq, s.sid, s.secret0)]

        for step in range(rng.randint(15, 50)):
            now += rng.choice([0, 1, 5, 35, 120])
            ev = rng.random()
            if ev < 0.05:
                cutover_on = not cutover_on
                continue
            if ev < 0.10:
                # Re-login: overwrites matching storage key id (domain, path, name), keeps creation time if overwrite
                sid_counter += 1
                s = Session(f"sid_{sid_counter}", now)
                s.history = [s.secret0]
                db[s.sid] = s
                h = rng.choice(["main", "sub"])
                kind = "parent" if (not cutover_on and h == "main") else h
                domain_key = "parent" if kind == "parent" else kind
                # overwrite entry with same (domain_key, path)
                found = False
                for i, (dk, path, cseq, _, _) in enumerate(cookies_ordered):
                    if dk == domain_key and path == "/api/user/auth":
                        cookies_ordered[i] = (dk, path, cseq, s.sid, s.secret0)
                        found = True
                        break
                if not found:
                    creation_seq += 1
                    cookies_ordered.append((domain_key, "/api/user/auth", creation_seq, s.sid, s.secret0))
                continue

            h = rng.choice(["main", "sub"])
            expected_sid = s.sid if rng.random() < 0.6 else ""
            # Browser selection: cookies whose domain matches h
            visible = []
            for (dk, path, cseq, csid, csec) in cookies_ordered:
                if dk == "parent" and (h == "main" or h == "sub"):
                    visible.append((dk, path, cseq, csid, csec))
                elif dk == h:
                    visible.append((dk, path, cseq, csid, csec))
            # Order: longer path first (all same path here), then creation asc
            visible.sort(key=lambda x: (-len(x[1]), x[2]))
            cand_raw = []
            secret_map = {}
            for idx, (_, _, _, csid, csec) in enumerate(visible):
                raw = f"{csid}.{csec}.{idx}"  # unique per cookie slot so duplicates across slots are distinct strings
                cand_raw.append(raw)
                secret_map[raw] = (csid, csec)
            # Simulate sometimes >4 cookies? Cap at 6 and if chosen slot index >=4 it would be truncated!
            chosen_raw, action = resolve_candidate(cand_raw, expected_sid, db, now, secret_map)
            if isinstance(action, tuple) and action[0] == "chosen":
                tier = action[1]
                csid, csec = secret_map[chosen_raw]
                sess_obj = db[csid]
                st, ns = sess_obj.rotate(csec, now)
                if st.startswith("OK"):
                    stats["normal_success"] += 1
                    # Server writes host-only cookie on host h with (csid, ns)
                    dk_new = "parent" if (not cutover_on) else h
                    found = False
                    for i, (dk, path, cseq, _, _) in enumerate(cookies_ordered):
                        if dk == dk_new and path == "/api/user/auth":
                            cookies_ordered[i] = (dk, path, cseq, csid, ns)
                            found = True
                            break
                    if not found:
                        creation_seq += 1
                        cookies_ordered.append((dk_new, "/api/user/auth", creation_seq, csid, ns))
                elif st == "RACE_409":
                    # Concurrent race - benign retry
                    pass
                elif st == "REUSE_REVOKED":
                    # Should never happen to chosen candidate!
                    # Note: if user re-logged into a NEW session, old session is separate SID; if same session got advanced
                    # between resolve and rotate? Single-threaded sim so only possible if tier1 wasn't recoverable!
                    stats["reuse_revoked"] += 1
                    raise AssertionError(f"CHOSEN CANDIDATE CAUSED REUSE REVOKE! tier={tier} action={action} st={st} s.status={s.status}")
            # Also check random candidate from raw top-of-header if host-only switch OFF (passthrough legacy behavior):
            if not cutover_on and cand_raw:
                # When switch off, R2 uses first cookie header value -> check it doesn't cause reuse revoke during active cutover race
                first = cand_raw[0]
                csid, csec = secret_map[first]
                st, _ = db[csid].rotate(csec, now)
                if st == "REUSE_REVOKED":
                    # Legacy behavior before switch-on is upstream native; track separately, not a violation of switch-on filter
                    pass
    return stats

s = run_sim(100000)
print("Simulation stats (100,000 trials):", s)
assert s["reuse_revoked"] == 0
print("PASS: chosen candidate never triggers refresh_reuse family revocation across 100k adversarial sequences.")
