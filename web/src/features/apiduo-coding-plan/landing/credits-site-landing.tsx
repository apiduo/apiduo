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
import { useMemo, useRef, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { Check, ChevronDown, Copy, Rocket } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { codingPlanPath, useCodingPublicOrigin, useCodingSurface } from '../lib/surface'
import { useCurrentSiteContext } from '../lib/site-context'
import { CODING_PLAN_LANDING_QUERY_KEY, getCodingPlanLandingCatalog } from '../api'
import { OfficialPriceCompare } from './official-price-compare'
import { CodingPlanPurchaseDialog } from '../console/coding-plan-purchase-dialog'
import { useAuthStore } from '@/stores/auth-store'
import { copyToClipboard } from '@/lib/copy-to-clipboard'
import type { CodingPlanLandingPlan } from '../types'
import './credits-site-landing.css'

function toHexDarkenOrSoft(hex: string, alpha: number): string {
  const h = hex.replace('#', '')
  if (h.length !== 6) return `rgba(0,181,120,${alpha})`
  const r = Number.parseInt(h.slice(0, 2), 16)
  const g = Number.parseInt(h.slice(2, 4), 16)
  const b = Number.parseInt(h.slice(4, 6), 16)
  return `rgba(${r},${g},${b},${alpha})`
}

function isLightHex(hex: string): boolean {
  const h = hex.replace('#', '')
  if (h.length !== 6) return false
  const r = Number.parseInt(h.slice(0, 2), 16) / 255
  const g = Number.parseInt(h.slice(2, 4), 16) / 255
  const b = Number.parseInt(h.slice(4, 6), 16) / 255
  const l = 0.2126 * r + 0.7152 * g + 0.0722 * b
  return l > 0.62
}

function planCreditsText(plan: CodingPlanLandingPlan, q: number, unit: string): string {
  const c = Math.round((plan.total_amount / q) * 100) / 100
  return `${c.toLocaleString()} ${unit}`
}

export function CreditsSiteLanding() {
  const { t } = useTranslation()
  const site = useCurrentSiteContext()
  const surface = useCodingSurface()
  const publicOrigin = useCodingPublicOrigin()
  const user = useAuthStore((s) => s.auth.user)
  const navigate = useNavigate()
  const [purchasePlan, setPurchasePlan] = useState<CodingPlanLandingPlan | null>(null)
  const [subBillingTab, setSubBillingTab] = useState<'monthly' | 'yearly'>('monthly')
  const [footerYear] = useState(() => new Date().getFullYear())
  const [modelFilter, setModelFilter] = useState<string>('all')
  const [onbTab, setOnbTab] = useState<string>('')

  // Live client lab state
  const [selectedModelId, setSelectedModelId] = useState<string>('')
  const [menuOpen, setMenuOpen] = useState(false)
  const [scenario, setScenario] = useState<'doc' | 'code' | 'deep'>('code')
  const [running, setRunning] = useState(false)
  const [replyText, setReplyText] = useState('')
  const [lastCost, setLastCost] = useState<number | null>(null)
  const timerRef = useRef<number | null>(null)

  const catalogQuery = useQuery({
    queryKey: CODING_PLAN_LANDING_QUERY_KEY,
    queryFn: getCodingPlanLandingCatalog,
  })

  const catalogPlans = catalogQuery.data?.plans
  const planIds = site?.plan_ids
  const plans = useMemo(() => {
    const all = [...(catalogPlans ?? [])]
    const filtered =
      planIds && planIds.length > 0
        ? all.filter((p) => new Set(planIds).has(p.id))
        : all
    return filtered.sort(
      (a, b) =>
        (a.sort_order ?? 0) - (b.sort_order ?? 0) ||
        a.price_amount - b.price_amount
    )
  }, [catalogPlans, planIds])
  const minTrialPrice = useMemo(
    () =>
      plans.length > 0
        ? Math.min(...plans.map((p) => Number(p.price_amount) || 0))
        : null,
    [plans]
  )

  const unitLabel = site?.unit.unit_label || t('Credits')
  const q = site?.unit.quota_per_unit || 500000
  const accent = site?.brand.primary_color || '#00B578'
  const deepAccent = isLightHex(accent) ? accent : accent

  const cssVars = {
    '--cs-accent': accent,
    '--cs-accent-deep': deepAccent,
    '--cs-accent-soft': toHexDarkenOrSoft(accent, 0.1),
    '--cs-accent-line': toHexDarkenOrSoft(accent, 0.24),
  } as React.CSSProperties

  const effectiveModels = useMemo(() => {
    if (site?.models?.length) return site.models
    // Fallback: derive labels from catalog coding_models list
    return (catalogQuery.data?.common_models ?? []).slice(0, 12).map((name) => ({
      public_id: name,
      target_id: name,
      pin_credits: 20,
      pout_credits: 80,
      pcr_credits: 2,
      multiple: 1,
      credits_label: '1.00x',
    }))
  }, [site?.models, catalogQuery.data?.common_models])

  const activeModelId =
    selectedModelId && effectiveModels.some((m) => m.public_id === selectedModelId)
      ? selectedModelId
      : effectiveModels[0]?.public_id || 'kimi-k3'
  const activeModel =
    effectiveModels.find((m) => m.public_id === activeModelId) ?? effectiveModels[0]

  const scenarios = {
    doc: {
      label: t('Write weekly report'),
      prompt: t('Help me organize this week\'s progress, risks and next week\'s plan into a clear weekly report.'),
      reply: t('Weekly progress is on track and core modules have entered grey release. Main risks are upstream quota limits and cross-team scheduling. Next week prioritize quota expansion and lock integration windows.'),
      pinTok: 18000, crTok: 120000, outTok: 1500,
    },
    code: {
      label: t('Fix a bug'),
      prompt: t('Investigate the inconsistent quota deduction issue and provide a minimal fix.'),
      reply: t('Root cause identified: pre-consume and settlement snapshots used different factors. Freezing the billing factor once per request keeps deduction, refund and ledger consistent.'),
      pinTok: 42000, crTok: 210000, outTok: 3200,
    },
    deep: {
      label: t('Deep refactor'),
      prompt: t('Scan the gateway billing pipeline and propose a refactoring plan.'),
      reply: t('Found 3 duplicated conversion blocks and 2 scattered ratio readers. Consolidate into one BillingSession facade and add 18 boundary regression tests.'),
      pinTok: 180000, crTok: 860000, outTok: 12000,
    },
  }

  const runLab = () => {
    if (running || !activeModel) return
    const sc = scenarios[scenario]
    const cost =
      (activeModel.pin_credits * sc.pinTok) / 1_000_000 +
      (activeModel.pcr_credits * sc.crTok) / 1_000_000 +
      (activeModel.pout_credits * sc.outTok) / 1_000_000
    setRunning(true)
    setLastCost(null)
    setReplyText('')
    let i = 0
    timerRef.current = window.setInterval(() => {
      i += 3
      setReplyText(sc.reply.slice(0, i))
      if (i >= sc.reply.length) {
        if (timerRef.current) window.clearInterval(timerRef.current)
        timerRef.current = null
        setLastCost(cost)
        setRunning(false)
      }
    }, 26)
  }

  const handleSubscribe = (plan: CodingPlanLandingPlan) => {
    if (!user) {
      void navigate({
        to: '/sign-in',
        search: { redirect: codingPlanPath(surface, 'console') },
      } as never)
      return
    }
    setPurchasePlan(plan)
  }

  const ctaHref = codingPlanPath(surface, 'console')
  const importConsolePath = `${ctaHref}?import=workbuddy`
  const importHref = user
    ? importConsolePath
    : `/sign-in?redirect=${encodeURIComponent(importConsolePath)}`
  const modelsFiltered = effectiveModels.filter((m) => {
    if (modelFilter === 'all') return true
    if (modelFilter === 'flash') return m.multiple <= 0.2
    if (modelFilter === 'mid') return m.multiple > 0.2 && m.multiple <= 0.8
    if (modelFilter === 'pro') return m.multiple > 0.8 && m.multiple <= 2
    return m.multiple > 2
  })

  const isWorkBuddy = !site || site.ecosystem === 'workbuddy'
  const onboardingCards = site?.onboarding ?? []
  const activeOnb =
    onboardingCards.find((o) => o.kind === onbTab) || onboardingCards[0]
  const baseV1 = `${(site?.public_origin || publicOrigin).replace(/\/+$/, '')}/v1`

  const monthlyPlans = useMemo(
    () => plans.filter((p) => (p.pool_kind || 'subscription') === 'subscription'),
    [plans]
  )
  const yearlyPlans = useMemo(
    () => plans.filter((p) => p.pool_kind === 'yearly'),
    [plans]
  )
  const hasYearly = yearlyPlans.length > 0
  const subPlans = subBillingTab === 'yearly' && hasYearly ? yearlyPlans : monthlyPlans
  const isYearlyTab = subBillingTab === 'yearly' && hasYearly
  const packPlans = useMemo(
    () => plans.filter((p) => (p.pool_kind || 'subscription') !== 'subscription' && p.pool_kind !== 'yearly'),
    [plans]
  )

  const renderProductCards = (list: CodingPlanLandingPlan[], kind: 'subscription' | 'topup') =>
    list.length === 0 ? (
      <p style={{ textAlign: 'center', color: '#64736c', padding: '18px 0' }}>
        {kind === 'subscription' ? t('No subscription plans available right now.') : t('No credit packs available right now.')}
      </p>
    ) : (
      <div className='wb-cs-plans'>
        {list.map((p, idx) => {
          const reco = list.length > 1 && idx === Math.min(1, list.length - 1)
          const isYearlyCard = kind === 'subscription' && p.pool_kind === 'yearly'
          const per1kShown = Math.round((p.price_amount / (p.total_amount / q / 1000)) * 1000) / 1000
          // Original monthly cost for yearly card: price / 10 * 12 (since 10 months paid for 12 months)
          const origYearPrice = isYearlyCard ? Math.round(p.price_amount * 1.2) : 0
          const avgMonthPrice = isYearlyCard ? Math.round((p.price_amount / 12) * 100) / 100 : p.price_amount
          let priceSuffix = ` · ${t('One-time purchase')}`
          if (kind === 'subscription') priceSuffix = ` / ${t('month')}`
          if (isYearlyCard) priceSuffix = ` · ${t('One-time yearly')}`
          return (
            <div key={p.id} className={`wb-cs-plan ${reco ? 'reco' : ''}`}>
              <div className='wb-cs-plan-top'>
                <span className='wb-cs-plan-name'>{p.title}</span>
                {isYearlyCard && (
                  <span className='wb-cs-yr-badge'>{t('Buy 10 get 12 months')}</span>
                )}
                {!isYearlyCard && reco && (
                  <span className='wb-cs-reco'>{kind === 'subscription' ? t('Most popular') : t('Best value top-up')}</span>
                )}
              </div>
              <p className='wb-cs-plan-desc'>{p.subtitle || (kind === 'subscription' ? t('Monthly subscription credits') : t('Pure credit pack · 1-year validity'))}</p>
              <div className='wb-cs-price'>
                ¥{p.price_amount}
                <small>{priceSuffix}</small>
              </div>
              {isYearlyCard && (
                <div className='wb-cs-yr-orig'>
                  <s>¥{origYearPrice}</s>
                  <b>{t('Save')} ¥{origYearPrice - p.price_amount}</b>
                  <span>{t('Avg')} ¥{avgMonthPrice}/{t('month')}</span>
                </div>
              )}
              <div className='wb-cs-cred'>
                {t('Credits received')} <b>{planCreditsText(p, q, unitLabel)}</b>
              </div>
              <div className='wb-cs-unit-price'>
                {t('Equivalent to')} ¥{per1kShown} / 1,000 {unitLabel}
              </div>
              <button
                type='button'
                className='wb-cs-btn wb-cs-btn-black'
                onClick={() => handleSubscribe(p)}
              >
                {kind === 'subscription' ? t('Subscribe credits') : t('Buy credits')}
              </button>
              <ul className='wb-cs-feats'>
                {kind === 'subscription' ? (
                  <>
                    <li><Check size={13} /> <span>{isYearlyCard ? t('Valid 12 months upfront, renew extends by 1 year') : t('Credits valid for 1 month; renew to extend & carry over')}</span></li>
                    <li><Check size={13} /> <span>{t('Spent first automatically (lowest cost)')}</span></li>
                    <li><Check size={13} /> <span>{t('No 5-hour or weekly window caps')}</span></li>
                    <li><Check size={13} /> <span>{effectiveModels.length} {t('selected models included')}</span></li>
                  </>
                ) : (
                  <>
                    <li><Check size={13} /> <span>{t('Valid for 1 year, extends on recharge')}</span></li>
                    <li><Check size={13} /> <span>{t('Automatically kicks in when subscription runs out')}</span></li>
                    <li><Check size={13} /> <span>{t('No 5-hour or weekly window caps')}</span></li>
                    <li><Check size={13} /> <span>{t('Same API key, top up and keep using')}</span></li>
                  </>
                )}
              </ul>
            </div>
          )
        })}
      </div>
    )

  const scrollToId = (id: string) => {
    const el = document.getElementById(id)
    if (el) el.scrollIntoView({ behavior: 'smooth', block: 'start' })
  }
  const poolCompareCards = [
    monthlyPlans.length > 0
      ? {
          key: 'subscription',
          targetId: 'subscribe-plans',
          prio: 1,
          title: t('Monthly subscription pool'),
          badge: t('Priority 1 · Spent first'),
          validity: t('1 month · expires by cycle unless renewed'),
          merge: t('Same-type renewals merge & extend; unused balance carries over'),
          keyShare: t('Share one API key; deducted before annual and top-up pools'),
          cta: t('View monthly plans'),
        }
      : null,
    yearlyPlans.length > 0
      ? {
          key: 'yearly',
          targetId: 'subscribe-plans',
          prio: 2,
          title: t('Annual subscription pool'),
          badge: t('Priority 2 · After monthly'),
          validity: t('12 months upfront · 1-year validity'),
          merge: t('Independent from monthly pool; renew extends the annual pool'),
          keyShare: t('Deducted after monthly pool and before top-up packs'),
          cta: t('View annual plans'),
        }
      : null,
    packPlans.length > 0
      ? {
          key: 'topup',
          targetId: 'credit-packs',
          prio: packPlans.length > 0 && yearlyPlans.length > 0 ? 3 : 2,
          title: t('Credit top-up pool'),
          badge: yearlyPlans.length > 0 ? t('Priority 3 · Backup credits') : t('Priority 2 · After monthly'),
          validity: t('Valid 1 year, extends on every recharge'),
          merge: t('Recharges merge into this pool only; never mixed into monthly pool'),
          keyShare: t('Used automatically after subscription pools run out or expire'),
          cta: t('View top-up packs'),
        }
      : null,
  ].filter(Boolean) as {
    key: string
    targetId: string
    prio: number
    title: string
    badge: string
    validity: string
    merge: string
    keyShare: string
    cta: string
  }[]

  const poolCompareSection: React.ReactNode =
    poolCompareCards.length > 1 ? (
      <div className='wb-cs-pool-compare-wrap' data-testid='landing-pool-compare'>
        <div className='wb-cs-pool-compare-title-row'>
          <h3 className='wb-cs-pool-compare-title'>{t('Subscription pools & credit pack pool')}</h3>
          <p className='wb-cs-pool-compare-sub'>{t('Monthly pool, annual pool and top-up pool are independent and coexist. All share one API key: monthly pool is spent first, then annual pool, then top-up pool.')}</p>
        </div>
        <div className='wb-cs-pool-compare'>
          {poolCompareCards.map((card) => (
            <div
              key={card.key}
              className='wb-cs-pool-card'
              role='button'
              tabIndex={0}
              data-testid={`pool-compare-card-${card.key}`}
              onClick={() => scrollToId(card.targetId)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' || e.key === ' ') scrollToId(card.targetId)
              }}
            >
              <div className='wb-cs-pool-card-head'>
                <span className='wb-cs-pool-card-title'>{card.title}</span>
                <span className={`wb-cs-pool-prio ${card.prio === 3 ? 'prio-3' : ''}`}>{card.badge}</span>
              </div>
              <div className='wb-cs-pool-meta'>
                <span><b>{t('Credit validity')}</b>：{card.validity}</span>
                <span><b>{t('How balances merge')}</b>：{card.merge}</span>
                <span><b>{t('How deduction works')}</b>：{card.keyShare}</span>
              </div>
              <div className='wb-cs-pool-card-foot'>{card.cta} →</div>
            </div>
          ))}
        </div>
      </div>
    ) : null

  const pricingContent: React.ReactNode = (
    <div className='wb-cs-dual-pricing'>
      {poolCompareSection}
      <div className='wb-cs-billing-rule'>
        <b>{t('How billing works:')}</b>{' '}
        {t('One API key for all pools. Each request draws from monthly pool first, then annual pool, then 1-year top-up pack pool; pools with insufficient balance or uncovered models are skipped automatically. No switching keys, never charges your wallet.')}
      </div>

      <div className='wb-cs-subgroup' id='subscribe-plans'>
        <div className='wb-cs-subgroup-head wb-cs-subgroup-head-row'>
          <div>
            <span className='wb-cs-eyebrow'>{isYearlyTab ? t('Annual subscription') : t('Monthly subscription')}</span>
            <h3>{isYearlyTab ? t('Annual subscription · pay 10 months get 12 months') : t('Monthly subscription plans · lower unit price')}</h3>
            <p>{isYearlyTab ? t('12 months of credits arrive at once with 1-year validity. Only charged 10 months, no auto-billing.') : t('Renew monthly to extend validity and keep unused credits in the same pool. No auto-renewal lock-in.')}</p>
          </div>
          {hasYearly && (
            <div className='wb-cs-bill-tabs' role='tablist' aria-label={t('Billing cycle')}>
              <button
                type='button'
                role='tab'
                aria-selected={!isYearlyTab}
                className={`wb-cs-bill-tab ${!isYearlyTab ? 'active' : ''}`}
                onClick={() => setSubBillingTab('monthly')}
              >
                {t('Monthly billing')}
              </button>
              <button
                type='button'
                role='tab'
                aria-selected={isYearlyTab}
                className={`wb-cs-bill-tab ${isYearlyTab ? 'active' : ''}`}
                onClick={() => setSubBillingTab('yearly')}
              >
                {t('Yearly billing')}
                <span className='wb-cs-bill-tag'>{t('Pay 10 get 12')}</span>
              </button>
            </div>
          )}
        </div>
        {catalogQuery.isLoading ? <p style={{ color: '#64736c' }}>{t('Loading...')}</p> : renderProductCards(subPlans, 'subscription')}
      </div>

      <div className='wb-cs-subgroup' id='credit-packs'>
        <div className='wb-cs-subgroup-head'>
          <div>
            <span className='wb-cs-eyebrow'>{t('Credit top-up packs')}</span>
            <h3>{t('Credit top-up packs · 1-year validity, never expire soon')}</h3>
            <p>{t('Buy anytime without subscription. Top-ups merge into your credit pool and extend its 1-year validity.')}</p>
          </div>
        </div>
        {catalogQuery.isLoading ? <p style={{ color: '#64736c' }}>{t('Loading...')}</p> : renderProductCards(packPlans, 'topup')}
      </div>
    </div>
  )

  return (
    <div className='wb-cs' style={cssVars} data-testid='credits-site-landing'>
      <nav className='wb-cs-nav'>
        <div className='wb-cs-nav-in'>
          <a href='/' className='wb-cs-brand'>
            {site?.brand.logo ? (
              <img
                src={site.brand.logo}
                alt={site.brand.site_name || 'Site logo'}
                className='wb-cs-logo-img'
              />
            ) : (
              <span className='wb-cs-mark'>
                {site?.brand.brand_short || (site?.brand.site_name || 'Token Plan').slice(0, 2)}
              </span>
            )}
            <span>{site?.brand.site_name || catalogQuery.data?.display_name || 'Token Plan'}</span>
          </a>
          <div className='wb-cs-links'>
            <a href='#pricing'>{t('Pricing')}</a>
            <a href='#official-compare'>{t('Official comparison')}</a>
            <a href='#models'>{t('Model multipliers')}</a>
            <a href='#quick-start'>{t('Quick start')}</a>
          </div>
          <div className='wb-cs-actions'>
            {user ? (
              <a
                href={ctaHref}
                className='wb-cs-btn wb-cs-btn-sm wb-cs-btn-black'
                data-testid='nav-console-cta'
              >
                {t('Console')} →
              </a>
            ) : (
              <>
                <a
                  href={`/sign-in?redirect=${encodeURIComponent(ctaHref)}`}
                  className='wb-cs-btn wb-cs-btn-sm'
                >
                  {t('Sign in')}
                </a>
                <a
                  href='#pricing'
                  className='wb-cs-btn wb-cs-btn-sm wb-cs-btn-black'
                  data-testid='nav-pricing-cta'
                >
                  {t('Get started')} →
                </a>
              </>
            )}
          </div>
        </div>
      </nav>

      <section className='wb-cs-hero'>
        <div className='wb-cs-wrap wb-cs-hero-grid'>
          <div>
            <div className='wb-cs-badge'>
              <span className='wb-cs-badge-tag'>NEW</span>
              <span>{site?.hero?.badge || t('Designed for WorkBuddy users')}</span>
            </div>
            <h1>
              {site?.hero?.title_a || t('Use familiar')}
              <span className='wb-cs-hl'>{site?.hero?.title_hl || unitLabel + t(' multipliers')}</span>，
              <br />
              {site?.hero?.title_b || t('affordable access to all models')}
            </h1>
            <p className='wb-cs-lead'>
              {site?.hero?.lead ||
                t('Pay in CNY for credits, pick models by familiar x multipliers, and import into your AI workspace with one click.')}
            </p>
            <div className='wb-cs-ctas'>
              <div className='wb-cs-sticker-wrap'>
                {minTrialPrice !== null && minTrialPrice > 0 && (
                  <span className='wb-cs-sticker'>
                    {t('Trial from')} ¥{minTrialPrice} ✦
                  </span>
                )}
                <a href='#pricing' className='wb-cs-btn wb-cs-btn-lg wb-cs-btn-black'>
                  {t('Pick credits & subscription')}
                </a>
              </div>
              <a href='#quick-start' className='wb-cs-btn wb-cs-btn-lg'>
                {t('Connect client in 30s')}
              </a>
            </div>
            <div className='wb-cs-trust'>
              <span><Check size={14} /> {t('Pay CNY, receive credits')}</span>
              <span><Check size={14} /> {t('Isolated dedicated keys')}</span>
              <span><Check size={14} /> {t('No official credits consumed')}</span>
            </div>
          </div>

          {isWorkBuddy ? (
            <div className='wb-cs-win'>
              <div className='wb-cs-mac'>
                <span className='wb-cs-dot' style={{ background: '#ff5f57' }} />
                <span className='wb-cs-dot' style={{ background: '#febc2e' }} />
                <span className='wb-cs-dot' style={{ background: '#28c840' }} />
                <span style={{ marginLeft: 8 }}>WorkBuddy · {t('Client live preview')}</span>
                <span className='wb-cs-mono' style={{ marginLeft: 'auto', fontSize: 10, color: '#8c9a93' }}>models.json</span>
              </div>
              <div className='wb-cs-body'>
                <div className='wb-cs-side'>
                  <div className='wb-cs-side-i on'>{t('New task')}</div>
                  <div className='wb-cs-side-i'>{t('Assistant')}</div>
                  <div className='wb-cs-side-i'>{t('Projects')}</div>
                  <div className='wb-cs-side-i'>{t('Skills')}</div>
                  <div style={{ marginTop: 'auto', fontSize: 10, color: '#8c9a93' }}>{t('Custom models connected')}</div>
                </div>
                <div className='wb-cs-main'>
                  <div className='wb-cs-chat-h'>
                    <span>WorkBuddy，{t('at your service')}</span>
                    <span className='wb-cs-pill'>{t('Credit simulator')}</span>
                  </div>
                  <div className='wb-cs-user'>{scenarios[scenario].prompt}</div>
                  <div className='wb-cs-ai'>
                    <div className='wb-cs-mono' style={{ fontSize: 11, color: '#64736c', marginBottom: 4 }}>{activeModelId}</div>
                    <div>
                      {replyText || (
                        <span style={{ color: '#8c9a93' }}>
                          {t('Pick a model and click "Send simulation" to see exact credit deduction.')}
                        </span>
                      )}
                    </div>
                    {lastCost !== null ? (
                      <div className='wb-cs-receipt'>
                        <Check size={12} /> {t('Deducted')} {lastCost.toFixed(2)} {unitLabel}
                      </div>
                    ) : null}
                  </div>
                  <div className='wb-cs-chips'>
                    {(Object.keys(scenarios) as Array<keyof typeof scenarios>).map((k) => (
                      <button
                        key={k}
                        type='button'
                        className={`wb-cs-chip ${scenario === k ? 'on' : ''}`}
                        onClick={() => {
                          if (timerRef.current) window.clearInterval(timerRef.current)
                          setRunning(false)
                          setScenario(k)
                          setReplyText('')
                          setLastCost(null)
                        }}
                      >
                        {scenarios[k].label}
                      </button>
                    ))}
                  </div>
                  <div className='wb-cs-comp'>
                    <div className='wb-cs-comp-bar'>
                      <button
                        type='button'
                        className='wb-cs-mtrig wb-cs-mono'
                        onClick={() => setMenuOpen((v) => !v)}
                      >
                        <span>{activeModelId}</span>
                        <ChevronDown size={11} />
                      </button>
                      <button
                        type='button'
                        className='wb-cs-chip on'
                        disabled={running}
                        onClick={runLab}
                      >
                        {running ? t('Generating...') : t('Send simulation')}
                      </button>
                    </div>
                    {menuOpen ? (
                      <div className='wb-cs-menu' onMouseLeave={() => setMenuOpen(false)}>
                        {effectiveModels.slice(0, 12).map((m) => (
                          <div
                            key={m.public_id}
                            className={`wb-cs-mrow ${m.public_id === activeModelId ? 'sel' : ''}`}
                            onClick={() => {
                              setSelectedModelId(m.public_id)
                              setMenuOpen(false)
                              setReplyText('')
                              setLastCost(null)
                            }}
                          >
                            <span className='wb-cs-mono'>{m.public_id}</span>
                            <span className='mult'>{m.credits_label || `${m.multiple.toFixed(2)}x`}</span>
                          </div>
                        ))}
                      </div>
                    ) : null}
                  </div>
                </div>
              </div>
            </div>
          ) : (
            <div className='wb-cs-win'>
              <div className='wb-cs-mac'>
                <span className='wb-cs-dot' style={{ background: '#ff5f57' }} />
                <span className='wb-cs-dot' style={{ background: '#febc2e' }} />
                <span className='wb-cs-dot' style={{ background: '#28c840' }} />
                <span style={{ marginLeft: 8 }}>
                  {windowTitleForEco(site?.ecosystem, t('Custom model'))}
                </span>
              </div>
              <div style={{ padding: 22 }}>
                {[
                  [t('Base URL'), baseV1],
                  ['API Key', 'sk-coding-••••••••••••'],
                  ['Model ID', effectiveModels[0]?.public_id || 'deepseek-v4.1-flash'],
                ].map(([label, val]) => (
                  <div key={label} className='wb-cs-copy' style={{ marginBottom: 10 }}>
                    <div>
                      <label>{label}</label>
                      <code>{val}</code>
                    </div>
                    <button type='button' className='wb-cs-btn wb-cs-btn-sm' onClick={() => { void copyToClipboard(val); toast.success(t('Copied')) }}>
                      {t('Copy')}
                    </button>
                  </div>
                ))}
                <p style={{ fontSize: 12, color: '#64736c', lineHeight: 1.7, marginTop: 14 }}>
                  {t('Model inference fees are settled in site credits. Official tool fees may still apply per platform rules.')}
                </p>
              </div>
            </div>
          )}
        </div>
      </section>

      <section className='wb-cs-sec' id='pricing' style={{ scrollMarginTop: 70 }}>
        <div className='wb-cs-wrap'>
          <div className='wb-cs-sec-head'>
            <span className='wb-cs-eyebrow'>{t('Pricing')}</span>
            <h2>{t('Clear CNY pricing, transparent credit spending')}</h2>
            <p className='wb-cs-sub-p'>
              {t('Monthly subscriptions give the lowest unit price, and credit top-up packs give 1-year flexibility. Pick either or combine both. Never fall back to your wallet balance.')}
            </p>
          </div>
          {pricingContent}
          <div className='wb-cs-note'>
            <b>{t('About multipliers:')}</b>{' '}
            {t('The x multiplier label shows relative credit burn speed per model, derived from published model credit rates. Custom model calls do not consume your official platform credits.')}
          </div>
        </div>
      </section>

      {site?.ecosystem === 'workbuddy' && (
        <OfficialPriceCompare site={site} plans={plans} unitQ={q} />
      )}

      <section className='wb-cs-sec' id='models' style={{ background: 'rgba(229,248,240,0.35)', scrollMarginTop: 70 }}>
        <div className='wb-cs-wrap'>
          <div className='wb-cs-sec-head'>
            <span className='wb-cs-eyebrow'>{t('Model credit rates')}</span>
            <h2>{t('Transparent per-model credit pricing')}</h2>
            <p className='wb-cs-sub-p'>
              {t('Unit prices per 1M tokens in site credits')} · {t('Multiplier labels derive directly from these rates.')}
            </p>
          </div>
          <div className='wb-cs-filter'>
            <div className='wb-cs-fbtns'>
              {[
                ['all', t('All models')],
                ['flash', t('Lightning')],
                ['mid', t('Balanced')],
                ['pro', t('Pro')],
                ['ultra', t('Flagship')],
              ].map(([k, label]) => (
                <button key={k} type='button' className={`wb-cs-fbtn ${modelFilter === k ? 'on' : ''}`} onClick={() => setModelFilter(k)}>
                  {label}
                </button>
              ))}
            </div>
          </div>
          <div className='wb-cs-models'>
            {modelsFiltered.map((m) => (
              <div key={m.public_id} className='wb-cs-model'>
                <div className='wb-cs-mcard-h'>
                  <span>{m.public_id}</span>
                  <span className='wb-cs-mult'>{modelBadgeLabel(isWorkBuddy, m.credits_label, m.multiple, unitLabel)}</span>
                </div>
                <div className='wb-cs-mid'>{m.target_id === m.public_id ? 'WorkBuddy Custom' : `Target · ${m.target_id}`}</div>
                <div className='wb-cs-prices'>
                  <div><span>{t('Input')}/M</span><b>{m.pin_credits}</b></div>
                  <div><span>{t('Output')}/M</span><b>{m.pout_credits}</b></div>
                  <div><span>{t('Cache')}/M</span><b>{m.pcr_credits}</b></div>
                </div>
              </div>
            ))}
          </div>
        </div>
      </section>

      <section className='wb-cs-sec' id='quick-start' style={{ scrollMarginTop: 70 }}>
        <div className='wb-cs-wrap'>
          <div className='wb-cs-sec-head'>
            <span className='wb-cs-eyebrow'>{t('Quick start')}</span>
            <h2>{t('Connect your client in three steps')}</h2>
          </div>
          <div className='wb-cs-notices'>
            <div className='wb-cs-notice-i'>
              {ecoNoticeText(site?.ecosystem, t)}
            </div>
            <div className='wb-cs-notice-w'>
              {t('Keep your API key private. Never share full deep links containing plaintext keys with others.')}
            </div>
          </div>
          <div className='wb-cs-onb'>
            {onboardingCards.length > 1 ? (
              <div className='wb-cs-tabs'>
                {onboardingCards.map((o) => (
                  <button
                    key={o.kind}
                    type='button'
                    className={`wb-cs-tab ${(activeOnb?.kind || '') === o.kind ? 'on' : ''}`}
                    onClick={() => setOnbTab(o.kind)}
                  >
                    {o.title}
                  </button>
                ))}
              </div>
            ) : null}
            {activeOnb?.kind === 'deeplink' ? (
              <>
                <div className='wb-cs-banner'>
                  <div>
                    <h3>{activeOnb.title}</h3>
                    <p>{activeOnb.summary}</p>
                  </div>
                  <div style={{ display: 'flex', gap: 10 }}>
                    <a href={importHref} className='wb-cs-btn wb-cs-btn-black'>
                      <Rocket size={15} /> {t('One-click import WorkBuddy')}
                    </a>
                  </div>
                </div>
                <div className='wb-cs-steps'>
                  <div className='wb-cs-step'><div className='wb-cs-step-num'>STEP 01</div><h4>{t('Click import in Console')}</h4><p>{t('Sign in and go to Console, or click Import to pick an existing key.')}</p></div>
                  <div className='wb-cs-step'><div className='wb-cs-step-num'>STEP 02</div><h4>{t('Confirm in WorkBuddy')}</h4><p>{t('wb-models runs pre-check before merging into ~/.workbuddy/models.json.')}</p></div>
                  <div className='wb-cs-step'><div className='wb-cs-step-num'>STEP 03</div><h4>{t('Start working')}</h4><p>{t('Select imported models in WorkBuddy model dropdown with visible x multipliers.')}</p></div>
                </div>
              </>
            ) : (
              <div className='wb-cs-copies'>
                <div className='wb-cs-copy'>
                  <div><label>{t('Base URL')}</label><code>{baseV1}</code></div>
                  <button type='button' className='wb-cs-btn wb-cs-btn-sm' onClick={() => { void copyToClipboard(baseV1); toast.success(t('Copied')) }}>
                    <Copy size={12} /> {t('Copy')}
                  </button>
                </div>
                <div className='wb-cs-copy'>
                  <div><label>Model ID</label><code>{effectiveModels[0]?.public_id || 'deepseek-v4.1-flash'}</code></div>
                  <button type='button' className='wb-cs-btn wb-cs-btn-sm' onClick={() => { void copyToClipboard(effectiveModels[0]?.public_id || ''); toast.success(t('Copied')) }}>
                    <Copy size={12} /> {t('Copy')}
                  </button>
                </div>
              </div>
            )}
          </div>
        </div>
      </section>

      <footer className='wb-cs-footer'>
        <div className='wb-cs-wrap wb-cs-footer-in'>
          <span>© {footerYear} {site?.brand.site_name || catalogQuery.data?.display_name || 'Token Plan'}</span>
          {site?.brand.icp_number ? (
            <a href='https://beian.miit.gov.cn' target='_blank' rel='noopener noreferrer' className='wb-cs-mono'>
              {site.brand.icp_number}
            </a>
          ) : null}
        </div>
      </footer>

      {purchasePlan ? (
        <CodingPlanPurchaseDialog
          open
          onOpenChange={(open) => {
            if (!open) setPurchasePlan(null)
          }}
          plan={{
            ...purchasePlan,
            allow_balance_pay: false,
            supports_stripe: false,
            supports_creem: false,
            supports_waffo_pancake: false,
            max_purchase_per_user: 0,
            purchased_count: 0,
          } as unknown as Parameters<typeof CodingPlanPurchaseDialog>[0]['plan']}
        />
      ) : null}
    </div>
  )
}

function ecoNoticeText(eco: string | undefined, t: (k: string) => string): string {
  if (eco === 'doubao_work') {
    return t('Doubao tool calls and artifacts are still charged by Doubao official credits separately from model inference.')
  }
  if (eco === 'qwenwork') {
    return t('Requires enterprise BYOK permission enabled by your QwenWork admin.')
  }
  return t('Custom model inference uses this site\'s credits and never deducts your official WorkBuddy model credits.')
}

function windowTitleForEco(eco: string | undefined, fallback: string): string {
  if (eco === 'doubao_work') return '豆包工作 · 自定义模型'
  if (eco === 'qwenwork') return '千问办公 · BYOK 模型目录'
  return fallback
}

function modelBadgeLabel(isWb: boolean, label: string, mult: number, unit: string): string {
  if (!isWb) return unit
  return label || `${mult.toFixed(2)}x`
}
