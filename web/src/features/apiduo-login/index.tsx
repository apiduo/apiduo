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
import { Link, useSearch } from '@tanstack/react-router'
import {
  useEffect,
  useRef,
  useState,
  type CSSProperties,
  type PointerEvent as ReactPointerEvent,
} from 'react'
import { useTranslation } from 'react-i18next'

import { NavLinkItem } from '@/components/layout/components/nav-link-item'
import { apiduoAppearanceQueryOptions } from '@/features/apiduo-appearance/hooks'
import { TermsFooter } from '@/features/auth/components/terms-footer'
// APIDUO:signup-guard:BEGIN
import { registrationAvailability } from '@/features/auth/lib/registration-availability'
// APIDUO:signup-guard:END
import { UserAuthForm } from '@/features/auth/sign-in/components/user-auth-form'
import { useStatus } from '@/hooks/use-status'
import { useSystemConfig } from '@/hooks/use-system-config'

import { APIDUO_LOGIN_SLOGAN, resolveLoginSlogan } from './slogan'

import './skins.css'

/** 官网一致的三方列表，纯展示，不参与任何登录逻辑。 */
const MODEL_NAMES = [
  'OpenAI',
  'Anthropic',
  'Gemini',
  'DeepSeek',
  'Qwen',
  'Grok',
  'Mistral',
]

type ModalityKey = 'text' | 'image' | 'video'

interface ModalityGroup {
  key: ModalityKey
  labelKey: 'Text' | 'Image' | 'Video'
  code: string
  models: string[]
}

/** 右侧模型列：文本 / 图片 / 视频三模态各 4 个代表模型，纯展示。 */
const MODALITY_GROUPS: readonly ModalityGroup[] = [
  {
    key: 'text',
    labelKey: 'Text',
    code: 'TXT',
    models: ['GPT-5.2', 'Claude', 'Gemini', 'DeepSeek'],
  },
  {
    key: 'image',
    labelKey: 'Image',
    code: 'IMG',
    models: ['GPT Image', 'Seedream', 'FLUX', 'Midjourney'],
  },
  {
    key: 'video',
    labelKey: 'Video',
    code: 'VID',
    models: ['Sora 2', 'Veo 3', 'Seedance', 'Kling'],
  },
]

/**
 * 出站落点按右侧列几何计算（CSS：每组 = 18 标题 + 6 间距 + 4×24.5 胶囊 + 3×6 间隙
 * = 140 高，组距 16，胶囊中心距 30.5）。viewBox 中心 450 对应布局垂直中心；
 * 调整 skins.css 的 .al-modality / .al-models 尺寸时同步这里。
 */
const FLOW_CENTER_Y = 450
const MODALITY_STRIDE = 156
const CHIP_STRIDE = 30.5
const CHIP_OFFSET = -34

/**
 * 背景聚合网络连线（viewBox 1440×900，中心 720,450）。
 * 左侧 7 条入站曲线对准供应商胶囊列，右侧 12 条出站曲线按文本 / 图片 / 视频
 * 三组对准模型胶囊列；每条路径同时驱动一个沿路径运动的数据包光点。
 */
const INBOUND_ROUTES = MODEL_NAMES.map((name, index) => {
  const y = FLOW_CENTER_Y + (index - 3) * 36
  return {
    key: `in-${name}`,
    tone: 'in' as const,
    d: `M 190 ${y} C 400 ${y} 500 450 720 450`,
    dur: `${4.6 + index * 0.32}s`,
    begin: `${-index * 0.62}s`,
  }
})

const OUTBOUND_ROUTES = MODALITY_GROUPS.flatMap((group, groupIndex) =>
  group.models.map((name, index) => {
    const y =
      FLOW_CENTER_Y +
      (groupIndex - 1) * MODALITY_STRIDE +
      CHIP_OFFSET +
      index * CHIP_STRIDE
    return {
      key: `out-${group.key}-${name}`,
      tone: group.key,
      d: `M 720 450 C 940 450 1040 ${y} 1250 ${y}`,
      dur: `${4.2 + groupIndex * 0.42 + index * 0.18}s`,
      begin: `${-0.3 - (groupIndex * 0.7 + index * 0.34)}s`,
    }
  })
)

const FLOW_ROUTES = [...INBOUND_ROUTES, ...OUTBOUND_ROUTES]

/**
 * 背景「光纤束」：26 条贝塞尔曲线从左下扫向右上，参照 tokenhublink.cn 首页
 * hero 的 weave（viewBox 1050×580，横向渐变描边）。每 4 条挑一条叠加高亮流光
 * （flow），靠 pathLength=100 归一化后用 stroke-dashoffset 驱动。
 */
