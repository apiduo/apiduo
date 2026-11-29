import { createFileRoute } from '@tanstack/react-router'

import { Billing } from '@/features/billing'
import { billingSearchSchema } from '@/features/billing/search'
import type { BillingSearch } from '@/features/billing/types'

// 账期与页签都进 URL：刷新、分享、从邮件点回来都落在同一视图。
export const Route = createFileRoute('/_authenticated/billing')({
  component: RouteComponent,
  validateSearch: billingSearchSchema,
})

// undefined 与空串不写进 URL：它们会被读回来，再走一遍「缺失」的默认值分支，
// 徒增一次不必要的渲染，也让分享出去的链接多出一串空参数。
function cleanSearch(input: BillingSearch): BillingSearch {
  const output: BillingSearch = {}
  for (const [key, value] of Object.entries(input)) {
    if (value === undefined || value === '') continue
    output[key as keyof BillingSearch] = value as never
  }
  return output
}

function RouteComponent() {
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  return (
    <Billing
      search={search}
      onSearchChange={(next) =>
        navigate({
          search: (prev) => cleanSearch({ ...prev, ...next }),
          replace: true,
        })
      }
    />
  )
}
