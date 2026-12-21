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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

import type { PlazaSceneId, PlazaStats } from '../lib/plaza'
import {
  BUILTIN_PLAZA_BANNER,
  plazaBannerLayers,
  type PlazaBanner,
} from '../lib/plaza-banner'
import { resolveSceneIcon } from '../lib/scene-icons'

import './plaza-hero.css'
import { heroGrid, heroPadding } from './plaza-layout'
import { SearchBar } from './search-bar'

export type PlazaSceneItem = {
  id: PlazaSceneId
  label: string
  /** Label is operator-written final text; do not translate it again. */
  translated?: boolean
  /** Icon name from scene-icons.ts; absent renders no glyph. */
  icon?: string
  count: number
}

export interface PlazaHeroProps {
  stats: PlazaStats
  search: string
  onSearchChange: (value: string) => void
  onSearchClear: () => void
  /** Rows left after every filter; shown inside the search box. */
  resultCount?: number
  scenes: PlazaSceneItem[]
  activeScene: PlazaSceneId
  onSceneChange: (scene: PlazaSceneId) => void
  /** Operator-configured hero backgrounds; empty keeps the theme gradient. */
  banner?: PlazaBanner
}

/**
 * One full-bleed custom background layer. Kept separate from the default wash
 * so a failed image load simply removes the layer and reveals the theme
 * background underneath instead of leaving a broken-image hole.
 */
function HeroBannerLayer(props: { src: string; className?: string }) {
  const [failed, setFailed] = useState(false)
  if (failed) return null
  return (
    <div
      aria-hidden='true'
      data-plaza-banner=''
      className={cn(
        'pointer-events-none absolute inset-0 -z-10 overflow-hidden',
        props.className
      )}
    >
      <img
        src={props.src}
        alt=''
        className='size-full object-cover'
        decoding='async'
        loading='eager'
        onError={() => setFailed(true)}
      />
      {/* Theme-coloured scrim: keeps the title, stats and search legible on
          any photograph while still letting the image read on the right. */}
      <div className='from-card via-card/85 to-card/55 absolute inset-0 bg-gradient-to-r' />
    </div>
  )
}

