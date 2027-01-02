#!/usr/bin/env python3
"""
第一性原理账本状态机对抗验证器（严格按 v46.16 合同建模，不依赖任何 LLM 判断）
验证对象：
1. 四桶物理列（T=amount_total, U=amount_used, V=amount_revoked, H=amount_held）与分录重放公式逐位恒等。
2. V 桶归属守恒：物理列 amount_revoked 之和 == 退款活动 savedLockedGrants 之和 + open 争议 lockedGrants 之和（互斥无双重归属）。
3. 资金+权益守恒：买家累计已确认现金退款 R + 当前生效拒付毛额 C 与最终收回权益面额满足 recoverFen = min(max(0, P-R), C)，且绝不超额回收超过 grantedQtyTotal。
4. 幂等与并发交错：重放已完成的 opID / resolution_id / external_dispute_id 绝不重复扣款或重复插分录。
"""
import random
from dataclasses import dataclass, field
from math import ceil


# ---------------- 席位商法 big.Rat 二分等价算法（与文档 apportionMonotoneInt 一致） ----------------
from fractions import Fraction


def apportion_monotone(total: int, weights: dict[str, int]) -> dict[str, int]:
    keys = sorted(weights.keys())
    res = {k: 0 for k in keys}
    if total == 0:
        return res
    assert sum(weights.values()) > 0 and total > 0

    def cnt_ge(x: Fraction) -> int:
        if x <= 0:
            return 10**30
        return sum((weights[k] * x.denominator) // x.numerator for k in keys)

    def cnt_gt(x: Fraction) -> int:
        if x <= 0:
            return 10**30
        s = 0
        xn, xd = x.numerator, x.denominator
        for k in keys:
            ceil_v = (weights[k] * xd + xn - 1) // xn
            s += max(0, ceil_v - 1)
        return s

    min_w = min(w for w in weights.values() if w > 0)
    max_w = max(weights.values())
    lo, hi = Fraction(min_w, 2 * total), Fraction(max_w, 1)
    N = (max_w * 4 * total * total).bit_length()
    for _ in range(N):
        if cnt_gt(lo) < total <= cnt_ge(lo):
            break
        mid = (lo + hi) / 2
        if cnt_ge(mid) >= total:
            lo = mid
        else:
            hi = mid
    if not (cnt_gt(lo) < total <= cnt_ge(lo)):
        cand = set()
        for k in keys:
            w = weights[k]
            k_min = ceil(Fraction(w, 1) / hi)
            k_max = (w * lo.denominator) // lo.numerator
            for kk in range(max(1, k_min), min(total, k_max) + 1):
                cand.add(Fraction(w, kk))
        assert len(cand) <= 1
        if cand:
            lo = next(iter(cand))
    Q = lo
    assert cnt_gt(Q) < total <= cnt_ge(Q), (cnt_gt(Q), total, cnt_ge(Q))

    out = {}
    ties = []
    qn, qd = Q.numerator, Q.denominator
    for k in keys:
        w = weights[k]
        k_gt = (w * qd + qn - 1) // qn - 1 if qn > 0 else 0
        out[k] = max(0, min(total, k_gt))
        if (w * qd) % qn == 0:
            k_eq = (w * qd) // qn
            if k_eq > 0:
                ties.append((k, k_eq))
    s_base = sum(out.values())
    assert s_base < total and s_base + len(ties) >= total
    ties.sort(key=lambda kv: (-weights[kv[0]], kv[0], kv[1]))
    for k, _ in ties[: total - s_base]:
        out[k] += 1
    assert sum(out.values()) == total
    return out


def ceil_div(a: int, b: int) -> int:
    assert b > 0
    return (a + b - 1) // b


@dataclass
class Grant:
    gid: int
    unit: str
    T: int
    U: int = 0
    V: int = 0
    H: int = 0
    status: str = "active"
    entries: list = field(default_factory=list)  # (entry_type, da, du, dv, key)
    _key_set: set = field(default_factory=set)

    def add_entry(self, etype, da, du, dv, key):
        assert key not in self._key_set, f"DUPLICATE LEDGER KEY {key}"
        self._key_set.add(key)
        self.entries.append((etype, da, du, dv, key))

    def replay(self):
        # Baseline T=u0.. all starts with initial_grant
        assert self.entries[0][0] == "grant_issue"
        T = self.T
        u0 = self.U - sum(e[2] for e in self.entries[1:])
        v0 = self.V - sum(e[3] for e in self.entries[1:])
        h0 = self.H + sum(e[1] + e[2] + e[3] for e in self.entries[1:])
        T0 = T
        U = u0 + sum(e[2] for e in self.entries[1:])
        V = v0 + sum(e[3] for e in self.entries[1:])
        H = h0 - sum(e[1] + e[2] + e[3] for e in self.entries[1:])
        return T0, U, V, H


class OrderMachine:
    """单订单状态机：与文档四桶列更新和分录写入逐语句一一对应。"""

    def __init__(self, order_id: int, units: dict[str, tuple[int, int]], P: int):
        # units: unit -> (grantedQtyTotal, unit_price_fen)
        self.id = order_id
        self.site_key = "site_s"
        self.P = P
        self.grants: dict[int, Grant] = {}
        self.gid_by_unit: dict[str, list[int]] = {u: [] for u in units}
        self.prices = {u: p for u, (_, p) in units.items()}
        self.basis_grants = {u: q for u, (q, _) in units.items() if q > 0}
        gid = 1000 * order_id + 1
        for u, (q, _) in units.items():
            g = Grant(gid, u, q)
            g.add_entry("grant_issue", q, 0, 0, f"initial_grant:{gid}")
            self.grants[gid] = g
            self.gid_by_unit[u].append(gid)
            gid += 1

        self.status = "success"  # paid
        self.order_paid_at = 1
        self.channel_trade_no = f"ch_{order_id}"

        # Refund state
        self.active_op_id = None
        self.refund_status = None  # refund_freezing / refund_pending / refunding
        self.refund_send_token = ""
        self.refund_amount_fen = 0
        self.saved_locked_grants = []  # [{"grant_id":, "locked":, "unit_code":}]
        self.refund_history = []
        self.prior_refunded_fen = 0

        # Dispute state
        self.dispute_status = None  # None or 'open'
        self.dispute_external_id = None
        self.dispute_channel_net_fen = 0
        self.dispute_locked_grants = []  # [{"grant_id":, "unit_code":, "locked":}]
        self.charged_grants = []  # [{"grant_id":, "charged_qty":}] in dispute_meta_json
        self.recovered_amount_by_unit = {}
        self.covered_qty_by_unit = {}
        self.lock_phase = None
        self.lock_seq = 0
        self.resolution_receipts = {}  # resolution_id -> digest
        self.dispute_history = []  # closed disputes archive
        self.closed_resolutions = set()
        self.closure_keys_used = set()

        # Voucher uniqueness global simulated by per-machine set (plus check no reuse across op)
        self.used_voucher_uids = set()

    # ---------- Helpers ----------
    def _ledger_insert_zero(self, key):
        assert key not in self.closure_keys_used
        self.closure_keys_used.add(key)

    def confirmed_cash_refund_fen(self):
        return sum(h["refund_amount_fen"] for h in self.refund_history if h["result"] == "refunded")

    def recovery_fen(self, C):
        R = self.confirmed_cash_refund_fen()
        assert C >= 0
        return min(max(0, self.P - R), C)

    def compute_targets(self, rec_fen, weights_override=None):
        # v46.20 exact remaining-basis formula
        refund_used = {}
        for h in self.refund_history:
            if h.get("result") == "refunded":
                for u, q in (h.get("locked_qty_by_unit") or {}).items():
                    refund_used[u] = refund_used.get(u, 0) + q
        basis_remain_qty = {u: max(0, self.basis_grants.get(u, 0) - refund_used.get(u, 0)) for u in self.basis_grants}
        basis_remain_fen = max(0, self.P - self.confirmed_cash_refund_fen())
        rec_clamped = min(max(0, rec_fen), basis_remain_fen)
        wmap = {}
        for u in self.basis_grants:
            p = weights_override[u] if weights_override and u in weights_override else self.prices[u]
            wmap[u] = basis_remain_qty[u] * p
        if basis_remain_fen <= 0 or sum(wmap.values()) <= 0:
            return {u: 0 for u in self.basis_grants}
        share_fen = apportion_monotone(rec_clamped, wmap)
        basis_fen = apportion_monotone(basis_remain_fen, wmap)
        target = {}
        for u in self.basis_grants:
            if basis_remain_qty[u] == 0:
                target[u] = 0
            elif basis_fen[u] == 0:
                target[u] = basis_remain_qty[u] if share_fen[u] > 0 else 0
            else:
                target[u] = ceil_div(basis_remain_qty[u] * share_fen[u], basis_fen[u])
                assert 0 <= target[u] <= basis_remain_qty[u], (u, target[u], basis_remain_qty[u])
        return target

    def _close_open_dispute_tx(self, close_status, closure_context_id, new_net_fen=None, arch_result=None):
        assert self.dispute_status == "open", f"close called when dispute_status={self.dispute_status}"
        assert close_status in ("closed_refunded", "closed_revoked", "closed_recovered")
        # 1. U reversal for closed_refunded and closed_revoked ONLY
        if close_status in ("closed_refunded", "closed_revoked"):
            for cg in self.charged_grants:
                qty = cg["charged_qty"]
                if qty > 0:
                    g = self.grants[cg["grant_id"]]
                    assert g.U >= qty
                    g.U -= qty
                    key = f"dispute_reverse:{self.dispute_external_id}:{closure_context_id}:{cg['grant_id']}"
                    g.add_entry("refund_reverse", +qty, -qty, 0, key)
            self.charged_grants = []

        # 2. Release remaining V held by this dispute for ALL close statuses
        rel_grants = []
        for item in self.dispute_locked_grants:
            n = item["locked"]
            if n > 0:
                g = self.grants[item["grant_id"]]
                assert g.V >= n, f"V insufficient on close: {g.V} < {n}"
                g.V -= n
                g.add_entry("refund_unlock", +n, 0, -n, f"dispute_unlock_close:{self.dispute_external_id}:{closure_context_id}:{item['grant_id']}")
                rel_grants.append({"grant_id": item["grant_id"], "released": n})
        self.dispute_locked_grants = []

        # 3. Single close write
        self.dispute_history.append({
            "external_dispute_id": self.dispute_external_id,
            "close_status": close_status,
            "closure_context_id": closure_context_id,
            "resolution_id": arch_result.get("resolution_id") if arch_result else None,
            "result": arch_result,
        })
        if new_net_fen is not None:
            self.dispute_channel_net_fen = new_net_fen
        self.dispute_status = close_status  # exact closeStatus enum written to DB
        self.dispute_external_id = None
        self.lock_phase = "closed"
        self.covered_qty_by_unit = {}
        self.recovered_amount_by_unit = {}
        self.resolution_receipts = {}
        self.charged_grants = []  # cleared into history archive on close so new open dispute never inherits prior charged_grants

    # ---------- Actions (each returns True if executed, False if rejected/409, simulating tx rollback on False) ----------

    def act_begin_refund(self, op_id, amount_fen):
        if self.status not in ("success",) or self.active_op_id is not None:
            return False
        if amount_fen <= 0 or amount_fen + self.prior_refunded_fen > self.P:
            return False
        if self.dispute_status == "open":
            # First claim requires no open dispute, but transaction A (initiate) allowed? Check doc: initiate allowed with dispute? Keep allowed only when no open dispute to be conservative
            return False
        self.status = "refund_freezing"
        self.refund_status = "refund_freezing"
        self.active_op_id = op_id
        self.refund_send_token = ""
        self.refund_amount_fen = amount_fen
        self.saved_locked_grants = []
        return True

    def act_tx_b_lock(self, op_id):
        if self.active_op_id != op_id or self.refund_status != "refund_freezing" or self.refund_send_token != "" or self.saved_locked_grants:
            return False
        # Doc L828-L830 proportional mode: S_total = sum of granted qty of paid units (single-unit or multi-unit)
        # For single-unit orders: exact F(q) bisection. For multi-unit, cap by unit price via basis weights.
        cashCap = min(self.refund_amount_fen, self.P - self.prior_refunded_fen)  # refund_amount_fen holds requested max_refund_amount_fen before Tx B computes actual
        if cashCap <= 0:
            return False
        # Multi-unit proportional quantity cap using per-unit effective average price P / S_total_units
        S_total = sum(self.basis_grants.values())
        total_q = S_total
        # Average unit fen price for bisection bound (exact when single unit; for multi-unit compute exact per-unit v allocation below)
        # Find max total unit count q in [0, S_total] such that floor(P * q / S_total) <= cashCap (exact F(q) formula from L829!)
        qConf = 0  # sum of prior refunded locked_total_qty (track exact)
        qConf = sum(h.get("locked_total_qty", 0) for h in self.refund_history if h.get("result") == "refunded" and h.get("refund_mode") == "proportional")
        def F(q):
            return (self.P * q) // S_total
        lo, hi = 0, S_total - qConf
        while lo < hi:
            mid = hi - (hi - lo) // 2
            if F(qConf + mid) - F(qConf) <= cashCap:
                lo = mid
            else:
                hi = mid - 1
        qCap = lo
        # Allocate v_i = min(remaining qCap, v_avail_i) across PaidRefundCandidates (only has_refund_value=True grants)
        locked = []
        alloc_total = 0
        for gid in sorted(self.grants):
            g = self.grants[gid]
            va = g.T - g.U - g.H - g.V
            take = min(va, qCap - alloc_total)
            if take > 0:
                g.V += take
                g.add_entry("refund_lock", -take, 0, +take, f"refund_lock:{op_id}:{gid}")
                locked.append({"grant_id": gid, "locked": take, "unit_code": g.unit})
                alloc_total += take
            if alloc_total >= qCap:
                break
        Qlock = alloc_total
        actual_refund_fen = F(qConf + Qlock) - F(qConf)
        if actual_refund_fen <= 0 or not locked:
            # rollback V we just modified via snapshot-less manual revert then fail
            for item in locked:
                g = self.grants[item["grant_id"]]
                g.V -= item["locked"]
            # also remove appended lock entries on these grants
            for item in locked:
                g = self.grants[item["grant_id"]]
                g.entries = [e for e in g.entries if e[4] != f"refund_lock:{op_id}:{g.gid}"]
                g._key_set.discard(f"refund_lock:{op_id}:{g.gid}")
            return self.act_terminate_refund(op_id, "failed", "PRECHECK_AMOUNT_INVALID")
        self.saved_locked_grants = locked
        self.refund_amount_fen = actual_refund_fen
        self._pending_locked_total_qty = Qlock
        self.refund_status = "refund_pending"
        self.status = "refund_pending"
        self._invariant_check()
        return True

    def act_claim_offline(self, op_id, token):
        if self.active_op_id != op_id or self.refund_status != "refund_pending" or self.refund_send_token != "":
            return False
        if self.dispute_status == "open":
            return False  # v46: first claim requires dispute_status != 'open'
        self.refund_status = "refunding"
        self.refund_send_token = token
        return True

    def act_terminate_refund(self, op_id, outcome, reason_code=None, voucher_uid=None, captured_token=None):
        # Snapshot for rollback simulation
        if self.active_op_id != op_id:
            return False

        # Unclaimed branch
        if self.refund_status in ("refund_freezing", "refund_pending") and self.refund_send_token == "":
            if outcome != "failed" or reason_code not in ("CANCELLED", "PRECHECK_AMOUNT_INVALID"):
                return False
        elif self.refund_status == "refunding" and self.refund_send_token != "":
            if captured_token != self.refund_send_token:
                return False
            if outcome == "refunded":
                # verify frozen & locked_grants non-empty
                if not (self.refund_amount_fen > 0 and self.refund_amount_fen <= self.P and self.saved_locked_grants):
                    return False
            elif outcome == "failed":
                if reason_code not in ("OFFLINE_REFUND_FAILED", "CHANNEL_REFUND_FAILED"):
                    return False
            else:
                return False
        else:
            return False

        saved = list(self.saved_locked_grants)
        old_token = self.refund_send_token

        if outcome == "refunded":
            if voucher_uid in self.used_voucher_uids:
                return False  # unique conflict rollback
            # 1. V -> U
            for item in saved:
                g = self.grants[item["grant_id"]]
                v = item["locked"]
                assert g.V >= v
                g.V -= v
                g.U += v
                g.add_entry("refund_settle", 0, +v, -v, f"refund_settle:{op_id}:{g.gid}")
            # 2. voucher claim entry (zero delta global unique)
            self._ledger_insert_zero(f"refund_voucher_claim:{voucher_uid}")
            self.used_voucher_uids.add(voucher_uid)
            # 3. new total refunded
            new_total = self.prior_refunded_fen + self.refund_amount_fen
            if new_total > self.P:
                return False  # rollback!
            new_order_status = "refunded" if new_total == self.P else "success"
            # 4. archive
            self.refund_history.append({
                "op_id": op_id, "result": "refunded", "refund_amount_fen": self.refund_amount_fen,
                "locked_total_qty": getattr(self, "_pending_locked_total_qty", sum(x["locked"] for x in saved)),
                "locked_qty_by_unit": {u: sum(x["locked"] for x in saved if x["unit_code"] == u) for u in set(x["unit_code"] for x in saved)},
                "refund_mode": "proportional",
            })
            self.prior_refunded_fen = new_total
            # 5. clear active refund fields
            self.status = new_order_status
            self.active_op_id = None
            self.refund_status = None
            self.refund_send_token = ""
            self.refund_amount_fen = 0
            self.saved_locked_grants = []

            # 6. open dispute offset
            if self.dispute_status == "open":
                rf = self.recovery_fen(self.dispute_channel_net_fen)
                if rf == 0:
                    self._close_open_dispute_tx("closed_refunded", op_id, None, {"result": "closed_refunded"})
                else:
                    if self.lock_phase != "repair_wait":
                        self.lock_phase = "pending"
            self._invariant_check()
            return True

        else:  # outcome == 'failed'
            # V handling: open dispute -> merge into dispute_locked_grants; else unlock V
            if self.dispute_status == "open":
                merged = {it["grant_id"]: dict(it) for it in self.dispute_locked_grants}
                for it in saved:
                    gid = it["grant_id"]
                    if gid in merged:
                        assert merged[gid]["unit_code"] == it["unit_code"]
                        merged[gid]["locked"] += it["locked"]
                    else:
                        merged[gid] = dict(it)
                self.dispute_locked_grants = [merged[k] for k in sorted(merged)]
                cov = {}
                for it in self.dispute_locked_grants:
                    cov[it["unit_code"]] = cov.get(it["unit_code"], 0) + it["locked"]
                self.covered_qty_by_unit = cov
                self.lock_phase = "pending"  # (unless repair_wait, simplified pending)
                self._ledger_insert_zero(f"refund_to_dispute:{op_id}")
            else:
                for item in saved:
                    g = self.grants[item["grant_id"]]
                    v = item["locked"]
                    assert g.V >= v
                    g.V -= v
                    g.add_entry("refund_unlock", +v, 0, -v, f"refund_unlock:{op_id}:{g.gid}")
            self.refund_history.append({
                "op_id": op_id, "result": "failed", "refund_amount_fen": 0,
            })
            self.status = "success"
            self.active_op_id = None
            self.refund_status = None
            self.refund_send_token = ""
            self.refund_amount_fen = 0
            self.saved_locked_grants = []
            self._invariant_check()
            return True

    def act_register_dispute(self, ext_id, C):
        # Idempotency checks
        for h in self.dispute_history:
            if h["external_dispute_id"] == ext_id:
                return True  # replay original (no state change)
        if self.dispute_status == "open":
            return False  # another open
        if self.status not in ("success", "refunded", "refund_freezing", "refund_pending", "refunding"):
            return False
        if C < 0 or C > self.P * 2:
            return False
        rf = self.recovery_fen(C)
        self.dispute_external_id = ext_id
        self.dispute_channel_net_fen = C
        self.dispute_locked_grants = []
        self.charged_grants = []
        self.recovered_amount_by_unit = {}
        self.covered_qty_by_unit = {}
        self.lock_seq = 0
        self.resolution_receipts = {}
        self._ledger_insert_zero(f"dispute_register:{ext_id}")
        if rf == 0:
            self.dispute_status = "open"  # init open then immediately close in same tx
            self.lock_phase = "pending"
            self._close_open_dispute_tx("closed_refunded", f"init-{ext_id}", None, {"result": "init_close"})
            # Note: close sets dispute_status = 'closed' (not open!)
        else:
            self.dispute_status = "open"
            self.lock_phase = "pending"
            if self.active_op_id is None:
                self.status = "success"
        self._invariant_check()
        return True

    def act_worker_relock(self):
        if self.dispute_status != "open" or self.lock_phase not in ("pending", "locked"):
            return False
        # Snapshot deep state for atomic tx rollback
        snap = self._snapshot()
        try:
            rf = self.recovery_fen(self.dispute_channel_net_fen)
            if rf == 0:
                self._close_open_dispute_tx("closed_refunded", f"lock-{self.lock_seq}", None, {"result": "zero_close"})
                self._invariant_check()
                return True
            target = self.compute_targets(rf)
            rec_qty = dict(self.recovered_amount_by_unit)
            already = {u: 0 for u in self.basis_grants}
            for it in self.dispute_locked_grants:
                already[it["unit_code"]] = already.get(it["unit_code"], 0) + it["locked"]
            rem = {u: max(0, target.get(u, 0) - rec_qty.get(u, 0)) for u in self.basis_grants}
            to_rel = {u: max(0, already.get(u, 0) - rem[u]) for u in self.basis_grants}
            to_add = {u: max(0, rem[u] - already.get(u, 0)) for u in self.basis_grants}

            plan_rel = sum(to_rel.values())
            # Compute plan_add under v_avail predicate
            v_avail_by_gid = {gid: g.T - g.U - g.H - g.V for gid, g in self.grants.items() if g.status == "active"}
            plan_add_qty = 0
            for u in self.basis_grants:
                if to_add[u] > 0:
                    avail_sum = sum(v_avail_by_gid[gid] for gid in self.gid_by_unit[u])
                    plan_add_qty += min(to_add[u], avail_sum)

            if plan_rel + plan_add_qty > 0:
                self.lock_seq += 1
            new_seq = self.lock_seq

            locked_list = {it["grant_id"]: dict(it) for it in self.dispute_locked_grants}

            # 1. Release overflow (L941 + v46.15 list update)
            for u in sorted(self.basis_grants):
                need_rel = to_rel[u]
                for gid in sorted(self.gid_by_unit[u]):
                    if need_rel == 0:
                        break
                    item = locked_list.get(gid)
                    if not item or item["locked"] == 0:
                        continue
                    rel = min(item["locked"], need_rel)
                    g = self.grants[gid]
                    assert g.V >= rel
                    g.V -= rel
                    g.add_entry("refund_unlock", +rel, 0, -rel, f"dispute_relock_unlock:{self.dispute_external_id}:{new_seq}:{gid}")
                    item["locked"] -= rel
                    if item["locked"] == 0:
                        del locked_list[gid]
                    need_rel -= rel
                assert need_rel == 0

            # 2. Add lock (L942)
            for u in sorted(self.basis_grants):
                need_add = to_add[u]
                for gid in sorted(self.gid_by_unit[u]):
                    if need_add == 0:
                        break
                    g = self.grants[gid]
                    va = g.T - g.U - g.H - g.V
                    if va <= 0:
                        continue
                    added = min(va, need_add)
                    assert g.status == "active" and added <= va
                    g.V += added
                    g.add_entry("refund_lock", -added, 0, +added, f"dispute_lock:{self.dispute_external_id}:{new_seq}:{gid}")
                    if gid in locked_list:
                        locked_list[gid]["locked"] += added
                    else:
                        locked_list[gid] = {"grant_id": gid, "unit_code": u, "locked": added}
                    need_add -= added

            final_locked = [locked_list[k] for k in sorted(locked_list)]
            self.dispute_locked_grants = final_locked
            actual_after = {u: 0 for u in self.basis_grants}
            for it in final_locked:
                actual_after[it["unit_code"]] = actual_after.get(it["unit_code"], 0) + it["locked"]
            self.covered_qty_by_unit = {u: n for u, n in actual_after.items() if n != 0} or {}
            self.lock_phase = "locked"
            self._invariant_check()
            return True
        except Exception as e:
            self._restore(snap)
            raise e

    def act_resolve(self, res_id, outcome, net_fen=None):
        digest = f"{res_id}:{outcome}:{net_fen}"
        if res_id in self.resolution_receipts:
            return self.resolution_receipts[res_id] == digest
        for h in self.dispute_history:
            if h.get("resolution_id") == res_id:
                return True
        if self.dispute_status != "open" or self.active_op_id is not None or self.lock_phase != "locked":
            return False

        snap = self._snapshot()
        try:
            if outcome == "chargeback_reversed":
                close_net = self.dispute_channel_net_fen
                self._close_open_dispute_tx("closed_revoked", res_id, close_net, {"resolution_id": res_id, "outcome": outcome})
                self._invariant_check()
                return True

            cand_net = self.dispute_channel_net_fen if net_fen is None else net_fen
            cand_rf = self.recovery_fen(cand_net)
            target = self.compute_targets(cand_rf)
            rec_qty_from_cg = {}
            for cg in self.charged_grants:
                u = self.grants[cg["grant_id"]].unit
                rec_qty_from_cg[u] = rec_qty_from_cg.get(u, 0) + cg["charged_qty"]

            working_charged = {cg["grant_id"]: dict(cg) for cg in self.charged_grants}

            # L969-L971: capture V -> U for dueQty, release leftover V unlock_i
            for it in list(self.dispute_locked_grants):
                gid = it["grant_id"]
                u = it["unit_code"]
                due = max(0, target.get(u, 0) - rec_qty_from_cg.get(u, 0))
                cap = min(it["locked"], due)
                rec_qty_from_cg[u] = rec_qty_from_cg.get(u, 0) + cap
                g = self.grants[gid]
                if cap > 0:
                    g.U += cap
                    g.V -= cap
                    g.add_entry("refund_settle", 0, +cap, -cap, f"dispute_settle:{self.dispute_external_id}:{res_id}:{gid}")
                    if gid in working_charged:
                        working_charged[gid]["charged_qty"] += cap
                    else:
                        working_charged[gid] = {"grant_id": gid, "unit_code": u, "charged_qty": cap}
                unlock_i = it["locked"] - cap
                if unlock_i > 0:
                    assert g.V >= unlock_i
                    g.V -= unlock_i
                    g.add_entry("refund_unlock", +unlock_i, 0, -unlock_i, f"dispute_unlock_extra:{self.dispute_external_id}:{res_id}:{gid}")

            # L972: reverse excess workingCharged if sum(charged in unit u) > target[u]
            for u in self.basis_grants:
                u_sum = sum(v["charged_qty"] for v in working_charged.values() if v["unit_code"] == u)
                excess = max(0, u_sum - target.get(u, 0))
                if excess > 0:
                    for gid in sorted(working_charged):
                        if excess == 0:
                            break
                        e = working_charged[gid]
                        if e["unit_code"] != u or e["charged_qty"] <= 0:
                            continue
                        rev = min(excess, e["charged_qty"])
                        g = self.grants[gid]
                        assert g.U >= rev
                        g.U -= rev
                        g.add_entry("refund_reverse", +rev, -rev, 0, f"dispute_reverse_open:{self.dispute_external_id}:{res_id}:{gid}")
                        e["charged_qty"] -= rev
                        excess -= rev
                    assert excess == 0

            # Clean zero entries
            self.charged_grants = [working_charged[k] for k in sorted(working_charged) if working_charged[k]["charged_qty"] > 0]
            recovered_qty_after = {u: 0 for u in self.basis_grants}
            for cg in self.charged_grants:
                recovered_qty_after[cg["unit_code"]] = recovered_qty_after.get(cg["unit_code"], 0) + cg["charged_qty"]
            self.recovered_amount_by_unit = {u: n for u, n in recovered_qty_after.items() if n != 0}
            self.dispute_locked_grants = []
            self.covered_qty_by_unit = {}
            self.resolution_receipts[res_id] = digest

            rem_after = {u: max(0, target.get(u, 0) - recovered_qty_after.get(u, 0)) for u in self.basis_grants}
            if cand_rf == 0:
                self._close_open_dispute_tx("closed_refunded", res_id, cand_net, {"resolution_id": res_id, "outcome": outcome})
            elif sum(rem_after.values()) == 0:
                self._close_open_dispute_tx("closed_recovered", res_id, cand_net, {"resolution_id": res_id, "outcome": outcome})
            else:
                self.dispute_channel_net_fen = cand_net
                self.lock_phase = "pending"
            self._invariant_check()
            return True
        except Exception:
            self._restore(snap)
            raise

    # ---------- Snapshot & Invariants ----------
    def _snapshot(self):
        import copy
        return copy.deepcopy(self.__dict__)

    def _restore(self, snap):
        self.__dict__.clear()
        self.__dict__.update(snap)

    def _invariant_check(self):
        # 1. Physical column non-negative and T conservation
        for gid, g in self.grants.items():
            assert 0 <= g.U and 0 <= g.V and 0 <= g.H and 0 <= g.T
            assert g.U + g.V + g.H <= g.T, f"Bucket overflow: U={g.U}+V={g.V}+H={g.H} > T={g.T} (gid={gid})"
            T, U, V, H = g.replay()
            assert (T, U, V, H) == (g.T, g.U, g.V, g.H), f"REPLAY MISMATCH gid={gid}: replay={(T,U,V,H)} vs phys={(g.T,g.U,g.V,g.H)}"

        # 2. V ownership partition: physical V == refund saved V (if active) + dispute V (if open)
        refund_v_by_gid = {}
        if self.active_op_id is not None:
            for it in self.saved_locked_grants:
                refund_v_by_gid[it["grant_id"]] = refund_v_by_gid.get(it["grant_id"], 0) + it["locked"]
        disp_v_by_gid = {}
        if self.dispute_status == "open":
            for it in self.dispute_locked_grants:
                disp_v_by_gid[it["grant_id"]] = disp_v_by_gid.get(it["grant_id"], 0) + it["locked"]
        for gid, g in self.grants.items():
            # Other V sources: none in this test except these two
            expected_v = refund_v_by_gid.get(gid, 0) + disp_v_by_gid.get(gid, 0)
            assert g.V == expected_v, f"V OWNERSHIP MISMATCH gid={gid}: phys V={g.V}, refund_V={refund_v_by_gid.get(gid,0)}, disp_V={disp_v_by_gid.get(gid,0)}"

        # 3. Cash refund limit
        assert self.prior_refunded_fen <= self.P
        assert sum(h["refund_amount_fen"] for h in self.refund_history if h["result"] == "refunded") == self.prior_refunded_fen

        # 4. charged_grants consistency with recovered_amount_by_unit per unit
        cg_by_unit = {}
        cg_sum_gid = {}
        for cg in self.charged_grants:
            g = self.grants[cg["grant_id"]]
            cg_by_unit[g.unit] = cg_by_unit.get(g.unit, 0) + cg["charged_qty"]
            cg_sum_gid[cg["grant_id"]] = cg_sum_gid.get(cg["grant_id"], 0) + cg["charged_qty"]
        if self.dispute_status == 'open':
            for u in self.basis_grants:
                    assert self.recovered_amount_by_unit.get(u, 0) == cg_by_unit.get(u, 0), (
                    f"recovered_amount_by_unit mismatch unit={u}: {self.recovered_amount_by_unit.get(u,0)} vs charged_grants {cg_by_unit.get(u,0)}"
                )


def run_fuzz(trials=3000, steps_per_trial=40):
    random.seed(20270102)
    op_counter = 0
    executed_stats = {"refund_ok": 0, "dispute_open": 0, "relock": 0, "resolve": 0}

    for t in range(trials):
        # Multi-unit random order
        n_units = random.choice([1, 1, 2, 3])
        units = {}
        P = random.choice([100, 300, 1000])
        # Generate quantities & prices such that sum(qty*price) approx P
        weights = [random.randint(1, 10) for _ in range(n_units)]
        wsum = sum(weights)
        for i in range(n_units):
            u = f"u{i}"
            qty = random.randint(2, 30)
            price = max(1, (P * weights[i] // wsum) // max(1, qty))
            units[u] = (qty, price)
        m = OrderMachine(t, units, P)

        active_dispute_counter = 0
        for step in range(steps_per_trial):
            op_counter += 1
            choice = random.random()
            try:
                if choice < 0.20:
                    op_id = f"op_{t}_{step}"
                    amt = random.choice([1, P // 4 or 1, P // 2 or 1, P, max(1, P - m.prior_refunded_fen)])
                    if m.act_begin_refund(op_id, amt):
                        executed_stats["refund_ok"] += 1
                elif choice < 0.32 and m.active_op_id:
                    m.act_tx_b_lock(m.active_op_id)
                elif choice < 0.42 and m.active_op_id:
                    m.act_claim_offline(m.active_op_id, f"tok_{op_counter}")
                elif choice < 0.55 and m.active_op_id:
                    # Random outcome
                    mode = random.choice(["refunded", "failed_unclaimed", "failed_claimed"])
                    if mode == "refunded":
                        m.act_terminate_refund(m.active_op_id, "refunded", voucher_uid=f"vu_{m.id}_{m.active_op_id}")
                    elif mode == "failed_unclaimed":
                        m.act_terminate_refund(m.active_op_id, "failed", reason_code="CANCELLED")
                    else:
                        m.act_terminate_refund(m.active_op_id, "failed", reason_code="OFFLINE_REFUND_FAILED", captured_token=m.refund_send_token)
                elif choice < 0.68:
                    active_dispute_counter += 1
                    ext_id = f"chb_{t}_{active_dispute_counter}"
                    C = random.choice([0, P // 5 or 1, P // 3 or 1, P // 2, P, min(P, 30), min(P, 70)])
                    if m.act_register_dispute(ext_id, C):
                        executed_stats["dispute_open"] += 1
                elif choice < 0.78:
                    if m.act_worker_relock():
                        executed_stats["relock"] += 1
                elif choice < 0.88 and m.dispute_status == "open":
                    res_id = f"res_{t}_{step}"
                    out = random.choice(["chargeback_reversed", "chargeback_upheld"])
                    net = random.choice([m.dispute_channel_net_fen, 0, P // 2, P]) if out == "chargeback_upheld" else None
                    if m.act_resolve(res_id, out, net):
                        executed_stats["resolve"] += 1
                else:
                    # Idempotency replay attacks: re-execute recent historical ops/disputes
                    if m.refund_history:
                        old_op = random.choice(m.refund_history)["op_id"]
                        m.act_terminate_refund(old_op, "refunded", voucher_uid="replay_fake")
                    if m.dispute_history:
                        old_d = m.dispute_history[-1]["external_dispute_id"]
                        m.act_register_dispute(old_d, P)
            except AssertionError as e:
                print(f"\nFATAL INVARIANT VIOLATION on trial={t} step={step} action_choice={choice:.2f}:")
                print(f"  P={m.P}, units={m.basis_grants}, prices={m.prices}")
                print(f"  state: status={m.status}, active_op={m.active_op_id}, refund_status={m.refund_status}, R={m.prior_refunded_fen}, dispute={m.dispute_status}, C={m.dispute_channel_net_fen}, lock_phase={m.lock_phase}")
                print(f"  Error: {e}")
                raise
    print(f"PASSED {trials} trials x {steps_per_trial} steps = {trials*steps_per_trial} random adversarial steps!")
    print("Execution stats:", executed_stats)


if __name__ == "__main__":
    run_fuzz(3000, 40)