const WEAVE_FIBERS = Array.from({ length: 26 }, (_, index) => ({
  id: `al-fiber-${index}`,
  index,
  d:
    `M -20 ${410 + index * 5} ` +
    `C 215 ${505 - index * 6} 205 ${65 + index * 18} 484 ${128 + index * 11} ` +
    `S 838 ${380 + index * 6} 1100 ${-35 + index * 14}`,
  flow: index % 4 === 1,
}))

/**
 * 底部能力滚动带条目（两份列表 + translateX(-50%) 无缝循环）。
 * code / live 是协议遥测（只保留 /v1/chat/completions 与 /v1/images/generations），
 * cap 是能力词，tone 决定圆点颜色（对应文本 / 图片 / 视频三种模态色）。
 */
const TICKER_ITEMS: ReadonlyArray<
  | { id: string; kind: 'code'; text: string }
  | { id: string; kind: 'live'; text: string }
  | { id: string; kind: 'cap'; textKey: string; tone: ModalityKey }
> = [
  { id: 'chat', kind: 'code', text: 'POST /v1/chat/completions' },
  { id: 'text', kind: 'cap', textKey: 'Text generation', tone: 'text' },
  { id: 'image', kind: 'cap', textKey: 'Image generation', tone: 'image' },
  { id: 'images', kind: 'code', text: 'POST /v1/images/generations' },
  { id: 'video', kind: 'cap', textKey: 'Video generation', tone: 'video' },
  {
    id: 'multimodal',
    kind: 'cap',
    textKey: 'Multimodal understanding',
    tone: 'text',
  },
  { id: 'tools', kind: 'cap', textKey: 'Function calling', tone: 'text' },
  { id: 'stream', kind: 'cap', textKey: 'Streaming', tone: 'text' },
  { id: 'json', kind: 'cap', textKey: 'Structured output', tone: 'text' },
  { id: 'long', kind: 'cap', textKey: 'Long context window', tone: 'text' },
  { id: 'embed', kind: 'cap', textKey: 'Embeddings', tone: 'image' },
  { id: 'rerank', kind: 'cap', textKey: 'Reranking', tone: 'image' },
  { id: 'vision', kind: 'cap', textKey: 'Vision', tone: 'image' },
  { id: 'batch', kind: 'cap', textKey: 'Batch inference', tone: 'text' },
  { id: 'edit', kind: 'cap', textKey: 'Image editing', tone: 'image' },
  { id: 'live', kind: 'live', text: '200 OK · SSE · CH·01 CH·02 CH·03' },
]

const TICKER_LOOPS = ['primary', 'clone'] as const

/** 三种模态的小图标，只做类别提示，不参与布局。 */
function ModalityIcon({ kind }: { kind: ModalityKey }) {
  if (kind === 'image') {
    return (
      <svg viewBox='0 0 12 12' aria-hidden='true'>
        <rect x='1.4' y='2' width='9.2' height='8' rx='1.6' />
        <circle cx='8.3' cy='4.8' r='0.9' />
        <path d='M1.8 8.6 4 6.5l1.8 1.6L7.3 6.7l2.9 2.5' />
      </svg>
    )
  }
  if (kind === 'video') {
    return (
      <svg viewBox='0 0 12 12' aria-hidden='true'>
        <rect x='1.4' y='2.6' width='9.2' height='6.8' rx='1.6' />
        <path d='M5 4.8 7.6 6 5 7.2Z' fill='currentColor' stroke='none' />
      </svg>
    )
  }
  return (
    <svg viewBox='0 0 12 12' aria-hidden='true'>
      <path d='M2.4 3.4h7.2M2.4 6h7.2M2.4 8.6h4.4' />
    </svg>
  )
}

/** 稀疏星点（top%, left%），纯装饰。 */
const STARS: ReadonlyArray<readonly [number, number]> = [
  [7, 11],
  [13, 79],
  [21, 33],
  [28, 90],
  [35, 6],
  [42, 61],
  [49, 22],
  [56, 92],
  [63, 47],
  [70, 16],
  [76, 72],
  [82, 36],
  [88, 83],
  [93, 9],
  [18, 51],
  [69, 29],
]

function documentationHref(value: unknown): string | undefined {
  if (typeof value !== 'string') return
  const href = value.trim()
  if (!href || href.startsWith('#')) return
  try {
    const url = new URL(href, document.baseURI)
    if (url.protocol === 'https:' || url.protocol === 'http:') return href
  } catch {
    return
  }
}