export function PlazaHero(props: PlazaHeroProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const bannerLayers = plazaBannerLayers(props.banner, BUILTIN_PLAZA_BANNER)
  const showScenes = props.scenes.some(
    (scene) =>
      scene.id !== 'all' && (scene.count > 0 || scene.id === props.activeScene)
  )
  const stats = [
    { label: t('Models'), value: props.stats.models },
    { label: t('Vendors'), value: props.stats.vendors },
    { label: t('Endpoints'), value: props.stats.endpoints },
    ...(props.stats.capabilities > 0
      ? [{ label: t('Capabilities'), value: props.stats.capabilities }]
      : []),
  ]

  return (
    <header className='bg-card relative isolate min-w-0 overflow-hidden rounded-2xl border shadow-xs'>
      {/* 品牌底色从 --primary 派生：浅色/深色都由主题令牌算出，不再是一块
          写死的深蓝横幅，和下方卡片处在同一套材质里。 */}
      <div
        aria-hidden='true'
        className='pointer-events-none absolute inset-0 -z-30'
        style={{
          background:
            'radial-gradient(ellipse 52% 130% at 92% -30%, color-mix(in oklch, var(--primary) 22%, transparent), transparent 68%)',
        }}
      />
      <div
        aria-hidden='true'
        className='pointer-events-none absolute inset-0 -z-20 hidden sm:block'
        style={{
          backgroundImage:
            'radial-gradient(color-mix(in oklch, var(--foreground) 12%, transparent) 1px, transparent 1px)',
          backgroundSize: '20px 20px',
          maskImage: 'linear-gradient(100deg, transparent 45%, black)',
          WebkitMaskImage: 'linear-gradient(100deg, transparent 45%, black)',
        }}
      />
      {bannerLayers.map((layer) => (
        <HeroBannerLayer
          key={`${layer.theme}-${layer.src}`}
          src={layer.src}
          className={cn(
            layer.theme === 'light' && 'dark:hidden',
            layer.theme === 'dark' && 'hidden dark:block'
          )}
        />
      ))}
      {/* Static artwork + CSS micro-motion: right side only, compositor-only,
          turns off under prefers-reduced-motion. No GIF weight or banding. */}
      <div aria-hidden='true' className='plaza-hero-motion'>
        <span className='plaza-hero-glow plaza-hero-glow--a' />
        <span className='plaza-hero-glow plaza-hero-glow--b' />
        <span className='plaza-hero-sheen' />
        <span className='plaza-hero-glint plaza-hero-glint--a' />
        <span className='plaza-hero-glint plaza-hero-glint--b' />
        <span className='plaza-hero-glint plaza-hero-glint--c' />
        <span className='plaza-hero-glint plaza-hero-glint--d' />
      </div>

      <div className={heroPadding}>
        <div className={heroGrid}>
          <div className='min-w-0'>
            <p className='text-muted-foreground flex flex-wrap items-center gap-x-2 gap-y-1 text-xs font-medium tracking-[0.12em] uppercase'>
              <span
                aria-hidden='true'
                className='bg-primary h-px w-4 shrink-0'
              />
              {t('Model catalog · pricing · contracts')}
            </p>
            <h1 className='mt-1.5 text-[1.75rem] leading-[1.1] font-semibold tracking-tight text-balance min-[1700px]:text-[max(var(--text-4xl),2.75rem)]! sm:text-4xl'>
              {t('Model Square')}
            </h1>
            <p className='text-muted-foreground mt-1.5 max-w-xl text-sm leading-relaxed min-[1700px]:max-w-2xl min-[1700px]:text-[max(var(--text-base),1rem)]! sm:text-[15px]'>
              {t(
                'One place to see what a model can do, what it costs, and which endpoint carries it.'
              )}
            </p>
            <dl className='mt-3 flex flex-wrap items-center gap-x-5 gap-y-1.5 min-[1700px]:mt-4 min-[1700px]:gap-x-7'>
              {stats.map((stat) => (
                <div
                  key={stat.label}
                  className='flex min-w-0 items-baseline gap-1.5'
                >
                  <dd className='text-foreground text-base leading-none font-semibold tracking-tight tabular-nums min-[1700px]:text-[max(var(--text-xl),1.25rem)]! sm:text-lg'>
                    {formatNumber(stat.value, locale)}
                  </dd>
                  <dt className='text-muted-foreground text-xs leading-none [overflow-wrap:anywhere] min-[1700px]:text-[max(var(--text-xs),0.8125rem)]'>
                    {stat.label}
                  </dt>
                </div>
              ))}
            </dl>
          </div>

          <SearchBar
            value={props.search}
            onChange={props.onSearchChange}
            onClear={props.onSearchClear}
            hint={
              props.search && props.resultCount !== undefined
                ? t('{{count}} models', { count: props.resultCount })
                : undefined
            }
            className='w-full max-w-2xl min-[1700px]:max-w-none'
          />
        </div>
      </div>

      {showScenes && (
        <div className='border-border/70 bg-muted/40 relative border-t'>
          <div
            className='hover-scrollbar flex items-center gap-1 overflow-x-auto overscroll-x-contain px-2.5 py-2 min-[1700px]:gap-1.5! min-[1700px]:px-6! min-[1700px]:py-2.5! sm:px-4 lg:flex-wrap'
            role='group'
            aria-label={t('Scenes')}
          >
            {props.scenes.map((scene) => {
              const active = scene.id === props.activeScene
              const Icon = resolveSceneIcon(scene.icon)
              const label = scene.translated ? scene.label : t(scene.label)

              return (
                <Button
                  key={scene.id}
                  type='button'
                  variant='ghost'
                  size='sm'
                  aria-pressed={active}
                  disabled={scene.id !== 'all' && scene.count === 0 && !active}
                  onClick={() => props.onSceneChange(scene.id)}
                  className={cn(
                    'h-8 max-w-[90%] justify-start gap-1.5 rounded-lg px-2.5 text-[13px] min-[1700px]:h-9 min-[1700px]:px-3 min-[1700px]:text-[max(var(--text-sm),0.875rem)]',
                    active
                      ? 'bg-foreground text-background hover:bg-foreground hover:text-background shadow-xs'
                      : 'text-muted-foreground hover:bg-foreground/5 hover:text-foreground'
                  )}
                  title={label}
                >
                  {Icon && <Icon aria-hidden='true' className='size-3.5' />}
                  <span className='truncate'>{label}</span>{' '}
                  <span
                    className={cn(
                      'rounded-md px-1.5 text-xs tabular-nums',
                      active ? 'bg-background/15' : 'bg-foreground/5'
                    )}
                  >
                    {formatNumber(scene.count, locale)}
                  </span>
                </Button>
              )
            })}
          </div>
        </div>
      )}
    </header>
  )
}
