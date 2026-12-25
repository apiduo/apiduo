// APIDUO:plaza:BEGIN
import { Search } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { EmptyState as SharedEmptyState } from '@/components/empty-state'
import { Button } from '@/components/ui/button'

export interface EmptyStateProps {
  searchQuery?: string
  hasActiveFilters: boolean
  onClearFilters: () => void
}

export function EmptyState(props: EmptyStateProps) {
  const { t } = useTranslation()
  const hasSearch = Boolean(props.searchQuery?.trim())
  // 有筛选（搜索词或任意筛选条件）才提示「没有匹配」并给出清除按钮；
  // 目录本身为空时直说暂无可用模型，不要让用户去找一个不存在的筛选。
  const filtered = hasSearch || props.hasActiveFilters
  let title = t('No models available')
  let description: string | undefined
  if (hasSearch) {
    title = t('No models found')
    description = t(
      'No results for "{{query}}". Try adjusting your search or filters.',
      { query: props.searchQuery }
    )
  } else if (filtered) {
    title = t('No models found')
    description = t('No models match your current filters.')
  }

  return (
    <SharedEmptyState
      bordered
      className='bg-card rounded-xl [overflow-wrap:anywhere]'
      icon={Search}
      title={title}
      description={description}
      action={
        filtered ? (
          <Button variant='outline' size='sm' onClick={props.onClearFilters}>
            {t('Clear all filters')}
          </Button>
        ) : undefined
      }
    />
  )
}
// APIDUO:plaza:END
