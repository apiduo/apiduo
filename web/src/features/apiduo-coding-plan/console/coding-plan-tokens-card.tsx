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
import {
  Check,
  Copy,
  Edit,
  KeyRound,
  Plus,
  Power,
  PowerOff,
  Search,
  Trash2,
} from 'lucide-react'
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { DataTableRowActionMenu } from '@/components/data-table/core/row-action-menu'
import { DateTimePicker } from '@/components/datetime-picker'
import { Dialog } from '@/components/dialog'
import { Button, buttonVariants } from '@/components/ui/button'
import {
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuShortcut,
} from '@/components/ui/dropdown-menu'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { useMediaQuery } from '@/hooks'
import { copyToClipboard } from '@/lib/copy-to-clipboard'
import { formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { cn } from '@/lib/utils'
import { useSystemConfigStore } from '@/stores/system-config-store'

import {
  CODING_PLAN_SEATS_QUERY_KEY,
  getCodingPlanSeats,
  CODING_PLAN_TOKENS_QUERY_KEY,
  createCodingPlanToken,
  getCodingPlanTokens,
  revokeCodingPlanToken,
  updateCodingPlanToken,
} from '../api'
import type { CodingPlanTab } from '../lib/console-tab'
import { useCodingPlanDisplayName } from '../lib/display-name'
import {
  resolveSitePoolKind,
  sitePoolKindShortTag,
  sortSitePoolsByDeductionOrder,
} from '../lib/credit-pools'
import { tokenStatusLabelKey, groupName } from '../lib/groups'
import { invalidateCodingPlanGroupQueries } from '../lib/invalidate-readers'
import { useCodingPublicOrigin, useCodingSurface } from '../lib/surface'
import { buildWorkBuddyDeepLink } from '../lib/workbuddy-deeplink'
import type {
  CodingPlanCurrentSubscription,
  CodingPlanToken,
  CodingPlanTokenCreatePayload,
} from '../types'
import { PlanStatusBadge } from './coding-plan-groups'

const TOKEN_STATUS_FILTERS = [
  'active',
  'suspended',
  'revoked',
  'expired',
] as const

const NO_TOKENS: CodingPlanToken[] = []

function isTerminalToken(status: string): boolean {
  return status === 'revoked' || status === 'expired'
}

function formatShortDate(timestamp: number): string {
  return formatTimestampToDate(timestamp).slice(0, 16)
}

function TokenPrefixCell(props: {
  token: CodingPlanToken
  copied: boolean
  onCopy: (token: CodingPlanToken) => void
}) {
  const { t } = useTranslation()
  const { token, copied } = props
  return (
    <div className='flex min-w-0 items-center gap-1'>
      <Popover>
        <PopoverTrigger
          render={
            <button
              type='button'
              className='cs-token-prefix hover:bg-secondary max-w-full cursor-pointer truncate transition-colors'
              aria-label={`${t('Token prefix')}: ${token.token_prefix}`}
            />
          }
        >
          <span className='truncate'>{`${token.token_prefix}…`}</span>
        </PopoverTrigger>
        <PopoverContent
          align='start'
          className='w-auto max-w-[min(90vw,24rem)]'
        >
          <div className='space-y-2'>
            <p className='text-muted-foreground text-xs'>{t('Token prefix')}</p>
            <code className='bg-muted/50 block rounded-md border px-3 py-2 font-mono text-xs break-all'>
              {token.token_prefix}
            </code>
            <p className='text-muted-foreground text-xs'>
              {t(
                'The full token is shown only once at creation and cannot be retrieved again.'
              )}
            </p>
          </div>
        </PopoverContent>
      </Popover>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              type='button'
              variant='ghost'
              size='icon-sm'
              className='shrink-0'
              aria-label={t('Copy prefix')}
              onClick={() => props.onCopy(token)}
            />
          }
        >
          {copied ? (
            <Check className='size-3.5 text-green-600' aria-hidden='true' />
          ) : (
            <Copy className='size-3.5' aria-hidden='true' />
          )}
        </TooltipTrigger>
        <TooltipContent>
          {copied ? t('Copied!') : t('Copy prefix')}
        </TooltipContent>
      </Tooltip>
    </div>
  )
}

function TokenProtocolsCell(props: { protocols: string[] }) {
  const { t } = useTranslation()
  const { protocols } = props
  if (protocols.length === 0) {
    return <span className='text-muted-foreground text-xs'>—</span>
  }
  const label =
    protocols.length === 3
      ? t('All protocols')
      : t('{{count}} protocols', { count: protocols.length })
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <button
            type='button'
            className='cs-tag max-w-full cursor-default truncate'
            aria-label={`${t('Protocols')}: ${protocols.join(', ')}`}
          />
        }
      >
        {label}
      </TooltipTrigger>
      <TooltipContent>
        <div className='space-y-0.5 font-mono text-xs'>
          {protocols.map((protocol) => (
            <div key={protocol}>{protocol}</div>
          ))}
        </div>
      </TooltipContent>
    </Tooltip>
  )
}

