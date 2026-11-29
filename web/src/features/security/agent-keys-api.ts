import { api } from '@/lib/api'
import {
  AuthOperationError,
  authRequestOptions,
  authResult,
} from '@/lib/secure-verification'

// APIDUO:agent-key:BEGIN
export interface AgentKeyItem {
  id: number
  name: string
  public_key: string
  key_type: string
  /** Unix seconds; 0 means the key never expires. */
  expires_at: number
  /** Unix seconds; non-zero means the key can no longer be exchanged. */
  revoked_at: number
  last_used_at: number
  last_used_ip: string
  created_at: number
}

export interface AgentKeyInput {
  name: string
  public_key: string
  scopes: string[]
  expires_at: number
}

export async function listAgentKeys(signal?: AbortSignal) {
  const res = await api.get<{ success: boolean; data: AgentKeyItem[] }>(
    '/api/agent/keys',
    { signal }
  )
  return res.data.data ?? []
}

export async function createAgentKey(
  input: AgentKeyInput,
  proofToken: string,
  signal: AbortSignal
): Promise<AgentKeyItem> {
  const created = await authResult<AgentKeyItem>(
    api.post('/api/agent/keys', input, {
      ...authRequestOptions,
      headers: { 'X-Security-Proof': proofToken },
      singleUseAuthorization: true,
      signal,
    }),
    'Failed to register the key'
  )
  if (!created?.id) throw new AuthOperationError('Failed to register the key')
  return created
}

export async function revokeAgentKey(
  id: number,
  proofToken: string,
  signal: AbortSignal
): Promise<void> {
  await authResult(
    api.delete(`/api/agent/keys/${id}`, {
      ...authRequestOptions,
      headers: { 'X-Security-Proof': proofToken },
      singleUseAuthorization: true,
      signal,
    }),
    'Failed to revoke the key'
  )
}
// APIDUO:agent-key:END
