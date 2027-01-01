/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useTranslation } from 'react-i18next'
import { Award, ExternalLink, Info, Scale, Zap } from 'lucide-react'
import type { CodingPlanLandingPlan } from '../types'
import type { SiteContext } from '../lib/site-context'

// Official WorkBuddy cheapest per-1,000-credit reference (verified 2026-12-31):
// Official Flagship annual auto-renew = ¥6,720/year -> ¥560/month -> 50,000 credits/month (20,000 base + 30,000 limited-time bonus).
// 560 / 50 = ¥11.20 per 1,000 credits. Base-only without bonus = 560 / 20 = ¥28.00 per 1,000 credits.
const OFFICIAL_FLOOR_PER_1K = 11.2
const OFFICIAL_PACK_PER_1K = 50.0

const OFFICIAL_BENCHMARK_PLANS = [
  { key: 'off-yr', nameZh: 'Official Flagship (annual auto-renew, cheapest)', priceLabel: 'Official flagship monthly equivalent (¥6,720 billed yearly)', credits: 50000, per1k: 11.2, noteKey: 'Official lowest rate: requires ¥6,720/yr auto-renew and includes 30,000 time-limited bonus credits' },
  { key: 'off-adv-yr', nameZh: 'Official Advanced (annual auto-renew)', priceLabel: 'Official advanced monthly equivalent (¥1,344 billed yearly)', credits: 9000, per1k: 12.44, noteKey: 'Requires annual auto-renew; includes 5,000 time-limited bonus credits' },
  { key: 'off-mon-auto', nameZh: 'Official Flagship (monthly auto-renew)', priceLabel: '¥700/月', credits: 50000, per1k: 14.0, noteKey: 'Requires monthly auto-renew; includes 30,000 time-limited bonus credits' },
  { key: 'off-one', nameZh: 'Official Standard (one-time monthly)', priceLabel: '¥99', credits: 4000, per1k: 24.75, noteKey: 'One-time purchase, no auto-renew; includes 2,000 time-limited bonus credits' },
  { key: 'off-pack', nameZh: 'Official credit top-up pack (pure credits)', priceLabel: '¥50', credits: 1000, per1k: 50.0, noteKey: 'Requires active official paid plan; 1-month validity, no bonus' },
]

const OFFICIAL_MULTIPLIERS: Record<string, string> = {
  'deepseek-v4.1-flash': '0.11x',
  'qwen4-max': '0.53x',
  'glm-5.3-flash': '0.08x',
  'kimi-k3': '1.62x',
}

