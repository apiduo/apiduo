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
/* APIDUO:legacy-unmarked:BEGIN */
import {
  ArrowDown,
  ArrowDownToLine,
  ArrowRight,
  ArrowUp,
  Check,
  ChevronDown,
  ChevronRight,
  CircleDollarSign,
  Code2,
  Info,
  ListTree,
  // APIDUO:primary-endpoint:BEGIN
  Network,
  // APIDUO:primary-endpoint:END
  Plus,
  Send,
  Shuffle,
  Trash2,
  type LucideIcon,
} from 'lucide-react'
import { type ReactNode, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { JsonCodeEditor } from '@/components/json-code-editor'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
/* APIDUO:endpoint-autofill:BEGIN */
import { Checkbox } from '@/components/ui/checkbox'
/* APIDUO:endpoint-autofill:END */
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Combobox } from '@/components/ui/combobox'
import { Input } from '@/components/ui/input'
/* APIDUO:endpoint-autofill:BEGIN */
import { Label } from '@/components/ui/label'
/* APIDUO:endpoint-autofill:END */
import {
  Popover,
  PopoverContent,
  PopoverDescription,
  PopoverHeader,
  PopoverTitle,
  PopoverTrigger,
} from '@/components/ui/popover'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Separator } from '@/components/ui/separator'
import { Switch } from '@/components/ui/switch'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
// APIDUO:primary-endpoint:BEGIN
import { apiduoBlockMark } from '@/features/apiduo-marks/marks'
import { cn } from '@/lib/utils'

/* APIDUO:endpoint-autofill:BEGIN */
import { probeChannelEndpoints, probeDraftChannelEndpoints } from '../../api'
import {
  ADVANCED_CUSTOM_BALANCE_LABEL,
  ADVANCED_CUSTOM_BALANCE_PATH,
  ADVANCED_CUSTOM_AUTH_MODE_OPTIONS,
  ADVANCED_CUSTOM_CONVERTER_OPTIONS,
  ADVANCED_CUSTOM_INCOMING_PATH_OPTIONS,
  ADVANCED_CUSTOM_MODEL_LIST_LABEL,
  ADVANCED_CUSTOM_MODEL_LIST_PATH,
  ADVANCED_CUSTOM_TEMPLATE_OPTIONS,
  type AdvancedCustomAuthMode,
  buildAdvancedCustomAuth,
  createAdvancedCustomConfig,
  createAdvancedCustomManagementRoute,
  createAdvancedCustomRoute,
  getAdvancedCustomAuthMode,
  getAdvancedCustomConverterDefaults,
  getAdvancedCustomConverterOptions,
  getAdvancedCustomIncomingPathLabel,
  getAdvancedCustomModelRuleKind,
  getAdvancedCustomManagementRoute,
  getAdvancedCustomRegexModelPattern,
  getAdvancedCustomTemplateConfig,
  getAdvancedCustomUpstreamPathPlaceholder,
  getDefaultAdvancedCustomIncomingPath,
  isAdvancedCustomIncomingPathAllowed,
  isAdvancedCustomManagementPath,
  isAdvancedCustomPassThroughAllowed,
  normalizeAdvancedCustomConfig,
  parseAdvancedCustomRouteModels,
  parseAdvancedCustomConfig,
  stringifyAdvancedCustomConfig,
  validateAdvancedCustomConfig,
  replaceAdvancedCustomForwardingRoutes,
  replaceAdvancedCustomManagementRoute,
} from '../../lib/advanced-custom'
import {
  PROBE_DETAIL_MESSAGE_KEYS,
  baseUrlHasApiPathSuffix,
  buildAutofillPlan,
  findProbeAuthFailure,
  getAutofillEndpointLabel,
  type AutofillProbePayload,
  type AutofillProbeState,
} from '../../lib/advanced-custom-autofill'
/* APIDUO:endpoint-autofill:END */
// APIDUO:primary-endpoint:BEGIN
import type { ImageProtocolSettings } from '../../lib/image-protocol-settings'
// APIDUO:primary-endpoint:END
import { withPrimaryFallbackRoutes } from '../../lib/primary-endpoint'
// APIDUO:primary-endpoint:END
import type {
  AdvancedCustomAuthType,
  AdvancedCustomConfig,
  AdvancedCustomConverter,
  AdvancedCustomRoute,
} from '../../types'
import { PrimaryEndpointEditor } from '../primary-endpoint-editor'

type AdvancedCustomEditorDialogProps = {
  open: boolean
  value: string
  onOpenChange: (open: boolean) => void
  onSave: (value: string) => void
  // APIDUO:coverage:BEGIN
  /** 渠道声明的模型清单（逗号分隔），只用于覆盖视图，不写进配置。 */
  channelModels?: string
  // APIDUO:coverage:END
  // APIDUO:primary-endpoint:BEGIN
  /** 渠道 base_url，只用于主端点页签画数据流的第三段（上游），不写进配置。 */
  baseUrl?: string
  /** settings.primary_endpoint；空表示还没声明，中心从路由推导。 */
  primaryEndpoint?: string
  onPrimaryEndpointChange?: (primary: string) => void
  /** settings.image_protocol；不传就不渲染协议区块。 */
  imageProtocol?: ImageProtocolSettings | null
  onImageProtocolChange?: (next: ImageProtocolSettings | null) => void
  // APIDUO:primary-endpoint:END
  // APIDUO:endpoint-autofill:BEGIN
  /** 已保存渠道的 id；为 0 表示新建渠道，探测走草稿接口。 */
  channelId?: number
  /** 表单里的渠道密钥（未改动时为空，探测沿用已保存渠道的存储密钥）。 */
  apiKey?: string
  /** 表单里的渠道代理；随探测请求发送，未传则沿用已保存渠道的设置。 */
  proxy?: string
  /** 表单里的 header 覆盖；随探测请求发送。 */
  headerOverride?: string
  // APIDUO:endpoint-autofill:END
}

// APIDUO:matrix-grid:BEGIN
type AdvancedCustomEditorTab =
  | 'primary'
  | 'forwarding'
  | 'models'
  | 'balance'
  | 'json'
// APIDUO:matrix-grid:END

// APIDUO:primary-endpoint:BEGIN
// 开关关着时内容只有两行，固定 70vh 会留一大片空白；按内容长，
// 超过 90dvh 时由外层的 max-h + overflow 兜住。
const DIALOG_CONTENT_HEIGHT = 'auto'
// APIDUO:primary-endpoint:END

const longSelectContentClass = 'w-[360px] max-w-[calc(100vw-2rem)]'
const longSelectItemClass =
  'items-start py-2 [&_[data-slot=select-item-text]]:min-w-0 [&_[data-slot=select-item-text]]:shrink [&_[data-slot=select-item-text]]:whitespace-normal'
const routeEditorGridClassName =
  'lg:grid-cols-[minmax(9rem,0.9fr)_minmax(0,1fr)_minmax(0,1.25fr)_minmax(0,1.1fr)_minmax(0,0.85fr)_5.5rem_7rem]'
const upstreamPathDescriptionKey =
  'Use a path to append it to the channel Base URL, or enter a full URL to override the Base URL for this route.'
const passThroughDescriptionKey =
  'Send the original request body to upstream without conversion. Only available for native forwarding routes.'
const catchAllOrderErrorMessage =
  'Catch-all route must be last for the same incoming path'
const emptyAdvancedRoutes: AdvancedCustomRoute[] = []
const advancedCustomTabs = new Set<AdvancedCustomEditorTab>([
  // APIDUO:primary-endpoint:BEGIN
  'primary',
  // APIDUO:primary-endpoint:END
  'forwarding',
  'models',
  'balance',
  'json',
])

type AdvancedCustomRouteRow = {
  route: AdvancedCustomRoute
  routeKey: string
  index: number
}

type AdvancedCustomRouteGroup = {
  incomingPath: string
  routeRows: AdvancedCustomRouteRow[]
}

function getOptionLabel(
  options: ReadonlyArray<{ value: string; label: string }>,
  value: string
) {
  return options.find((option) => option.value === value)?.label || value
}

function getRouteIncomingPath(route: AdvancedCustomRoute): string {
  return (route.incoming_path || '').trim()
}

function isCatchAllRoute(route: AdvancedCustomRoute): boolean {
  return !route.models || route.models.length === 0
}

function getRouteConverterLabel(route: AdvancedCustomRoute): string {
  const converter = route.converter || 'none'
  return (
    ADVANCED_CUSTOM_CONVERTER_OPTIONS.find(
      (option) => option.value === converter
    )?.triggerLabel || converter
  )
}

function getRouteConverters(
  routes: AdvancedCustomRoute[]
): Array<{ converter: AdvancedCustomConverter; label: string }> {
  const converters = new Map<
    AdvancedCustomConverter,
    { converter: AdvancedCustomConverter; label: string }
  >()
  for (const route of routes) {
    const converter = route.converter || 'none'
    if (!converters.has(converter)) {
      converters.set(converter, {
        converter,
        label: getRouteConverterLabel(route),
      })
    }
  }
  return [...converters.values()]
}

export function RouteModeBadges(props: { routes: AdvancedCustomRoute[] }) {
  const { t } = useTranslation()
  const hasPassThrough = props.routes.some(
    (route) => route.pass_through_body_enabled === true
  )
  return (
    <>
      {getRouteConverters(props.routes).map((item) => (
        <Badge
          key={item.converter}
          variant={item.converter === 'none' ? 'secondary' : 'outline'}
          className='max-w-full'
        >
          {item.converter === 'none' ? (
            <ArrowRight aria-hidden='true' />
          ) : (
            <Shuffle aria-hidden='true' />
          )}
          <span className='truncate'>{t(item.label)}</span>
        </Badge>
      ))}
      {hasPassThrough ? (
        <Badge variant='outline' className='max-w-full'>
          <Send aria-hidden='true' />
          <span className='truncate'>{t('Pass-through')}</span>
        </Badge>
      ) : null}
    </>
  )
}

