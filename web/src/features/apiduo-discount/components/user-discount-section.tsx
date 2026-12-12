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
import { forwardRef, useEffect, useImperativeHandle, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { usePricingData } from '@/features/pricing/hooks/use-pricing-data'

import { getUserDiscounts, updateUserDiscounts } from '../api'
import type { DiscountRule } from '../types'
import { DiscountEditor } from './discount-editor'

export type UserDiscountSectionRef = {
  /**
   * 把本次编辑提交上去。
   *
   * 未读到基线或没有改动时返回 null；返回响应表示发过请求，调用方据此
   * 决定是否关闭抽屉——折扣没存上却关掉抽屉，运营会以为已经生效。
   */
  flush: (
    userId: number
  ) => Promise<{ success: boolean; message?: string } | null>
}

export type UserDiscountSectionProps = {
  userId: number
  /** 全站分组，来自编辑抽屉已有的 /api/group/ 查询 */
  groups: string[]
}

type DiscountLoadState =
  | { status: 'loading' | 'error' }
  | { status: 'ready'; saved: DiscountRule[]; usableGroups: string[] }

/**
 * 用户编辑抽屉里的折扣区块。
 *
 * 折扣存在 users.setting 的独立 key 里，不参与用户主表单的 zod schema，
 * 但保存是同一个动作：抽屉提交时通过 ref.flush 一并写入。
 * 逻辑集中在这里，上游的 users-mutate-drawer.tsx 只保留挂载点。
 */
export const UserDiscountSection = forwardRef<
  UserDiscountSectionRef,
  UserDiscountSectionProps
>(function UserDiscountSection({ userId, groups }, ref) {
  const { t } = useTranslation()
  const [rules, setRules] = useState<DiscountRule[]>([])
  const [load, setLoad] = useState<DiscountLoadState>({ status: 'loading' })
  const [attempt, setAttempt] = useState(0)

  const { models, groupRatio, isLoading } = usePricingData()
  const modelNames = models.map((model) => model.model_name)

  useEffect(() => {
    let cancelled = false
    getUserDiscounts(userId)
      .then((result) => {
        if (cancelled) return
        const saved = result.data?.rules
        if (!result.success || (saved !== null && !Array.isArray(saved))) {
          setLoad({ status: 'error' })
          return
        }
        const baseline = saved ?? []
        // 重试前新增的草稿排在已有规则之后，保留服务端的匹配顺序。
        setRules((draft) => [...baseline, ...draft])
        setLoad({
          status: 'ready',
          saved: baseline,
          usableGroups: result.data?.usable_groups ?? [],
        })
      })
      .catch(() => {
        if (!cancelled) setLoad({ status: 'error' })
      })

    return () => {
      cancelled = true
    }
  }, [attempt, userId])

  useImperativeHandle(ref, () => ({
    flush: async (targetId: number) => {
      if (targetId !== userId || load.status !== 'ready') return null
      if (JSON.stringify(rules) === JSON.stringify(load.saved)) return null

      const response = await updateUserDiscounts(targetId, rules)
      if (response.success) {
        const saved = response.data ?? rules
        setLoad({ ...load, saved })
        setRules((current) => (current === rules ? saved : current))
      }
      return { success: response.success, message: response.message }
    },
  }))

  if (load.status === 'loading') {
    return <LoadingState inline size='sm' message={t('Loading...')} />
  }

  return (
    <>
      {load.status === 'error' && (
        <ErrorState
          title={t('Personal discount')}
          description={t(
            'Discount rules could not be loaded. Retry to save discount edits. Saving now updates only the user profile.'
          )}
          onRetry={() => {
            setLoad({ status: 'loading' })
            setAttempt((previous) => previous + 1)
          }}
          className='min-h-0 p-4'
        />
      )}
      <DiscountEditor
        rules={rules}
        onChange={setRules}
        groups={groups}
        usableGroups={load.status === 'ready' ? load.usableGroups : []}
        groupRatios={groupRatio}
        models={modelNames}
        modelsLoading={isLoading}
      />
    </>
  )
})
