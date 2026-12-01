import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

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
  className?: string
}

/**
 * The plaza's masthead: what this page is, how big the catalog is, and the two
 * entry points a caller actually uses — free text and a scene.
 *
 * Scenes are hidden when the catalog carries no metadata: a row of zeros is a
 * worse answer than no row at all.
 */
export function PlazaHero(props: PlazaHeroProps) {
  const { t } = useTranslation()
  const showScenes = props.scenes.some(
    (scene) => scene.id !== 'all' && scene.count > 0
  )

  return (
    <header className={cn('flex flex-col', props.className)}>
      <p className='text-muted-foreground/70 mb-2 text-[11px] font-medium tracking-[0.14em] uppercase'>
        {t('Model catalog · pricing · contracts')}
      </p>
      <h1 className='text-[clamp(1.75rem,4vw,2.625rem)] leading-[1.08] font-semibold tracking-[-0.045em]'>
        {t('Model Square')}
      </h1>
      <p className='text-muted-foreground mt-2.5 max-w-[640px] text-sm'>
        {t(
          'One place to see what a model can do, what it costs, and which endpoint carries it.'
        )}
      </p>

      <div className='mt-5 flex flex-wrap items-end justify-between gap-x-8 gap-y-4'>
        {/* 分隔线而不是纯留白：四个数字读成一排刻度，Apple 的 grouped 布局。 */}
        <dl className='[&>div+div]:border-border/60 flex flex-wrap items-end gap-y-4 [&>div]:pr-8 [&>div+div]:border-l [&>div+div]:pl-8 [&>div:last-child]:pr-0'>
          <div>
            <dd className='text-[clamp(1.625rem,3vw,2.125rem)] leading-[1.05] font-semibold tracking-[-0.035em] tabular-nums'>
              {props.stats.models}
            </dd>
            <dt className='text-muted-foreground mt-1 text-xs'>
              {t('Models')}
            </dt>
          </div>
          <div>
            <dd className='text-[clamp(1.625rem,3vw,2.125rem)] leading-[1.05] font-semibold tracking-[-0.035em] tabular-nums'>
              {props.stats.endpoints}
            </dd>
            <dt className='text-muted-foreground mt-1 text-xs'>
              {t('Endpoints')}
            </dt>
          </div>
          <div>
            <dd className='text-[clamp(1.625rem,3vw,2.125rem)] leading-[1.05] font-semibold tracking-[-0.035em] tabular-nums'>
              {props.stats.vendors}
            </dd>
            <dt className='text-muted-foreground mt-1 text-xs'>
              {t('Vendors')}
            </dt>
          </div>
          {/* 没有模型声明能力时，这个 0 只是把「我们没数据」写成了一句话。 */}
          {props.stats.capabilities > 0 && (
            <div>
              <dd className='text-[clamp(1.625rem,3vw,2.125rem)] leading-[1.05] font-semibold tracking-[-0.035em] tabular-nums'>
                {props.stats.capabilities}
              </dd>
              <dt className='text-muted-foreground mt-1 text-xs'>
                {t('Capabilities')}
              </dt>
            </div>
          )}
        </dl>

        {/* 搜索和统计同一行：分开堆叠时，第一张卡片要滚到 590px 才看得到。 */}
        <SearchBar
          value={props.search}
          onChange={props.onSearchChange}
          onClear={props.onSearchClear}
          hint={
            props.search && props.resultCount !== undefined
              ? t('{{count}} models', { count: props.resultCount })
              : undefined
          }
          placeholder={t(
            'Search model, vendor, capability or endpoint — try "video" or "function calling"'
          )}
          className='w-full sm:max-w-[460px]'
        />
      </div>

      {showScenes && (
        <div
          className='mt-4 flex flex-wrap gap-1.5'
          role='group'
          aria-label={t('Scenes')}
        >
          {props.scenes.map((scene) => {
            const active = scene.id === props.activeScene
            // 0 个模型的场景留着（看得出「我们有这类目，只是还没有货」），
            // 但点进去必然空态，所以不可点；当前选中的那个例外，否则退不回来。
            const empty = scene.count === 0 && !active
            return (
              <button
                key={scene.id}
                type='button'
                aria-pressed={active}
                disabled={empty}
                onClick={() => props.onSceneChange(scene.id)}
                className={cn(
                  'inline-flex items-center gap-1.5 rounded-full border px-3 py-1.5 text-[12.5px] transition-[background-color,border-color,color,transform,box-shadow] duration-200 ease-[cubic-bezier(0.22,1,0.36,1)] active:scale-[0.96] motion-reduce:transition-none motion-reduce:active:scale-100',
                  active
                    ? 'border-foreground bg-foreground text-background shadow-sm'
                    : 'border-border/70 bg-background text-muted-foreground hover:border-border hover:bg-muted/40 hover:text-foreground',
                  empty &&
                    'cursor-not-allowed opacity-40 hover:border-border/70 hover:text-muted-foreground'
                )}
              >
                {(() => {
                  const Icon = resolveSceneIcon(scene.icon)
                  return Icon ? <Icon className='size-3.5 opacity-80' /> : null
                })()}
                {scene.translated ? scene.label : t(scene.label)}
                <span
                  className={cn(
                    'text-[10.5px] tabular-nums',
                    active ? 'opacity-65' : 'text-muted-foreground/70'
                  )}
                >
                  {scene.count}
                </span>
              </button>
            )
          })}
        </div>
      )}
    </header>
  )
}
