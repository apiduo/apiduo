import { createFileRoute } from '@tanstack/react-router'

import { ApiduoMcp } from '@/features/apiduo-mcp'

// 每个客户端一条自己的地址，侧边栏的二级项直接指向这里。
export const Route = createFileRoute('/_authenticated/connect/$clientId')({
  component: ConnectClient,
})

function ConnectClient() {
  const { clientId } = Route.useParams()
  return <ApiduoMcp clientId={clientId} />
}