function buildRouteGroups(
  routeRows: AdvancedCustomRouteRow[]
): AdvancedCustomRouteGroup[] {
  const groups: AdvancedCustomRouteGroup[] = []
  const groupByPath = new Map<string, AdvancedCustomRouteGroup>()

  for (const routeRow of routeRows) {
    const incomingPath = getRouteIncomingPath(routeRow.route)
    let group = groupByPath.get(incomingPath)
    if (!group) {
      group = { incomingPath, routeRows: [] }
      groupByPath.set(incomingPath, group)
      groups.push(group)
    }
    group.routeRows.push(routeRow)
  }

  return groups
}

export function AdvancedCustomEditorDialog({
  open,
  value,
  onOpenChange,
  onSave,
  // APIDUO:coverage:BEGIN
  channelModels,
  // APIDUO:coverage:END
  // APIDUO:primary-endpoint:BEGIN
  baseUrl,
  primaryEndpoint,
  onPrimaryEndpointChange,
  imageProtocol,
  onImageProtocolChange,
  // APIDUO:primary-endpoint:END
  // APIDUO:endpoint-autofill:BEGIN
  channelId = 0,
  apiKey = '',
  proxy,
  headerOverride,
  // APIDUO:endpoint-autofill:END
}: AdvancedCustomEditorDialogProps) {
  const { t } = useTranslation()
  const routeKeyCounterRef = useRef(0)
  const [config, setConfig] = useState<AdvancedCustomConfig>(
    () => parseAdvancedCustomConfig(value) || createAdvancedCustomConfig()
  )
  const [routeKeys, setRouteKeys] = useState<string[]>(() => {
    const initialConfig =
      parseAdvancedCustomConfig(value) || createAdvancedCustomConfig()
    const normalized = normalizeAdvancedCustomConfig(initialConfig)
    return (normalized.advanced_routes || []).map(
      (_, routeIndex) => `advanced-custom-route-initial-${routeIndex}`
    )
  })
  // APIDUO:primary-endpoint:BEGIN
  // 开关关着时默认落在「转发路由」，与 new-api 完全一致；开着才进「主端点」。
  // 对话框关闭时会卸载（父组件条件渲染），所以这里用初始化值就够。
  const [activeTab, setActiveTab] = useState<AdvancedCustomEditorTab>(() =>
    (primaryEndpoint || '').trim() ? 'primary' : 'forwarding'
  )
  // APIDUO:primary-endpoint:END
  const [jsonText, setJsonText] = useState(() =>
    stringifyAdvancedCustomConfig(
      parseAdvancedCustomConfig(value) || createAdvancedCustomConfig()
    )
  )
  const [jsonError, setJsonError] = useState('')
  const [templateKey, setTemplateKey] = useState(
    ADVANCED_CUSTOM_TEMPLATE_OPTIONS[0]?.value || ''
  )
  const [templateConfirmOpen, setTemplateConfirmOpen] = useState(false)
  const [expandedRouteGroups, setExpandedRouteGroups] = useState<Set<string>>(
    () => new Set()
  )
  // APIDUO:endpoint-autofill:BEGIN
  const [autofillEnabled, setAutofillEnabled] = useState(true)
  const [probeState, setProbeState] = useState<AutofillProbeState>({
    status: 'idle',
  })
  const [autofilledPaths, setAutofilledPaths] = useState<Set<string>>(
    () => new Set()
  )
  const probeRequestRef = useRef(0)
  // APIDUO:endpoint-autofill:END

  const normalizedConfig = useMemo(
    () => normalizeAdvancedCustomConfig(config),
    [config]
  )
  const routes = normalizedConfig.advanced_routes || emptyAdvancedRoutes
  const allRouteRows = useMemo(
    () =>
      routes.map((route, index) => ({
        route,
        index,
        routeKey:
          routeKeys.at(index) ||
          route.incoming_path ||
          route.upstream_path ||
          route.converter ||
          'advanced-custom-route',
      })),
    [routeKeys, routes]
  )
  const routeRows = useMemo(
    () =>
      allRouteRows.filter(
        (routeRow) =>
          !isAdvancedCustomManagementPath(getRouteIncomingPath(routeRow.route))
      ),
    [allRouteRows]
  )
  const routeGroups = useMemo(() => buildRouteGroups(routeRows), [routeRows])
  // APIDUO:endpoint-autofill:BEGIN
  const forwardingRouteCount = routeRows.length
  const autofillPlan = useMemo(
    () =>
      buildAutofillPlan({
        routes,
        probe: probeState.data,
        probing: probeState.status === 'probing',
        autofilledPaths,
      }),
    [routes, probeState.data, probeState.status, autofilledPaths]
  )
  const autofillFirstModel = useMemo(() => {
    const firstModel = (channelModels || '')
      .split(',')
      .map((item) => item.trim())
      .find((item) => item.length > 0)
    return firstModel || ''
  }, [channelModels])
  const baseUrlPathWarning = baseUrlHasApiPathSuffix(baseUrl)
  // 探测结果与表单输入绑定：任何影响探测目标的未保存编辑都会作废旧结果（并忽略在途响应）。
  const probeInputsKey = useMemo(
    () =>
      JSON.stringify([
        channelId,
        (baseUrl || '').trim(),
        (apiKey || '').trim(),
        (channelModels || '').trim(),
        (proxy || '').trim(),
        (headerOverride || '').trim(),
      ]),
    [channelId, baseUrl, apiKey, channelModels, proxy, headerOverride]
  )
  const lastProbeInputsRef = useRef(probeInputsKey)
  useEffect(() => {
    if (lastProbeInputsRef.current === probeInputsKey) return
    lastProbeInputsRef.current = probeInputsKey
    probeRequestRef.current += 1
    setProbeState({ status: 'idle' })
  }, [probeInputsKey])
  // APIDUO:endpoint-autofill:END
  const usedIncomingPaths = useMemo(
    () => new Set(routeGroups.map((routeGroup) => routeGroup.incomingPath)),
    [routeGroups]
  )
  const availableIncomingPathOptions = useMemo(
    () =>
      ADVANCED_CUSTOM_INCOMING_PATH_OPTIONS.filter(
        (option) =>
          !isAdvancedCustomManagementPath(option.value) &&
          !usedIncomingPaths.has(option.value)
      ),
    [usedIncomingPaths]
  )
  const validationError = useMemo(
    /* APIDUO:primary-endpoint:BEGIN */
    // 主端点自身形状不合法时先报它：补齐会把非法值灌进空路由，最后报的是
    // 「上游路径必须是…」，用户对着路由表改不到真正填错的那个字段。
    () => {
      const declared = (primaryEndpoint || '').trim()
      if (declared && !declared.startsWith('/')) {
        return { message: 'Primary endpoint must be a path starting with /' }
      }
      // 开着主端点时，空 upstream 是「跟随主端点」：校验前先补齐副本。
      return validateAdvancedCustomConfig(
        (primaryEndpoint || '').trim()
          ? {
              ...normalizedConfig,
              advanced_routes: withPrimaryFallbackRoutes(
                normalizedConfig.advanced_routes || [],
                primaryEndpoint || ''
              ),
            }
          : normalizedConfig
      )
    },
    [normalizedConfig, primaryEndpoint]
    /* APIDUO:primary-endpoint:END */
  )
  const canFixCatchAllOrder =
    validationError?.message === catchAllOrderErrorMessage
  const modelListRoute = getAdvancedCustomManagementRoute(
    normalizedConfig,
    ADVANCED_CUSTOM_MODEL_LIST_PATH
  )
  const balanceRoute = getAdvancedCustomManagementRoute(
    normalizedConfig,
    ADVANCED_CUSTOM_BALANCE_PATH
  )
  const selectedTemplate = useMemo(
    () =>
      ADVANCED_CUSTOM_TEMPLATE_OPTIONS.find(
        (template) => template.value === templateKey
      ) || ADVANCED_CUSTOM_TEMPLATE_OPTIONS[0],
    [templateKey]
  )

  // Synchronize the draft only when the dialog opens or the source value changes.
  // Route keys are disposable UI identity and do not belong in the saved config.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (!open) return
    const parsed =
      parseAdvancedCustomConfig(value) || createAdvancedCustomConfig()
    const normalized = normalizeAdvancedCustomConfig(parsed)
    setConfig(normalized)
    setRouteKeys(createRouteKeys(normalized.advanced_routes?.length || 0))
    setJsonText(stringifyAdvancedCustomConfig(normalized))
    setJsonError('')
    // APIDUO:primary-endpoint:BEGIN
    // 套模板后去看结果，但开关关着时「主端点」页签只有关闭说明，落在路由页更有用。
    setActiveTab((primaryEndpoint || '').trim() ? 'primary' : 'forwarding')
    // APIDUO:primary-endpoint:END
    setTemplateConfirmOpen(false)
    // APIDUO:endpoint-autofill:BEGIN
    probeRequestRef.current += 1
    setAutofillEnabled(true)
    setProbeState({ status: 'idle' })
    setAutofilledPaths(new Set())
    // APIDUO:endpoint-autofill:END
    const firstForwardingPath = (normalized.advanced_routes || [])
      .map((route) => getRouteIncomingPath(route))
      .find((path) => !isAdvancedCustomManagementPath(path))
    setExpandedRouteGroups(
      firstForwardingPath ? new Set([firstForwardingPath]) : new Set()
    )
  }, [open, value])

  const createRouteKey = () => {
    routeKeyCounterRef.current += 1
    return `advanced-custom-route-${routeKeyCounterRef.current}`
  }

  const createRouteKeys = (count: number) =>
    Array.from({ length: count }, () => createRouteKey())

  const updateRoute = (index: number, patch: Partial<AdvancedCustomRoute>) => {
    setConfig((current) => {
      const next = normalizeAdvancedCustomConfig(current)
      const nextRoutes = [...(next.advanced_routes || [])]
      nextRoutes[index] = { ...nextRoutes[index], ...patch }
      return { ...next, advanced_routes: nextRoutes }
    })
  }

  const replaceRoutes = (
    nextRoutes: AdvancedCustomRoute[],
    nextRouteKeys = allRouteRows.map((routeRow) => routeRow.routeKey)
  ) => {
    setConfig((current) => {
      const next = normalizeAdvancedCustomConfig(current)
      return { ...next, advanced_routes: nextRoutes }
    })
    setRouteKeys(nextRouteKeys)
  }

  const addRoute = (incomingPath: string | null) => {
    if (!incomingPath || usedIncomingPaths.has(incomingPath)) return
    setConfig((current) => {
      const next = normalizeAdvancedCustomConfig(current)
      return {
        ...next,
        advanced_routes: [
          ...(next.advanced_routes || []),
          {
            ...createAdvancedCustomRoute(),
            incoming_path: incomingPath,
            upstream_path: incomingPath,
          },
        ],
      }
    })
    setRouteKeys((current) => [...current, createRouteKey()])
    setExpandedRouteGroups((current) => new Set(current).add(incomingPath))
  }

  const addRouteForIncomingPath = (incomingPath: string) => {
    const resolvedIncomingPath = incomingPath || '/v1/chat/completions'
    setConfig((current) => {
      const next = normalizeAdvancedCustomConfig(current)
      return {
        ...next,
        advanced_routes: [
          ...(next.advanced_routes || []),
          {
            ...createAdvancedCustomRoute(),
            incoming_path: resolvedIncomingPath,
            upstream_path: resolvedIncomingPath,
          },
        ],
      }
    })
    setRouteKeys((current) => [...current, createRouteKey()])
    setExpandedRouteGroups((current) =>
      new Set(current).add(resolvedIncomingPath)
    )
  }

  const removeRoute = (index: number) => {
    setConfig((current) => {
      const next = normalizeAdvancedCustomConfig(current)
      return {
        ...next,
        advanced_routes: (next.advanced_routes || []).filter(
          (_, routeIndex) => routeIndex !== index
        ),
      }
    })
    setRouteKeys((current) =>
      current.filter((_, routeIndex) => routeIndex !== index)
    )
  }

  const updateGroupIncomingPath = (
    group: AdvancedCustomRouteGroup,
    nextIncomingPath: string | null
  ) => {
    const resolvedIncomingPath = nextIncomingPath || '/v1/chat/completions'
    const groupRouteIndexes = new Set(
      group.routeRows.map((routeRow) => routeRow.index)
    )
    const nextRoutes = routes.map((route, routeIndex) => {
      if (!groupRouteIndexes.has(routeIndex)) return route
      if (resolvedIncomingPath === ADVANCED_CUSTOM_MODEL_LIST_PATH) {
        return {
          ...route,
          incoming_path: resolvedIncomingPath,
          upstream_path: ADVANCED_CUSTOM_MODEL_LIST_PATH,
          converter: 'none' as const,
          models: [],
        }
      }
      const converter = route.converter || 'none'
      return {
        ...route,
        incoming_path: resolvedIncomingPath,
        converter: isAdvancedCustomIncomingPathAllowed(
          resolvedIncomingPath,
          converter
        )
          ? converter
          : 'none',
      }
    })
    replaceRoutes(nextRoutes)
    setExpandedRouteGroups((current) => {
      const next = new Set(current)
      next.delete(group.incomingPath)
      next.add(resolvedIncomingPath)
      return next
    })
  }

  const swapRoutes = (fromIndex: number, toIndex: number) => {
    if (fromIndex === toIndex) return
    const nextRoutes = [...routes]
    const nextRouteKeys = allRouteRows.map((routeRow) => routeRow.routeKey)
    const fromRoute = nextRoutes[fromIndex]
    nextRoutes[fromIndex] = nextRoutes[toIndex]
    nextRoutes[toIndex] = fromRoute
    const fromRouteKey = nextRouteKeys[fromIndex]
    nextRouteKeys[fromIndex] = nextRouteKeys[toIndex]
    nextRouteKeys[toIndex] = fromRouteKey
    replaceRoutes(nextRoutes, nextRouteKeys)
  }

  const moveRouteWithinGroup = (index: number, direction: -1 | 1) => {
    const incomingPath = getRouteIncomingPath(routes[index])
    const samePathIndexes = routes
      .map((route, routeIndex) => ({ route, routeIndex }))
      .filter(({ route }) => getRouteIncomingPath(route) === incomingPath)
      .map(({ routeIndex }) => routeIndex)
    const position = samePathIndexes.indexOf(index)
    const nextIndex = samePathIndexes.at(position + direction)
    if (nextIndex === undefined) return
    swapRoutes(index, nextIndex)
  }

  const moveRouteToGroupEnd = (index: number) => {
    const incomingPath = getRouteIncomingPath(routes[index])
    let lastSamePathIndex = -1
    for (let routeIndex = routes.length - 1; routeIndex >= 0; routeIndex -= 1) {
      if (getRouteIncomingPath(routes[routeIndex]) === incomingPath) {
        lastSamePathIndex = routeIndex
        break
      }
    }
    if (lastSamePathIndex < 0 || index === lastSamePathIndex) return

    const nextRoutes = [...routes]
    const nextRouteKeys = allRouteRows.map((routeRow) => routeRow.routeKey)
    const [route] = nextRoutes.splice(index, 1)
    const [routeKey] = nextRouteKeys.splice(index, 1)
    nextRoutes.splice(lastSamePathIndex, 0, route)
    nextRouteKeys.splice(lastSamePathIndex, 0, routeKey)
    replaceRoutes(nextRoutes, nextRouteKeys)
  }

  const fixCatchAllOrder = () => {
    const routeRowsByPath = new Map<string, AdvancedCustomRouteRow[]>()
    for (const routeRow of routeRows) {
      const incomingPath = getRouteIncomingPath(routeRow.route)
      routeRowsByPath.set(incomingPath, [
        ...(routeRowsByPath.get(incomingPath) || []),
        routeRow,
      ])
    }

    const orderedRowsByPath = new Map<string, AdvancedCustomRouteRow[]>()
    for (const [incomingPath, rows] of routeRowsByPath) {
      orderedRowsByPath.set(incomingPath, [
        ...rows.filter((routeRow) => !isCatchAllRoute(routeRow.route)),
        ...rows.filter((routeRow) => isCatchAllRoute(routeRow.route)),
      ])
    }

    const nextRows = routeRows.map((routeRow) => {
      const incomingPath = getRouteIncomingPath(routeRow.route)
      const orderedRows = orderedRowsByPath.get(incomingPath)
      return orderedRows?.shift() || routeRow
    })
    const orderedRoutes = [...nextRows]
    const orderedRouteKeys = [...nextRows]
    replaceRoutes(
      routes.map((route) =>
        isAdvancedCustomManagementPath(getRouteIncomingPath(route))
          ? route
          : orderedRoutes.shift()?.route || route
      ),
      allRouteRows.map((routeRow) =>
        isAdvancedCustomManagementPath(getRouteIncomingPath(routeRow.route))
          ? routeRow.routeKey
          : orderedRouteKeys.shift()?.routeKey || routeRow.routeKey
      )
    )
  }

  const parseJsonEditorConfig = (): AdvancedCustomConfig | null => {
    const parsed = parseAdvancedCustomConfig(jsonText)
    if (!parsed) {
      setJsonError(t('Invalid JSON'))
      return null
    }

    /* APIDUO:primary-endpoint:BEGIN */
    const error = validateAdvancedCustomConfig(
      (primaryEndpoint || '').trim()
        ? {
            ...parsed,
            advanced_routes: withPrimaryFallbackRoutes(
              parsed.advanced_routes || [],
              primaryEndpoint || ''
            ),
          }
        : parsed
    )
    /* APIDUO:primary-endpoint:END */
    if (error) {
      setJsonError(t(error.message))
      return null
    }

    setJsonError('')
    return parsed
  }

  const switchTab = (nextTab: AdvancedCustomEditorTab) => {
    if (!advancedCustomTabs.has(nextTab)) return
    if (activeTab !== 'json') {
      if (nextTab === 'json') {
        setJsonText(stringifyAdvancedCustomConfig(normalizedConfig))
        setJsonError('')
      }
      setActiveTab(nextTab)
      return
    }

    const parsed = parseJsonEditorConfig()
    if (!parsed) return
    const normalized = normalizeAdvancedCustomConfig(parsed)
    setConfig(normalized)
    setRouteKeys(createRouteKeys(normalized.advanced_routes?.length || 0))
    setActiveTab(nextTab)
  }

  const handleJsonChange = (nextValue: string) => {
    setJsonText(nextValue)
    if (jsonError) setJsonError('')
  }

  const selectTemplate = (nextTemplateKey: string) => {
    const template =
      ADVANCED_CUSTOM_TEMPLATE_OPTIONS.find(
        (option) => option.value === nextTemplateKey
      ) || ADVANCED_CUSTOM_TEMPLATE_OPTIONS[0]
    setTemplateKey(template.value)
    setTemplateConfirmOpen(true)
  }

  const applySelectedTemplate = () => {
    if (!selectedTemplate) return
    const templateRoutes = (selectedTemplate.config.advanced_routes || []).map(
      (route) => ({
        ...route,
        models: [],
      })
    )
    const normalized = replaceAdvancedCustomForwardingRoutes(
      normalizedConfig,
      templateRoutes
    )
    setConfig(normalized)
    setRouteKeys(createRouteKeys(normalized.advanced_routes?.length || 0))
    setJsonText(stringifyAdvancedCustomConfig(normalized))
    setJsonError('')
    setExpandedRouteGroups(
      new Set(templateRoutes.map((route) => getRouteIncomingPath(route)))
    )
    setTemplateConfirmOpen(false)
  }

  // APIDUO:endpoint-autofill:BEGIN
  const probeUpstreamEndpoints = async () => {
    const requestToken = probeRequestRef.current + 1
    probeRequestRef.current = requestToken
    setProbeState({ status: 'probing' })
    const payload: AutofillProbePayload & { base_url: string } = {
      base_url: (baseUrl || '').trim(),
      key: (apiKey || '').trim(),
      model: autofillFirstModel,
      advanced_custom: normalizedConfig,
    }
    if (proxy !== undefined) payload.proxy = proxy.trim()
    if (headerOverride !== undefined) {
      payload.header_override = headerOverride.trim()
    }
    if (primaryEndpoint !== undefined) {
      payload.primary_endpoint = primaryEndpoint.trim()
    }
    try {
      const response = channelId
        ? await probeChannelEndpoints(channelId, payload)
        : await probeDraftChannelEndpoints(payload)
      if (probeRequestRef.current !== requestToken) return
      if (!response.success || !response.data) {
        setProbeState({
          status: 'error',
          message: response.message || t('Probe failed'),
        })
        return
      }
      if (findProbeAuthFailure(response.data)) {
        setProbeState({
          status: 'error',
          data: response.data,
          message: t(
            'Authentication failed. Fix the channel key and probe again; no routes were changed.'
          ),
        })
        return
      }
      setProbeState({ status: 'done', data: response.data })
    } catch (error) {
      if (probeRequestRef.current !== requestToken) return
      setProbeState({
        status: 'error',
        message: error instanceof Error ? error.message : t('Probe failed'),
      })
    }
  }

  const applyAutofill = () => {
    const drafts = autofillPlan.drafts
    if (drafts.length === 0) return
    setConfig((current) => {
      const next = normalizeAdvancedCustomConfig(current)
      const existing = next.advanced_routes || []
      const existingPaths = new Set(
        existing.map((route) => (route.incoming_path || '').trim())
      )
      const additions = drafts.filter(
        (route) => !existingPaths.has((route.incoming_path || '').trim())
      )
      return { ...next, advanced_routes: [...existing, ...additions] }
    })
    setRouteKeys((current) => [
      ...current,
      ...drafts.map(() => createRouteKey()),
    ])
    setAutofilledPaths(
      new Set(drafts.map((route) => (route.incoming_path || '').trim()))
    )
    setExpandedRouteGroups((current) => {
      const next = new Set(current)
      for (const route of drafts) {
        next.add((route.incoming_path || '').trim())
      }
      return next
    })
  }

  const undoAutofill = () => {
    const paths = autofilledPaths
    if (paths.size === 0) return
    setConfig((current) => {
      const next = normalizeAdvancedCustomConfig(current)
      return {
        ...next,
        advanced_routes: (next.advanced_routes || []).filter(
          (route) => !paths.has((route.incoming_path || '').trim())
        ),
      }
    })
    setRouteKeys(
      allRouteRows
        .filter((routeRow) => !paths.has(getRouteIncomingPath(routeRow.route)))
        .map((routeRow) => routeRow.routeKey)
    )
    setAutofilledPaths(new Set())
  }

  const probeInProgress = probeState.status === 'probing'
  const probeCompleted = probeState.status === 'done'
  const autofillFillDisabled =
    probeInProgress ||
    probeState.status === 'error' ||
    autofillPlan.drafts.length === 0
  const autofillAllSet =
    !probeInProgress &&
    probeState.status !== 'error' &&
    autofillPlan.drafts.length === 0 &&
    forwardingRouteCount > 0
  let autofillStatusText: ReactNode = t(
    'Not probed · derived from configured routes'
  )
  if (probeInProgress) {
    autofillStatusText = t('Probing upstream endpoints…')
  } else if (probeState.status === 'error') {
    autofillStatusText = (
      <span className='text-destructive'>{probeState.message}</span>
    )
  } else if (probeCompleted) {
    autofillStatusText = t('Probe complete · plan updated')
  } else if (forwardingRouteCount === 0 && autofillPlan.drafts.length === 0) {
    autofillStatusText = t(
      'Probe first to confirm at least one native endpoint'
    )
  }
  let autofillProbeButtonLabel: string = t('Probe upstream endpoints')
  if (probeInProgress) {
    autofillProbeButtonLabel = t('Probing…')
  } else if (probeCompleted) {
    autofillProbeButtonLabel = t('Probe again')
  }
  let autofillFillButtonLabel: string = t('Fill missing routes')
  if (autofillAllSet) {
    autofillFillButtonLabel = t('All set')
  }
  // APIDUO:endpoint-autofill:END

  const saveConfig = () => {
    if (activeTab === 'json') {
      const parsed = parseJsonEditorConfig()
      if (!parsed) {
        toast.error(t('Please fix JSON errors before saving'))
        return
      }
      onSave(stringifyAdvancedCustomConfig(parsed))
      onOpenChange(false)
      return
    }

    if (validationError) {
      toast.error(t(validationError.message))
      return
    }
    onSave(stringifyAdvancedCustomConfig(normalizedConfig))
    onOpenChange(false)
  }

  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title={t('Advanced Custom Routes')}
      titleClassName='apiduo-text'
      description={t('Advanced Custom')}
      contentClassName='flex max-h-[min(90dvh,var(--dialog-available-height))] flex-col gap-0 p-0 sm:max-w-5xl'
      headerClassName='border-b px-6 py-4'
      footerClassName='border-t px-6 py-4'
      /* APIDUO:primary-endpoint:BEGIN */
      contentHeight={DIALOG_CONTENT_HEIGHT}
      /* APIDUO:primary-endpoint:END */
      footer={
        <>
          <Button
            type='button'
            variant='outline'
            onClick={() => onOpenChange(false)}
          >
            {t('Cancel')}
          </Button>
          <Button type='button' onClick={saveConfig}>
            <Check data-icon='inline-start' />
            {t('Save changes')}
          </Button>
        </>
      }
    >
      <Tabs
        value={activeTab}
        onValueChange={(value) => switchTab(value as AdvancedCustomEditorTab)}
        className='min-w-0 gap-0'
      >
        <div className='border-b px-4 py-3'>
          {/* APIDUO:primary-endpoint:BEGIN */}
          {/* h-auto! ：基础样式在 Tabs 横向时锁了 h-8（group-data-horizontal 变体，
              特异性高于普通 h-auto），窄屏两列换行后第三行会被裁掉。 */}
          <TabsList className='grid h-auto! w-full grid-cols-2 gap-1 sm:grid-cols-5'>
            <TabsTrigger value='primary'>
              <Network className='size-4' aria-hidden='true' />
              <span
                className='apiduo-text'
                data-apiduo={apiduoBlockMark('channel:primary-endpoint')}
              >
                {t('Primary endpoint')}
              </span>
            </TabsTrigger>
            {/* APIDUO:primary-endpoint:END */}
            <TabsTrigger value='forwarding'>
              <ListTree className='size-4' aria-hidden='true' />
              {t('Forwarding Routes')}
              <Badge variant='outline'>{routeRows.length}</Badge>
            </TabsTrigger>
            <TabsTrigger value='models'>
              <ListTree className='size-4' aria-hidden='true' />
              {t('Model List')}
              <Badge variant='outline'>
                {modelListRoute ? t('Configured') : t('Not configured')}
              </Badge>
            </TabsTrigger>
            <TabsTrigger value='balance'>
              <CircleDollarSign className='size-4' aria-hidden='true' />
              {t('Balance Query')}
              <Badge variant='outline'>
                {balanceRoute ? t('Configured') : t('Not configured')}
              </Badge>
            </TabsTrigger>
            <TabsTrigger value='json'>
              <Code2 className='size-4' aria-hidden='true' />
              {t('Full JSON')}
            </TabsTrigger>
          </TabsList>
        </div>

        {/* APIDUO:primary-endpoint:BEGIN */}
        <TabsContent value='primary' className='p-4'>
          <PrimaryEndpointEditor
            routes={config.advanced_routes || []}
            models={channelModels}
            baseUrl={baseUrl}
            primaryEndpoint={primaryEndpoint}
            onPrimaryEndpointChange={onPrimaryEndpointChange}
            imageProtocol={imageProtocol}
            onImageProtocolChange={onImageProtocolChange}
            onChange={(nextRoutes) => {
              const stamp = Date.now()
              replaceRoutes(
                nextRoutes,
                nextRoutes.map(
                  (_, index) =>
                    `advanced-custom-primary-endpoint-${index}-${stamp}`
                )
              )
            }}
          />
        </TabsContent>
        {/* APIDUO:primary-endpoint:END */}

        <TabsContent value='forwarding' className='flex flex-col gap-4 p-4'>
          {/* APIDUO:endpoint-autofill:BEGIN */}
          <section
            className='rounded-lg border'
            data-apiduo={apiduoBlockMark('channel:endpoint-autofill')}
          >
            <div className='flex items-start gap-3 p-4'>
              <Checkbox
                id='advanced-custom-endpoint-autofill'
                checked={autofillEnabled}
                aria-label={t('Endpoint autofill')}
                onCheckedChange={(checked) =>
                  setAutofillEnabled(checked === true)
                }
              />
              <div className='min-w-0 flex-1 space-y-0.5'>
                <div className='flex flex-wrap items-center gap-2'>
                  <Label
                    htmlFor='advanced-custom-endpoint-autofill'
                    className='font-medium'
                  >
                    {t('Endpoint autofill')}
                  </Label>
                  <Badge variant='secondary'>{t('Default on')}</Badge>
                </div>
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'Make /v1/chat/completions, /v1/responses, /v1/messages and Gemini generateContent all work. Only missing entries are added; existing routes stay untouched.'
                  )}
                </p>
              </div>
            </div>
            {autofillEnabled ? (
              <>
                <div className='border-t'>
                  {autofillPlan.rows.map((row) => {
                    const isAdded = row.kind === 'added'
                    const isExisting = row.kind === 'existing'
                    let kindBadges: ReactNode = null
                    let kindDetail: ReactNode = null
                    if (isExisting || isAdded) {
                      kindBadges = (
                        <>
                          <Badge variant={isAdded ? 'default' : 'outline'}>
                            {isAdded ? t('Filled') : t('Configured')}
                          </Badge>
                          {row.kind === 'added' && row.target ? (
                            <>
                              <span className='text-xs'>
                                {t('Convert to {{target}}', {
                                  target: getAutofillEndpointLabel(row.target),
                                })}
                              </span>
                              {row.quality ? (
                                <Badge
                                  variant='outline'
                                  className={
                                    row.quality === 'discouraged'
                                      ? 'border-amber-500/60 text-amber-600 dark:text-amber-400'
                                      : undefined
                                  }
                                >
                                  {row.quality}
                                </Badge>
                              ) : null}
                            </>
                          ) : null}
                        </>
                      )
                      if (isExisting) {
                        kindDetail = (
                          <span className='text-muted-foreground text-xs'>
                            {t('Kept unchanged')}
                          </span>
                        )
                      } else if (row.target) {
                        kindDetail = null
                      } else {
                        kindDetail = (
                          <span className='text-xs'>{t('Native')}</span>
                        )
                      }
                    } else if (row.kind === 'native') {
                      kindBadges = <Badge>{t('Native')}</Badge>
                      kindDetail = (
                        <span className='text-muted-foreground text-xs'>
                          {t('Will be filled as a direct route')}
                        </span>
                      )
                    } else if (row.kind === 'convert') {
                      kindBadges = (
                        <>
                          <Badge>
                            {t('Convert to {{target}}', {
                              target: getAutofillEndpointLabel(
                                row.target || row.endpoint.key
                              ),
                            })}
                          </Badge>
                          {row.quality ? (
                            <Badge
                              variant='outline'
                              className={
                                row.quality === 'discouraged'
                                  ? 'border-amber-500/60 text-amber-600 dark:text-amber-400'
                                  : undefined
                              }
                            >
                              {row.quality}
                            </Badge>
                          ) : null}
                        </>
                      )
                    } else if (row.kind === 'probing') {
                      kindBadges = (
                        <Badge variant='outline'>{t('Probing…')}</Badge>
                      )
                    } else if (row.kind === 'unknown') {
                      kindBadges = (
                        <>
                          <Badge variant='outline'>{t('Not probed')}</Badge>
                          <span className='text-muted-foreground text-xs'>
                            {t('Probe the upstream first')}
                          </span>
                        </>
                      )
                    } else if (row.kind === 'unsupported') {
                      kindBadges = (
                        <Badge variant='destructive'>{t('Unsupported')}</Badge>
                      )
                    }

                    let rowDetail: ReactNode = row.detail
                    if (row.detailCode) {
                      const messageKey =
                        PROBE_DETAIL_MESSAGE_KEYS[row.detailCode]
                      if (messageKey) {
                        const parts: string[] = []
                        if (row.detailStatus) {
                          parts.push(`POST {} → ${row.detailStatus}`)
                        }
                        parts.push(t(messageKey))
                        rowDetail =
                          parts.join(' · ') +
                          (row.detailSnippet ? `: ${row.detailSnippet}` : '')
                      }
                    }
                    if (!rowDetail) {
                      if (probeInProgress) {
                        rowDetail = t('Waiting for probe…')
                      } else if (forwardingRouteCount > 0) {
                        rowDetail = t(
                          'Not probed · derived from configured routes'
                        )
                      } else {
                        rowDetail = t('Not probed')
                      }
                    }
                    let converterLabel: string | null = null
                    if (
                      row.kind === 'convert' ||
                      (row.kind === 'added' && row.target)
                    ) {
                      converterLabel = row.converter
                    }
                    return (
                      <div
                        key={row.endpoint.key}
                        className='grid grid-cols-1 gap-2 border-t px-4 py-3 first:border-t-0 lg:grid-cols-[minmax(0,11rem)_minmax(0,1fr)_minmax(0,14rem)] lg:gap-3'
                      >
                        <div className='flex min-w-0 flex-col'>
                          <span className='text-sm font-medium'>
                            {row.endpoint.label}
                          </span>
                          <span className='text-muted-foreground truncate font-mono text-[11px]'>
                            {row.endpoint.path}
                          </span>
                        </div>
                        <div className='flex min-w-0 flex-col gap-1'>
                          <div className='flex flex-wrap items-center gap-1.5'>
                            {kindBadges}
                            {kindDetail}
                          </div>
                          {converterLabel ? (
                            <span className='text-muted-foreground font-mono text-[10px] break-all'>
                              {converterLabel}
                            </span>
                          ) : null}
                        </div>
                        <div className='text-muted-foreground text-[11px] leading-relaxed break-words'>
                          {rowDetail}
                        </div>
                      </div>
                    )
                  })}
                </div>
                {autofilledPaths.size > 0 ? (
                  <div className='bg-muted/30 flex flex-wrap items-center justify-between gap-3 border-t px-4 py-3'>
                    <span className='inline-flex items-center gap-2 text-sm'>
                      <Check className='size-4' aria-hidden='true' />
                      {t(
                        'Filled {{count}} routes into the form; not saved yet.',
                        {
                          count: autofilledPaths.size,
                        }
                      )}
                    </span>
                    <Button
                      type='button'
                      variant='outline'
                      size='sm'
                      onClick={undoAutofill}
                    >
                      {t('Undo')}
                    </Button>
                  </div>
                ) : (
                  <div className='bg-muted/30 flex flex-wrap items-center justify-between gap-3 border-t px-4 py-3'>
                    <div className='flex flex-wrap gap-2'>
                      <Button
                        type='button'
                        variant='outline'
                        size='sm'
                        onClick={() => {
                          void probeUpstreamEndpoints()
                        }}
                        disabled={probeInProgress}
                      >
                        <Send data-icon='inline-start' />
                        {autofillProbeButtonLabel}
                      </Button>
                      <Button
                        type='button'
                        size='sm'
                        onClick={applyAutofill}
                        disabled={autofillFillDisabled}
                      >
                        <Check data-icon='inline-start' />
                        {autofillFillButtonLabel}
                      </Button>
                    </div>
                    <div className='text-muted-foreground text-right text-xs'>
                      {autofillStatusText}
                    </div>
                  </div>
                )}
                <p className='text-muted-foreground border-t border-dashed px-4 py-2 text-[11px]'>
                  {t(
                    'The probe sends empty JSON requests (POST {}): 400 / 401 / 429 mean the path exists, 404 means it does not. No tokens are consumed.'
                  )}
                </p>
              </>
            ) : (
              <div className='text-muted-foreground border-t px-4 py-3 text-xs'>
                {t(
                  'Off: routes are forwarded exactly as listed below, with no autofill.'
                )}
              </div>
            )}
            {baseUrlPathWarning ? (
              <p className='border-t border-dashed px-4 py-2 text-[11px] text-amber-600 dark:text-amber-400'>
                {t(
                  'base_url already includes an API path (such as /v1). Probes and forwarding append /v1/… to it and reach /v1/v1/…; keep base_url to the host or vendor prefix and put the endpoint path in the route.'
                )}
              </p>
            ) : null}
          </section>
          {/* APIDUO:endpoint-autofill:END */}
          <div className='flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between'>
            <div>
              <p className='font-medium'>{t('Forwarding Routes')}</p>
              <p className='text-muted-foreground text-xs'>
                {t('Add routes individually or replace them from a template.')}
              </p>
            </div>
            <div className='flex flex-wrap gap-2'>
              <Combobox
                options={availableIncomingPathOptions}
                value=''
                onValueChange={(incomingPath) => {
                  if (typeof incomingPath === 'string') addRoute(incomingPath)
                }}
                disabled={availableIncomingPathOptions.length === 0}
                className='w-full'
                placeholder={t('Add route')}
              />
              <Select
                value={null}
                onValueChange={(value) => {
                  if (typeof value === 'string') selectTemplate(value)
                }}
              >
                <SelectTrigger size='sm'>
                  <SelectValue placeholder={t('Add template')} />
                </SelectTrigger>
                <SelectContent align='end' alignItemWithTrigger={false}>
                  <SelectGroup>
                    {ADVANCED_CUSTOM_TEMPLATE_OPTIONS.map((template) => (
                      <SelectItem key={template.value} value={template.value}>
                        {t(template.label)}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={() => setExpandedRouteGroups(new Set())}
              >
                {t('Collapse all')}
              </Button>
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={() =>
                  setExpandedRouteGroups(
                    new Set(routeGroups.map((group) => group.incomingPath))
                  )
                }
              >
                {t('Expand all')}
              </Button>
            </div>
          </div>

          {validationError ? (
            <Alert variant='destructive'>
              <AlertDescription className='flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between'>
                <span>
                  {validationError.routeIndex !== undefined
                    ? `${t('Route')} ${validationError.routeIndex + 1}: `
                    : ''}
                  {t(validationError.message)}
                </span>
                {canFixCatchAllOrder ? (
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    onClick={fixCatchAllOrder}
                  >
                    {t('Fix order')}
                  </Button>
                ) : null}
              </AlertDescription>
            </Alert>
          ) : null}

          <div className='flex flex-col gap-3'>
            {routeGroups.map((routeGroup) => (
              <Collapsible
                key={routeGroup.incomingPath || 'advanced-custom-empty-path'}
                open={expandedRouteGroups.has(routeGroup.incomingPath)}
                onOpenChange={(expanded) =>
                  setExpandedRouteGroups((current) => {
                    const next = new Set(current)
                    if (expanded) next.add(routeGroup.incomingPath)
                    else next.delete(routeGroup.incomingPath)
                    return next
                  })
                }
                className='rounded-md border'
              >
                <CollapsibleTrigger
                  render={
                    <button
                      type='button'
                      className='hover:bg-muted/50 focus-visible:ring-ring/50 flex min-h-11 w-full items-center gap-3 rounded-md px-3 py-2 text-left outline-none focus-visible:ring-3'
                    />
                  }
                >
                  {expandedRouteGroups.has(routeGroup.incomingPath) ? (
                    <ChevronDown
                      className='size-4 shrink-0'
                      aria-hidden='true'
                    />
                  ) : (
                    <ChevronRight
                      className='size-4 shrink-0'
                      aria-hidden='true'
                    />
                  )}
                  <span className='min-w-0 flex-1'>
                    <span className='flex min-w-0 flex-wrap items-center gap-2'>
                      <span className='truncate font-medium'>
                        {getAdvancedCustomIncomingPathLabel(
                          routeGroup.incomingPath
                        )}
                      </span>
                      <RouteModeBadges
                        routes={routeGroup.routeRows.map(
                          (routeRow) => routeRow.route
                        )}
                      />
                    </span>
                    <span className='text-muted-foreground block truncate font-mono text-xs'>
                      {routeGroup.incomingPath}
                    </span>
                  </span>
                  <Badge variant='outline'>
                    {routeGroup.routeRows.length} {t('Routes')}
                  </Badge>
                </CollapsibleTrigger>
                <CollapsibleContent className='border-t'>
                  <RouteGroupEditor
                    group={routeGroup}
                    usedIncomingPaths={usedIncomingPaths}
                    validationError={validationError}
                    hideHeader
                    onAddRoute={() =>
                      addRouteForIncomingPath(routeGroup.incomingPath)
                    }
                    onIncomingPathChange={(nextIncomingPath) =>
                      updateGroupIncomingPath(routeGroup, nextIncomingPath)
                    }
                    onMoveRoute={(index, direction) =>
                      moveRouteWithinGroup(index, direction)
                    }
                    onMoveRouteToEnd={moveRouteToGroupEnd}
                    onRemoveRoute={removeRoute}
                    onRouteChange={updateRoute}
                  />
                </CollapsibleContent>
              </Collapsible>
            ))}
          </div>
        </TabsContent>

        <TabsContent value='models' className='p-4'>
          <ManagementRouteEditor
            route={modelListRoute}
            path={ADVANCED_CUSTOM_MODEL_LIST_PATH}
            title={ADVANCED_CUSTOM_MODEL_LIST_LABEL}
            description={t(
              'This route is used only by channel management to discover upstream models.'
            )}
            onChange={(route) =>
              setConfig((current) =>
                replaceAdvancedCustomManagementRoute(
                  current,
                  ADVANCED_CUSTOM_MODEL_LIST_PATH,
                  route
                )
              )
            }
          />
        </TabsContent>

        <TabsContent value='balance' className='p-4'>
          <ManagementRouteEditor
            route={balanceRoute}
            path={ADVANCED_CUSTOM_BALANCE_PATH}
            title={ADVANCED_CUSTOM_BALANCE_LABEL}
            description={t(
              'This route is used only by channel management to query the upstream balance.'
            )}
            onChange={(route) =>
              setConfig((current) =>
                replaceAdvancedCustomManagementRoute(
                  current,
                  ADVANCED_CUSTOM_BALANCE_PATH,
                  route
                )
              )
            }
          />
        </TabsContent>

        <TabsContent value='json' className='p-4'>
          <JsonCodeEditor
            value={jsonText}
            onChange={handleJsonChange}
            placeholder={stringifyAdvancedCustomConfig(
              getAdvancedCustomTemplateConfig(templateKey)
            )}
            heightClassName='h-[420px] min-h-[420px] max-h-[420px]'
            aria-invalid={Boolean(jsonError)}
            ariaLabel={t('Advanced text editing')}
          />
          <p className='text-muted-foreground mt-2 text-xs'>
            {t('Edit JSON text directly. Format will be validated on save.')}
          </p>
          {jsonError ? (
            <p className='text-destructive mt-1 text-xs'>{jsonError}</p>
          ) : null}
        </TabsContent>
      </Tabs>

      <ConfirmDialog
        open={templateConfirmOpen}
        onOpenChange={setTemplateConfirmOpen}
        title={t('Replace forwarding routes?')}
        desc={t(
          'This will remove {{removed}} forwarding routes and replace them with the {{template}} template ({{created}} routes). Model list and balance routes will be preserved.',
          {
            removed: routeRows.length,
            created: selectedTemplate?.config.advanced_routes?.length || 0,
            template: selectedTemplate?.label || '',
          }
        )}
        confirmText={t('Replace')}
        handleConfirm={applySelectedTemplate}
      />
    </Dialog>
  )
}

function ManagementRouteEditor({
  route,
  path,
  title,
  description,
  onChange,
}: {
  route: AdvancedCustomRoute | undefined
  path: string
  title: string
  description: string
  onChange: (route: AdvancedCustomRoute | null) => void
}) {
  const { t } = useTranslation()
  const authMode = route ? getAdvancedCustomAuthMode(route) : 'default'

  if (!route) {
    return (
      <div className='flex min-h-52 flex-col items-center justify-center gap-4 rounded-lg border border-dashed p-6 text-center'>
        <div>
          <p className='font-medium'>{title}</p>
          <p className='text-muted-foreground mt-1 max-w-lg text-sm'>
            {description}
          </p>
          <p className='text-muted-foreground mt-2 font-mono text-xs'>{path}</p>
        </div>
        <Button
          type='button'
          onClick={() => onChange(createAdvancedCustomManagementRoute(path))}
        >
          <Plus data-icon='inline-start' />
          {t('Add management route')}
        </Button>
      </div>
    )
  }

  const updateAuth = (
    field: Exclude<keyof NonNullable<AdvancedCustomRoute['auth']>, 'type'>,
    value: string
  ) => {
    if (!route.auth || route.auth.type === 'none') return
    onChange({
      ...route,
      auth: {
        type: route.auth.type,
        name: route.auth.name || '',
        value: route.auth.value || '',
        [field]: value,
      },
    })
  }

  return (
    <div className='flex flex-col gap-4 rounded-lg border p-4'>
      <div className='flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between'>
        <div>
          <p className='font-medium'>{title}</p>
          <p className='text-muted-foreground mt-1 text-sm'>{description}</p>
          <p className='text-muted-foreground mt-1 font-mono text-xs'>{path}</p>
        </div>
        <Button
          type='button'
          variant='ghost'
          size='sm'
          onClick={() => onChange(null)}
        >
          <Trash2 data-icon='inline-start' />
          {t('Delete')}
        </Button>
      </div>
      <div className='grid gap-4 md:grid-cols-2'>
        <FieldBlock label={t('Upstream path')}>
          <Input
            value={route.upstream_path || ''}
            onChange={(event) =>
              onChange({ ...route, upstream_path: event.target.value })
            }
            placeholder={
              path === ADVANCED_CUSTOM_MODEL_LIST_PATH
                ? '/v1/models'
                : '/dashboard/billing/credit_grants'
            }
          />
        </FieldBlock>
        <FieldBlock label={t('Auth')}>
          <Select
            value={authMode}
            onValueChange={(value) =>
              onChange({
                ...route,
                auth: buildAdvancedCustomAuth(
                  value as AdvancedCustomAuthMode,
                  route.auth
                ),
              })
            }
          >
            <SelectTrigger>
              <SelectValue className='min-w-0 truncate'>
                {t(getOptionLabel(ADVANCED_CUSTOM_AUTH_MODE_OPTIONS, authMode))}
              </SelectValue>
            </SelectTrigger>
            <SelectContent alignItemWithTrigger={false}>
              <SelectGroup>
                {ADVANCED_CUSTOM_AUTH_MODE_OPTIONS.map((option) => (
                  <SelectItem key={option.value} value={option.value}>
                    {t(option.label)}
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
        </FieldBlock>
        {authMode === 'header' || authMode === 'query' ? (
          <>
            <FieldBlock label={t('Auth name')}>
              <Input
                value={route.auth?.name || ''}
                onChange={(event) => updateAuth('name', event.target.value)}
                placeholder={
                  authMode === 'header' ? 'Authorization' : 'api_key'
                }
              />
            </FieldBlock>
            <FieldBlock label={t('Auth value')}>
              <Input
                value={route.auth?.value || ''}
                onChange={(event) => updateAuth('value', event.target.value)}
                placeholder={
                  authMode === 'header' ? 'Bearer {api_key}' : '{api_key}'
                }
              />
            </FieldBlock>
          </>
        ) : null}
      </div>
      <p className='text-muted-foreground text-xs'>
        {t(upstreamPathDescriptionKey)}
      </p>
    </div>
  )
}

function RouteGroupEditor({
  group,
  usedIncomingPaths,
  validationError,
  hideHeader = false,
  onAddRoute,
  onIncomingPathChange,
  onMoveRoute,
  onMoveRouteToEnd,
  onRemoveRoute,
  onRouteChange,
}: {
  group: AdvancedCustomRouteGroup
  usedIncomingPaths: ReadonlySet<string>
  validationError: ReturnType<typeof validateAdvancedCustomConfig>
  hideHeader?: boolean
  onAddRoute: () => void
  onIncomingPathChange: (incomingPath: string | null) => void
  onMoveRoute: (index: number, direction: -1 | 1) => void
  onMoveRouteToEnd: (index: number) => void
  onRemoveRoute: (index: number) => void
  onRouteChange: (index: number, patch: Partial<AdvancedCustomRoute>) => void
}) {
  const { t } = useTranslation()
  const incomingPath = group.incomingPath || '/v1/chat/completions'
  const isModelListGroup = incomingPath === ADVANCED_CUSTOM_MODEL_LIST_PATH
  const catchAllRoute = group.routeRows.find((routeRow) =>
    isCatchAllRoute(routeRow.route)
  )
  const catchAllRoutePosition = catchAllRoute
    ? group.routeRows.findIndex(
        (routeRow) => routeRow.index === catchAllRoute.index
      )
    : -1
  const hasCatchAll = catchAllRoute !== undefined
  const catchAllIsLast =
    !hasCatchAll || catchAllRoutePosition === group.routeRows.length - 1
  const groupHasError =
    validationError?.routeIndex !== undefined &&
    group.routeRows.some(
      (routeRow) => routeRow.index === validationError.routeIndex
    )

  return (
    <section
      className={cn(
        'border-border overflow-hidden rounded-md border',
        groupHasError && 'border-destructive/60'
      )}
    >
      {!hideHeader ? (
        <div className='bg-muted/20 flex flex-col gap-3 p-3 lg:flex-row lg:items-center lg:justify-between'>
          <div className='flex min-w-0 flex-1 flex-col gap-2'>
            <div className='flex flex-wrap items-center gap-2'>
              <span className='text-sm font-medium'>{t('Route group')}</span>
              <Badge variant='secondary'>
                {group.routeRows.length} {t('Routes')}
              </Badge>
              {isModelListGroup ? (
                <Badge variant='outline'>
                  {ADVANCED_CUSTOM_MODEL_LIST_LABEL}
                </Badge>
              ) : (
                <Badge variant={hasCatchAll ? 'outline' : 'secondary'}>
                  {hasCatchAll ? t('Fallback route') : t('Model-scoped only')}
                </Badge>
              )}
              {!isModelListGroup && !catchAllIsLast ? (
                <Badge variant='destructive'>
                  {t('Fallback must be last')}
                </Badge>
              ) : null}
            </div>
            <Combobox
              options={ADVANCED_CUSTOM_INCOMING_PATH_OPTIONS.map((option) => ({
                ...option,
                description: option.value,
                disabled:
                  (option.value !== incomingPath &&
                    usedIncomingPaths.has(option.value)) ||
                  (option.value === ADVANCED_CUSTOM_MODEL_LIST_PATH &&
                    group.routeRows.length > 1),
              }))}
              value={incomingPath}
              onValueChange={onIncomingPathChange}
              className='h-9 max-w-full lg:max-w-[420px]'
            />
          </div>
        </div>
      ) : null}

      <div className={cn('px-3 py-2', !hideHeader && 'border-t')}>
        <div className='flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between'>
          <p className='text-muted-foreground text-xs leading-relaxed'>
            {isModelListGroup
              ? t(
                  'This route discovers upstream OpenAI models and cannot be split or matched by client model rules.'
                )
              : t(
                  'Routes with the same incoming path are split by client model rules. Unmatched requests use the final fallback.'
                )}
          </p>
          {!isModelListGroup ? (
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={onAddRoute}
            >
              <Plus data-icon='inline-start' aria-hidden='true' />
              {t('Add split')}
            </Button>
          ) : null}
        </div>
        {groupHasError && validationError ? (
          <p className='text-destructive mt-1 text-xs'>
            {validationError.routeIndex !== undefined
              ? `${t('Route')} ${validationError.routeIndex + 1}: `
              : ''}
            {t(validationError.message)}
          </p>
        ) : null}
      </div>

      <div
        className={cn(
          'text-muted-foreground hidden items-center gap-2 border-t bg-muted/10 px-3 py-2 text-xs font-medium lg:grid',
          routeEditorGridClassName
        )}
      >
        <span>{t('Route')}</span>
        <span className='inline-flex items-center gap-1'>
          {t('Client model')}
          <ModelRuleHelpPopover />
        </span>
        <span>{t('Upstream path')}</span>
        <span>{t('Converter')}</span>
        <span>{t('Auth')}</span>
        <span className='inline-flex items-center gap-1'>
          {t('Pass-through')}
          <PassThroughHelpPopover />
        </span>
        <span className='text-right'>{t('Actions')}</span>
      </div>

      <div className='divide-y'>
        {group.routeRows.map((routeRow, position) => {
          const canMoveUp = position > 0
          const canMoveDown = position < group.routeRows.length - 1
          const catchAllOutOfOrder =
            isCatchAllRoute(routeRow.route) && canMoveDown
          const routeErrorMessage =
            validationError?.routeIndex === routeRow.index
              ? validationError.message
              : undefined

          return (
            <RouteEditor
              key={routeRow.routeKey}
              route={routeRow.route}
              index={routeRow.index}
              errorMessage={routeErrorMessage}
              canMoveUp={canMoveUp}
              canMoveDown={canMoveDown}
              catchAllOutOfOrder={catchAllOutOfOrder}
              onChange={(patch) => onRouteChange(routeRow.index, patch)}
              onMoveDown={() => onMoveRoute(routeRow.index, 1)}
              onMoveUp={() => onMoveRoute(routeRow.index, -1)}
              onMoveCatchAllToEnd={() => onMoveRouteToEnd(routeRow.index)}
              onRemove={() => onRemoveRoute(routeRow.index)}
            />
          )
        })}
      </div>
    </section>
  )
}

function RouteEditor({
  route,
  index,
  errorMessage,
  canMoveUp,
  canMoveDown,
  catchAllOutOfOrder,
  onChange,
  onMoveUp,
  onMoveDown,
  onMoveCatchAllToEnd,
  onRemove,
}: {
  route: AdvancedCustomRoute
  index: number
  errorMessage?: string
  canMoveUp: boolean
  canMoveDown: boolean
  catchAllOutOfOrder: boolean
  onChange: (patch: Partial<AdvancedCustomRoute>) => void
  onMoveUp: () => void
  onMoveDown: () => void
  onMoveCatchAllToEnd: () => void
  onRemove: () => void
}) {
  const { t } = useTranslation()
  const converter = route.converter || 'none'
  const authMode = getAdvancedCustomAuthMode(route)
  const incomingPath =
    route.incoming_path || getDefaultAdvancedCustomIncomingPath(converter)
  const isModelListRoute = incomingPath === ADVANCED_CUSTOM_MODEL_LIST_PATH
  const converterOptions = useMemo(
    () => getAdvancedCustomConverterOptions(incomingPath),
    [incomingPath]
  )
  const converterTriggerLabel =
    ADVANCED_CUSTOM_CONVERTER_OPTIONS.find(
      (option) => option.value === converter
    )?.triggerLabel || converter
  const authLabel = getOptionLabel(ADVANCED_CUSTOM_AUTH_MODE_OPTIONS, authMode)
  const modelsInputValue = route.models?.join(', ') || ''
  const parsedRouteModels = parseAdvancedCustomRouteModels(modelsInputValue)
  const isFallback = !isModelListRoute && parsedRouteModels.length === 0
  const passThroughAllowed =
    !isModelListRoute && isAdvancedCustomPassThroughAllowed(converter)
  const passThroughEnabled =
    passThroughAllowed && route.pass_through_body_enabled === true

  const setConverter = (nextConverter: AdvancedCustomConverter) => {
    let nextIncomingPath = incomingPath
    if (!isAdvancedCustomIncomingPathAllowed(nextIncomingPath, nextConverter)) {
      nextIncomingPath = getDefaultAdvancedCustomIncomingPath(nextConverter)
    }
    const defaults = getAdvancedCustomConverterDefaults(
      nextConverter,
      nextIncomingPath
    )
    onChange({
      converter: nextConverter,
      incoming_path: nextIncomingPath,
      upstream_path: defaults.upstream_path,
      auth: defaults.auth,
      pass_through_body_enabled: isAdvancedCustomPassThroughAllowed(
        nextConverter
      )
        ? route.pass_through_body_enabled
        : false,
    })
  }

  const setAuthMode = (mode: AdvancedCustomAuthMode) => {
    onChange({ auth: buildAdvancedCustomAuth(mode, route.auth) })
  }

  const setModelsInput = (value: string) => {
    onChange({
      models: value === '' ? [] : value.split(','),
    })
  }

  const normalizeModelsInput = (value: string) => {
    onChange({ models: parseAdvancedCustomRouteModels(value) })
  }

  const updateAuth = (
    field: Exclude<keyof NonNullable<AdvancedCustomRoute['auth']>, 'type'>,
    value: string
  ) => {
    const currentAuth = route.auth
    if (!currentAuth || currentAuth.type === 'none') return
    onChange({
      auth: {
        type: currentAuth.type as AdvancedCustomAuthType,
        name: currentAuth.name || '',
        value: currentAuth.value || '',
        [field]: value,
      },
    })
  }

  return (
    <div
      className={cn(
        'flex flex-col gap-4 px-4 py-4 lg:gap-2 lg:px-3 lg:py-3',
        errorMessage && 'bg-destructive/5'
      )}
    >
      <div
        className={cn(
          'grid gap-4 md:grid-cols-2 lg:items-center lg:gap-2',
          routeEditorGridClassName
        )}
      >
        <div className='flex min-w-0 items-start justify-between gap-3 md:col-span-2 lg:col-span-1'>
          <div className='min-w-0 space-y-2'>
            <div className='flex min-w-0 flex-wrap items-center gap-2'>
              <div className='text-sm font-medium'>
                {t('Route')} {index + 1}
              </div>
              {isModelListRoute ? (
                <Badge variant='outline'>
                  {ADVANCED_CUSTOM_MODEL_LIST_LABEL}
                </Badge>
              ) : null}
              {!isModelListRoute && isFallback ? (
                <Badge variant='outline'>{t('Fallback')}</Badge>
              ) : null}
              <RouteModeBadges routes={[route]} />
            </div>
          </div>
          <div className='flex shrink-0 items-center gap-1 lg:hidden'>
            <TooltipIconButton
              label={t('Move route up')}
              icon={ArrowUp}
              disabled={!canMoveUp}
              onClick={onMoveUp}
            />
            <TooltipIconButton
              label={t('Move route down')}
              icon={ArrowDown}
              disabled={!canMoveDown}
              onClick={onMoveDown}
            />
            {catchAllOutOfOrder ? (
              <TooltipIconButton
                label={t('Move fallback to end')}
                icon={ArrowDownToLine}
                onClick={onMoveCatchAllToEnd}
              />
            ) : null}
            <TooltipIconButton
              label={t('Delete')}
              icon={Trash2}
              onClick={onRemove}
            />
          </div>
        </div>

        <FieldBlock
          label={
            <span className='inline-flex items-center gap-1'>
              {t('Client model')}
              <ModelRuleHelpPopover />
            </span>
          }
          className='lg:gap-1'
          labelClassName='lg:sr-only'
        >
          {isModelListRoute && parsedRouteModels.length === 0 ? (
            <div className='flex h-9 items-center'>
              <Badge variant='outline'>
                {ADVANCED_CUSTOM_MODEL_LIST_LABEL}
              </Badge>
            </div>
          ) : (
            <>
              <Input
                value={modelsInputValue}
                onChange={(event) => setModelsInput(event.target.value)}
                onBlur={(event) => normalizeModelsInput(event.target.value)}
                placeholder={
                  isFallback
                    ? t('Leave empty for fallback')
                    : t('e.g. gpt-4o, gemini-2.5-flash')
                }
                aria-invalid={Boolean(errorMessage)}
              />
              <div className='flex flex-wrap gap-1'>
                {isFallback ? (
                  <Badge variant='outline'>{t('Fallback')}</Badge>
                ) : (
                  parsedRouteModels.map((model) => {
                    const ruleKind = getAdvancedCustomModelRuleKind(model)
                    const displayModel =
                      ruleKind === 'regex'
                        ? getAdvancedCustomRegexModelPattern(model) || model
                        : model
                    return (
                      <Badge
                        key={model}
                        variant={ruleKind === 'regex' ? 'outline' : 'secondary'}
                        className='max-w-full gap-1.5 font-mono'
                      >
                        <span className='font-sans text-[10px] font-semibold tracking-normal uppercase'>
                          {t(ruleKind === 'regex' ? 'Regex' : 'Exact')}
                        </span>
                        <span className='truncate'>{displayModel}</span>
                      </Badge>
                    )
                  })
                )}
              </div>
            </>
          )}
        </FieldBlock>

        <FieldBlock
          label={t('Upstream path')}
          className='lg:gap-1'
          labelClassName='lg:sr-only'
        >
          <Input
            value={route.upstream_path || ''}
            onChange={(event) =>
              onChange({
                upstream_path: event.target.value,
              })
            }
            placeholder={getAdvancedCustomUpstreamPathPlaceholder(
              converter,
              incomingPath
            )}
          />
          <p className='text-muted-foreground text-xs leading-relaxed lg:hidden'>
            {t(upstreamPathDescriptionKey)}
          </p>
        </FieldBlock>

        <FieldBlock
          label={t('Converter')}
          className='lg:gap-1'
          labelClassName='lg:sr-only'
        >
          <Select
            value={converter}
            disabled={isModelListRoute && converter === 'none'}
            onValueChange={(value) =>
              setConverter(value as AdvancedCustomConverter)
            }
          >
            <SelectTrigger className='w-full max-w-full lg:h-8'>
              <SelectValue className='min-w-0 truncate'>
                {t(converterTriggerLabel)}
              </SelectValue>
            </SelectTrigger>
            <SelectContent
              alignItemWithTrigger={false}
              className={longSelectContentClass}
            >
              <SelectGroup>
                {converterOptions.map((option) => (
                  <SelectItem
                    key={option.value}
                    value={option.value}
                    className={longSelectItemClass}
                  >
                    <span className='min-w-0 leading-snug break-words whitespace-normal'>
                      {t(option.label)}
                    </span>
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
        </FieldBlock>

        <FieldBlock
          label={t('Auth')}
          className='lg:gap-1'
          labelClassName='lg:sr-only'
        >
          <Select
            value={authMode}
            onValueChange={(value) =>
              setAuthMode(value as AdvancedCustomAuthMode)
            }
          >
            <SelectTrigger className='w-full max-w-full lg:h-8'>
              <SelectValue className='min-w-0 truncate'>
                {t(authLabel)}
              </SelectValue>
            </SelectTrigger>
            <SelectContent alignItemWithTrigger={false}>
              <SelectGroup>
                {ADVANCED_CUSTOM_AUTH_MODE_OPTIONS.map((option) => (
                  <SelectItem key={option.value} value={option.value}>
                    {t(option.label)}
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
        </FieldBlock>

        <FieldBlock
          label={
            <span className='inline-flex items-center gap-1'>
              {t('Pass-through')}
              <PassThroughHelpPopover />
            </span>
          }
          className='lg:gap-1'
          labelClassName='lg:sr-only'
        >
          <div className='flex h-9 items-center lg:h-8'>
            <Switch
              checked={passThroughEnabled}
              disabled={!passThroughAllowed}
              aria-label={t('Pass-through')}
              onCheckedChange={(checked) =>
                onChange({ pass_through_body_enabled: checked })
              }
            />
          </div>
          <p className='text-muted-foreground text-xs leading-relaxed lg:hidden'>
            {t(passThroughDescriptionKey)}
          </p>
        </FieldBlock>

        <div className='hidden items-center justify-end gap-1 lg:flex'>
          <TooltipIconButton
            label={t('Move route up')}
            icon={ArrowUp}
            disabled={!canMoveUp}
            onClick={onMoveUp}
          />
          <TooltipIconButton
            label={t('Move route down')}
            icon={ArrowDown}
            disabled={!canMoveDown}
            onClick={onMoveDown}
          />
          {catchAllOutOfOrder ? (
            <TooltipIconButton
              label={t('Move fallback to end')}
              icon={ArrowDownToLine}
              onClick={onMoveCatchAllToEnd}
            />
          ) : null}
          <TooltipIconButton
            label={t('Delete')}
            icon={Trash2}
            onClick={onRemove}
          />
        </div>
      </div>

      {errorMessage ? (
        <p className='text-destructive text-xs'>{t(errorMessage)}</p>
      ) : null}

      {authMode === 'header' || authMode === 'query' ? (
        <>
          <Separator className='lg:hidden' />
          <div
            className={cn(
              'grid gap-4 md:grid-cols-2 lg:items-end lg:gap-2 lg:border-t lg:pt-2',
              routeEditorGridClassName
            )}
          >
            <span className='hidden lg:block' aria-hidden='true' />
            <FieldBlock
              label={t('Auth name')}
              className='lg:gap-1'
              labelClassName='lg:text-xs'
            >
              <Input
                value={route.auth?.name || ''}
                onChange={(event) => updateAuth('name', event.target.value)}
                placeholder={
                  authMode === 'header' ? 'Authorization' : 'api_key'
                }
              />
            </FieldBlock>
            <FieldBlock
              label={t('Auth value')}
              className='lg:gap-1'
              labelClassName='lg:text-xs'
            >
              <Input
                value={route.auth?.value || ''}
                onChange={(event) => updateAuth('value', event.target.value)}
                placeholder={
                  authMode === 'header' ? 'Bearer {api_key}' : '{api_key}'
                }
              />
            </FieldBlock>
            <span className='hidden lg:block' aria-hidden='true' />
            <span className='hidden lg:block' aria-hidden='true' />
            <span className='hidden lg:block' aria-hidden='true' />
            <span className='hidden lg:block' aria-hidden='true' />
          </div>
        </>
      ) : null}
    </div>
  )
}

function PassThroughHelpPopover() {
  const { t } = useTranslation()

  return (
    <Popover>
      <PopoverTrigger
        render={
          <Button
            type='button'
            variant='ghost'
            size='icon'
            className='text-muted-foreground hover:text-foreground size-6'
            aria-label={t('Pass-through help')}
          />
        }
      >
        <Info className='size-3.5' aria-hidden='true' />
      </PopoverTrigger>
      <PopoverContent
        align='start'
        side='bottom'
        sideOffset={8}
        className='w-[min(22rem,calc(100vw-2rem))] p-3'
      >
        <PopoverHeader className='gap-1'>
          <PopoverTitle>{t('Pass-through')}</PopoverTitle>
          <PopoverDescription className='text-xs leading-relaxed'>
            {t(passThroughDescriptionKey)}
          </PopoverDescription>
        </PopoverHeader>
      </PopoverContent>
    </Popover>
  )
}

function ModelRuleHelpPopover() {
  const { t } = useTranslation()

  return (
    <Popover>
      <PopoverTrigger
        render={
          <Button
            type='button'
            variant='ghost'
            size='icon'
            className='text-muted-foreground hover:text-foreground size-6'
            aria-label={t('Client model matching help')}
          />
        }
      >
        <Info className='size-3.5' aria-hidden='true' />
      </PopoverTrigger>
      <PopoverContent
        align='start'
        side='bottom'
        sideOffset={8}
        className='w-[min(22rem,calc(100vw-2rem))] gap-3 p-3'
      >
        <PopoverHeader className='gap-1'>
          <PopoverTitle>{t('Client model matching')}</PopoverTitle>
          <PopoverDescription className='text-xs leading-relaxed'>
            {t(
              'Rules match the original model value from the client request body.'
            )}
          </PopoverDescription>
        </PopoverHeader>
        <div className='text-muted-foreground space-y-2 text-xs leading-relaxed'>
          <p>
            {t(
              'Use exact model names such as gpt-4o, or regex rules prefixed with re: such as re:^gemini-.'
            )}
          </p>
          <p>
            {t(
              'Separate multiple rules with English commas. For regex patterns that need commas, switch to JSON Text.'
            )}
          </p>
          <p>
            {t(
              'Leave the final split empty as the fallback for models not matched above.'
            )}
          </p>
        </div>
      </PopoverContent>
    </Popover>
  )
}

function TooltipIconButton({
  label,
  icon: Icon,
  disabled,
  onClick,
}: {
  label: string
  icon: LucideIcon
  disabled?: boolean
  onClick: () => void
}) {
  return (
    <TooltipProvider delay={100}>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              type='button'
              variant='ghost'
              size='icon'
              disabled={disabled}
              onClick={onClick}
            />
          }
        >
          <Icon data-icon='inline-start' aria-hidden='true' />
          <span className='sr-only'>{label}</span>
        </TooltipTrigger>
        <TooltipContent side='top'>{label}</TooltipContent>
      </Tooltip>
    </TooltipProvider>
  )
}

function FieldBlock({
  label,
  className,
  labelClassName,
  children,
}: {
  label: ReactNode
  className?: string
  labelClassName?: string
  children: ReactNode
}) {
  return (
    <div className={cn('flex min-w-0 flex-col gap-2', className)}>
      <span className={cn('text-sm font-medium', labelClassName)}>{label}</span>
      {children}
    </div>
  )
}
/* APIDUO:legacy-unmarked:END */
