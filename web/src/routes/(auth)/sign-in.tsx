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

/* APIDUO:login-skin:BEGIN */
// 路由默认解析器会先对每个 search 值做 JSON.parse：`?redirect=null` 到手是 null、
// `?redirect=123` 是数字，裸 z.string() 会让 validateSearch 抛错并把整页打进错误边界。
// 与广场筛选同一容错口径：标量还原为文本，对象/数组回落 undefined（随后走默认落点）。
const redirectParam = z
  .union([z.string(), z.number(), z.boolean()])
  .nullish()
  .transform((value) => (value == null ? undefined : String(value)))
  .catch(undefined)

const searchSchema = z.object({
  redirect: redirectParam,
})
/* APIDUO:login-skin:END */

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