/**
 * apiduo 登录页。
 *
 * 居中单栏 + 深空藏蓝/青绿玻璃卡片（参考 tokenhublink.cn 登录页）；背景层是
 * 不占布局高度的聚合网络：7 个供应商胶囊 → 中心轨道 hub → 文本 / 图片 /
 * 视频三模态共 12 个模型胶囊，带虚线流动与沿路径运动的数据包光点。
 * 动态层参照 tokenhublink.cn 首页补齐：weave 光纤束（26 条渐变贝塞尔 + 流光）、
 * 底部能力滚动带（暂停/继续按钮、悬停暂停、宽屏自动补足循环份数；reduced-motion
 * 下停播并改为可手动横向滚动）、卡片指针聚光与网络指针视差。
 * 主 Slogan「万模归一，API 直达」收认知，副行域名 Slogan「一个 API，就是
 * AAPI」+ aapi.cn 收记忆。三段文案都可在「界面模板」里按站点改写（留空用
 * 内置多语言默认值），还可按访问域名配覆盖规则（精确主机或 *.通配），由
 * slogan.ts 按 window.location.hostname 解析。
 *
 * 颜色与观感全部来自 skins.css 的 --al-* 令牌；站点模板由 styles/apiduo-tech.css
 * 把 --al-* 接到各模板的 --ap-* 色板（classic 固定为深空藏蓝 + 青绿）。
 * 表单本身仍然是上游的 UserAuthForm——登录牵扯二次验证、通行密钥、Turnstile、
 * 协议同意，重写这些换视觉不划算，样式只负责壳与控件观感。
 */
