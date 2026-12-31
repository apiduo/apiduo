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
import { ExternalLink, Info, Scale, Zap } from 'lucide-react'
import type { CodingPlanLandingPlan } from '../types'
import type { SiteContext } from '../lib/site-context'

type OfficialRow = {
  key: string
  nameZh: string
  nameEn: string
  priceOneTime: number
  priceAutoRenew: number | null
  credits: number
  isOurs: boolean
  noteZh: string
  noteEn: string
}

// Official WorkBuddy domestic individual plan pricing (effective since 2026-07-01).
// Sources:
// - https://codebuddy.cn/docs/workbuddy/Pricing
// - https://www.workbuddy.cn/docs/workbuddy/Pricing
const OFFICIAL_COMPARE_ROWS: Omit<OfficialRow, 'isOurs'>[] = [
  {
    key: 'pack',
    nameZh: '个人加量包（1,000 积分）',
    nameEn: 'Credit Top-up Pack (1,000)',
    priceOneTime: 50,
    priceAutoRenew: null,
    credits: 1000,
    noteZh: '需已是官方付费会员才能购买，1 个月有效',
    noteEn: 'Requires active official paid plan; 1-month validity',
  },
  {
    key: 'std',
    nameZh: '标准版',
    nameEn: 'Standard',
    priceOneTime: 99,
    priceAutoRenew: 70,
    credits: 4000,
    noteZh: '基础 2,000 + 限时加赠 2,000（加赠为限时活动）',
    noteEn: '2,000 base + 2,000 time-limited bonus credits',
  },
  {
    key: 'adv',
    nameZh: '高级版',
    nameEn: 'Advanced',
    priceOneTime: 199,
    priceAutoRenew: 140,
    credits: 9000,
    noteZh: '基础 4,000 + 限时加赠 5,000（单月买断 ¥199）',
    noteEn: '4,000 base + 5,000 time-limited bonus credits',
  },
  {
    key: 'flag',
    nameZh: '旗舰版',
    nameEn: 'Flagship',
    priceOneTime: 999,
    priceAutoRenew: 700,
    credits: 50000,
    noteZh: '基础 20,000 + 限时加赠 30,000（跨应用权益属另一档位 Buddy One）',
    noteEn: '20,000 base + 30,000 time-limited bonus credits',
  },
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
  const { t, i18n } = useTranslation()
  const isZh = (i18n.resolvedLanguage || i18n.language || 'zh').startsWith('zh')

  const oursRows: OfficialRow[] = plans.map((p, idx) => {
    const credits = Math.round((p.total_amount / unitQ) * 100) / 100
    return {
      key: `ours-${p.id}-${idx}`,
      nameZh: p.title,
      nameEn: p.title,
      priceOneTime: Number(p.price_amount) || 0,
      priceAutoRenew: null,
      credits,
      isOurs: true,
      noteZh: '单次买断当月使用，到期不自动续费，不扣官方积分',
      noteEn: 'One-time monthly purchase, no auto-renew, zero official credits used',
    }
  })

  const ourStd = oursRows[1] ?? oursRows[0]
  const ourStdPer1000 = ourStd && ourStd.credits > 0 ? (ourStd.priceOneTime / ourStd.credits) * 1000 : 0

  const renderRow = (r: OfficialRow) => {
    const per100 = r.credits > 0 ? (r.priceOneTime / r.credits) * 100 : 0
    const autoPer100 =
      r.priceAutoRenew !== null && r.credits > 0 ? (r.priceAutoRenew / r.credits) * 100 : null
    return (
      <tr key={r.key} className={r.isOurs ? 'wb-ocmp-ours-row' : 'wb-ocmp-off-row'}>
        <td>
          <span className={r.isOurs ? 'wb-ocmp-badge wb-ocmp-badge-ours' : 'wb-ocmp-badge wb-ocmp-badge-off'}>
            {r.isOurs ? t('Our site') : t('Official')}
          </span>
          <b>{r.nameZh}</b>
        </td>
        <td className='wb-ocmp-price-cell'>
          <span className='wb-ocmp-cny'>¥{r.priceOneTime}</span>
          {r.priceAutoRenew !== null && (
            <div className='wb-ocmp-auto-sub'>
              {t('Official auto-renew')} ¥{r.priceAutoRenew}
            </div>
          )}
        </td>
        <td><b>{r.credits.toLocaleString()}</b></td>
        <td className={r.isOurs ? 'wb-ocmp-per-ours' : 'wb-ocmp-per-off'}>¥{per100.toFixed(2)}</td>
        <td className='wb-ocmp-per-cell-sub'>{autoPer100 !== null ? `¥${autoPer100.toFixed(2)}` : '—'}</td>
        <td className='wb-ocmp-note-cell'>{isZh ? r.noteZh : r.noteEn}</td>
      </tr>
    )
  }

  return (
    <section
      className='wb-cs-sec'
      id='official-compare'
      style={{ background: 'rgba(229,248,240,0.35)', scrollMarginTop: 70 }}
      data-testid='official-price-compare'
    >
      <div className='wb-cs-wrap'>
        <div className='wb-cs-sec-head'>
          <span className='wb-cs-eyebrow'>{t('Official pricing comparison')}</span>
          <h2>{t('Buy credits by the pack, compare with official plans')}</h2>
          <p className='wb-cs-sub-p'>
            {t('Our model credit multipliers match official built-in model multipliers, while credits are priced separately without forcing a membership subscription.')}
          </p>
        </div>

        {/* 3 KPI cards */}
        <div className='wb-ocmp-kpi-grid'>
          <div className='wb-ocmp-kpi'>
            <div className='wb-ocmp-kpi-label'>{t('Official credit pack (top-up)')}</div>
            <div className='wb-ocmp-kpi-num'>¥50 <small>/ 1,000</small></div>
            <div className='wb-ocmp-kpi-foot'>≈ ¥0.050 / {t('credit')} · {t('Requires official paid subscription')}</div>
          </div>
          <div className='wb-ocmp-kpi wb-ocmp-kpi-hl'>
            <div className='wb-ocmp-kpi-label'>{t('Standard plan credit price on our site')}</div>
            <div className='wb-ocmp-kpi-num'>¥{ourStdPer1000.toFixed(2)} <small>/ 1,000</small></div>
            <div className='wb-ocmp-kpi-foot'>
              ¥{ourStd?.priceOneTime ?? 69} / 4,000 {t('credits')} · <b>{t('No subscription to official platform required')}</b>
            </div>
          </div>
          <div className='wb-ocmp-kpi'>
            <div className='wb-ocmp-kpi-label'>{t('Official Standard plan (one-time monthly)')}</div>
            <div className='wb-ocmp-kpi-num'>¥99 <small>/ 4,000</small></div>
            <div className='wb-ocmp-kpi-foot'>{t('Auto-renew ¥70/mo (requires auto-billing; includes time-limited bonus credits)')}</div>
          </div>
        </div>

        {/* Comparison table */}
        <div className='wb-ocmp-table-wrap'>
          <div className='wb-ocmp-table-h'>
            <Scale size={17} />
            <b>{t('Plan & credit price comparison (CNY)')}</b>
          </div>
          <div className='wb-ocmp-scroll'>
            <table className='wb-ocmp-table'>
              <thead>
                <tr>
                  <th>{t('Plan')}</th>
                  <th>{t('Price (one-time monthly)')}</th>
                  <th>{t('Monthly credits')}</th>
                  <th>{t('Per 100 credits (one-time)')}</th>
                  <th>{t('Per 100 credits (auto-renew)')}</th>
                  <th>{t('Notes')}</th>
                </tr>
              </thead>
              <tbody>
                {oursRows.map(renderRow)}
                {OFFICIAL_COMPARE_ROWS.map((r) => renderRow({ ...r, isOurs: false }))}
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
            {site.models
                            .map((m) => {
                const official = OFFICIAL_MULTIPLIERS[m.public_id] || m.credits_label
                return (
                  <div key={m.public_id} className='wb-ocmp-mult-item'>
                    <div className='wb-ocmp-mult-name'>{m.public_id}</div>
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
        </div>

        {/* Honest boundaries & sources */}
        <div className='wb-ocmp-notes'>
          <div className='wb-ocmp-notes-title'>{t('Important notes before comparing:')}</div>
          <ul>
            <li>
              <b>{t('Different credit pools:')}</b>{' '}
              {t('Site credits pay for custom model calls made through our API keys and never deduct official WorkBuddy credits. Official credits pay for built-in official models and official tools.')}
            </li>
            <li>
              <b>{t('About official bonus credits:')}</b>{' '}
              {t('Official plan totals above include limited-time bonus credits (2,000/5,000/30,000 per month) from the official promotion, which may change with campaign rules; official pure credit top-up packs are ¥50 per 1,000 credits.')}
            </li>
            <li>
              <b>{t('Pack validity:')}</b>{' '}
              {t('Our plan credits are valid for 1 month from purchase (no carry-over) and never auto-renew. Official auto-renew prices require enabling recurring billing.')}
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

