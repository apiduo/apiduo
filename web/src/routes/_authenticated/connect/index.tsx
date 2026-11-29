import { createFileRoute, redirect } from '@tanstack/react-router'

import { CLIENTS } from '@/features/apiduo-mcp/clients'

// `/mcp` itself is the protocol endpoint on the server, so the console page
// that explains how to reach it lives one segment over. The bare path lands on
// the first client; every other client has its own child route.
export const Route = createFileRoute('/_authenticated/connect/')({
  beforeLoad: () => {
    throw redirect({
      to: '/connect/$clientId',
      params: { clientId: CLIENTS[0].id },
    })
  },
})