export function ApiduoSignIn() {
  const { t } = useTranslation()
  const { redirect } = useSearch({ from: '/(auth)/sign-in' })
  const { status } = useStatus()
  const { systemName, logo, loading } = useSystemConfig()
  const docsLink = documentationHref(status?.docs_link)
  // Shares the ['apiduo-appearance'] cache entry with ApiduoSiteTemplate at the
  // root, so this adds no request: the operator's copy overrides (if any) are
  // already on the way for the site template.
  const { data: appearanceData } = useQuery(apiduoAppearanceQueryOptions)
  const [tickerPaused, setTickerPaused] = useState(false)
  // 每半（primary / clone）重复几份列表：窄屏 1 份，宽屏按滚动带可视宽度补足，
  // 保证单半宽度 ≥ 可视宽度，translateX(-50%) 才能无缝循环。
  const [tickerCopies, setTickerCopies] = useState(1)
  const [reducedMotion, setReducedMotion] = useState(false)
  const rootRef = useRef<HTMLDivElement>(null)
  const beltRef = useRef<HTMLDivElement>(null)
  const trackRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (
      typeof window === 'undefined' ||
      typeof window.matchMedia !== 'function'
    ) {
      return
    }
    const query = window.matchMedia('(prefers-reduced-motion: reduce)')
    const sync = () => setReducedMotion(query.matches)
    sync()
    query.addEventListener('change', sync)
    return () => query.removeEventListener('change', sync)
  }, [])

  useEffect(() => {
    const belt = beltRef.current
    const track = trackRef.current
    if (!belt || !track) return
    const measure = () => {
      const list = track.querySelector('ul')
      if (!list) return
      const beltWidth = belt.clientWidth
      // ul 的 padding-left 与条目 gap 相等，因此 ul 宽度 / 份数 正好是单份宽度。
      const singleWidth = list.getBoundingClientRect().width / tickerCopies
      if (beltWidth === 0 || singleWidth <= 0) return
      const needed = Math.max(1, Math.ceil(beltWidth / singleWidth))
      setTickerCopies((current) => (current === needed ? current : needed))
    }
    measure()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(measure)
    observer.observe(belt)
    observer.observe(track)
    return () => observer.disconnect()
  }, [tickerCopies])

  // 指针视差（聚合网络轻微平移）与卡片聚光的坐标都写进 CSS 变量，由 CSS 决定
  // 是否消费（触屏下不生效）。reduced-motion 下直接跳过，避免无意义的 DOM 读写；
  // 聚光只在指针位于卡片内时更新坐标。这里不用 rAF 节流：每次 pointermove
  // 只写 4 个变量，直接写反而在后台/隐藏标签页里也能同步生效。
  const handlePointerMove = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (event.pointerType === 'touch' || reducedMotion) return
    const root = rootRef.current
    if (!root) return
    const rect = root.getBoundingClientRect()
    if (rect.width === 0 || rect.height === 0) return
    root.style.setProperty(
      '--al-px',
      ((event.clientX - rect.left) / rect.width - 0.5).toFixed(3)
    )
    root.style.setProperty(
      '--al-py',
      ((event.clientY - rect.top) / rect.height - 0.5).toFixed(3)
    )
    const card = root.querySelector<HTMLElement>('.al-card')
    if (!card) return
    const box = card.getBoundingClientRect()
    if (
      event.clientX < box.left ||
      event.clientX > box.right ||
      event.clientY < box.top ||
      event.clientY > box.bottom
    ) {
      return
    }
    card.style.setProperty(
      '--al-mx',
      `${Math.round(event.clientX - box.left)}px`
    )
    card.style.setProperty(
      '--al-my',
      `${Math.round(event.clientY - box.top)}px`
    )
  }

  const handlePointerLeave = () => {
    const root = rootRef.current
    if (!root) return
    root.style.removeProperty('--al-px')
    root.style.removeProperty('--al-py')
  }

  const copy = resolveLoginSlogan(
    appearanceData?.data,
    {
      slogan: t(APIDUO_LOGIN_SLOGAN.sloganKey),
      subtitle: t(APIDUO_LOGIN_SLOGAN.subtitleKey),
      domainSlogan: t(APIDUO_LOGIN_SLOGAN.domainSloganKey),
      domain: APIDUO_LOGIN_SLOGAN.domain,
    },
    typeof window === 'undefined' ? undefined : window.location.hostname
  )
  const badge = copy.badge

  return (
    <div
      ref={rootRef}
      className='apiduo-login'
      data-apiduo='login-skin'
      data-ticker-paused={tickerPaused ? 'true' : undefined}
      onPointerMove={handlePointerMove}
      onPointerLeave={handlePointerLeave}
    >
      <div className='al-bg' aria-hidden='true'>
        <div className='al-bg__orb al-bg__orb--a' />
        <div className='al-bg__orb al-bg__orb--b' />
        <div className='al-bg__orb al-bg__orb--c' />
        <div className='al-bg__grid' />
        <div className='al-bg__vig' />
        {STARS.map(([top, left], index) => (
          <i
            className='al-star'
            key={`${top}-${left}`}
            style={{
              top: `${top}%`,
              left: `${left}%`,
              animationDelay: `${-index * 0.9}s`,
            }}
          />
        ))}
      </div>

      <div className='al-flow' aria-hidden='true'>
        <div className='al-flow__stage'>
          <svg
            className='al-flow__weave'
            viewBox='0 0 1050 580'
            preserveAspectRatio='none'
            fill='none'
          >
            <defs>
              <linearGradient id='al-weave-fade' x1='0' x2='1'>
                <stop offset='0' stopColor='currentColor' stopOpacity='0' />
                <stop
                  offset='0.26'
                  stopColor='currentColor'
                  stopOpacity='0.72'
                />
                <stop offset='0.85' stopColor='currentColor' />
                <stop offset='1' stopColor='currentColor' stopOpacity='0.7' />
              </linearGradient>
            </defs>
            {WEAVE_FIBERS.map((fiber) => (
              <path
                key={fiber.id}
                className='al-fiber'
                d={fiber.d}
                stroke='url(#al-weave-fade)'
              />
            ))}
            {WEAVE_FIBERS.filter((fiber) => fiber.flow).map((fiber) => (
              <path
                key={`${fiber.id}-flow`}
                className={`al-fiber al-fiber--flow al-fiber--tone-${fiber.index % 3}`}
                d={fiber.d}
                pathLength={100}
                style={
                  {
                    '--al-dur': `${7.5 + (fiber.index % 3) * 2}s`,
                    '--al-delay': `${-fiber.index * 0.55}s`,
                  } as CSSProperties
                }
              />
            ))}
          </svg>

          <div className='al-flow__providers'>
            {MODEL_NAMES.map((name, index) => (
              <span
                className='al-provider'
                key={name}
                style={{ '--al-i': index } as CSSProperties}
              >
                <i>{name.slice(0, 2).toUpperCase()}</i>
                <b>{name}</b>
                <em />
              </span>
            ))}
          </div>

          <div className='al-models'>
            {MODALITY_GROUPS.map((group, groupIndex) => (
              <div
                className={`al-modality al-modality--${group.key}`}
                key={group.key}
              >
                <div className='al-modality__head'>
                  <span className='al-modality__badge'>
                    <ModalityIcon kind={group.key} />
                  </span>
                  <span className='al-modality__label'>
                    {t(group.labelKey)}
                  </span>
                  <span className='al-modality__code'>{group.code}</span>
                </div>
                <div className='al-modality__chips'>
                  {group.models.map((name, index) => (
                    <span
                      key={name}
                      style={
                        {
                          '--al-i': groupIndex * 4 + index,
                        } as CSSProperties
                      }
                    >
                      {name}
                    </span>
                  ))}
                </div>
              </div>
            ))}
          </div>

          <div className='al-hub'>
            <span className='al-hub__ring' />
            <span className='al-hub__ring al-hub__ring--inner' />
          </div>

          <svg
            className='al-flow__map'
            viewBox='0 0 1440 900'
            preserveAspectRatio='xMidYMid slice'
          >
            {FLOW_ROUTES.map((route) => (
              <g key={route.key} className={`al-route al-route--${route.tone}`}>
                <path d={route.d} />
                <circle r='2.4'>
                  <animateMotion
                    dur={route.dur}
                    begin={route.begin}
                    repeatCount='indefinite'
                    path={route.d}
                  />
                </circle>
              </g>
            ))}
          </svg>
        </div>
      </div>

      <div className='al-ticker'>
        <div
          ref={beltRef}
          className='al-ticker__belt'
          tabIndex={reducedMotion ? 0 : undefined}
        >
          <div
            ref={trackRef}
            className='al-ticker__track'
            style={{ animationDuration: `${48 * tickerCopies}s` }}
          >
            {TICKER_LOOPS.map((loop) => (
              <ul
                key={loop}
                data-loop={loop}
                aria-hidden={loop === 'clone' ? true : undefined}
              >
                {Array.from({ length: tickerCopies }, (_, copyIndex) =>
                  TICKER_ITEMS.map((item) => (
                    <li
                      key={`${copyIndex}-${item.id}`}
                      data-kind={item.kind}
                      data-tone={item.kind === 'cap' ? item.tone : undefined}
                    >
                      {item.kind === 'cap' ? (
                        <>
                          <i />
                          <span>{t(item.textKey)}</span>
                        </>
                      ) : (
                        <>
                          {item.kind === 'live' && <i />}
                          <code>{item.text}</code>
                        </>
                      )}
                    </li>
                  ))
                )}
              </ul>
            ))}
          </div>
        </div>
        <button
          type='button'
          className='al-ticker__toggle'
          onClick={() => setTickerPaused((paused) => !paused)}
        >
          {tickerPaused ? (
            <svg viewBox='0 0 24 24' aria-hidden='true'>
              <path d='M8 5l11 7-11 7z' fill='currentColor' stroke='none' />
            </svg>
          ) : (
            <svg viewBox='0 0 24 24' aria-hidden='true'>
              <path d='M8 5v14M16 5v14' />
            </svg>
          )}
          <span>
            {tickerPaused ? t('Resume scrolling') : t('Pause scrolling')}
          </span>
        </button>
      </div>

      <header className='al-top'>
        {docsLink && (
          <nav className='al-nav'>
            <NavLinkItem
              link={{ href: docsLink, title: t('Docs'), external: true }}
            />
          </nav>
        )}
      </header>

      <main className='al-main'>
        <section className='al-hero'>
          <div className='al-logo'>
            {loading ? (
              <span className='al-mark__ph' />
            ) : (
              <img src={logo} alt='' width={64} height={64} />
            )}
          </div>
          <h1 className='al-title'>
            <span className='al-grad'>{copy.slogan}</span>
          </h1>
          <p className='al-lede'>{copy.subtitle}</p>
          {badge && (
            <p className='al-aapi'>
              <i className='al-aapi__gem' aria-hidden='true' />
              <span className='al-aapi__line'>{badge.slogan}</span>
              {badge.href ? (
                <a
                  className='al-aapi__domain'
                  href={badge.href}
                  target='_blank'
                  rel='noopener noreferrer'
                >
                  {badge.label}
                </a>
              ) : (
                <span className='al-aapi__domain'>{badge.label}</span>
              )}
            </p>
          )}
        </section>

        <section className='al-panel'>
          <div className='al-card'>
            <span className='al-card__glow' aria-hidden='true' />
            <h2 className='al-card__title'>{t('Welcome back')}</h2>
            <p className='al-card__sub'>
              {t('Sign in to your account to continue')}
            </p>

            <UserAuthForm redirectTo={redirect} />

            {status && registrationAvailability(status).any && (
              <p className='al-card__foot'>
                {t("Don't have an account?")}{' '}
                <Link to='/sign-up'>{t('Sign up')}</Link>
              </p>
            )}

            <TermsFooter
              variant='sign-in'
              status={status}
              className='al-terms'
            />
          </div>
        </section>
      </main>

      <footer className='al-foot'>
        © {new Date().getFullYear()} {systemName}
      </footer>
    </div>
  )
}
