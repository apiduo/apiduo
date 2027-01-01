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
import { useQuery } from '@tanstack/react-query'
import {
  Activity,
  AudioLines,
  BadgePercent,
  Binary,
  Boxes,
  CalendarRange,
  ChevronDown,
  CircleAlert,
  Code2,
  CreditCard,
  Crown,
  Eye,
  Flame,
  Gauge,
  Gift,
  KeyRound,
  Layers,
  LayoutDashboard,
  LayoutGrid,
  MessageCircleQuestion,
  MessageSquareText,
  Network,
  PlugZap,
  RefreshCw,
  Rocket,
  RotateCcw,
  ShieldCheck,
  Sparkles,
  Table2,
  Terminal,
  Timer,
  Wallet,
  Zap,
  type LucideIcon,
} from 'lucide-react'
import { useEffect, useState, type CSSProperties, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { useSystemConfig } from '@/hooks/use-system-config'
import { getLobeIcon } from '@/lib/lobe-icon'
import { resolveModelProvider } from '@/lib/model-provider'
import { useAuthStore } from '@/stores/auth-store'

import {
  CODING_PLAN_LANDING_QUERY_KEY,
  getCodingPlanLandingCatalog,
} from '../api'
import { useCodingPlanMoney } from '../lib/currency'
import { useCodingPlanDisplayName } from '../lib/display-name'
import {
  formatCodingPlanDuration,
  formatCodingWindowDuration,
  formatCodingShortWindowExemption,
} from '../lib/format'
import { useInviteCapture } from '../lib/invite-capture'
import {
  MODEL_CATEGORY_ORDER,
  MODEL_SHOWCASE_PREVIEW_LIMIT,
  modelCategoryOf,
  PLAN_MODEL_PREVIEW_LIMIT,
  planDisplayModels,
  planModelPreview,
  uniqueModels,
  type CodingPlanModelCategory,
} from '../lib/models'
import {
  formatQuotaMultiple,
  planCoversModels,
  planQuotaMultiple,
  rankMonthlyOffersByPrice,
} from '../lib/plan-compare'
import { groupCodingPlanOffers, promoBaseTitle } from '../lib/promo'
import {
  codingPlanPath,
  useCodingPublicOrigin,
  useCodingSurface,
  planCheckoutHref,
} from '../lib/surface'
import { isTeamPackPlan, teamPackFeatures } from '../lib/team-pack'
import {
  planTier,
  TIER_VISUALS,
  tierStyle,
  trackSpotlight,
} from '../lib/tier-visual'
import {
  formatCodingPlanMultiplier,
  pickBestValuePlanId,
  resolveCodingPlanValue,
} from '../lib/value'
import type { CodingPlanLandingPlan, CodingPlanModelDetail } from '../types'
import { PlanModelTable } from './plan-model-table'
import { PlanPriceAnchor } from './plan-price-anchor'

import './coding-plan-landing.css'

// 页脚版权年份在模块加载时取一次：避免渲染期间调用 impure 的 new Date()（react purity）。
const FOOTER_YEAR = new Date().getFullYear()

const TOOLS = [
  { name: 'Claude Code', mark: 'CC' },
  { name: 'Codex CLI', mark: 'CX' },
  { name: 'Cursor', mark: 'Cu' },
  { name: 'Cline', mark: 'Cl' },
  { name: 'Roo Code', mark: 'RC' },
  { name: 'Trae', mark: 'Tr' },
  { name: 'CodeBuddy', mark: 'CB' },
  { name: 'Qoder', mark: 'Qo' },
  { name: 'Windsurf', mark: 'Ws' },
  { name: 'OpenCode', mark: 'OC' },
]

function SecLabel(props: { icon: LucideIcon; children: ReactNode }) {
  const Icon = props.icon
  return (
    <div className='cpl-sec-label'>
      <span className='cpl-sec-label-ic' aria-hidden='true'>
        <Icon size={13} />
      </span>
      {props.children}
    </div>
  )
}

const NAV_SECTION_IDS = ['models', 'pricing', 'quick-start', 'faq'] as const

/**
 * 当前可视区块（scrollspy）：观察器只收窄到视口中带，落在带内比例最高的分区胜出。
 * 不支持 IntersectionObserver 的环境（测试 / 旧浏览器）直接返回空串，导航无激活态。
 */
function useActiveSection(): string {
  const [active, setActive] = useState('')
  useEffect(() => {
    if (typeof IntersectionObserver === 'undefined') return undefined
    const targets = NAV_SECTION_IDS.map((id) =>
      document.querySelector<HTMLElement>(`#${id}`)
    ).filter((item): item is HTMLElement => item !== null)
    if (targets.length === 0) return undefined
    const observer = new IntersectionObserver(
      (entries) => {
        const visible = entries
          .filter((entry) => entry.isIntersecting)
          .sort((a, b) => b.intersectionRatio - a.intersectionRatio)[0]
        if (visible) setActive(visible.target.id)
      },
      { rootMargin: '-38% 0px -52% 0px', threshold: [0, 0.2, 0.5] }
    )
    targets.forEach((section) => observer.observe(section))
    return () => observer.disconnect()
  }, [])
  return active
}

function LandingNav(props: { consolePath: string; authenticated: boolean }) {
  const { t } = useTranslation()
  const { systemName, logo } = useSystemConfig()
  const displayName = useCodingPlanDisplayName()
  const active = useActiveSection()
  const links: { id: string; label: string }[] = [
    { id: 'models', label: t('Models') },
    { id: 'pricing', label: t('Pricing') },
    { id: 'quick-start', label: t('Quick Start') },
    { id: 'faq', label: t('FAQ') },
  ]

  return (
    <nav className='cpl-nav'>
      <div className='cpl-nav-in'>
        <a href='/' className='cpl-brand'>
          <span className='cpl-brand-mark'>
            {logo ? <img src={logo} alt='' /> : 'a·'}
          </span>
          <span>{systemName}</span>
          <span>{displayName}</span>
        </a>
        <div className='cpl-nav-links'>
          {links.map((link) => {
            const isActive = active === link.id
            return (
              <a
                key={link.id}
                href={`#${link.id}`}
                className={isActive ? 'cpl-nav-link--active' : undefined}
                aria-current={isActive ? 'location' : undefined}
              >
                {link.label}
              </a>
            )
          })}
        </div>
        <div className='cpl-nav-right'>
          {props.authenticated ? (
            <a href={props.consolePath} className='cpl-btn cpl-btn-solid'>
              <LayoutDashboard size={15} aria-hidden='true' />
              {t('Console')}
            </a>
          ) : (
            <>
              <a
                href={`/sign-in?redirect=${encodeURIComponent(props.consolePath)}`}
                className='cpl-nav-login'
              >
                {t('Sign in')}
              </a>
              <a href='#pricing' className='cpl-btn cpl-btn-solid'>
                <Rocket size={15} aria-hidden='true' />
                {t('Get started')}
              </a>
            </>
          )}
        </div>
      </div>
    </nav>
  )
}

function PlanModelTags(props: {
  plan: CodingPlanLandingPlan
  commonModels?: string[]
}) {
  const { t } = useTranslation()
  const [expanded, setExpanded] = useState(false)
  const models = planDisplayModels(props.plan)
  const visibleModels = expanded
    ? models
    : planModelPreview(props.plan, PLAN_MODEL_PREVIEW_LIMIT)
  const hiddenModelCount = models.length - visibleModels.length
  const commonSet =
    props.commonModels && props.commonModels.length > 0
      ? new Set(props.commonModels)
      : null
  return (
    <div className='cpl-tags'>
      {visibleModels.map((model) => (
        <span
          key={model}
          className={
            commonSet && !commonSet.has(model)
              ? 'cpl-tag cpl-tag--extra'
              : 'cpl-tag'
          }
        >
          {model}
        </span>
      ))}
      {hiddenModelCount > 0 ? (
        <button
          type='button'
          className='cpl-tag cpl-tag--more'
          aria-expanded={expanded}
          onClick={() => setExpanded(true)}
        >
          {t('+{{count}} more', { count: hiddenModelCount })}
          <ChevronDown size={12} aria-hidden='true' className='cpl-tag-chev' />
        </button>
      ) : null}
      {expanded && models.length > PLAN_MODEL_PREVIEW_LIMIT ? (
        <button
          type='button'
          className='cpl-tag cpl-tag--more'
          aria-expanded={expanded}
          onClick={() => setExpanded(false)}
        >
          {t('Collapse')}
          <ChevronDown
            size={12}
            aria-hidden='true'
            className='cpl-tag-chev cpl-tag-chev--up'
          />
        </button>
      ) : null}
    </div>
  )
}

const EMPTY_MODEL_DETAILS: Record<string, CodingPlanModelDetail> = {}

const MODEL_CATEGORY_LABELS: Record<CodingPlanModelCategory, string> = {
  language: 'Language models',
  embedding: 'Embedding models',
  vision: 'Vision models',
  speech: 'Speech models',
}

const MODEL_CATEGORY_ICONS: Record<CodingPlanModelCategory, LucideIcon> = {
  language: MessageSquareText,
  embedding: Binary,
  vision: Eye,
  speech: AudioLines,
}

function ModelShowcase(props: {
  commonModels: string[]
  extraModels: string[]
  details: Record<string, CodingPlanModelDetail>
}) {
  const { t } = useTranslation()
  const [selectedCategory, setSelectedCategory] =
    useState<CodingPlanModelCategory | null>(null)
  const [expanded, setExpanded] = useState(false)
  const extraSet = new Set(props.extraModels)
  const models = uniqueModels([...props.commonModels, ...props.extraModels])
  const categories = MODEL_CATEGORY_ORDER.map((category) => ({
    category,
    models: models.filter(
      (name) => modelCategoryOf(name, props.details[name]) === category
    ),
  })).filter((group) => group.models.length > 0)
  const active =
    categories.find((group) => group.category === selectedCategory) ??
    categories[0] ??
    null
  const activeModels = active ? active.models : []
  const visibleModels = expanded
    ? activeModels
    : activeModels.slice(0, MODEL_SHOWCASE_PREVIEW_LIMIT)

  if (!active) {
    return (
      <div className='cpl-state'>{t('Plans are not on sale right now.')}</div>
    )
  }

  return (
    <div className='cpl-models'>
      <div className='cpl-model-tabs' role='tablist'>
        {categories.map((group) => {
          const selected = group.category === active.category
          const CategoryIcon = MODEL_CATEGORY_ICONS[group.category]
          return (
            <button
              key={group.category}
              type='button'
              role='tab'
              aria-selected={selected}
              className={`cpl-model-tab${selected ? ' cpl-model-tab--active' : ''}`}
              onClick={() => {
                setSelectedCategory(group.category)
                setExpanded(false)
              }}
            >
              <CategoryIcon size={15} aria-hidden='true' />
              {t(MODEL_CATEGORY_LABELS[group.category])}
            </button>
          )
        })}
      </div>
      <div className='cpl-model-grid'>
        {visibleModels.map((name, index) => {
          const detail = props.details[name]
          const provider = resolveModelProvider(name)
          const icon = detail?.icon || provider?.icon
          const isExtra = extraSet.has(name)
          const description =
            detail?.description ||
            (isExtra
              ? t(
                  'Included in higher-tier plans. Usage counts against your plan quota.'
                )
              : t(
                  'Included in every plan. Usage counts against your plan quota.'
                ))
          return (
            <div
              key={name}
              className='cpl-model-card'
              style={{ '--cs-i': index } as CSSProperties}
            >
              <span className='cpl-model-icon' aria-hidden='true'>
                {icon ? (
                  getLobeIcon(icon, 22)
                ) : (
                  <span className='cpl-model-initial'>
                    {name.slice(0, 1).toUpperCase()}
                  </span>
                )}
              </span>
              <div className='cpl-model-body'>
                <div className='cpl-model-head'>
                  <span className='cpl-model-name'>{name}</span>
                  {isExtra ? (
                    <span className='cpl-model-badge'>
                      <Crown size={10} aria-hidden='true' />
                      {t('Higher-tier extra')}
                    </span>
                  ) : null}
                </div>
                <p className='cpl-model-desc' title={description}>
                  {description}
                </p>
              </div>
            </div>
          )
        })}
      </div>
      {active.models.length > MODEL_SHOWCASE_PREVIEW_LIMIT ? (
        <button
          type='button'
          className='cpl-model-more'
          aria-expanded={expanded}
          onClick={() => setExpanded((value) => !value)}
        >
          {expanded ? t('Collapse') : t('Show all models')}
          <ChevronDown
            size={14}
            aria-hidden='true'
            className={expanded ? 'cpl-model-more-icon--open' : undefined}
          />
        </button>
      ) : null}
    </div>
  )
}

type ModelSectionView = 'cards' | 'compare'

/**
 * 模型展示区：两种视图二选一 ——
 * 「模型卡片」按模型分类浏览（图标 / 描述 / 高阶额外标记），
 * 「套餐对比」给出模型 × 套餐包含矩阵（搜索、复制、✓/– 标记）。
 * 套餐卡上的「查看模型对比 ↓」锚点（#models-compare）会切到对比视图并滚动到这里。
 */
function ModelSection(props: {
  commonModels: string[]
  extraModels: string[]
  details: Record<string, CodingPlanModelDetail>
  comparePlans: CodingPlanLandingPlan[]
}) {
  const { t } = useTranslation()
  const [view, setView] = useState<ModelSectionView>(() =>
    typeof window !== 'undefined' && window.location.hash === '#models-compare'
      ? 'compare'
      : 'cards'
  )

  useEffect(() => {
    const syncFromHash = () => {
      if (window.location.hash === '#models-compare') setView('compare')
    }
    window.addEventListener('hashchange', syncFromHash)
    return () => window.removeEventListener('hashchange', syncFromHash)
  }, [])

  const views: { id: ModelSectionView; label: string; icon: LucideIcon }[] = [
    { id: 'cards', label: t('Model cards'), icon: LayoutGrid },
    { id: 'compare', label: t('Compare plans'), icon: Table2 },
  ]

  let content: ReactNode
  if (view === 'cards') {
    content = (
      <ModelShowcase
        commonModels={props.commonModels}
        extraModels={props.extraModels}
        details={props.details}
      />
    )
  } else if (props.comparePlans.length > 0) {
    content = <PlanModelTable plans={props.comparePlans} />
  } else {
    content = (
      <div className='cpl-state'>{t('Plans are not on sale right now.')}</div>
    )
  }

  return (
    <div className='cpl-models-view' id='models-compare'>
      <div
        className='cpl-models-switch'
        role='tablist'
        aria-label={t('Models')}
      >
        {views.map((item) => {
          const ViewIcon = item.icon
          return (
            <button
              key={item.id}
              type='button'
              role='tab'
              aria-selected={view === item.id}
              className={`cpl-models-switch-btn${view === item.id ? ' cpl-models-switch-btn--active' : ''}`}
              onClick={() => setView(item.id)}
            >
              <ViewIcon size={14} aria-hidden='true' />
              {item.label}
            </button>
          )
        })}
      </div>
      {content}
    </div>
  )
}

function PlanCard(props: {
  plan: CodingPlanLandingPlan
  promo?: CodingPlanLandingPlan
  promoTag?: boolean
  featured: boolean
  best: boolean
  ctaHref: string
  commonModels?: string[]
  /** 相邻更低档位标题：仅当本档模型完整覆盖该档时传入，展示「包含上一档全部模型」。 */
  lowerTitle?: string
  /** 相对入门档的月额度倍数文案（如 2.25 / 4 / 12.5）；入门档自身或倍数过小时不传。 */
  quotaMultiple?: string
  entryTitle?: string
  /** 网格内序号，用于入场动画的逐卡延迟。 */
  index: number
}) {
  const { t } = useTranslation()
  const money = useCodingPlanMoney()
  const { plan, promo, featured, best } = props
  const offerPlan = promo ?? plan
  const showPromoTag = Boolean(promo) || Boolean(props.promoTag)
  const firstOnly = Boolean(plan.first_purchase_only)
  const shortWindowSeconds = plan.coding_window_short_seconds
  const longWindowSeconds = plan.coding_window_long_seconds
  const shortWindowExemption = formatCodingShortWindowExemption(plan, t)
  const value = resolveCodingPlanValue(offerPlan, money.quotaPerUnit)
  const showValue = value !== null && value.multiplier >= 1
  const subtitle = promo?.subtitle || plan.subtitle
  const tier = planTier(plan.title)
  const TierIcon = TIER_VISUALS[tier].icon

  return (
    <div
      className={`cpl-plan cpl-plan--${tier}${featured ? ' cpl-plan--hot' : ''}${best ? ' cpl-plan--best' : ''}${promo ? ' cpl-plan--promo' : ''}${firstOnly ? ' cpl-plan--first' : ''}`}
      style={tierStyle(tier, props.index)}
      onPointerMove={trackSpotlight}
    >
      <span className='cpl-plan-aurora' aria-hidden='true'>
        <i />
        <i />
      </span>
      {featured || best || showPromoTag || firstOnly ? (
        <div className='cpl-plan-tags'>
          {firstOnly ? (
            <div className='cpl-plan-tag cpl-plan-tag--first'>
              <Gift size={12} aria-hidden='true' />
              {t('First-purchase offer')}
            </div>
          ) : null}
          {featured ? (
            <div className='cpl-plan-tag cpl-plan-tag--hot'>
              <Flame size={12} aria-hidden='true' />
              {t('Most popular')}
            </div>
          ) : null}
          {showPromoTag ? (
            <div className='cpl-plan-tag cpl-plan-tag--promo'>
              <Flame size={12} aria-hidden='true' />
              {t('First-month offer')}
            </div>
          ) : null}
          {best ? (
            <div className='cpl-plan-tag cpl-plan-tag--best'>
              <Crown size={12} aria-hidden='true' />
              {t('Best value')}
            </div>
          ) : null}
        </div>
      ) : null}
      <div className='cpl-plan-inner'>
        <div className='cpl-plan-top'>
          <span className='cpl-plan-emblem' aria-hidden='true'>
            <TierIcon size={18} strokeWidth={2} />
          </span>
          <div className='cpl-plan-name'>{plan.title}</div>
        </div>
        {subtitle ? (
          <div
            className={`cpl-plan-sub${firstOnly ? ' cpl-plan-sub--first' : ''}`}
          >
            {firstOnly ? <Sparkles size={14} aria-hidden='true' /> : null}
            <span>{subtitle}</span>
          </div>
        ) : null}
        <div className='cpl-price'>
          <span className='cpl-price-num'>
            {money.formatPrice(offerPlan.price_amount)}
          </span>
          {promo ? (
            <s className='cpl-price-orig'>
              {money.formatPrice(plan.price_amount)}
            </s>
          ) : null}
          <span className='cpl-price-per'>
            / {formatCodingPlanDuration(plan, t)}
          </span>
        </div>
        <div className='cpl-price-note'>
          {t('One-time purchase, no auto-renewal')}
        </div>
        {showValue && value ? (
          <div className='cpl-value' role='group' aria-label={t('Quota value')}>
            <div className='cpl-value-top'>
              <span className='cpl-value-head'>
                <span className='cpl-value-mult'>
                  <Zap size={15} aria-hidden='true' />×
                  {formatCodingPlanMultiplier(value.multiplier)}
                </span>
                <span className='cpl-value-label'>{t('Quota value')}</span>
              </span>
              {value.savingsPercent > 0 ? (
                <span className='cpl-value-save'>
                  <BadgePercent size={12} aria-hidden='true' />
                  {t('Save {{percent}}%', { percent: value.savingsPercent })}
                </span>
              ) : null}
            </div>
            {value.savingsPercent > 0 ? (
              <div className='cpl-value-bar' aria-hidden='true'>
                <span style={{ width: `${value.savingsPercent}%` }} />
              </div>
            ) : null}
          </div>
        ) : null}
        <ul className='cpl-feats'>
          <li>
            <Wallet aria-hidden='true' />
            <span>
              {t('Monthly quota')}:{' '}
              <b>{money.formatQuota(plan.total_amount)}</b>
            </span>
          </li>
          <li>
            <Timer aria-hidden='true' />
            {shortWindowExemption === null ? (
              <span>
                {t('Short window quota')} (
                {formatCodingWindowDuration(shortWindowSeconds, t)}):{' '}
                <b>{money.formatQuota(plan.coding_window_5h_quota)}</b>
              </span>
            ) : (
              <span>{shortWindowExemption}</span>
            )}
          </li>
          <li>
            <CalendarRange aria-hidden='true' />
            <span>
              {t('Long window quota')} (
              {formatCodingWindowDuration(longWindowSeconds, t)}):{' '}
              <b>{money.formatQuota(plan.coding_window_week_quota)}</b>
            </span>
          </li>
          <li>
            <Layers aria-hidden='true' />
            <span>
              {t('Concurrency limit')}: <b>{plan.coding_concurrency_limit}</b>
            </span>
          </li>
          {plan.coding_rpm_limit > 0 ? (
            <li>
              <Gauge aria-hidden='true' />
              <span>
                {t('Requests per minute')}: <b>{plan.coding_rpm_limit}</b>
              </span>
            </li>
          ) : null}
          {plan.coding_reset_limit > 0 ? (
            <li>
              <RotateCcw aria-hidden='true' />
              <span>
                {t('Included resets')}: <b>{plan.coding_reset_limit}</b>
              </span>
            </li>
          ) : null}
          {/* 对比结论两行固定占位：入门/最低档没有倍数或包含说明时保留空行，
              让四张卡的权益区、模型区与底部按钮保持同一水平线。 */}
          {props.quotaMultiple && props.entryTitle ? (
            <li>
              <Zap aria-hidden='true' />
              <span>
                {t('{{multiple}}× the {{plan}} monthly quota', {
                  multiple: props.quotaMultiple,
                  plan: props.entryTitle,
                })}
              </span>
            </li>
          ) : (
            <li className='cpl-feats-spacer' aria-hidden='true' />
          )}
          {props.lowerTitle ? (
            <li>
              <Boxes aria-hidden='true' />
              <span>
                {t('Includes every model in {{plan}}', {
                  plan: props.lowerTitle,
                })}
              </span>
            </li>
          ) : (
            <li className='cpl-feats-spacer' aria-hidden='true' />
          )}
        </ul>
        <div className='cpl-plan-group'>
          <span className='cpl-plan-group-label'>
            <Boxes size={13} aria-hidden='true' />
            {t('Models')}
          </span>
          <PlanModelTags plan={plan} commonModels={props.commonModels} />
        </div>
        <a href='#models-compare' className='cpl-plan-link'>
          <Table2 size={13} aria-hidden='true' />
          {t('See model comparison')} ↓
        </a>
        <div className='cpl-plan-cta'>
          <a
            href={planCheckoutHref(props.ctaHref, props.plan.id)}
            className={`cpl-btn cpl-plan-btn ${featured || promo ? 'cpl-btn-solid' : 'cpl-btn-ghost'}`}
          >
            <Sparkles size={15} aria-hidden='true' />
            {t('Subscribe Now')}
          </a>
        </div>
      </div>
    </div>
  )
}

function TeamPackCard(props: {
  plan: CodingPlanLandingPlan
  promo?: CodingPlanLandingPlan
  best: boolean
  ctaHref: string
  commonModels?: string[]
  index: number
}) {
  const { t } = useTranslation()
  const money = useCodingPlanMoney()
  const { plan, promo, best } = props
  const offerPlan = promo ?? plan
  const shortWindowExemption = formatCodingShortWindowExemption(plan, t)
  const value = resolveCodingPlanValue(offerPlan, money.quotaPerUnit)
  const showValue = value !== null && value.multiplier >= 1
  const subtitle = promo?.subtitle || plan.subtitle
  const models = planDisplayModels(plan)
  const TierIcon = TIER_VISUALS.team.icon
  const features = teamPackFeatures(plan, t)

  return (
    <div
      className='cpl-team'
      style={tierStyle('team', props.index)}
      onPointerMove={trackSpotlight}
    >
      <span className='cpl-plan-aurora' aria-hidden='true'>
        <i />
        <i />
      </span>
      <div className='cpl-team-main'>
        <div className='cpl-team-info'>
          <div className='cpl-team-head'>
            <span
              className='cpl-plan-emblem cpl-team-emblem'
              aria-hidden='true'
            >
              <TierIcon size={20} strokeWidth={2} />
            </span>
            <h3 className='cpl-team-name'>
              {plan.title} {t('Shared Pack')}
            </h3>
            {(plan.coding_team_seats ?? 0) > 0 && (
              <span className='cpl-plan-tag'>
                {t('{{count}} groups', { count: plan.coding_team_seats })}
              </span>
            )}
            {promo ? (
              <span className='cpl-plan-tag cpl-plan-tag--promo'>
                <Flame size={12} aria-hidden='true' />
                {t('First-month offer')}
              </span>
            ) : null}
            {best ? (
              <span className='cpl-plan-tag cpl-plan-tag--best'>
                <Crown size={12} aria-hidden='true' />
                {t('Best value')}
              </span>
            ) : null}
          </div>
          {subtitle ? <p className='cpl-team-sub'>{subtitle}</p> : null}
          <div className='cpl-team-price'>
            <span className='cpl-price-num'>
              {money.formatPrice(offerPlan.price_amount)}
            </span>
            {promo ? (
              <s className='cpl-price-orig'>
                {money.formatPrice(plan.price_amount)}
              </s>
            ) : null}
            <span className='cpl-price-per'>
              / {formatCodingPlanDuration(plan, t)}
            </span>
            {showValue && value ? (
              <span className='cpl-team-mult'>
                <Zap size={13} aria-hidden='true' />×
                {formatCodingPlanMultiplier(value.multiplier)}
              </span>
            ) : null}
            {showValue && value && value.savingsPercent > 0 ? (
              <span className='cpl-value-save'>
                <BadgePercent size={12} aria-hidden='true' />
                {t('Save {{percent}}%', { percent: value.savingsPercent })}
              </span>
            ) : null}
          </div>
          <p className='cpl-team-meta'>
            <span>
              <Wallet size={13} aria-hidden='true' />
              {t('Monthly quota')}:{' '}
              <b>{money.formatQuota(plan.total_amount)}</b>
            </span>
            {shortWindowExemption !== null ? (
              <span>
                <Timer size={13} aria-hidden='true' />
                {shortWindowExemption}
              </span>
            ) : (
              <span>
                <Timer size={13} aria-hidden='true' />
                {t('Short window quota')} (
                {formatCodingWindowDuration(
                  plan.coding_window_short_seconds,
                  t
                )}
                ): <b>{money.formatQuota(plan.coding_window_5h_quota)}</b>
              </span>
            )}
            <span>
              <Layers size={13} aria-hidden='true' />
              {t('Concurrency limit')}: <b>{plan.coding_concurrency_limit}</b>
            </span>
          </p>
          <div className='cpl-team-cta'>
            <a
              href={planCheckoutHref(props.ctaHref, props.plan.id)}
              className='cpl-btn cpl-btn-solid cpl-plan-btn'
            >
              <Sparkles size={15} aria-hidden='true' />
              {t('Subscribe Now')}
            </a>
          </div>
        </div>
        <div className='cpl-team-art' aria-hidden='true'>
          <svg
            className='cpl-team-lines'
            viewBox='0 0 260 150'
            fill='none'
            preserveAspectRatio='none'
          >
            <path
              className='cpl-team-line'
              d='M52 75 H78 C96 75 96 21 114 21'
            />
            <path className='cpl-team-line' d='M52 75 H132' />
            <path
              className='cpl-team-line'
              d='M52 75 H78 C96 75 96 127 114 127'
            />
            <path
              className='cpl-team-flow'
              pathLength={100}
              d='M52 75 H78 C96 75 96 21 114 21'
            />
            <path className='cpl-team-flow' pathLength={100} d='M52 75 H132' />
            <path
              className='cpl-team-flow'
              pathLength={100}
              d='M52 75 H78 C96 75 96 127 114 127'
            />
            <circle className='cpl-team-spark' cx='78' cy='75' r='3' />
          </svg>
          <span className='cpl-team-hub'>
            <Network size={22} />
          </span>
          <span className='cpl-team-node'>Members</span>
          <span className='cpl-team-node cpl-team-node--primary'>MEMBERS</span>
          <span className='cpl-team-node cpl-team-node--end'>Management</span>
        </div>
      </div>
      <ul className='cpl-team-feats'>
        {features.map((feature) => {
          const FeatureIcon = feature.icon
          return (
            <li key={feature.title}>
              <span className='cpl-team-feat-title'>
                <span className='cpl-team-feat-ic' aria-hidden='true'>
                  <FeatureIcon size={14} />
                </span>
                {feature.title}
              </span>
              <p>{feature.desc}</p>
            </li>
          )
        })}
      </ul>
      {models.length > 0 ? (
        <div className='cpl-team-models'>
          <span className='cpl-team-models-label'>
            <Boxes size={13} aria-hidden='true' />
            {t('Models')}
          </span>
          <PlanModelTags plan={plan} commonModels={props.commonModels} />
        </div>
      ) : null}
    </div>
  )
}

function LandingBrand(props: { displayName: string }) {
  const { systemName } = useSystemConfig()
  return (
    <>
      {systemName} <span>{props.displayName}</span>
    </>
  )
}

/**
 * 套餐卡上的对比结论：相对入门档的月额度倍数、是否完整覆盖相邻更低档的全部模型。
 * 只有计算结果成立时才给出对应 props，否则卡片不展示该条权益。
 */
function planComparisonProps(
  base: CodingPlanLandingPlan,
  lowerById: ReadonlyMap<number, CodingPlanLandingPlan>,
  entryPlan: CodingPlanLandingPlan | undefined
): {
  lowerTitle?: string
  quotaMultiple?: string
  entryTitle?: string
} {
  const lowerPlan = lowerById.get(base.id)
  const quotaMultiple = planQuotaMultiple(base, entryPlan)
  return {
    lowerTitle:
      lowerPlan && planCoversModels(base, lowerPlan)
        ? lowerPlan.title
        : undefined,
    quotaMultiple:
      quotaMultiple === null ? undefined : formatQuotaMultiple(quotaMultiple),
    entryTitle: entryPlan?.title,
  }
}

export function CodingPlanLanding() {
  const { candidate } = useInviteCapture()
  const { t } = useTranslation()
  const surface = useCodingSurface()
  const fallbackDisplayName = useCodingPlanDisplayName()
  const publicOrigin = useCodingPublicOrigin()
  const money = useCodingPlanMoney()
  const user = useAuthStore((state) => state.auth.user)
  const catalogQuery = useQuery({
    queryKey: CODING_PLAN_LANDING_QUERY_KEY,
    queryFn: getCodingPlanLandingCatalog,
  })
  const displayName = catalogQuery.data?.display_name || fallbackDisplayName
  const plans = catalogQuery.data?.plans ?? []
  const enabled = catalogQuery.data?.enabled ?? false
  const consolePath = codingPlanPath(surface, 'console')
  const ctaHref = user
    ? consolePath
    : `/sign-in?redirect=${encodeURIComponent(consolePath)}`
  const offerGroups = groupCodingPlanOffers(plans)
  const regularGroups = offerGroups.filter(
    (group) => !isTeamPackPlan(group.base)
  )
  // 主档位（不含独立首月特价 SKU）排前：第一排固定为 4 个主力套餐
  // （Lite / Pro / Max / Ultra 等），独立首月特价档紧随其后，Team 共享包横幅垫底。
  const primaryGroups = regularGroups.filter(
    (group) => promoBaseTitle(group.base.title) === null
  )
  const promoGroups = regularGroups.filter(
    (group) => promoBaseTitle(group.base.title) !== null
  )
  const teamGroups = offerGroups.filter((group) => isTeamPackPlan(group.base))
  const featuredIndex = primaryGroups.length > 1 ? 1 : -1
  const bestValueId = pickBestValuePlanId(
    offerGroups.map((group) => group.base),
    money.quotaPerUnit
  )
  // 入门档与「相邻更低档」按单月标价排序取：sort_order 只是展示顺序，不代表档位高低。
  const rankedMonthly = rankMonthlyOffersByPrice(primaryGroups)
  const entryPlan = rankedMonthly[0]
  const lowerMonthlyById = new Map<number, CodingPlanLandingPlan>()
  rankedMonthly.forEach((plan, position) => {
    if (position > 0) lowerMonthlyById.set(plan.id, rankedMonthly[position - 1])
  })
  const comparePlans = [
    ...primaryGroups.map((group) => group.base),
    ...teamGroups.map((group) => group.base),
  ]
  const modelDetails = catalogQuery.data?.model_details ?? EMPTY_MODEL_DETAILS
  const configuredCommonModels = catalogQuery.data?.common_models ?? []
  const planModelUnion = uniqueModels(
    plans.flatMap((plan) => planDisplayModels(plan))
  )
  const showcaseCommonModels =
    configuredCommonModels.length > 0
      ? uniqueModels(configuredCommonModels)
      : planModelUnion
  const showcaseExtraModels = uniqueModels(
    plans.flatMap((plan) => plan.coding_extra_models ?? [])
  ).filter((name) => !showcaseCommonModels.includes(name))
  // 首屏两侧的漂浮模型胶囊（≥1360px 才显示）：取目录里真实模型名，不写死任何型号。
  const heroModels = showcaseCommonModels.slice(0, 4)
  const baseV1 = `${publicOrigin.replace(/\/+$/, '')}/v1`

  let pricingContent: ReactNode
  if (catalogQuery.isLoading) {
    pricingContent = <div className='cpl-state'>{t('Loading...')}</div>
  } else if (catalogQuery.isError) {
    pricingContent = (
      <div className='cpl-state'>
        <strong>{t('Failed to load plans')}</strong>
        <button
          type='button'
          className='cpl-btn cpl-btn-ghost'
          onClick={() => void catalogQuery.refetch()}
        >
          <RefreshCw size={14} />
          {t('Retry')}
        </button>
      </div>
    )
  } else if (enabled && plans.length > 0) {
    pricingContent = (
      <div className='cpl-plans'>
        {primaryGroups.map((group, index) => (
          <PlanCard
            key={group.base.id}
            plan={group.base}
            promo={group.promo}
            featured={index === featuredIndex}
            best={group.base.id === bestValueId}
            ctaHref={ctaHref}
            commonModels={showcaseCommonModels}
            index={index}
            {...planComparisonProps(group.base, lowerMonthlyById, entryPlan)}
          />
        ))}
        {promoGroups.map((group, index) => (
          <PlanCard
            key={group.base.id}
            plan={group.base}
            promo={group.promo}
            promoTag
            featured={false}
            best={group.base.id === bestValueId}
            ctaHref={ctaHref}
            commonModels={showcaseCommonModels}
            index={primaryGroups.length + index}
            {...planComparisonProps(group.base, lowerMonthlyById, entryPlan)}
          />
        ))}
        {teamGroups.map((group, index) => (
          <TeamPackCard
            key={group.base.id}
            plan={group.base}
            promo={group.promo}
            best={group.base.id === bestValueId}
            ctaHref={ctaHref}
            commonModels={showcaseCommonModels}
            index={primaryGroups.length + promoGroups.length + index}
          />
        ))}
      </div>
    )
  } else {
    pricingContent = (
      <div className='cpl-state'>
        <strong>{t('Plans are not on sale right now.')}</strong>
        {t('Please check back later.')}
      </div>
    )
  }

  return (
    <div className='cpl-root'>
      <LandingNav consolePath={consolePath} authenticated={Boolean(user)} />
      <main className='cpl-main'>
        <section className='cpl-hero'>
          <div className='cpl-hero-bg' aria-hidden='true'>
            <span className='cpl-orb cpl-orb--a' />
            <span className='cpl-orb cpl-orb--b' />
            <span className='cpl-orb cpl-orb--c' />
            <span className='cpl-hero-grid' />
          </div>
          {heroModels.length > 0 ? (
            <div className='cpl-hero-sats' aria-hidden='true'>
              {heroModels.map((name, index) => (
                <span
                  key={name}
                  className={`cpl-sat cpl-sat--${index + 1}`}
                  style={{ '--cs-i': index } as CSSProperties}
                >
                  <i />
                  {name}
                </span>
              ))}
            </div>
          ) : null}
          {candidate?.valid && (
            <div
              role='status'
              className='relative mx-auto mb-5 flex w-fit max-w-full items-center gap-2 rounded-xl border border-cyan-300/25 bg-slate-950/85 px-4 py-2.5 text-left text-sm text-cyan-100'
            >
              <Sparkles className='size-4 shrink-0' aria-hidden />
              <span className='wrap-anywhere'>
                {candidate.inviter_name && (
                  <strong>
                    {t('{{name}} invited you.', {
                      name: candidate.inviter_name,
                    })}{' '}
                  </strong>
                )}
                {candidate.asset === 'coupon'
                  ? t(
                      'You both get a repeat purchase coupon after your first qualifying purchase.'
                    )
                  : t(
                      'You both get quota credits after your first qualifying purchase.'
                    )}
              </span>
            </div>
          )}
          <div className='cpl-chip'>
            <Sparkles size={13} aria-hidden='true' />
            {t(
              'Claude Code · Codex CLI · Cursor · Dedicated sk-coding- tokens'
            )}
          </div>
          <h1>
            <span className='cpl-h1-key'>{t('One Key')}</span>
            <br />
            {t('for every coding model in your subscription')}
          </h1>
          <p className='cpl-lead'>
            {t(
              'Flat monthly fee, flexible quota windows and concurrency — plug directly into Claude Code, Codex CLI and Cursor. Create a token in seconds and make your first call in minutes.'
            )}
          </p>
          <PlanPriceAnchor groups={offerGroups} />
          <div className='cpl-hero-cta'>
            {user ? (
              <a
                href='#pricing'
                className='cpl-btn cpl-btn-solid cpl-btn-sheen'
              >
                <Rocket size={16} aria-hidden='true' />
                {t('View plans')}
              </a>
            ) : (
              <a href={ctaHref} className='cpl-btn cpl-btn-solid cpl-btn-sheen'>
                <Sparkles size={16} aria-hidden='true' />
                {t('Subscribe Now')} →
              </a>
            )}
            <a href='#quick-start' className='cpl-btn cpl-btn-ghost'>
              <PlugZap size={16} aria-hidden='true' />
              {t('Quick Start')}
            </a>
          </div>

          <div className='cpl-term' aria-label={t('Client setup example')}>
            <div className='cpl-term-bar'>
              <i />
              <i />
              <i />
              <span className='cpl-term-label'>
                <Terminal size={13} aria-hidden='true' />
                claude code
              </span>
            </div>
            <div className='cpl-term-body'>
              <div className='cpl-term-comment'>
                # {t('One config, every model in your plan')}
              </div>
              <div>
                <span className='cpl-term-k'>export</span> ANTHROPIC_BASE_URL=
                <span className='cpl-term-c'>{baseV1}</span>
              </div>
              <div>
                <span className='cpl-term-k'>export</span> ANTHROPIC_AUTH_TOKEN=
                <span className='cpl-term-c'>sk-coding-••••••••</span>
              </div>
              <div>
                <span className='cpl-term-g'>✓</span> {t('Connected')} ·
                claude-sonnet-4-5
                <span className='cpl-term-caret' aria-hidden='true' />
              </div>
            </div>
          </div>
        </section>

        <section className='cpl-tools' aria-label={t('Supported coding tools')}>
          <p className='cpl-tools-label'>
            <PlugZap size={14} aria-hidden='true' />
            {t('Works with the coding tools you already use')}
          </p>
          <div className='cpl-tools-row'>
            {TOOLS.map((tool, index) => (
              <span
                key={tool.name}
                className='cpl-tool'
                style={{ '--cs-i': index } as CSSProperties}
              >
                <span className='cpl-tool-mark' aria-hidden='true'>
                  {tool.mark}
                </span>
                <span className='cpl-tool-name'>{tool.name}</span>
              </span>
            ))}
          </div>
          <a href='#quick-start' className='cpl-tools-link'>
            {t('Quick Start')} ↓
          </a>
        </section>

        <section className='cpl-sec' id='pricing'>
          <SecLabel icon={CreditCard}>{t('Pricing')}</SecLabel>
          <h2>{t('Simple, transparent plans')}</h2>
          <p className='cpl-sec-sub'>
            {t(
              'Requests are metered into quota at public list prices, not per call. Monthly quota and the rolling windows listed on each plan apply together: requests stop when exhausted and never fall back to your wallet.'
            )}
          </p>
          {pricingContent}
          <p className='cpl-price-note' style={{ marginTop: 18 }}>
            {t('One-time purchase, no auto-renewal')} ·{' '}
            {t('Refund terms follow the published policy')}
          </p>
        </section>

        <section className='cpl-sec' id='models'>
          <SecLabel icon={Boxes}>{t('Models')}</SecLabel>
          <h2>
            {t('Buy {{name}} and enjoy mainstream and multimodal models', {
              name: displayName,
            })}
          </h2>
          <p className='cpl-sec-sub'>
            {t(
              'Common models work in every plan. Higher-tier plans can add extra models on top; the allowlist is snapshotted into each subscription at purchase time.'
            )}
          </p>
          <ModelSection
            commonModels={showcaseCommonModels}
            extraModels={showcaseExtraModels}
            details={modelDetails}
            comparePlans={comparePlans}
          />
        </section>

        <section className='cpl-sec'>
          <SecLabel icon={ShieldCheck}>{t('Why it works')}</SecLabel>
          <h2>{t('Built for predictable coding usage')}</h2>
          <div className='cpl-cards'>
            <div
              className='cpl-card cpl-card--why'
              style={{ '--cs-i': 0 } as CSSProperties}
            >
              <span className='cpl-card-ic'>
                <ShieldCheck size={18} />
              </span>
              <h4>{t('Snapshot at purchase')}</h4>
              <p>
                {t(
                  'Model allowlist, quota windows and concurrency are snapshotted into each subscription. Editing a plan later only affects new purchases.'
                )}
              </p>
            </div>
            <div
              className='cpl-card cpl-card--why'
              style={{ '--cs-i': 1 } as CSSProperties}
            >
              <span className='cpl-card-ic'>
                <Activity size={18} />
              </span>
              <h4>{t('Traceable usage')}</h4>
              <p>
                {t(
                  'Every request is pre-charged, settled or refunded with quota, window and concurrency occupancy visible. Models and channels are not silently rewritten.'
                )}
              </p>
            </div>
            <div
              className='cpl-card cpl-card--why'
              style={{ '--cs-i': 2 } as CSSProperties}
            >
              <span className='cpl-card-ic'>
                <Zap size={18} />
              </span>
              <h4>{t('Stop on exhaustion, no wallet fallback')}</h4>
              <p>
                {t(
                  'When quota is exhausted requests are rejected with 403; window or concurrency limits return 429 with a retry hint. Wallet overflow is always disabled.'
                )}
              </p>
            </div>
            <div
              className='cpl-card cpl-card--why'
              style={{ '--cs-i': 3 } as CSSProperties}
            >
              <span className='cpl-card-ic'>
                <CreditCard size={18} />
              </span>
              <h4>{t('Revocable tokens, clear terms')}</h4>
              <p>
                {t(
                  'One-time purchase with no auto-renewal. Dedicated tokens can be revoked instantly; refund terms follow the published policy.'
                )}
              </p>
            </div>
          </div>
        </section>

        <section className='cpl-sec' id='quick-start'>
          <SecLabel icon={Rocket}>{t('Quick Start')}</SecLabel>
          <h2>{t('Finish your first call in three minutes')}</h2>
          <p className='cpl-sec-sub'>
            {t('Tighten the path from payment to first successful request.')}
          </p>
          <div className='cpl-cards cpl-cards--steps'>
            <div
              className='cpl-card cpl-card--step'
              style={{ '--cs-i': 0 } as CSSProperties}
            >
              <div className='cpl-step-head'>
                <div className='cpl-step-num'>01</div>
                <span className='cpl-step-ic' aria-hidden='true'>
                  <KeyRound size={16} />
                </span>
              </div>
              <h4>{t('Subscribe and create a token')}</h4>
              <p>
                {t(
                  'Pick a plan and pay; create a dedicated sk-coding- token in the console and copy it while it is shown once.'
                )}
              </p>
            </div>
            <div
              className='cpl-card cpl-card--step'
              style={{ '--cs-i': 1 } as CSSProperties}
            >
              <div className='cpl-step-head'>
                <div className='cpl-step-num'>02</div>
                <span className='cpl-step-ic' aria-hidden='true'>
                  <PlugZap size={16} />
                </span>
              </div>
              <h4>{t('Configure your client')}</h4>
              <p>
                {t(
                  'Set ANTHROPIC_BASE_URL for Claude Code, OPENAI_BASE_URL for Codex CLI, or use /v1/chat/completions with Cursor and other tools.'
                )}
              </p>
            </div>
            <div
              className='cpl-card cpl-card--step'
              style={{ '--cs-i': 2 } as CSSProperties}
            >
              <div className='cpl-step-head'>
                <div className='cpl-step-num'>03</div>
                <span className='cpl-step-ic' aria-hidden='true'>
                  <Code2 size={16} />
                </span>
              </div>
              <h4>{t('Start coding')}</h4>
              <p>
                {t(
                  'Use the tools as usual; monthly quota, rolling windows, concurrency and token counts update live in the console.'
                )}
              </p>
            </div>
            <div
              className='cpl-card cpl-card--step'
              style={{ '--cs-i': 3 } as CSSProperties}
            >
              <div className='cpl-step-head'>
                <div className='cpl-step-num'>04</div>
                <span className='cpl-step-ic' aria-hidden='true'>
                  <CircleAlert size={16} />
                </span>
              </div>
              <h4>{t('Understand limit errors')}</h4>
              <p>
                {t(
                  '403 means quota exhausted, model not allowlisted or subscription inactive; 429 means a rolling window or concurrency slot is full.'
                )}
              </p>
            </div>
          </div>
        </section>

        <section className='cpl-faq' id='faq'>
          <SecLabel icon={MessageCircleQuestion}>{t('FAQ')}</SecLabel>
          <h2>{t('Frequently asked questions')}</h2>
          <details open>
            <summary>
              {t('How is this different from a regular API key?')}
            </summary>
            <div className='cpl-faq-body'>
              {t(
                'Regular API keys bill the wallet per request. A plan is a dedicated subscription with sk-coding- tokens, limited to allowlisted models and coding protocols, with its own monthly quota, rolling windows and concurrency slots. A plan never falls back to your wallet.'
              )}
            </div>
          </details>
          <details>
            <summary>{t('Which coding tools are supported?')}</summary>
            <div className='cpl-faq-body'>
              {t(
                'Claude Code, Codex CLI, Cursor, Cline, Roo Code, Trae, Windsurf, OpenCode and other tools that speak the supported protocols. Check each client version for exact settings.'
              )}
            </div>
          </details>
          <details>
            <summary>{t('How does quota work?')}</summary>
            <div className='cpl-faq-body'>
              {t(
                'Usage is metered as quota at public list prices, not by request count. Each plan combines a monthly cap with rolling windows; every plan card lists its exact limits.'
              )}
            </div>
          </details>
          <details>
            <summary>{t('What happens when I reach a limit?')}</summary>
            <div className='cpl-faq-body'>
              {t(
                'Monthly quota exhaustion returns 403; a full rolling window or concurrency slot returns 429 with Retry-After. Requests are never queued, downgraded or charged to your wallet.'
              )}
            </div>
          </details>
          <details>
            <summary>{t('Can I revoke a token?')}</summary>
            <div className='cpl-faq-body'>
              {t(
                'Yes. Dedicated tokens can be revoked or suspended at any time in the console; new requests using that token are rejected immediately.'
              )}
            </div>
          </details>
          <details>
            <summary>{t('Can I have more than one plan at a time?')}</summary>
            <div className='cpl-faq-body'>
              {t(
                'Yes. Every purchase creates its own subscription with its own quota, windows, concurrency and tokens; the current subscription stays active until it expires, and the console lists every subscription separately.'
              )}
            </div>
          </details>
          <details>
            <summary>
              {t('Do quota windows reset on a fixed schedule?')}
            </summary>
            <div className='cpl-faq-body'>
              {t(
                'The monthly quota is the cap for the subscription period. Short and long windows are rolling, not fixed buckets: capacity is released as older usage ages out; the console shows when each window starts recovering.'
              )}
            </div>
          </details>
        </section>

        <section className='cpl-cta'>
          <div className='cpl-cta-in'>
            <div className='cpl-cta-aurora' aria-hidden='true'>
              <i />
              <i />
            </div>
            <h2>{t('Ready to stop worrying about per-token bills?')}</h2>
            <p>{t('Pick a plan, get a token and start coding in minutes.')}</p>
            <a href={ctaHref} className='cpl-btn cpl-btn-solid cpl-btn-sheen'>
              <Rocket size={16} aria-hidden='true' />
              {user ? t('Open console') : t('Get started')} →
            </a>
          </div>
        </section>
      </main>

      <footer className='cpl-footer'>
        <div className='cpl-footer-in'>
          <div>
            <div className='cpl-footer-brand'>
              <LandingBrand displayName={displayName} />
            </div>
            <div className='cpl-footer-desc'>
              {t('One key for every coding model in your plan')}
            </div>
          </div>
          <div className='cpl-footer-links'>
            <div className='cpl-footer-col'>
              <div className='cpl-footer-col-title'>{t('Product')}</div>
              <a href='#pricing'>{t('Pricing')}</a>
              <a href='#models'>{t('Models')}</a>
              <a href='#quick-start'>{t('Quick Start')}</a>
            </div>
            <div className='cpl-footer-col'>
              <div className='cpl-footer-col-title'>{t('Support')}</div>
              <a href='#faq'>{t('FAQ')}</a>
            </div>
            <div className='cpl-footer-col'>
              <div className='cpl-footer-col-title'>{t('Legal')}</div>
              <a href='/user-agreement'>{t('User Agreement')}</a>
              <a href='/privacy-policy'>{t('Privacy Policy')}</a>
            </div>
          </div>
        </div>
        <div className='cpl-footer-legal'>
          <span>
            © {FOOTER_YEAR} <LandingBrand displayName={displayName} />
          </span>
          <span>{t('Dedicated subscription for coding agents.')}</span>
        </div>
      </footer>
    </div>
  )
}
