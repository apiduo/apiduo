import { useQuery } from '@tanstack/react-query'
import {
  AlertTriangle,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  ExternalLink,
  RefreshCw,
  Shapes,
} from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { handleServerError } from '@/lib/handle-server-error'
import { cn } from '@/lib/utils'

import {
  fetchMetadataHealth,
  isDiagnosticCodeReason,
  METADATA_HEALTH_BUCKETS,
  type MetadataHealthBucket,
  type MetadataHealthFilter,
  type MetadataHealthItem,
  metadataHealthKeys,
  normalizeBuckets,
  reasonTranslationKey,
  totalPages,
} from '../metadata-health-api'
import type { Model } from '../types'
import { ModelMutateDrawer } from './drawers/model-mutate-drawer'

const BUCKET_META: Record<
  MetadataHealthBucket,
  {
    badgeVariant: 'default' | 'secondary' | 'warning' | 'destructive'
    iconClass: string
    ringClass: string
    labelKey: string
    descKey: string
  }
> = {
  ready: {
    badgeVariant: 'default',
    iconClass: 'text-emerald-600 dark:text-emerald-400',
    ringClass: 'ring-emerald-500/40',
    labelKey: 'Metadata Ready',
    descKey: 'Publishable contracts with facts or explicit overrides and no warnings.',
  },
  needs_facts: {
    badgeVariant: 'secondary',
    iconClass: 'text-sky-600 dark:text-sky-400',
    ringClass: 'ring-sky-500/40',
    labelKey: 'Needs Facts',
    descKey: 'Template-only contracts missing model-specific size, resolution or reference limits.',
  },
  needs_review: {
    badgeVariant: 'warning',
    iconClass: 'text-amber-600 dark:text-amber-400',
    ringClass: 'ring-amber-500/40',
    labelKey: 'Needs Review',
    descKey: 'Outdated template versions, lifecycle notices, or contract diagnostics.',
  },
  misclassified: {
    badgeVariant: 'destructive',
    iconClass: 'text-rose-600 dark:text-rose-400',
    ringClass: 'ring-rose-500/40',
    labelKey: 'Misclassified',
    descKey: 'Model kind, modality or endpoints conflict with published contracts.',
  },
}