function TokenActions(props: {
  token: CodingPlanToken
  busy: boolean
  onConnectWorkBuddy: (token: CodingPlanToken) => void
  onToggleStatus: (token: CodingPlanToken) => void
  onEdit: (token: CodingPlanToken) => void
  onCopyPrefix: (token: CodingPlanToken) => void
  onRevoke: (token: CodingPlanToken) => void
}) {
  const { t } = useTranslation()
  const { token } = props
  if (isTerminalToken(token.status)) {
    return <span className='text-muted-foreground pr-2 text-xs'>—</span>
  }
  const suspended = token.status === 'suspended'
  const toggleLabel = suspended ? t('Resume') : t('Suspend')
  return (
    <div className='flex flex-wrap items-center justify-end gap-1 sm:flex-nowrap'>
      {token.status === 'active' && (
        <Button
          type='button'
          variant='outline'
          size='sm'
          className='cs-btn-ghost'
          disabled={props.busy}
          onClick={() => props.onConnectWorkBuddy(token)}
        >
          {t('Connect WorkBuddy')}
        </Button>
      )}
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              type='button'
              variant='ghost'
              size='icon-sm'
              disabled={props.busy}
              aria-label={toggleLabel}
              className={cn(
                suspended
                  ? 'text-emerald-600 hover:text-emerald-600'
                  : 'text-destructive hover:text-destructive'
              )}
              onClick={() => props.onToggleStatus(token)}
            />
          }
        >
          {suspended ? (
            <Power className='size-4' aria-hidden='true' />
          ) : (
            <PowerOff className='size-4' aria-hidden='true' />
          )}
        </TooltipTrigger>
        <TooltipContent>{toggleLabel}</TooltipContent>
      </Tooltip>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              type='button'
              variant='ghost'
              size='icon-sm'
              aria-label={t('Edit')}
              onClick={() => props.onEdit(token)}
            />
          }
        >
          <Edit className='size-4' aria-hidden='true' />
        </TooltipTrigger>
        <TooltipContent>{t('Edit')}</TooltipContent>
      </Tooltip>
      <DataTableRowActionMenu
        ariaLabel={t('Open menu')}
        contentClassName='w-44'
        modal={false}
      >
        <DropdownMenuItem onClick={() => props.onCopyPrefix(token)}>
          {t('Copy prefix')}
          <DropdownMenuShortcut>
            <Copy size={16} />
          </DropdownMenuShortcut>
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem
          className='text-destructive focus:text-destructive'
          onClick={() => props.onRevoke(token)}
        >
          {t('Revoke token')}
          <DropdownMenuShortcut>
            <Trash2 size={16} />
          </DropdownMenuShortcut>
        </DropdownMenuItem>
      </DataTableRowActionMenu>
    </div>
  )
}

