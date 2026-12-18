import { createFileRoute, redirect } from '@tanstack/react-router'
import { z } from 'zod'

/* APIDUO:coding-surface:BEGIN */
import { defaultAuthenticatedPath } from '@/features/apiduo-coding-plan/lib/surface'
/* APIDUO:coding-surface:END */
// APIDUO:login-skin:BEGIN
import { ApiduoSignIn } from '@/features/apiduo-login'
import { sanitizeAuthRedirect } from '@/features/auth/lib/auth-redirect'
// APIDUO:login-skin:END
import { resolveAuthentication } from '@/lib/auth-session'
import { useAuthStore } from '@/stores/auth-store'

const searchSchema = z.object({
  redirect: z.string().optional(),
})

export const Route = createFileRoute('/(auth)/sign-in')({
  // APIDUO:login-skin:BEGIN
  // 上游的 SignIn 保留在 features/auth/sign-in，皮肤版只是换了外层壳；
  // 这里换掉 component 是唯一挂接点，别处一律落新文件。
  component: ApiduoSignIn,
  // APIDUO:login-skin:END
  validateSearch: searchSchema,
  beforeLoad: async ({ search }) => {
    // 根 guard 可能因为没有会话提示而跳过了 refresh。此处必须回源确认，
    // 否则持有有效 Refresh Cookie 的用户会被要求重新输入密码。
    await resolveAuthentication()

    const { auth } = useAuthStore.getState()

    // 如果已经有用户信息，说明已登录
    if (auth.user) {
      /* APIDUO:coding-surface:BEGIN */
      const target =
        sanitizeAuthRedirect(search?.redirect, window.location.origin) ??
        defaultAuthenticatedPath()
      /* APIDUO:coding-surface:END */
      throw redirect({ href: target, replace: true })
    }
  },
})
