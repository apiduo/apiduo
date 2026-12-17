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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Copy, KeyRound, Plus } from 'lucide-react'
import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { copyToClipboard } from '@/lib/copy-to-clipboard'
import { formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'

import {
  CODING_PLAN_TOKENS_QUERY_KEY,
  createCodingPlanToken,
  getCodingPlanTokens,
  revokeCodingPlanToken,
  updateCodingPlanToken,
} from '../api'
import { useCodingPlanDisplayName } from '../lib/display-name'
import type { CodingPlanCurrentSubscription, CodingPlanToken } from '../types'

function statusVariant(
  status: string
): 'default' | 'secondary' | 'destructive' | 'warning' | 'outline' {
  switch (status) {
    case 'active':
      return 'default'
    case 'suspended':
      return 'warning'
    case 'revoked':
    case 'expired':
      return 'destructive'
    default:
      return 'outline'
  }
}

export function CodingPlanTokensCard(props: {
  subscriptions: CodingPlanCurrentSubscription[]
}) {
  const { t } = useTranslation()
  const displayName = useCodingPlanDisplayName()
  const { subscriptions } = props
  const queryClient = useQueryClient()
  const tokensQuery = useQuery({
    queryKey: CODING_PLAN_TOKENS_QUERY_KEY,
    queryFn: getCodingPlanTokens,
  })

  const [selectedSubscriptionId, setSelectedSubscriptionId] = useState<
    number | null
  >(null)
  const subscription = useMemo(
    () =>
      subscriptions.find(
        (item) => item.user_subscription_id === selectedSubscriptionId
      ) ??
      subscriptions[0] ??
      null,
    [subscriptions, selectedSubscriptionId]
  )

  const availableProtocols = useMemo(
    () => subscription?.coding_protocols ?? [],
    [subscription?.coding_protocols]
  )
  const [name, setName] = useState('')
  const [selectedProtocols, setSelectedProtocols] = useState<string[]>([])
  const [revealed, setRevealed] = useState<CodingPlanToken | null>(null)
  const [formError, setFormError] = useState<string | null>(null)

  // 订阅或协议列表变化时，默认全选。未手动编辑过前跟随。
  const [protocolDraftFor, setProtocolDraftFor] = useState<string>('')
  const protocolsKey = `${subscription?.user_subscription_id ?? 0}:${availableProtocols.join('|')}`
  useEffect(() => {
    setProtocolDraftFor('')
    setSelectedProtocols([])
  }, [protocolsKey])

  const effectiveSelected =
    protocolDraftFor === protocolsKey ? selectedProtocols : availableProtocols

  const toggleProtocol = (protocol: string, checked: boolean) => {
    setProtocolDraftFor(protocolsKey)
    const base = effectiveSelected
    setSelectedProtocols(
      checked
        ? availableProtocols.filter(
            (item) => base.includes(item) || item === protocol
          )
        : base.filter((item) => item !== protocol)
    )
  }

  const refreshTokens = () =>
    queryClient.invalidateQueries({ queryKey: CODING_PLAN_TOKENS_QUERY_KEY })

  const createMutation = useMutation({
    mutationFn: () =>
      createCodingPlanToken({
        name: name.trim(),
        subscription_id: subscription?.user_subscription_id,
        protocols: effectiveSelected,
      }),
    onSuccess: (token) => {
      setName('')
      setSelectedProtocols([])
      setProtocolDraftFor('')
      setFormError(null)
      setRevealed(token)
      void refreshTokens()
      toast.success(t('Coding Plan token created'))
    },
    onError: (error) => handleServerError(error, t('Failed to create token')),
  })

  const statusMutation = useMutation({
    mutationFn: (variables: { id: number; status: string }) =>
      updateCodingPlanToken(variables.id, { status: variables.status }),
    onSuccess: () => {
      void refreshTokens()
      toast.success(t('Coding Plan token updated'))
    },
    onError: (error) => handleServerError(error, t('Failed to update token')),
  })

  const revokeMutation = useMutation({
    mutationFn: (id: number) => revokeCodingPlanToken(id),
    onSuccess: () => {
      if (revealed) setRevealed(null)
      void refreshTokens()
      toast.success(t('Coding Plan token revoked'))
    },
    onError: (error) => handleServerError(error, t('Failed to revoke token')),
  })

  const handleCreate = () => {
    const trimmed = name.trim()
    if (!trimmed) {
      setFormError('Coding Plan token name cannot be empty')
      return
    }
    if ([...trimmed].length > 64) {
      setFormError('Coding Plan token name must be 64 characters or fewer')
      return
    }
    if (effectiveSelected.length === 0) {
      setFormError('Select at least one protocol')
      return
    }
    setFormError(null)
    createMutation.mutate()
  }

  const handleCopy = async () => {
    if (!revealed?.plaintext) return
    const ok = await copyToClipboard(revealed.plaintext)
    if (ok) toast.success(t('Copied to clipboard'))
    else toast.error(t('Copy failed'))
  }

  const tokens = tokensQuery.data ?? []

  let tokenList: ReactNode
  if (tokensQuery.isLoading) {
    tokenList = (
      <p className='text-muted-foreground text-sm'>{t('Loading...')}</p>
    )
  } else if (tokensQuery.isError && !tokensQuery.data) {
    tokenList = (
      <div className='flex items-center gap-3 text-sm'>
        <span className='text-muted-foreground'>
          {t('Failed to load tokens')}
        </span>
        <Button
          type='button'
          size='sm'
          variant='outline'
          onClick={() => void tokensQuery.refetch()}
        >
          {t('Retry')}
        </Button>
      </div>
    )
  } else if (tokens.length === 0) {
    tokenList = (
      <p className='text-muted-foreground text-sm'>
        {t('No {{name}} tokens yet.', { name: displayName })}
      </p>
    )
  } else {
    tokenList = (
      <div className='space-y-2'>
        {tokens.map((token) => {
          const terminal =
            token.status === 'revoked' || token.status === 'expired'
          return (
            <div
              key={token.id}
              className='flex flex-wrap items-center justify-between gap-3 rounded-lg border px-3 py-2'
            >
              <div className='min-w-0 space-y-1'>
                <div className='flex flex-wrap items-center gap-2'>
                  <span className='text-sm font-medium'>{token.name}</span>
                  <Badge variant={statusVariant(token.status)}>
                    {t(token.status)}
                  </Badge>
                </div>
                <div className='text-muted-foreground font-mono text-xs'>
                  {token.token_prefix}…
                </div>
                <div className='text-muted-foreground text-xs'>
                  {t('Protocols')}:{' '}
                  {token.protocols.length > 0
                    ? token.protocols.join(', ')
                    : '—'}
                  {' · '}
                  {t('Created')}: {formatTimestampToDate(token.created_at)}
                </div>
              </div>
              <div className='flex shrink-0 items-center gap-2'>
                {!terminal && (
                  <Button
                    type='button'
                    size='sm'
                    variant='outline'
                    disabled={statusMutation.isPending}
                    onClick={() =>
                      statusMutation.mutate({
                        id: token.id,
                        status:
                          token.status === 'suspended' ? 'active' : 'suspended',
                      })
                    }
                  >
                    {token.status === 'suspended' ? t('Resume') : t('Suspend')}
                  </Button>
                )}
                {!terminal && (
                  <Button
                    type='button'
                    size='sm'
                    variant='destructive'
                    disabled={revokeMutation.isPending}
                    onClick={() => revokeMutation.mutate(token.id)}
                  >
                    {t('Revoke')}
                  </Button>
                )}
              </div>
            </div>
          )
        })}
      </div>
    )
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle className='flex items-center gap-2'>
          <KeyRound className='size-4' />
          {t('Dedicated tokens')}
        </CardTitle>
        <CardDescription>
          {t(
            'Create dedicated sk-coding tokens bound to this subscription. The full token is shown only once.'
          )}
        </CardDescription>
      </CardHeader>
      <CardContent className='space-y-5'>
        {revealed?.plaintext ? (
          <div className='bg-muted/50 space-y-2 rounded-lg border p-3'>
            <p className='text-xs font-medium'>
              {t('Copy this token now. It will not be shown again.')}
            </p>
            <div className='flex items-center gap-2'>
              <code
                data-testid='coding-plan-token-plaintext'
                className='bg-background min-w-0 flex-1 overflow-x-auto rounded px-2 py-1.5 font-mono text-xs break-all'
              >
                {revealed.plaintext}
              </code>
              <Button
                type='button'
                size='sm'
                variant='outline'
                onClick={() => void handleCopy()}
              >
                <Copy className='mr-1.5 size-3.5' />
                {t('Copy')}
              </Button>
            </div>
            <p className='text-muted-foreground text-xs'>
              {t('Token name')}: {revealed.name}
            </p>
          </div>
        ) : null}

        {subscription ? (
          <div className='space-y-3 rounded-lg border p-3'>
            {subscriptions.length > 1 && (
              <div className='space-y-1.5'>
                <Label htmlFor='coding-plan-token-subscription'>
                  {t('Subscription')}
                </Label>
                <NativeSelect
                  id='coding-plan-token-subscription'
                  className='w-full'
                  value={String(subscription.user_subscription_id)}
                  onChange={(event) =>
                    setSelectedSubscriptionId(Number(event.target.value))
                  }
                >
                  {subscriptions.map((item) => (
                    <NativeSelectOption
                      key={item.user_subscription_id}
                      value={String(item.user_subscription_id)}
                    >
                      {`${item.plan_title || displayName} · #${item.user_subscription_id}`}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
              </div>
            )}
            <div className='flex flex-wrap items-end gap-3'>
              <div className='min-w-48 flex-1 space-y-1.5'>
                <Label htmlFor='coding-plan-token-name'>
                  {t('Token name')}
                </Label>
                <Input
                  id='coding-plan-token-name'
                  maxLength={64}
                  placeholder={t('e.g. Laptop')}
                  value={name}
                  onChange={(event) => setName(event.target.value)}
                />
              </div>
              <Button
                type='button'
                size='sm'
                onClick={handleCreate}
                disabled={createMutation.isPending}
              >
                <Plus className='mr-1.5 size-3.5' />
                {createMutation.isPending
                  ? t('Creating...')
                  : t('Create token')}
              </Button>
            </div>
            <div className='space-y-1.5'>
              <Label>{t('Allowed protocols')}</Label>
              <div className='flex flex-wrap gap-4'>
                {availableProtocols.map((protocol) => (
                  <label
                    key={protocol}
                    className='flex items-center gap-2 text-sm'
                  >
                    <Checkbox
                      checked={effectiveSelected.includes(protocol)}
                      onCheckedChange={(checked) =>
                        toggleProtocol(protocol, Boolean(checked))
                      }
                    />
                    <span className='font-mono text-xs'>{protocol}</span>
                  </label>
                ))}
              </div>
              <p className='text-muted-foreground text-xs'>
                {t(
                  'Tokens can only use protocols allowed by the subscription.'
                )}
              </p>
            </div>
            {formError ? (
              <p className='text-destructive text-xs'>{t(formError)}</p>
            ) : null}
          </div>
        ) : (
          <p className='text-muted-foreground text-sm'>
            {t(
              'An active {{name}} subscription is required before creating tokens.',
              { name: displayName }
            )}
          </p>
        )}

        {tokenList}
      </CardContent>
    </Card>
  )
}