export function CodingPlanTokensCard(props: {
  onOpenTab?: (tab: CodingPlanTab) => void
  subscriptions: CodingPlanCurrentSubscription[]
}) {
  const { t } = useTranslation()
  const displayName = useCodingPlanDisplayName()
  const publicOrigin = useCodingPublicOrigin()
  const gatewayBaseUrl = `${publicOrigin.replace(/\/+$/, '')}/v1`
  // 后台配置的深链模板覆盖（/api/status 下发）；空值回落内置默认口径。
  const workbuddyTemplate = useSystemConfigStore(
    (state) => state.config.codingPlanWorkBuddyLink
  )
  // 弹窗渲染在 body portal 里，不会继承控制台根节点的门面主题类，需要显式传入。
  const neon = useCodingSurface() === 'coding'
  const dialogClass = neon ? 'cs-surface cs-dialog' : undefined
  const isMobile = useMediaQuery('(max-width: 640px)')
  const { subscriptions } = props
  const queryClient = useQueryClient()
  const tokensQuery = useQuery({
    queryKey: CODING_PLAN_TOKENS_QUERY_KEY,
    queryFn: getCodingPlanTokens,
  })

  const [selectedSubscriptionId, setSelectedSubscriptionId] = useState<
    number | null
  >(null)
  const subscriptionsById = useMemo(
    () => new Map(subscriptions.map((sub) => [sub.user_subscription_id, sub])),
    [subscriptions]
  )
  const subscription =
    subscriptionsById.get(selectedSubscriptionId ?? 0) ??
    subscriptions[0] ??
    null

  const [search, setSearch] = useState('')
  const [statusFilter, setStatusFilter] = useState('all')
  const [subscriptionFilter, setSubscriptionFilter] = useState('all')
  const [copiedId, setCopiedId] = useState<number | null>(null)
  const copiedTimerRef = useRef<ReturnType<typeof setTimeout>>(undefined)
  useEffect(() => {
    return () => clearTimeout(copiedTimerRef.current)
  }, [])

  const [createOpen, setCreateOpen] = useState(false)
  const [seatFilter, setSeatFilter] = useState('all')
  const [seatId, setSeatId] = useState(0)
  const subscriptionId = subscription?.user_subscription_id ?? 0
  const team = (subscription?.coding_team_seats ?? 0) > 0
  const seatsQuery = useQuery({
    queryKey: [...CODING_PLAN_SEATS_QUERY_KEY, subscriptionId],
    queryFn: () => getCodingPlanSeats(subscriptionId),
    enabled: createOpen && team,
    staleTime: 0,
    meta: { errorToast: false, errorPage: false },
  })
  const availableSeats =
    seatsQuery.data?.seats.filter(
      (seat) =>
        seat.user_subscription_id === subscriptionId && seat.status === 'active'
    ) ?? []
  const seatsBlocked =
    team &&
    (seatsQuery.isError || seatsQuery.isFetching || !availableSeats.length)
  const [name, setName] = useState('')
  const [createExpiry, setCreateExpiry] = useState<Date | undefined>(undefined)
  const [revealed, setRevealed] = useState<CodingPlanToken | null>(null)
  const [sessionPlaintexts, setSessionPlaintexts] = useState<
    Record<number, string>
  >({})
  const [workbuddyLink, setWorkbuddyLink] = useState<{
    token: CodingPlanToken
    apiKey: string
  } | null>(null)
  const [workbuddyBlocked, setWorkbuddyBlocked] =
    useState<CodingPlanToken | null>(null)
  const [revokeTarget, setRevokeTarget] = useState<CodingPlanToken | null>(null)
  const [formError, setFormError] = useState<string | null>(null)

  const [editTarget, setEditTarget] = useState<CodingPlanToken | null>(null)
  const [editName, setEditName] = useState('')
  const [editExpiry, setEditExpiry] = useState<Date | undefined>(undefined)
  const [editError, setEditError] = useState<string | null>(null)
  // 令牌是否过期按打开页面时的时间判断，渲染期不读时钟。
  const [nowMs] = useState(() => Date.now())

  const refreshTokens = () => invalidateCodingPlanGroupQueries(queryClient)

  const createMutation = useMutation({
    // 创建结果含明文，移交组件后立即释放 mutation 缓存。
    gcTime: 0,
    // 协议不再让用户选：留空由服务端按订阅快照授予全部支持协议，创建更简单。
    mutationFn: (input: {
      name: string
      seatId?: number
      subscriptionId?: number
      expiresAt?: number
    }) => {
      const payload: CodingPlanTokenCreatePayload = { name: input.name }
      if (input.seatId) payload.seat_id = input.seatId
      if (input.subscriptionId) payload.subscription_id = input.subscriptionId
      if (input.expiresAt) payload.expires_at = input.expiresAt
      return createCodingPlanToken(payload)
    },
    onSuccess: (token) => {
      setName('')
      setCreateExpiry(undefined)
      setFormError(null)
      setCreateOpen(false)
      setRevealed(token)
      const plaintext = token.plaintext
      if (plaintext) {
        setSessionPlaintexts((current) => ({
          ...current,
          [token.id]: plaintext,
        }))
      }
      createMutation.reset()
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

  const editMutation = useMutation({
    mutationFn: (variables: {
      id: number
      payload: { name: string; expires_at: number }
    }) => updateCodingPlanToken(variables.id, variables.payload),
    onSuccess: () => {
      setEditTarget(null)
      setEditError(null)
      void refreshTokens()
      toast.success(t('Coding Plan token updated'))
    },
    onError: (error) => handleServerError(error, t('Failed to update token')),
  })

  const revokeMutation = useMutation({
    mutationFn: (id: number) => revokeCodingPlanToken(id),
    onSuccess: (revoked) => {
      if (revealed?.id === revoked.id) setRevealed(null)
      setSessionPlaintexts((current) => {
        if (!current[revoked.id]) return current
        const next = { ...current }
        delete next[revoked.id]
        return next
      })
      setWorkbuddyLink((current) =>
        current?.token.id === revoked.id ? null : current
      )
      setWorkbuddyBlocked((current) =>
        current?.id === revoked.id ? null : current
      )
      setRevokeTarget(null)
      void refreshTokens()
      toast.success(t('Coding Plan token revoked'))
    },
    onError: (error) => {
      setRevokeTarget(null)
      handleServerError(error, t('Failed to revoke token'))
    },
  })

  const tokens = tokensQuery.data ?? NO_TOKENS

  const groups = new Map<number, string>()
  for (const token of tokens) {
    if (token.seat_id && token.seat_id > 0) {
      groups.set(token.seat_id, groupName(token))
    }
  }
  const showGroups =
    groups.size > 0 ||
    subscriptions.some((sub) => (sub.coding_team_seats ?? 0) > 0)

  const subscriptionText = (id: number) => {
    const sub = subscriptionsById.get(id)
    return sub ? `${sub.plan_title || displayName} · #${id}` : `#${id}`
  }

  const subscriptionOptions = useMemo(() => {
    const ids = new Set(tokens.map((token) => token.user_subscription_id))
    return Array.from(ids, (id) => {
      const sub = subscriptionsById.get(id)
      return {
        value: String(id),
        label: sub ? `${sub.plan_title || displayName} · #${id}` : `#${id}`,
      }
    })
  }, [tokens, subscriptionsById, displayName])

  const filteredTokens = useMemo(() => {
    const keyword = search.trim().toLowerCase()
    return tokens.filter((token) => {
      if (seatFilter !== 'all' && token.seat_id !== Number(seatFilter)) {
        return false
      }
      if (statusFilter !== 'all' && token.status !== statusFilter) return false
      if (
        subscriptionFilter !== 'all' &&
        String(token.user_subscription_id) !== subscriptionFilter
      ) {
        return false
      }
      if (!keyword) return true
      return (
        token.name.toLowerCase().includes(keyword) ||
        token.token_prefix.toLowerCase().includes(keyword)
      )
    })
  }, [tokens, search, statusFilter, subscriptionFilter, seatFilter])

  const filtersActive =
    seatFilter !== 'all' ||
    search.trim() !== '' ||
    statusFilter !== 'all' ||
    subscriptionFilter !== 'all'

  const resetFilters = () => {
    setSeatFilter('all')
    setSearch('')
    setStatusFilter('all')
    setSubscriptionFilter('all')
  }

  const openCreateDialog = () => {
    setSeatId(0)
    setName('')
    setCreateExpiry(undefined)
    setFormError(null)
    setCreateOpen(true)
  }

  const handleCreate = () => {
    if (!subscription || seatsBlocked) return
    if (team && !availableSeats.some((seat) => seat.id === seatId)) {
      setFormError('Please select a key group')
      return
    }
    const trimmed = name.trim()
    if (!trimmed) {
      setFormError('Coding Plan token name cannot be empty')
      return
    }
    if ([...trimmed].length > 64) {
      setFormError('Coding Plan token name must be 64 characters or fewer')
      return
    }
    let expiresAt: number | undefined
    if (createExpiry) {
      expiresAt = Math.floor(createExpiry.getTime() / 1000)
      if (expiresAt <= Math.floor(Date.now() / 1000)) {
        setFormError('Coding Plan token expiration must be in the future')
        return
      }
    }
    setFormError(null)
    createMutation.mutate({
      name: trimmed,
      subscriptionId,
      seatId: team ? seatId : undefined,
      expiresAt,
    })
  }

  const openEditDialog = (token: CodingPlanToken) => {
    setEditTarget(token)
    setEditName(token.name)
    setEditExpiry(
      token.expires_at > 0 ? new Date(token.expires_at * 1000) : undefined
    )
    setEditError(null)
  }

  const handleEditSubmit = () => {
    if (!editTarget) return
    const trimmed = editName.trim()
    if (!trimmed) {
      setEditError('Coding Plan token name cannot be empty')
      return
    }
    if ([...trimmed].length > 64) {
      setEditError('Coding Plan token name must be 64 characters or fewer')
      return
    }
    const expiresAt = editExpiry ? Math.floor(editExpiry.getTime() / 1000) : 0
    if (expiresAt > 0 && expiresAt <= Math.floor(Date.now() / 1000)) {
      setEditError('Coding Plan token expiration must be in the future')
      return
    }
    setEditError(null)
    editMutation.mutate({
      id: editTarget.id,
      payload: { name: trimmed, expires_at: expiresAt },
    })
  }

  const handleCopyPrefix = async (token: CodingPlanToken) => {
    const ok = await copyToClipboard(token.token_prefix)
    if (!ok) {
      toast.error(t('Copy failed'))
      return
    }
    setCopiedId(token.id)
    clearTimeout(copiedTimerRef.current)
    copiedTimerRef.current = setTimeout(() => setCopiedId(null), 2000)
    toast.success(t('Copied to clipboard'))
  }

  const handleToggleStatus = (token: CodingPlanToken) => {
    statusMutation.mutate({
      id: token.id,
      status: token.status === 'suspended' ? 'active' : 'suspended',
    })
  }

  const handleCopy = async (value: string | undefined) => {
    if (!value) return
    const ok = await copyToClipboard(value)
    if (ok) toast.success(t('Copied to clipboard'))
    else toast.error(t('Copy failed'))
  }

  const handleConnectWorkBuddy = (token: CodingPlanToken) => {
    const apiKey = sessionPlaintexts[token.id]
    if (apiKey) setWorkbuddyLink({ token, apiKey })
    else setWorkbuddyBlocked(token)
  }

  const closeTokenDialog = () => {
    setRevealed(null)
    setWorkbuddyLink(null)
    setWorkbuddyBlocked(null)
  }

  const workbuddyToken = workbuddyLink?.token ?? workbuddyBlocked
  const apiKey = revealed?.plaintext ?? workbuddyLink?.apiKey
  const link = apiKey
    ? buildWorkBuddyDeepLink({
        gatewayBaseUrl,
        apiKey,
        template: workbuddyTemplate,
      })
    : null

  const pendingStatusId = statusMutation.isPending
    ? statusMutation.variables?.id
    : undefined

  const renderActions = (token: CodingPlanToken) => (
    <TokenActions
      token={token}
      busy={pendingStatusId === token.id}
      onConnectWorkBuddy={handleConnectWorkBuddy}
      onToggleStatus={handleToggleStatus}
      onEdit={openEditDialog}
      onCopyPrefix={(target) => void handleCopyPrefix(target)}
      onRevoke={setRevokeTarget}
    />
  )

  const renderExpiry = (token: CodingPlanToken) => {
    if (token.expires_at <= 0) {
      return (
        <span className='text-muted-foreground text-[11.5px]'>
          {t('Follows subscription')}
        </span>
      )
    }
    const expired = token.expires_at * 1000 <= nowMs
    return (
      <span
        className={cn(
          'font-mono text-[11.5px] whitespace-nowrap',
          expired ? 'text-destructive' : 'text-muted-foreground'
        )}
      >
        {formatShortDate(token.expires_at)}
      </span>
    )
  }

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
        <span className='mb-1 flex size-10 items-center justify-center rounded-full border'>
          <KeyRound className='size-5' aria-hidden='true' />
        </span>
        <p className='text-foreground text-sm font-medium'>
          {t('No {{name}} tokens yet.', { name: displayName })}
        </p>
        <p className='max-w-sm text-xs'>
          {t('Create a dedicated token to connect your coding tools.')}
        </p>
      </div>
    )
  } else {
    let listBody: ReactNode
    if (filteredTokens.length === 0) {
      listBody = (
        <div className='cs-token-empty'>
          <p className='text-foreground text-sm font-medium'>
            {t('No tokens match')}
          </p>
          <p className='max-w-sm text-xs'>
            {t('Try a different search or status filter.')}
          </p>
          <Button
            type='button'
            size='sm'
            variant='outline'
            className='cs-btn-ghost mt-2'
            onClick={resetFilters}
          >
            {t('Clear filters')}
          </Button>
        </div>
      )
    } else if (isMobile) {
      listBody = (
        <div className='flex flex-col gap-3'>
          {filteredTokens.map((token) => {
            const sub = subscriptionsById.get(token.user_subscription_id)
            return (
              <div
                key={token.id}
                className={cn(
                  'min-w-0 rounded-xl border p-3',
                  isTerminalToken(token.status) && 'opacity-70'
                )}
              >
                <div className='flex items-start justify-between gap-2'>
                  <div className='min-w-0'>
                    <div className='truncate text-sm font-medium'>
                      {token.name}
                    </div>
                    <div className='text-muted-foreground mt-0.5 text-[11px]'>
                      {t('Created')}: {formatShortDate(token.created_at)}
                    </div>
                  </div>
                  <PlanStatusBadge status={token.status} />
                </div>
                <div className='mt-2 flex min-w-0 items-center'>
                  <TokenPrefixCell
                    token={token}
                    copied={copiedId === token.id}
                    onCopy={(target) => void handleCopyPrefix(target)}
                  />
                </div>
                <dl className='mt-2 grid grid-cols-2 gap-x-3 gap-y-1.5 text-[11.5px]'>
                  {showGroups && (
                    <div className='min-w-0'>
                      <dt className='text-muted-foreground'>
                        {t('Key group')}
                      </dt>
                      <dd className='truncate'>{groupName(token)}</dd>
                    </div>
                  )}
                  <div className='min-w-0'>
                    <dt className='text-muted-foreground'>
                      {t('Subscription')}
                    </dt>
                    <dd className='truncate'>
                      {sub
                        ? `${sub.plan_title || displayName} · #${token.user_subscription_id}`
                        : `#${token.user_subscription_id}`}
                    </dd>
                  </div>
                  <div className='min-w-0'>
                    <dt className='text-muted-foreground'>{t('Last used')}</dt>
                    <dd className='font-mono'>
                      {token.last_used_at
                        ? formatShortDate(token.last_used_at)
                        : t('Never used')}
                    </dd>
                  </div>
                  <div className='min-w-0'>
                    <dt className='text-muted-foreground'>{t('Expires')}</dt>
                    <dd>{renderExpiry(token)}</dd>
                  </div>
                  <div className='min-w-0'>
                    <dt className='text-muted-foreground'>{t('Protocols')}</dt>
                    <dd>
                      <TokenProtocolsCell protocols={token.protocols} />
                    </dd>
                  </div>
                </dl>
                {!isTerminalToken(token.status) && (
                  <div className='mt-2 flex justify-end border-t pt-2'>
                    {renderActions(token)}
                  </div>
                )}
              </div>
            )
          })}
        </div>
      )
    } else {
      listBody = (
        <div className='cs-table-wrap'>
          <Table withContainer={false}>
            <TableHeader>
              <TableRow>
                <TableHead className='pl-4'>{t('Name')}</TableHead>
                <TableHead>{t('Status')}</TableHead>
                <TableHead>{t('Token')}</TableHead>
                <TableHead>{t('Subscription')}</TableHead>
                {showGroups && <TableHead>{t('Key group')}</TableHead>}
                <TableHead>{t('Protocols')}</TableHead>
                <TableHead>{t('Last used')}</TableHead>
                <TableHead>{t('Expires')}</TableHead>
                <TableHead className='pr-4 text-right'>
                  {t('Actions')}
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {filteredTokens.map((token) => {
                const sub = subscriptionsById.get(token.user_subscription_id)
                return (
                  <TableRow
                    key={token.id}
                    className={cn(
                      isTerminalToken(token.status) && 'opacity-70'
                    )}
                  >
                    <TableCell className='pl-4 whitespace-normal'>
                      <div className='max-w-44 truncate text-[13px] font-medium'>
                        {token.name}
                      </div>
                      <div className='text-muted-foreground mt-0.5 text-[11px]'>
                        {t('Created')}: {formatShortDate(token.created_at)}
                      </div>
                    </TableCell>
                    <TableCell>
                      <PlanStatusBadge status={token.status} />
                    </TableCell>
                    <TableCell>
                      <TokenPrefixCell
                        token={token}
                        copied={copiedId === token.id}
                        onCopy={(target) => void handleCopyPrefix(target)}
                      />
                    </TableCell>
                    <TableCell className='whitespace-normal'>
                      {sub ? (
                        <>
                          <div className='max-w-40 truncate text-[12.5px]'>
                            {sub.plan_title || displayName}
                          </div>
                          <div className='text-muted-foreground mt-0.5 text-[11px]'>
                            #{token.user_subscription_id}
                          </div>
                        </>
                      ) : (
                        <span className='text-muted-foreground text-xs'>
                          #{token.user_subscription_id}
                        </span>
                      )}
                    </TableCell>
                    {showGroups && (
                      <TableCell className='max-w-44 truncate'>
                        {groupName(token)}
                      </TableCell>
                    )}
                    <TableCell className='whitespace-normal'>
                      <TokenProtocolsCell protocols={token.protocols} />
                    </TableCell>
                    <TableCell className='text-muted-foreground font-mono text-[11.5px] whitespace-nowrap'>
                      {token.last_used_at
                        ? formatShortDate(token.last_used_at)
                        : t('Never used')}
                    </TableCell>
                    <TableCell className='whitespace-nowrap'>
                      {renderExpiry(token)}
                    </TableCell>
                    <TableCell className='pr-4 text-right'>
                      {renderActions(token)}
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
        </div>
      )
    }

    tokenList = (
      <>
        <div className='flex flex-wrap items-center gap-2'>
          <div className='relative w-full min-w-0 sm:w-64'>
            <Search
              className='text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2'
              aria-hidden='true'
            />
            <Input
              value={search}
              onChange={(event) => setSearch(event.target.value)}
              placeholder={t('Search tokens by name or prefix...')}
              aria-label={t('Search tokens')}
              className='pl-8'
            />
          </div>
          <NativeSelect
            aria-label={t('Status')}
            value={statusFilter}
            onChange={(event) => setStatusFilter(event.target.value)}
            className='w-full sm:w-36'
          >
            <NativeSelectOption value='all'>
              {t('All statuses')}
            </NativeSelectOption>
            {TOKEN_STATUS_FILTERS.map((status) => (
              <NativeSelectOption key={status} value={status}>
                {t(tokenStatusLabelKey(status))}
              </NativeSelectOption>
            ))}
          </NativeSelect>
          {subscriptionOptions.length > 1 ? (
            <NativeSelect
              aria-label={t('Subscription')}
              value={subscriptionFilter}
              onChange={(event) => setSubscriptionFilter(event.target.value)}
              className='w-full sm:w-48'
            >
              <NativeSelectOption value='all'>
                {t('All subscriptions')}
              </NativeSelectOption>
              {subscriptionOptions.map((option) => (
                <NativeSelectOption key={option.value} value={option.value}>
                  {option.label}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          ) : null}
          {showGroups && (
            <NativeSelect
              aria-label={t('Key group')}
              className='w-full sm:w-48'
              value={seatFilter}
              onChange={(e) => setSeatFilter(e.target.value)}
            >
              <NativeSelectOption value='all'>
                {t('All groups')}
              </NativeSelectOption>
              {Array.from(groups, ([id, label]) => (
                <NativeSelectOption key={id} value={id}>
                  {label}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          )}
          {filtersActive ? (
            <Button
              type='button'
              size='sm'
              variant='outline'
              className='cs-btn-ghost'
              onClick={resetFilters}
            >
              {t('Reset')}
            </Button>
          ) : null}
        </div>
        {listBody}
      </>
    )
  }

  return (
    <TooltipProvider delay={200}>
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
          if (!open) {
            setFormError(null)
            setCreateExpiry(undefined)
          }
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
              disabled={
                createMutation.isPending || !subscription || seatsBlocked
              }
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
                {subscriptions.some((s) => s.pool_kind) ? (
                  <p className='text-muted-foreground text-xs'>
                    {t('Credit-site pools are shared by this key: requests draw from monthly pool first, then annual pool, then top-up pool, regardless of the entry pool selected here.')}
                  </p>
                ) : null}
                <NativeSelect
                  id='coding-plan-token-subscription'
                  disabled={createMutation.isPending}
                  className='w-full'
                  value={String(subscription.user_subscription_id)}
                  onChange={(event) => {
                    setSelectedSubscriptionId(Number(event.target.value))
                    setSeatId(0)
                    setFormError(null)
                  }}
                >
                  {sortSitePoolsByDeductionOrder(subscriptions).map((item) => (
                    <NativeSelectOption
                      key={item.user_subscription_id}
                      value={String(item.user_subscription_id)}
                    >
                      {item.pool_kind
                        ? `${sitePoolKindShortTag(resolveSitePoolKind(item), t)} · ${item.plan_title || displayName} · #${item.user_subscription_id}`
                        : `${item.plan_title || displayName} · #${item.user_subscription_id}`}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
              </div>
            )}
            {team && (
              <div className='space-y-1.5'>
                <Label htmlFor='coding-plan-token-group'>
                  {t('Key group')}
                </Label>
                <NativeSelect
                  required
                  id='coding-plan-token-group'
                  className='w-full'
                  value={seatId}
                  disabled={seatsBlocked || createMutation.isPending}
                  onChange={(e) => {
                    setSeatId(Number(e.target.value))
                    setFormError(null)
                  }}
                >
                  <NativeSelectOption value={0}>
                    {t('Select a group')}
                  </NativeSelectOption>
                  {availableSeats.map((seat) => (
                    <NativeSelectOption key={seat.id} value={seat.id}>
                      {seat.name}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
                {seatsQuery.isLoading && (
                  <p className='text-muted-foreground text-xs'>
                    {t('Loading...')}
                  </p>
                )}
                {seatsQuery.isError && (
                  <p role='alert' className='text-destructive text-xs'>
                    {t('Failed to load key groups')}{' '}
                    <Button
                      size='sm'
                      variant='ghost'
                      onClick={() => void seatsQuery.refetch()}
                    >
                      {t('Retry')}
                    </Button>
                  </p>
                )}
                {seatsQuery.isSuccess &&
                  !seatsQuery.isFetching &&
                  !availableSeats.length && (
                    <div className='flex flex-wrap items-center gap-2 text-xs'>
                      {t('Create a group on the Key groups page first.')}
                      <Button
                        variant='outline'
                        size='sm'
                        onClick={() => {
                          setCreateOpen(false)
                          props.onOpenTab?.('team')
                        }}
                      >
                        {t('Go to key groups')}
                      </Button>
                    </div>
                  )}
              </div>
            )}
            <div className='space-y-1.5'>
              <Label htmlFor='coding-plan-token-name'>{t('Token name')}</Label>
              <Input
                id='coding-plan-token-name'
                maxLength={64}
                placeholder={t('e.g. Laptop')}
                value={name}
                onChange={(event) => setName(event.target.value)}
              />
            </div>
            <div className='space-y-1.5'>
              <Label>{t('Expires')}</Label>
              <DateTimePicker
                value={createExpiry}
                onChange={setCreateExpiry}
                placeholder={t('Follows subscription')}
              />
              <p className='text-muted-foreground text-xs'>
                {t('Leave empty to follow the subscription expiry.')}
              </p>
            </div>
            {formError ? (
              <p className='text-destructive text-xs'>{t(formError)}</p>
            ) : null}
          </div>
        ) : null}
      </Dialog>

      <Dialog
        open={!!editTarget}
        onOpenChange={(open) => {
          if (editMutation.isPending) return
          if (!open) {
            setEditTarget(null)
            setEditError(null)
          }
        }}
        title={t('Edit token')}
        description={
          editTarget
            ? `${t('Token prefix')}: ${editTarget.token_prefix}…`
            : undefined
        }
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
              disabled={editMutation.isPending}
              onClick={() => setEditTarget(null)}
            >
              {t('Cancel')}
            </Button>
            <Button
              type='button'
              className={neon ? 'cs-btn-glow' : undefined}
              onClick={handleEditSubmit}
              disabled={editMutation.isPending}
            >
              {editMutation.isPending ? t('Saving...') : t('Save')}
            </Button>
          </>
        }
      >
        {editTarget ? (
          <div className='space-y-4'>
            <div className='space-y-1.5'>
              <Label htmlFor='coding-plan-token-edit-name'>
                {t('Token name')}
              </Label>
              <Input
                id='coding-plan-token-edit-name'
                maxLength={64}
                placeholder={t('e.g. Laptop')}
                value={editName}
                onChange={(event) => setEditName(event.target.value)}
              />
            </div>
            <div className='space-y-1.5'>
              <Label>{t('Expires')}</Label>
              <DateTimePicker
                value={editExpiry}
                onChange={setEditExpiry}
                placeholder={t('Follows subscription')}
              />
              <p className='text-muted-foreground text-xs'>
                {t('Leave empty to follow the subscription expiry.')}
              </p>
            </div>
            <p className='text-muted-foreground text-xs'>
              {t('Subscription')}:{' '}
              {subscriptionText(editTarget.user_subscription_id)}
            </p>
            {editError ? (
              <p className='text-destructive text-xs'>{t(editError)}</p>
            ) : null}
          </div>
        ) : null}
      </Dialog>

      <Dialog
        open={!!revealed || !!workbuddyToken}
        onOpenChange={(open) => {
          if (!open) closeTokenDialog()
        }}
        title={
          workbuddyToken
            ? t('Connect WorkBuddy')
            : t('Copy this token now. It will not be shown again.')
        }
        description={
          workbuddyToken
            ? `${workbuddyToken.name} · ${workbuddyToken.token_prefix}…`
            : revealed && `${t('Token name')}: ${revealed.name}`
        }
        contentClassName={
          neon ? 'cs-surface cs-dialog sm:max-w-lg' : 'sm:max-w-lg'
        }
        bodyClassName='flex flex-col gap-4'
        footer={
          workbuddyBlocked ? (
            <>
              <Button
                type='button'
                variant='outline'
                className={neon ? 'cs-btn-ghost' : undefined}
                onClick={closeTokenDialog}
              >
                {t('Cancel')}
              </Button>
              <Button
                type='button'
                className={neon ? 'cs-btn-glow' : undefined}
                disabled={!subscription}
                onClick={() => {
                  closeTokenDialog()
                  openCreateDialog()
                }}
              >
                {t('Create token and connect')}
              </Button>
            </>
          ) : (
            <>
              {link && (
                <Button
                  type='button'
                  variant='outline'
                  className={neon ? 'cs-btn-ghost' : undefined}
                  data-testid='workbuddy-copy-link'
                  disabled={link.overLimit}
                  onClick={() => void handleCopy(link.url)}
                >
                  {t('Copy deep link')}
                </Button>
              )}
              <Button
                type='button'
                className={neon ? 'cs-btn-glow' : undefined}
                onClick={closeTokenDialog}
              >
                {t('Done')}
              </Button>
            </>
          )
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
              onClick={() => void handleCopy(revealed.plaintext)}
            >
              <Copy className='size-3.5' aria-hidden />
              {t('Copy')}
            </Button>
          </div>
        ) : null}
        {workbuddyBlocked && (
          <p className='text-sm'>
            {t(
              'The plaintext token is only shown once at creation. Create a new token to build a WorkBuddy link that contains the key.'
            )}
          </p>
        )}
        {link && (
          <div className='flex flex-col items-start gap-2'>
            {link.overLimit ? (
              <p role='alert' className='text-destructive text-sm'>
                {link.overLimitReason === 'url'
                  ? t('The deep link exceeds the 16384 character limit.')
                  : t('The prompt exceeds the 8000 character limit.')}
              </p>
            ) : (
              <a
                data-testid='workbuddy-deeplink'
                href={link.url}
                rel='noreferrer'
                className={buttonVariants({ size: 'sm' })}
              >
                {t('Open in WorkBuddy')}
              </a>
            )}
            <p className='text-destructive text-xs'>
              {t('The link contains your plaintext token. Do not forward it.')}
            </p>
            <p className='text-muted-foreground text-xs'>
              {t(
                'The link only works when the WorkBuddy desktop app is installed.'
              )}
            </p>
          </div>
        )}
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
    </TooltipProvider>
  )
}
