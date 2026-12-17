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
import { useMemo, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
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
import { useCodingSurface } from '../lib/surface'
import type { CodingPlanCurrentSubscription, CodingPlanToken } from '../types'

function statusClass(status: string): string {
  switch (status) {
    case 'active':
      return 'cs-status cs-status--active'
    case 'suspended':
      return 'cs-status cs-status--suspended'
    case 'revoked':
    case 'expired':
      return 'cs-status cs-status--revoked'
    default:
      return 'cs-status'
  }
}

export function CodingPlanTokensCard(props: {
  subscriptions: CodingPlanCurrentSubscription[]
}) {
  const { t } = useTranslation()
  const displayName = useCodingPlanDisplayName()
  // 弹窗渲染在 body portal 里，不会继承控制台根节点的门面主题类，需要显式传入。
  const neon = useCodingSurface() === 'coding'
  const dialogClass = neon ? 'cs-surface cs-dialog' : undefined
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

  const [createOpen, setCreateOpen] = useState(false)
  const [name, setName] = useState('')
  const [revealed, setRevealed] = useState<CodingPlanToken | null>(null)
  const [revokeTarget, setRevokeTarget] = useState<CodingPlanToken | null>(
    null
  )
  const [formError, setFormError] = useState<string | null>(null)

  const refreshTokens = () =>
    queryClient.invalidateQueries({ queryKey: CODING_PLAN_TOKENS_QUERY_KEY })

  const createMutation = useMutation({
    // 协议不再让用户选：留空由服务端按订阅快照授予全部支持协议，创建更简单。
    mutationFn: () =>
      createCodingPlanToken({
        name: name.trim(),
        subscription_id: subscription?.user_subscription_id,
      }),
    onSuccess: (token) => {
      setName('')
      setFormError(null)
      setCreateOpen(false)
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
    onSuccess: (revoked) => {
      if (revealed?.id === revoked.id) setRevealed(null)
      setRevokeTarget(null)
      void refreshTokens()
      toast.success(t('Coding Plan token revoked'))
    },
    onError: (error) => {
      setRevokeTarget(null)
      handleServerError(error, t('Failed to revoke token'))
    },
  })

  const openCreateDialog = () => {
    setName('')
    setFormError(null)
    setCreateOpen(true)
  }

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
          className='cs-btn-ghost'
          onClick={() => void tokensQuery.refetch()}
        >
          {t('Retry')}
        </Button>
      </div>
    )
  } else if (tokens.length === 0) {
    tokenList = (
      <div className='cs-token-empty'>
        <p>{t('No {{name}} tokens yet.', { name: displayName })}</p>
      </div>
    )
  } else {
    tokenList = (
      <div className='cs-table-wrap'>
        <Table withContainer={false}>
          <TableHeader>
            <TableRow>
              <TableHead className='pl-4'>{t('Name')}</TableHead>
              <TableHead>{t('Token')}</TableHead>
              <TableHead>{t('Status')}</TableHead>
              <TableHead>{t('Protocols')}</TableHead>
              <TableHead>{t('Last used')}</TableHead>
              <TableHead className='pr-4 text-right'>
                {t('Actions')}
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {tokens.map((token) => {
              const terminal =
                token.status === 'revoked' || token.status === 'expired'
              return (
                <TableRow key={token.id}>
                  <TableCell className='pl-4 whitespace-normal'>
                    <div className='max-w-44 truncate text-[13px] font-medium'>
                      {token.name}
                    </div>
                    <div className='text-muted-foreground mt-0.5 text-[11px]'>
                      {t('Created')}:{' '}
                      {formatTimestampToDate(token.created_at).slice(0, 16)}
                    </div>
                  </TableCell>
                  <TableCell>
                    <code className='cs-token-prefix'>
                      {`${token.token_prefix}…`}
                    </code>
                  </TableCell>
                  <TableCell>
                    <span className={statusClass(token.status)}>
                      {t(token.status)}
                    </span>
                  </TableCell>
                  <TableCell className='whitespace-normal'>
                    <div className='cs-tags max-w-40'>
                      {token.protocols.length > 0 ? (
                        token.protocols.map((protocol) => (
                          <code key={protocol} className='cs-tag'>
                            {protocol}
                          </code>
                        ))
                      ) : (
                        <span className='text-muted-foreground text-xs'>—</span>
                      )}
                    </div>
                  </TableCell>
                  <TableCell className='text-muted-foreground font-mono text-[11.5px] whitespace-nowrap'>
                    {token.last_used_at
                      ? formatTimestampToDate(token.last_used_at).slice(0, 16)
                      : t('Never used')}
                  </TableCell>
                  <TableCell className='pr-4 text-right'>
                    {terminal ? (
                      <span className='text-muted-foreground text-xs'>—</span>
                    ) : (
                      <div className='flex justify-end gap-1.5'>
                        <Button
                          type='button'
                          size='sm'
                          variant='outline'
                          className='cs-btn-ghost'
                          disabled={statusMutation.isPending}
                          onClick={() =>
                            statusMutation.mutate({
                              id: token.id,
                              status:
                                token.status === 'suspended'
                                  ? 'active'
                                  : 'suspended',
                            })
                          }
                        >
                          {token.status === 'suspended'
                            ? t('Resume')
                            : t('Suspend')}
                        </Button>
                        <Button
                          type='button'
                          size='sm'
                          variant='outline'
                          className='cs-btn-danger'
                          disabled={revokeMutation.isPending}
                          onClick={() => setRevokeTarget(token)}
                        >
                          {t('Revoke')}
                        </Button>
                      </div>
                    )}
                  </TableCell>
                </TableRow>
              )
            })}
          </TableBody>
        </Table>
      </div>
    )
  }

  return (
    <>
      <section className='cs-panel'>
        <div className='cs-panel-head'>
          <div className='space-y-1'>
            <div className='cs-panel-title'>
              <span className='cs-panel-title-icon'>
                <KeyRound className='size-4' aria-hidden />
              </span>
              {t('Dedicated tokens')}
            </div>
            <div className='cs-panel-desc'>
              {t(
                'Create dedicated sk-coding tokens bound to this subscription. The full token is shown only once.'
              )}
            </div>
          </div>
          {subscription ? (
            <Button
              type='button'
              size='sm'
              className='cs-btn-glow'
              onClick={openCreateDialog}
            >
              <Plus className='size-3.5' aria-hidden />
              {t('Create token')}
            </Button>
          ) : null}
        </div>
        <div className='cs-panel-body flex flex-col gap-4'>
          {!subscription ? (
            <div className='cs-token-notice'>
              {t(
                'An active {{name}} subscription is required before creating tokens.',
                { name: displayName }
              )}
            </div>
          ) : null}

          {tokenList}
        </div>
      </section>

      <Dialog
        open={createOpen}
        onOpenChange={(open) => {
          if (createMutation.isPending) return
          setCreateOpen(open)
          if (!open) setFormError(null)
        }}
        title={t('Create token')}
        contentClassName={
          neon ? 'cs-surface cs-dialog sm:max-w-md' : 'sm:max-w-md'
        }
        bodyClassName='space-y-4'
        footer={
          <>
            <Button
              type='button'
              variant='outline'
              className={neon ? 'cs-btn-ghost' : undefined}
              disabled={createMutation.isPending}
              onClick={() => setCreateOpen(false)}
            >
              {t('Cancel')}
            </Button>
            <Button
              type='button'
              className={neon ? 'cs-btn-glow' : undefined}
              onClick={handleCreate}
              disabled={createMutation.isPending}
            >
              {createMutation.isPending ? t('Creating...') : t('Confirm')}
            </Button>
          </>
        }
      >
        {subscription ? (
          <div className='space-y-4'>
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
            <div className='space-y-1.5'>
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
            {formError ? (
              <p className='text-destructive text-xs'>{t(formError)}</p>
            ) : null}
          </div>
        ) : null}
      </Dialog>

      <Dialog
        open={!!revealed}
        onOpenChange={(open) => {
          if (!open) setRevealed(null)
        }}
        title={t('Copy this token now. It will not be shown again.')}
        description={
          revealed ? `${t('Token name')}: ${revealed.name}` : undefined
        }
        contentClassName={
          neon ? 'cs-surface cs-dialog sm:max-w-lg' : 'sm:max-w-lg'
        }
        footer={
          <Button
            type='button'
            className={neon ? 'cs-btn-glow' : undefined}
            onClick={() => setRevealed(null)}
          >
            {t('Done')}
          </Button>
        }
      >
        {revealed?.plaintext ? (
          <div className='flex min-w-0 items-center gap-2'>
            <code
              data-testid='coding-plan-token-plaintext'
              className={
                neon
                  ? 'cs-token-plaintext min-w-0 flex-1 overflow-x-auto'
                  : 'bg-muted min-w-0 flex-1 overflow-x-auto rounded-md border px-3 py-2.5 font-mono text-xs break-all'
              }
            >
              {revealed.plaintext}
            </code>
            <Button
              type='button'
              size='sm'
              variant='outline'
              className={neon ? 'cs-btn-ghost shrink-0' : 'shrink-0'}
              onClick={() => void handleCopy()}
            >
              <Copy className='size-3.5' aria-hidden />
              {t('Copy')}
            </Button>
          </div>
        ) : null}
      </Dialog>

      {revokeTarget ? (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open && !revokeMutation.isPending) setRevokeTarget(null)
          }}
          className={dialogClass}
          title={t('Revoke token')}
          desc={t(
            'New requests using this token are rejected immediately. This cannot be undone.'
          )}
          confirmText={t('Revoke')}
          destructive
          handleConfirm={() => revokeMutation.mutate(revokeTarget.id)}
          isLoading={revokeMutation.isPending}
        />
      ) : null}
    </>
  )
}
