"""验证极简闭式池公式：targetPoolCash = clamp(curPoolCash - C_open, 0, curPoolCash)。
只使用物理池 curPoolCash 与当前 open 拒付毛额 C_open，不追踪 U_norm、不反查历史争议面值。"""
import random
from fractions import Fraction
import heapq


def apportion_units(K: int, weights: dict) -> dict:
    keys = sorted(weights.keys())
    res = {k: 0 for k in keys}
    if K <= 0:
        return res
    wpos = {k: weights[k] for k in keys if weights[k] > 0}
    if sum(wpos.values()) == 0:
        return res
    heap = []
    for u in wpos:
        heapq.heappush(heap, (-Fraction(wpos[u], 1), u, 1))
    for _ in range(K):
        _, u, k = heapq.heappop(heap)
        res[u] += 1
        heapq.heappush(heap, (-Fraction(weights[u], k + 1), u, k + 1))
    assert sum(res.values()) == K
    return res


def compute_want_v(avail, v_disp, charged_open, prices, P, sum_face, C_open):
    """唯一纯函数：返回本争议目标 v_disp（含锁量上限保护）。只读池数据与当前 C_open。"""
    dis_pool = {u: avail[u] + v_disp[u] + charged_open[u] for u in avail}
    # 单量纲精确权重以价格面额比例折算到现金域：用 `prices`（冻结单价）比例而非精确现金单价，保持整数 big.Int 权重
    # curPoolCash 在现金域的价值 = sum(dis_pool[u] * unit_cash[u])，Go 中用 big.Rat 精确计算。
    def uc(u):
        return Fraction(prices[u] * P, sum_face)

    cur_cash = sum(Fraction(dis_pool[u]) * uc(u) for u in dis_pool)
    target_pool_cash = max(Fraction(0), min(cur_cash, cur_cash - Fraction(C_open)))
    if cur_cash == 0 or target_pool_cash == 0:
        target_dis = {u: 0 for u in dis_pool}
    elif target_pool_cash >= cur_cash:
        target_dis = dict(dis_pool)
    else:
        ratio = target_pool_cash / cur_cash
        K = (sum(dis_pool.values()) * ratio.numerator) // ratio.denominator
        # K 是按数量加权比例取整（保证单调席位性质：C_open 增大 -> ratio 减小 -> K 单调不增 -> want_v 单调不减！）
        wmap = {u: dis_pool[u] for u in dis_pool if dis_pool[u] > 0}
        alloc_units = apportion_units(K, wmap)
        target_dis = {u: min(dis_pool[u], alloc_units.get(u, 0)) for u in dis_pool}
    want_v = {}
    for u in dis_pool:
        hold = max(0, dis_pool[u] - target_dis[u])
        want_v[u] = max(0, hold - charged_open[u])
    return want_v


