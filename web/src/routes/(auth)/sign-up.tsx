import { createFileRoute, redirect } from '@tanstack/react-router'

// APIDUO:signup-guard:BEGIN
import { ApiduoSignUp } from '@/features/apiduo-login/sign-up-guard'
// APIDUO:signup-guard:END
import { useAuthStore } from '@/stores/auth-store'

export const Route = createFileRoute('/(auth)/sign-up')({
  // APIDUO:signup-guard:BEGIN
  // 上游的 SignUp 原样保留在 features/auth/sign-up；这里换掉 component 是唯一
  // 挂接点，守卫（注册开关、第三方-only 注册）都在 ApiduoSignUp 里。
  component: ApiduoSignUp,
  // APIDUO:signup-guard:END
  beforeLoad: async () => {
    const { auth } = useAuthStore.getState()

    // 如果已经有用户信息，说明已登录，注册页对其无意义，跳转到 dashboard
    if (auth.user) {
      throw redirect({ to: '/dashboard' })
    }
  },
})