export function MetadataHealthPanel() {
  const { t } = useTranslation()
  const [expanded, setExpanded] = useState(true)
  const [filter, setFilter] = useState<MetadataHealthFilter>('all')
  const [searchInput, setSearchInput] = useState('')
  const [search, setSearch] = useState('')
  const [page, setPage] = useState(1)
  const [editing, setEditing] = useState<Model | null>(null)
  const [editOpen, setEditOpen] = useState(false)

  const query = useQuery({
    queryKey: metadataHealthKeys.list(filter, search, page),
    queryFn: async () => fetchMetadataHealth({ bucket: filter, search, page }),
    placeholderData: (prev) => prev,
  })

  const buckets = useMemo(
    () => normalizeBuckets(query.data?.buckets),
    [query.data?.buckets]
  )
  const sumBuckets =
    buckets.ready +
    buckets.needs_facts +
    buckets.needs_review +
    buckets.misclassified
  const items = useMemo(() => query.data?.items ?? [], [query.data?.items])
  const total = query.data?.total ?? 0
  const pages = totalPages(total)
  const attentionCount = buckets.needs_facts + buckets.needs_review + buckets.misclassified

  function selectBucket(next: MetadataHealthFilter) {
    setFilter((prev) => {
      const value = prev === next && next !== 'all' ? 'all' : next
      setPage(1)
      return value
    })
  }

  function openEditor(row: MetadataHealthItem) {
    setEditing({
      id: row.model_id,
      model_name: row.model_name,
      kind: row.kind,
    } as unknown as Model)
    setEditOpen(true)
  }

  return (
    <div
      className='max-h-[52vh] shrink-0 overflow-y-auto rounded-xl border bg-card/50 shadow-xs'
      data-testid='metadata-health-panel'
    >
      <div className='flex flex-wrap items-center justify-between gap-3 px-4 py-3'>
        <button
          type='button'
          className='flex min-w-0 items-center gap-2 text-left'
          onClick={() => setExpanded((v) => !v)}
          aria-expanded={expanded}
        >
          {expanded ? (
            <ChevronDown className='size-4 shrink-0 text-muted-foreground' />
          ) : (
            <ChevronRight className='size-4 shrink-0 text-muted-foreground' />
          )}
          <Shapes className='size-4 shrink-0 text-primary' />
          <span className='font-medium'>{t('Metadata health overview')}</span>
          <span className='text-xs text-muted-foreground'>
            {t('One-source four-projection readiness across published models')}
          </span>
          {attentionCount > 0 && (
            <Badge variant='warning' className='ml-1'>
              {t('{{count}} need attention', { count: attentionCount })}
            </Badge>
          )}
        </button>
        <div className='flex items-center gap-2'>
          <Button
            size='sm'
            variant='outline'
            disabled={query.isFetching}
            onClick={() => void query.refetch()}
          >
            <RefreshCw
              className={cn('size-3.5', query.isFetching && 'animate-spin')}
            />
            {t('Refresh')}
          </Button>
        </div>
      </div>

      {expanded && (
        <div className='space-y-3 border-t px-4 pt-3 pb-4'>
          <div className='grid grid-cols-2 gap-2.5 lg:grid-cols-4'>
            {METADATA_HEALTH_BUCKETS.map((key) => {
              const meta = BUCKET_META[key]
              const active = filter === key
              return (
                <button
                  key={key}
                  type='button'
                  data-testid={`metadata-health-bucket-${key}`}
                  aria-pressed={active}
                  onClick={() => selectBucket(key)}
                  title={t(meta.descKey)}
                  className={cn(
                    'group rounded-lg border bg-background p-3 text-left transition-all hover:bg-muted/40',
                    active && cn('ring-2', meta.ringClass)
                  )}
                >
                  <div className='flex items-center justify-between gap-2'>
                    <span className='text-xs font-medium text-muted-foreground'>
                      {t(meta.labelKey)}
                    </span>
                    <CheckCircle2 className={cn('size-3.5', meta.iconClass)} />
                  </div>
                  <div className='mt-1.5 flex items-baseline gap-2'>
                    <span className='text-2xl font-semibold tabular-nums'>
                      {query.data ? buckets[key] : '—'}
                    </span>
                    {sumBuckets > 0 && query.data && (
                      <span className='text-xs text-muted-foreground'>
                        {Math.round((buckets[key] / sumBuckets) * 100)}%
                      </span>
                    )}
                  </div>
                  <p className='mt-1 line-clamp-2 text-[11px] leading-snug text-muted-foreground'>
                    {t(meta.descKey)}
                  </p>
                </button>
              )
            })}
          </div>

          <div className='flex flex-wrap items-center justify-between gap-2'>
            <div className='flex flex-wrap items-center gap-1.5'>
              <Button
                size='sm'
                variant={filter === 'all' ? 'default' : 'outline'}
                onClick={() => {
                  setFilter('all')
                  setPage(1)
                }}
              >
                {t('All')}
                <span className='ml-1 opacity-75 tabular-nums'>({sumBuckets})</span>
              </Button>
              {METADATA_HEALTH_BUCKETS.map((key) => (
                <Button
                  key={key}
                  size='sm'
                  variant={filter === key ? 'default' : 'ghost'}
                  onClick={() => selectBucket(key)}
                >
                  {t(BUCKET_META[key].labelKey)}
                </Button>
              ))}
            </div>
            <form
              className='flex items-center gap-2'
              onSubmit={(e) => {
                e.preventDefault()
                setPage(1)
                setSearch(searchInput.trim())
              }}
            >
              <Input
                value={searchInput}
                onChange={(e) => setSearchInput(e.target.value)}
                placeholder={t('Search model name...')}
                className='h-8 w-52 text-xs'
                aria-label={t('Search model name...')}
              />
              <Button type='submit' size='sm' variant='secondary'>
                {t('Search')}
              </Button>
              {(search || searchInput) && (
                <Button
                  type='button'
                  size='sm'
                  variant='ghost'
                  onClick={() => {
                    setSearchInput('')
                    setSearch('')
                    setPage(1)
                  }}
                >
                  {t('Clear')}
                </Button>
              )}
            </form>
          </div>

          {query.isError ? (
            <div className='flex items-center justify-between rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2 text-sm text-destructive'>
              <span>
                {query.error instanceof Error
                  ? query.error.message
                  : t('Failed to load metadata health')}
              </span>
              <Button
                size='sm'
                variant='outline'
                onClick={() => {
                  void query.refetch().catch(handleServerError)
                }}
              >
                {t('Retry')}
              </Button>
            </div>
          ) : query.isLoading ? (
            <div className='space-y-2'>
              {Array.from({ length: 4 }).map((_, i) => (
                <Skeleton key={i} className='h-12 w-full' />
              ))}
            </div>
          ) : items.length === 0 ? (
            <div className='rounded-md border border-dashed py-6 text-center text-sm text-muted-foreground'>
              {t('No models in this bucket')}
            </div>
          ) : (
            <div className='overflow-x-auto rounded-md border'>
              <table className='w-full text-left text-xs'>
                <thead className='bg-muted/50 text-muted-foreground'>
                  <tr>
                    <th className='px-3 py-2 font-medium'>{t('Model name')}</th>
                    <th className='px-3 py-2 font-medium'>{t('Bucket')}</th>
                    <th className='px-3 py-2 font-medium'>{t('Contracts')}</th>
                    <th className='px-3 py-2 font-medium'>{t('Reasons')}</th>
                    <th className='px-3 py-2 text-right font-medium'>
                      {t('Actions')}
                    </th>
                  </tr>
                </thead>
                <tbody className='divide-y'>
                  {items.map((row) => {
                    const meta = BUCKET_META[row.bucket] ?? BUCKET_META.needs_facts
                    return (
                      <tr
                        key={row.model_id}
                        data-testid={`metadata-health-row-${row.model_id}`}
                        className='align-top hover:bg-muted/30'
                      >
                        <td className='px-3 py-2.5'>
                          <div className='font-mono font-medium text-foreground'>
                            {row.model_name}
                          </div>
                          <div className='mt-0.5 flex flex-wrap gap-1 text-[11px] text-muted-foreground'>
                            <span>#{row.model_id}</span>
                            <span>·</span>
                            <span>{row.kind || 'model'}</span>
                            {row.output_modalities && (
                              <>
                                <span>·</span>
                                <span>{row.output_modalities}</span>
                              </>
                            )}
                          </div>
                        </td>
                        <td className='px-3 py-2.5'>
                          <Badge variant={meta.badgeVariant}>
                            {t(meta.labelKey)}
                          </Badge>
                        </td>
                        <td className='max-w-56 px-3 py-2.5'>
                          <div className='flex flex-wrap gap-1'>
                            {(row.operations ?? []).map((op) => (
                              <span
                                key={op}
                                className='rounded bg-muted px-1.5 py-0.5 font-mono text-[10px]'
                              >
                                {op}
                              </span>
                            ))}
                            {(row.operations ?? []).length === 0 && (
                              <span className='text-muted-foreground'>—</span>
                            )}
                          </div>
                          {row.template_id && (
                            <div className='mt-1 font-mono text-[10px] text-muted-foreground'>
                              {row.template_id}
                              {row.contract_revision
                                ? ` · rev ${row.contract_revision}`
                                : ''}
                            </div>
                          )}
                        </td>
                        <td className='max-w-md px-3 py-2.5'>
                          <ul className='space-y-0.5 text-foreground/85'>
                            {(row.reasons ?? []).map((r) => (
                              <li key={r} className='leading-snug'>
                                {isDiagnosticCodeReason(r) ? (
                                  <span className='font-mono text-[11px]'>
                                    {reasonTranslationKey(r)}
                                  </span>
                                ) : (
                                  t(reasonTranslationKey(r))
                                )}
                              </li>
                            ))}
                          </ul>
                          {(row.diagnostics ?? [])
                            .slice(0, 2)
                            .map((d, idx) => (
                              <div
                                key={`${d.code ?? 'diag'}-${idx}`}
                                className='mt-1 flex items-start gap-1 text-[11px] text-amber-700 dark:text-amber-400'
                              >
                                <AlertTriangle className='mt-0.5 size-3 shrink-0' />
                                <span className='line-clamp-2'>
                                  {d.field ? `${d.field}: ` : ''}
                                  {d.message}
                                </span>
                              </div>
                            ))}
                        </td>
                        <td className='px-3 py-2.5 text-right'>
                          <Button
                            size='sm'
                            variant='outline'
                            onClick={() => openEditor(row)}
                          >
                            {t('Edit metadata / contract')}
                            <ExternalLink className='ml-1 size-3' />
                          </Button>
                        </td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </div>
          )}

          <div className='flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground'>
            <span>
              {t('Total {{total}} models · Page {{page}} / {{pages}}', {
                total,
                page: Math.min(page, pages),
                pages,
              })}
            </span>
            <div className='flex items-center gap-1.5'>
              <Button
                size='sm'
                variant='outline'
                disabled={page <= 1 || query.isFetching}
                onClick={() => setPage((p) => Math.max(1, p - 1))}
              >
                {t('Previous')}
              </Button>
              <Button
                size='sm'
                variant='outline'
                disabled={page >= pages || query.isFetching}
                onClick={() => setPage((p) => Math.min(pages, p + 1))}
              >
                {t('Next')}
              </Button>
            </div>
          </div>
        </div>
      )}

      <ModelMutateDrawer
        open={editOpen}
        onOpenChange={(open) => {
          setEditOpen(open)
          if (!open) setEditing(null)
        }}
        currentRow={editing}
        initialSection='metadata'
      />
    </div>
  )
}