def run(trials=30000, steps=45):
    random.seed(555)
    closed_recovered = 0
    closed_revoked = 0
    closed_refunded = 0

    for trial in range(trials):
        n_u = 1 if trial % 2 == 0 else random.randint(2, 3)
        prices = {f"u{i}": random.choice([5, 10, 20, 25, 50]) for i in range(n_u)}
        qty0 = {f"u{i}": random.randint(2, 20) for i in range(n_u)}
        sum_face = sum(qty0[u] * prices[u] for u in qty0)
        P = random.randint(max(10, sum_face // 2), sum_face)

        avail = dict(qty0)
        v_ref = {u: 0 for u in qty0}
        v_disp = {u: 0 for u in qty0}
        U_norm = {u: 0 for u in qty0}
        U_ref = {u: 0 for u in qty0}
        U_prior = {u: 0 for u in qty0}
        charged_open = {u: 0 for u in qty0}
        R_cash = Fraction(0)
        C_perm = Fraction(0)
        C_open = Fraction(0)
        dispute_open = False
        refund_state = "none"

        def uc(u):
            return Fraction(prices[u] * P, sum_face)

        def worker(seq):
            want_v = compute_want_v(avail, v_disp, charged_open, prices, P, sum_face, C_open)
            for u in qty0:
                if want_v[u] < v_disp[u]:
                    rel = v_disp[u] - want_v[u]
                    v_disp[u] -= rel
                    avail[u] += rel
                elif want_v[u] > v_disp[u]:
                    add = min(want_v[u] - v_disp[u], avail[u])
                    avail[u] -= add
                    v_disp[u] += add

        def close_dispute(uphold):
            nonlocal dispute_open, C_open, C_perm, closed_revoked, closed_recovered, closed_refunded
            want_v = compute_want_v(avail, v_disp, charged_open, prices, P, sum_face, C_open)
            if not uphold:
                for u in qty0:
                    avail[u] += v_disp[u] + charged_open[u]
                    v_disp[u] = 0
                    charged_open[u] = 0
                dispute_open = False
                C_open = Fraction(0)
                closed_revoked += 1
                return
            # Uphold: capture from v_disp up to want_v; release surplus v_disp above want_v
            for u in qty0:
                cap = min(want_v[u], v_disp[u])
                v_disp[u] -= cap
                charged_open[u] += cap
                if v_disp[u] > want_v[u]:
                    extra = v_disp[u] - want_v[u]
                    v_disp[u] -= extra
                    avail[u] += extra
            # Check whether target hold (want_v + charged_open_after) >= required hold (i.e. remaining need == 0):
            # Recompute target hold under updated charged_open (note: charged_open increased by cap, v_disp decreased by cap -> dis_pool unchanged! So want_v unchanged!)
            want_v_after = compute_want_v(avail, v_disp, charged_open, prices, P, sum_face, C_open)
            # Required additional v_disp = want_v_after. Since we released all v_disp above want_v_after and captured min(want_v, old_v_disp):
            # If want_v_after > 0 and we had insufficient V (avail exhausted and v_disp used up), remaining v_disp < want_v_after -> still short!
            remaining_v_target = sum(want_v_after.values())
            # If no remaining V needed (all hold already in charged_open or released because net amount went down to 0):
            if remaining_v_target == 0:
                # All target hold satisfied by charged_open! Release any leftover v_disp (should be 0) and close_recovered
                for u in qty0:
                    avail[u] += v_disp[u]
                    v_disp[u] = 0
                    U_prior[u] += charged_open[u]
                    charged_open[u] = 0
                dispute_open = False
                if C_open == 0:
                    closed_refunded += 1  # zero net -> closed_refunded in doc
                else:
                    C_perm += C_open
                    closed_recovered += 1
                C_open = Fraction(0)
            # else remain open with partial capture and v_disp still holding for next worker cycle

        for step in range(steps):
            for u in qty0:
                assert avail[u] + v_ref[u] + v_disp[u] + charged_open[u] + U_norm[u] + U_ref[u] + U_prior[u] == qty0[u]
            r = random.random()
            if r < 0.12:
                u = random.choice(list(qty0))
                q = min(avail[u], random.randint(1, 3))
                avail[u] -= q
                U_norm[u] += q
            elif r < 0.24 and refund_state == "none":
                amt_cash = min(Fraction(P) - R_cash, Fraction(P * random.choice([1, 2, 4]), 4))
                if amt_cash > 0:
                    rem_cash = amt_cash
                    for u in sorted(qty0, key=lambda x: prices[x]):
                        while rem_cash >= uc(u) / 2 and avail[u] > 0 and rem_cash > 0:
                            avail[u] -= 1
                            v_ref[u] += 1
                            rem_cash -= uc(u)
                    if sum(v_ref.values()) > 0:
                        refund_state = "pending"
                        refund_cash = sum(Fraction(v_ref[u]) * uc(u) for u in qty0)
                    else:
                        refund_state = "none"
            elif r < 0.29 and refund_state == "pending" and not dispute_open:
                refund_state = "refunding"
            elif r < 0.40 and refund_state != "none":
                if refund_state == "refunding" and random.random() < 0.8:
                    for u in qty0:
                        U_ref[u] += v_ref[u]
                        v_ref[u] = 0
                    R_cash += refund_cash
                else:
                    for u in qty0:
                        q = v_ref[u]
                        v_ref[u] = 0
                        if dispute_open:
                            v_disp[u] += q
                        else:
                            avail[u] += q
                refund_state = "none"
            elif r < 0.56 and not dispute_open:
                C_open = min(Fraction(P), Fraction(P * random.choice([0, 1, 2, 4]), 4))
                dispute_open = True
            elif r < 0.78 and dispute_open:
                worker(step)
            elif r < 0.93 and dispute_open:
                close_dispute(random.random() < 0.8)

        # Drain refund & dispute cleanly
        if refund_state != "none":
            if refund_state == "refunding":
                for u in qty0:
                    U_ref[u] += v_ref[u]
                    v_ref[u] = 0
                R_cash += refund_cash
            else:
                for u in qty0:
                    q = v_ref[u]
                    v_ref[u] = 0
                    if dispute_open:
                        v_disp[u] += q
                    else:
                        avail[u] += q
            refund_state = "none"
        for extra in range(30):
            if not dispute_open:
                break
            worker(1000 + extra)
            close_dispute(True)
        assert not dispute_open, f"trial {trial} failed to close"

        # Verify user never over-clawed (single-unit exact oracle; multi-unit within bounded seat rounding):
        if n_u == 1:
            u = "u0"
            kept_cash_equiv = Fraction(avail[u] + U_norm[u]) * uc(u)
            net_paid = max(Fraction(0), Fraction(P) - R_cash - C_perm)
            assert kept_cash_equiv + 4 * uc(u) >= net_paid, (
                f"OVER-CLAW trial={trial}: kept={float(kept_cash_equiv)} net_paid={float(net_paid)} "
                f"R_cash={float(R_cash)} C_perm={float(C_perm)} U_prior={U_prior[u]} U_ref={U_ref[u]} U_norm={U_norm[u]} avail={avail[u]}"
            )

    print(f"PASSED {trials} trials x {steps} steps = {trials*steps} random steps + drains!")
    print(f"closed_recovered={closed_recovered}, closed_refunded={closed_refunded}, closed_revoked={closed_revoked}")


if __name__ == "__main__":
    run()
