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
import { Link } from '@tanstack/react-router'
import { Layers } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'

import { CODING_PLAN_STATUS_QUERY_KEY, getCodingPlanStatus } from '../api'
import { useCodingPlanDisplayName } from '../lib/display-name'

/**
 * 钱包页的 Coding Plan 入口卡。
 *
 * 普通订阅已退场：钱包页只保留余额充值与 Coding Plan 入口，
 * 计划、令牌与用量统一在 Coding Plan 控制台管理。
 */
export function CodingPlanWalletCard() {
  const { t } = useTranslation()
  const fallbackDisplayName = useCodingPlanDisplayName()
  const statusQuery = useQuery({
    queryKey: CODING_PLAN_STATUS_QUERY_KEY,
    queryFn: getCodingPlanStatus,
    retry: false,
  })
  const current = statusQuery.data?.current ?? null
  const enabled = statusQuery.data?.enabled ?? false
  const displayName = statusQuery.data?.display_name || fallbackDisplayName

  return (
    <Card data-card-hover='false'>
      <CardHeader className='gap-1 pb-3'>
        <CardTitle className='flex items-center gap-2 text-base'>
          <Layers className='h-4 w-4' />
          {displayName}
        </CardTitle>
      </CardHeader>
      <CardContent className='space-y-3 text-sm'>
        <p className='text-muted-foreground'>
          {t(
            'Dedicated subscription for coding agents, with monthly quota, rolling windows, concurrency and dedicated tokens.'
          )}
        </p>
        {current ? (
          <p className='font-medium'>
            {t('Current plan')}: {current.plan_title}
          </p>
        ) : (
          <p className='text-muted-foreground text-xs'>
            {enabled
              ? t('No active {{name}} subscription', { name: displayName })
              : t('{{name}} is not on sale right now.', { name: displayName })}
          </p>
        )}
        <Button
          variant='outline'
          className='w-full'
          render={<Link to='/coding-plan/console' />}
        >
          {t('Open {{name}}', { name: displayName })}
        </Button>
      </CardContent>
    </Card>
  )
}
