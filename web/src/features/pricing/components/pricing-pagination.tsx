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

import { ListPager } from '@/components/list-pager'
import { Button } from '@/components/ui/button'
import { pageCount } from '@/lib/pagination'
import { getPageNumbers } from '@/lib/utils'

import { PRICING_PAGE_SIZES } from '../lib/search-params'

export function PricingPagination(props: {
  page: number
  pageSize: number
  total: number
  onPageChange: (page: number) => void
  onPageSizeChange: (size: number) => void
}) {
  const { t } = useTranslation()
  const pages = pageCount(props.total, props.pageSize)
  const numbers = getPageNumbers(props.page, pages)

  return (
    <div className='flex flex-wrap items-center justify-end gap-2'>
      <ListPager
        {...props}
        className='flex-1'
        totalLabel={t('Models')}
        pageSizeOptions={PRICING_PAGE_SIZES}
      />
      {pages > 1 && (
        <nav className='flex items-center gap-1' aria-label={t('Page')}>
          {numbers.map((page, index) =>
            typeof page === 'number' ? (
              <Button
                key={page}
                size='sm'
                variant={page === props.page ? 'default' : 'outline'}
                aria-current={page === props.page ? 'page' : undefined}
                aria-label={t('Go to page {{page}}', { page })}
                onClick={() => props.onPageChange(page)}
              >
                {page}
              </Button>
            ) : (
              <span key={`gap-after-${numbers[index - 1]}`} aria-hidden>
                …
              </span>
            )
          )}
        </nav>
      )}
    </div>
  )
}
