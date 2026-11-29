import { createFileRoute, redirect } from '@tanstack/react-router'
import z from 'zod'

import { Pricing } from '@/features/pricing'
import { getModuleAccessForGuard } from '@/lib/nav-modules'
import { useAuthStore } from '@/stores/auth-store'

const pricingSearchSchema = z.object({
  search: z.string().optional(),
  sort: z.string().optional(),
  vendor: z.string().optional(),
  group: z.string().optional(),
  quotaType: z.string().optional(),
  endpointType: z.string().optional(),
  tag: z.string().optional(),
  tokenUnit: z.enum(['M', 'K']).optional(),
  // APIDUO:plaza:BEGIN
  // 许可与商品类型：多选，逗号分隔。旧链接里的单值仍然可用。
  license: z.string().optional(),
  kind: z.string().optional(),
  // 价格与上下文区间（单选枚举，值由 constants 定义）。
  price: z.string().optional(),
  ctx: z.string().optional(),
  view: z.enum(['card', 'table', 'matrix']).optional().catch(undefined),
  compare: z.string().optional(),
  // 场景与左栏分面。逗号分隔，与工具栏的筛选参数同样可分享。
  scene: z.string().optional(),
  out: z.string().optional(),
  in: z.string().optional(),
  caps: z.string().optional(),
  page: z.coerce.number().int().min(1).optional().catch(undefined),
  // APIDUO:plaza:END
  rechargePrice: z.boolean().optional(),
})

export const Route = createFileRoute('/pricing/')({
  validateSearch: pricingSearchSchema,
  beforeLoad: async ({ context, location }) => {
    const access = await getModuleAccessForGuard(context.queryClient, 'pricing')
    if (!access.enabled) {
      throw redirect({ to: '/' })
    }
    if (access.requireAuth) {
      const { auth } = useAuthStore.getState()
      if (!auth.user) {
        throw redirect({
          to: '/sign-in',
          search: { redirect: location.href },
        })
      }
    }
  },
  component: Pricing,
})