export function OfficialPriceCompare({
  site,
  plans,
  unitQ,
}: {
  site: SiteContext
  plans: CodingPlanLandingPlan[]
  unitQ: number
}) {
  const { t } = useTranslation()

  const calcRow = (p: CodingPlanLandingPlan, benchmark: number) => {
    const credits = Math.round((p.total_amount / unitQ) * 100) / 100
    const price = Number(p.price_amount) || 0
    const per1k = credits > 0 ? (price / credits) * 1000 : 0
    const savingPct = per1k > 0 && benchmark > 0 ? Math.max(0, Math.round((1 - per1k / benchmark) * 1000) / 10) : 0
    return { plan: p, credits, price, per1k, savingPct, benchmark }
  }
  const subRows = plans
    .filter((p) => p.pool_kind === 'subscription' || p.pool_kind === 'yearly')
    .map((p) => calcRow(p, OFFICIAL_FLOOR_PER_1K))
  const packRows = plans
    .filter((p) => (p.pool_kind || 'topup') === 'topup')
    .map((p) => calcRow(p, OFFICIAL_PACK_PER_1K))

  const bestPer1k = subRows.length > 0 ? Math.min(...subRows.map((r) => r.per1k)) : 0
  const bestSaving = bestPer1k > 0 ? Math.round((1 - bestPer1k / OFFICIAL_FLOOR_PER_1K) * 1000) / 10 : 0

  return (
    <section
      className='wb-cs-sec'
      id='official-compare'
      style={{ background: 'rgba(229,248,240,0.35)', scrollMarginTop: 70 }}
      data-testid='official-price-compare'
    >
      <div className='wb-cs-wrap'>
        <div className='wb-cs-sec-head'>
          <span className='wb-cs-eyebrow'>{t('Official best-price benchmark')}</span>
          <h2>{t('Benchmarked against the official lowest credit price')}</h2>
          <p className='wb-cs-sub-p'>
            {t('Even compared against official annual auto-renew bundles with all promotional bonus credits included, our credits cost a fraction of the price — with no annual lock-in.')}
          </p>
        </div>

        {/* Benchmark banner */}
        <div className='wb-ocmp-banner'>
          <div className='wb-ocmp-banner-item'>
            <div className='wb-ocmp-banner-tag'>{t('Official absolute lowest credit price (benchmark)')}</div>
            <div className='wb-ocmp-banner-num'>¥11.20 <small>/ 1,000 {t('credits')}</small></div>
            <div className='wb-ocmp-banner-sub'>
              {t('Official Flagship annual auto-renew ¥6,720/yr (avg ¥560/mo) ÷ 50,000 monthly credits (requires auto-billing & includes 30,000 limited-time bonus credits)')}
            </div>
          </div>
          <div className='wb-ocmp-banner-div' />
          <div className='wb-ocmp-banner-item'>
            <div className='wb-ocmp-banner-tag'>{t('Our lowest monthly subscription credit price')}</div>
            <div className='wb-ocmp-banner-num wb-ocmp-accent'>
              ¥{Number(bestPer1k.toFixed(3))} <small>/ 1,000 {t('credits')}</small>
            </div>
            <div className='wb-ocmp-banner-sub'>
              {bestSaving > 0 && (
                <b className='wb-ocmp-save-pill'>
                  <Award size={13} /> {t('Save')} {bestSaving}% {t('vs official lowest credit price')}
                </b>
              )}
            </div>
          </div>
        </div>

        {/* Our plans tables: subscription vs official annual floor; top-up packs vs official pure credit packs */}
        {[
          { title: t('Our monthly subscriptions vs official cheapest credits'), rows: subRows, benchText: t('Compared with official annual auto-renew floor (¥11.20/1,000 credits)'), showBench: false },
          { title: t('Our top-up credit packs vs official pure credit top-up pack'), rows: packRows, benchText: t('Compared with official pure top-up pack (¥50.00/1,000 credits, requires official membership)'), showBench: true },
        ].map((grp) =>
          grp.rows.length > 0 ? (
            <div key={grp.title} className='wb-ocmp-table-wrap'>
              <div className='wb-ocmp-table-h'>
                <Scale size={17} />
                <b>{grp.title}</b>
                <span style={{ marginLeft: 'auto', fontSize: 12, color: 'var(--cs-sub)' }}>{grp.benchText}</span>
              </div>
              <div className='wb-ocmp-scroll'>
                <table className='wb-ocmp-table'>
                  <thead>
                    <tr>
                      <th>{t('Product')}</th>
                      <th>{t('Price')}</th>
                      <th>{t('Credits included')}</th>
                      <th>{t('Price per 1,000 credits')}</th>
                      <th>{grp.showBench ? t('Cheaper than official pack') : t('Cheaper than official lowest')}</th>
                      <th>{t('Validity')}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {grp.rows.map(({ plan, credits, price, per1k, savingPct }) => {
                      const isSub = plan.pool_kind === 'subscription' || plan.pool_kind === 'yearly'
                      const isYearly = plan.pool_kind === 'yearly'
                      let validityText = t('1 year (extends on recharge)')
                      if (isSub) validityText = t('1 month (extends on renewal)')
                      if (isYearly) validityText = t('1 year upfront (extends on renewal)')
                      let priceUnitText = ''
                      if (isSub) priceUnitText = ` / ${t('month')}`
                      if (isYearly) priceUnitText = ` / ${t('year')}`
                      return (
                        <tr key={plan.id} className='wb-ocmp-ours-row'>
                          <td>
                            <span className='wb-ocmp-badge wb-ocmp-badge-ours'>{t('Ours')}</span>
                            <b>{plan.title}</b>
                          </td>
                          <td className='wb-ocmp-cny'>¥{price}{priceUnitText ? <small style={{ fontWeight: 500, color: 'var(--cs-sub)' }}>{priceUnitText}</small> : null}</td>
                          <td><b>{credits.toLocaleString()}</b></td>
                          <td className='wb-ocmp-per-ours'>¥{Number(per1k.toFixed(3))}</td>
                          <td><span className='wb-ocmp-save-pill'>↓ {savingPct}%</span></td>
                          <td className='wb-ocmp-note-cell'>{validityText}</td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
            </div>
          ) : null
        )}

        {/* Official reference table */}
        <div className='wb-ocmp-table-wrap'>
          <div className='wb-ocmp-table-h'>
            <Info size={17} />
            <b>{t('Official WorkBuddy reference prices (from cheapest to standard)')}</b>
          </div>
          <div className='wb-ocmp-scroll'>
            <table className='wb-ocmp-table'>
              <thead>
                <tr>
                  <th>{t('Official tier / billing mode')}</th>
                  <th>{t('Monthly cost / billing')}</th>
                  <th>{t('Monthly credits')}</th>
                  <th>{t('Price per 1,000 credits')}</th>
                  <th>{t('Conditions')}</th>
                </tr>
              </thead>
              <tbody>
                {OFFICIAL_BENCHMARK_PLANS.map((r) => (
                  <tr key={r.key} className='wb-ocmp-off-row'>
                    <td>
                      <span className='wb-ocmp-badge wb-ocmp-badge-off'>{t('Official')}</span>
                      {t(r.nameZh)}
                    </td>
                    <td className='wb-ocmp-cny'>{t(r.priceLabel)}</td>
                    <td>{r.credits.toLocaleString()}</td>
                    <td className='wb-ocmp-per-off'>¥{r.per1k.toFixed(2)}</td>
                    <td className='wb-ocmp-note-cell'>{t(r.noteKey)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>

        {/* Multiplier parity strip */}
        <div className='wb-ocmp-mult-box'>
          <div className='wb-ocmp-mult-h'>
            <Zap size={16} />
            <b>{t('Model multiplier scale: aligned with official built-in models')}</b>
          </div>
          <div className='wb-ocmp-mult-grid'>
            {site.models.map((m) => {
              const official = OFFICIAL_MULTIPLIERS[m.public_id] || m.credits_label
              return (
                <div key={m.public_id} className='wb-ocmp-mult-item'>
                  <div className='wb-ocmp-mult-name' title={m.public_id}>{m.public_id}</div>
                  <div className='wb-ocmp-mult-nums'>
                    <div>
                      <small>{t('Ours')}</small>
                      <b className='wb-ocmp-m-green'>{m.credits_label || `${m.multiple}x`}</b>
                    </div>
                    <span className='wb-ocmp-eq'>=</span>
                    <div>
                      <small>{t('Official')}</small>
                      <span className='wb-ocmp-m-off'>{official}</span>
                    </div>
                  </div>
                </div>
              )
            })}
          </div>
          <div className='wb-ocmp-mult-foot'>
            {t('The model multipliers are identical (same relative credit burn per token). Site credits are only used for model inference via custom model keys and never deduct official WorkBuddy credits.')}
          </div>
        </div>

        {/* Honest notes */}
        <div className='wb-ocmp-notes'>
          <div className='wb-ocmp-notes-title'>{t('Comparison basis & notes:')}</div>
          <ul>
            <li>
              <b>{t('Why we benchmark against official annual auto-renew:')}</b>{' '}
              {t('Official lowest per-credit price (¥11.20/1,000 credits) requires paying ¥6,720 upfront per year on auto-renew and counts all 30,000 promotional bonus credits per month. Even comparing with that rock-bottom floor, our plans are cheaper and require no annual commitment.')}
            </li>
            <li>
              <b>{t('Base-only official floor:')}</b>{' '}
              {t('Excluding time-limited promotional bonus credits, the official lowest price for base credits is ¥28.00 per 1,000 credits (¥560 ÷ 20,000). Pure credit top-up packs are ¥50 per 1,000 credits and require an active official paid subscription.')}
            </li>
            <li>
              <b>{t('Credit pool separation:')}</b>{' '}
              {t('Official credits can be spent inside official built-in models and official tools (Auto routing, free model promos, cloud agents, etc.). Our credits only pay for custom model API calls from this site — both work side by side in the same WorkBuddy client.')}
            </li>
            <li>
              <b>{t('Validity:')}</b>{' '}
              {t('Our credits are valid for 1 month from purchase (no carry-over, no auto-renew). Actual per-task credit burn depends on input/output token counts and cache hit rate.')}
            </li>
          </ul>
          <div className='wb-ocmp-src'>
            <Info size={12} /> {t('Official price sources:')}{' '}
            <a href='https://www.codebuddy.cn/pricing' target='_blank' rel='noreferrer'>
              codebuddy.cn/pricing <ExternalLink size={10} />
            </a>
            {' · '}
            <a href='https://codebuddy.cn/docs/workbuddy/Pricing' target='_blank' rel='noreferrer'>
              WorkBuddy 定价详情 <ExternalLink size={10} />
            </a>
          </div>
        </div>
      </div>
    </section>
  )
}
