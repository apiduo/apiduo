import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import type { PlazaSceneId, PlazaStats } from '../lib/plaza'
import { resolveSceneIcon } from '../lib/scene-icons'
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
}

export function PlazaHero(props: PlazaHeroProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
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
    <header className='bg-card min-w-0 overflow-hidden rounded-2xl border shadow-xs'>
      <div className='relative isolate grid items-end gap-5 overflow-hidden bg-[#12172e] px-4 py-5 sm:gap-6 sm:px-8 sm:py-7 lg:grid-cols-[minmax(0,1fr)_minmax(0,0.85fr)] lg:items-center lg:px-9 lg:py-9'>
        <div
          aria-hidden='true'
          className='pointer-events-none absolute inset-0 -z-10 bg-[radial-gradient(ellipse_at_85%_5%,#3d478c_0%,transparent_63%),linear-gradient(120deg,#12172e,#202a53)]'
        />
        <div
          aria-hidden='true'
          className='pointer-events-none absolute inset-y-0 right-0 -z-10 w-4/5 bg-[linear-gradient(white_1px,transparent_1px),linear-gradient(90deg,white_1px,transparent_1px)] mask-[linear-gradient(to_left,black,transparent)] bg-size-[28px_28px] opacity-[0.09]'
        />

        <div className='min-w-0'>
          <h1 className='text-[clamp(1.875rem,4vw,3.25rem)] leading-[1.12] font-semibold tracking-tight text-white'>
            {t('Model Square')}
          </h1>
          <p className='mt-2 max-w-lg text-sm leading-relaxed text-indigo-100/85 sm:mt-3 sm:text-base'>
            {t(
              'One place to see what a model can do, what it costs, and which endpoint carries it.'
            )}
          </p>
          <SearchBar
            value={props.search}
            onChange={props.onSearchChange}
            onClear={props.onSearchClear}
            hint={
              props.search && props.resultCount !== undefined
                ? t('{{count}} models', { count: props.resultCount })
                : undefined
            }
            className='mt-4 max-w-xl sm:mt-5'
          />
        </div>

        <dl className='grid min-w-0 auto-cols-fr grid-flow-col divide-x divide-white/15 rounded-xl border border-white/15 bg-white/[0.07] lg:ml-auto lg:w-full lg:max-w-lg'>
          {stats.map((stat) => (
            <div
              key={stat.label}
              className='flex min-w-0 flex-col gap-1 px-2 py-2.5 sm:px-4 sm:py-4'
            >
              <dt className='order-2 text-[11px] leading-tight [overflow-wrap:anywhere] text-indigo-100/85 sm:text-xs'>
                {stat.label}
              </dt>
              <dd className='text-lg leading-none font-semibold tracking-tight [overflow-wrap:anywhere] text-white tabular-nums sm:text-2xl lg:text-3xl'>
                {formatNumber(stat.value, locale)}
              </dd>
            </div>
          ))}
        </dl>
      </div>

      {showScenes && (
        <div
          className='hover-scrollbar flex items-center gap-1.5 overflow-x-auto px-3 py-2.5 sm:flex-wrap sm:px-5'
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
                className='text-muted-foreground h-9 max-w-[90%] justify-start gap-1.5 rounded-lg px-2.5 aria-pressed:bg-indigo-50 aria-pressed:text-indigo-700 dark:aria-pressed:bg-indigo-400/15 dark:aria-pressed:text-indigo-200'
                title={label}
              >
                {Icon && <Icon aria-hidden='true' className='size-3.5' />}
                <span className='truncate'>{label}</span>{' '}
                <span className='bg-foreground/5 rounded-md px-1.5 text-[11px] tabular-nums'>
                  {formatNumber(scene.count, locale)}
                </span>
              </Button>
            )
          })}
        </div>
      )}
    </header>
  )
}
