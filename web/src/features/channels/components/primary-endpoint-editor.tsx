import {
  ArrowRight,
  ChevronRight,
  CornerDownRight,
  MoreHorizontal,
  Trash2,
} from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Combobox } from '@/components/ui/combobox'
import { Input } from '@/components/ui/input'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { apiduoBlockMark } from '@/features/apiduo-marks/marks'
import { isImageModelName } from '@/features/apiduo-playground/lib/model-kind'
import {
  ADVANCED_CUSTOM_INCOMING_PATH_OPTIONS,
  getAdvancedCustomConverterOptions,
  getAdvancedCustomIncomingPathLabel,
} from '@/features/channels/lib/advanced-custom'
import {
  type ImageEnhanceSettings,
  type ImageEnhanceStep,
  type ImageProtocolSettings,
  IMAGE_PROTOCOL_UPSTREAMS,
  MAX_ENHANCE_STEPS,
} from '@/features/channels/lib/image-protocol-settings'
import {
  addDerivation,
  applyPrimaryEndpoint,
  buildDerivations,
  DEFAULT_PRIMARY_ENDPOINT,
  type RouteDerivation,
  looksLikeImagePath,
  patchDerivation,
  removeDerivation,
  resolveDefaultPrimaryEndpoint,
  resolvePrimaryEndpoint,
  seedPrimaryRoute,
} from '@/features/channels/lib/primary-endpoint'
import type { AdvancedCustomRoute } from '@/features/channels/types'
import { converterLabel } from '@/features/protocol-matrix/lib/mode-label'
import { cn } from '@/lib/utils'

// 顺序与 IMAGE_PROTOCOL_UPSTREAMS 一一对应（解构命名即文档）。
// 每张卡只说两件事：图生图走哪、用什么编码——这正是两种布局的全部差别。
const [IMAGE_SHAPE_SINGLE, IMAGE_SHAPE_DUAL, IMAGE_SHAPE_GEMINI] =
  IMAGE_PROTOCOL_UPSTREAMS

// 入口列表每行一个 grid，第三列必须写成固定宽而不是 auto：
// auto 会按每行自己的内容算列宽（两行是「更多/删除」按钮、三行是「图片协议接管」徽标），
// 于是中间那列「主端点」在两类行里各落一个 x，竖着看就是错开的。
const ENTRY_ROW_GRID =
  'grid grid-cols-1 items-center gap-2 px-4 py-2 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.05fr)_7.5rem]'

// 每张卡只回答一个问题：主端点在上游落成几条路径。
// 不复述下游请求类型——下游只认主端点，那是另一层的事（见入口卡的「入口去向」）。
const IMAGE_SHAPE_CARDS = [
  {
    value: IMAGE_SHAPE_SINGLE.value,
    title: 'One upstream path',
    subtitle: IMAGE_SHAPE_SINGLE.label,
    rows: [{ label: 'Every request', target: 'primary', encoding: 'JSON' }],
    note: 'Image references stay in the JSON body; mask is not forwarded.',
    dual: false,
  },
  {
    value: IMAGE_SHAPE_DUAL.value,
    title: 'Two upstream paths',
    subtitle: IMAGE_SHAPE_DUAL.label,
    rows: [
      { label: 'Without an image', target: 'primary', encoding: 'JSON' },
      { label: 'With an image', target: 'edit', encoding: 'multipart' },
    ],
    note: 'Image and mask are uploaded as files.',
    dual: true,
  },
  {
    value: IMAGE_SHAPE_GEMINI.value,
    title: 'One upstream path',
    subtitle: IMAGE_SHAPE_GEMINI.label,
    // Gemini 不落主端点：路径由 Base URL、版本和模型名拼出，所以这一行不能
    // 回显 primary（那会让页面写着 /v1/images/generations，实际发到 /v1beta）。
    rows: [{ label: 'Every request', target: 'gemini', encoding: 'JSON' }],
    note: 'References become inlineData; the path is base URL + version + /models/…:generateContent. Every entry on this channel returns an image, so keep the channel image-only.',
    dual: false,
  },
] as const

/**
 * 主端点：一个渠道对上游只讲一种「母语」。
 *
 * 开关默认关闭——关着时这一页与 new-api 完全一致：每个入口各按 `advanced_routes`
 * 里的上游转发，报文原样，既不折叠也不改写。打开之后才声明 `primary_endpoint`，
 * 空 upstream 的路由跟随它。
 *
 * 页面只允许「主端点」被声明一次：入口表里的落点默认写「跟随主端点」而不是把
 * 那个地址再抄一遍，否则同一个 URL 会在标题、输入框、每行落点里各出现一次，
 * 用户看不出哪一处才是源头。同理，转换器与透传收进行尾的菜单——它们与
 * 「路由转发」页签编辑的是同一份数据，摆成两列只是让同一字段看上去像两件事。
 */
export function PrimaryEndpointEditor(props: {
  routes: AdvancedCustomRoute[]
  models?: string
  /** 渠道的 base_url。数据流的第三段（上游）要它才讲得完整。 */
  baseUrl?: string
  primaryEndpoint?: string
  onChange: (routes: AdvancedCustomRoute[]) => void
  onPrimaryEndpointChange?: (primary: string) => void
  imageProtocol?: ImageProtocolSettings | null
  onImageProtocolChange?: (next: ImageProtocolSettings | null) => void
}) {
  const { t } = useTranslation()
  const declared = (props.primaryEndpoint || '').trim()
  // 输入框允许清空后再填：清空时不能让整块（含开关）自己收起，
  // 否则用户删一个字，页面就跳回关闭态。
  const [keepOpen, setKeepOpen] = useState(false)
  const protocolOn = props.imageProtocol?.enabled === true
  const enabled = declared !== '' || protocolOn || keepOpen
  // 下拉触发器要显示可读标签，不能把存储值（seedream）直接摆在页面上：
  // base-ui 的 SelectValue 在选项是延迟挂载时拿不到 label，会退回原始 value。
  const upstreamLayout =
    props.imageProtocol?.upstream || IMAGE_PROTOCOL_UPSTREAMS[1].value
  const upstreamLayoutLabel =
    IMAGE_PROTOCOL_UPSTREAMS.find((option) => option.value === upstreamLayout)
      ?.label || upstreamLayout
  // 从端点只存在于双端点布局：单端点没有第二个地址可覆盖，
  // 摆一个永远填不进去的输入框等于让用户怀疑自己配漏了。
  const dualEndpoint = upstreamLayout === IMAGE_PROTOCOL_UPSTREAMS[1].value

  // 编排：没有步骤等同于没配，与读接口的口径一致（见 image-protocol-settings）。
  const enhance = props.imageProtocol?.enhance ?? null
  const enhanceOn = enhance?.enabled === true
  const enhanceSteps = enhance?.steps ?? []
  // 仅用于编辑器的稳定行标识，不落渠道配置；删除前一步时后一步不复用旧 DOM。
  const [enhanceStepKeys, setEnhanceStepKeys] = useState(() =>
    Array.from({ length: MAX_ENHANCE_STEPS }, () => crypto.randomUUID())
  )
  const updateEnhance = (patch: Partial<ImageEnhanceSettings>) => {
    props.onImageProtocolChange?.({
      ...props.imageProtocol,
      enabled: true,
      enhance: { ...enhance, ...patch },
    })
  }
  const updateStep = (index: number, patch: Partial<ImageEnhanceStep>) => {
    updateEnhance({
      steps: enhanceSteps.map((step, i) =>
        i === index ? { ...step, ...patch } : step
      ),
    })
  }

  // 未声明时输入框用路由推导值当 placeholder：地址只出现一次，
  // 且用户能立刻看出「现在实际发到哪里」。
  const derived = useMemo(
    () => resolvePrimaryEndpoint(props.routes),
    [props.routes]
  )
  // 🔴 不能用 `enabled ? declared : derived` 作中心值：图片协议开着而主端点没声明时
  // enabled 为 true、declared 为空串，于是每条路由的 upstream 都不等于中心，
  // 整张表被判成「全部显式覆盖」——地址会在每行重复一遍，正是这次要消掉的冗余。
  // 中心值只取决于「有没有声明」，开关只管界面展开。
  const primary = declared || derived
  const derivations = useMemo(
    () => buildDerivations(props.routes, primary),
    [props.routes, primary]
  )

  // 模型清单先于开关打开就需要：它决定「这个渠道是不是图片渠道」，进而决定
  // 打开开关时种图片地址还是 chat 地址。
  const modelList = (props.models || '')
    .split(',')
    .map((item) => item.trim())
    .filter(Boolean)
  const imageOnlyChannel =
    modelList.length > 0 && modelList.every((name) => isImageModelName(name))
  // 图片渠道的三个信号：协议已开、声明模型全是图片模型、路由里已有图片入口或落点。
  // 任一成立，主端点默认值就不能从 chat 路由推导——图片协议不认 chat 主端点。
  const imageChannel =
    protocolOn ||
    imageOnlyChannel ||
    props.routes.some(
      (route) =>
        looksLikeImagePath(route.incoming_path || '') ||
        looksLikeImagePath(route.upstream_path || '')
    )
  // 只有「声明了模型、且不全是图片模型」才算文本渠道：它的主端点仍按上游众数推导。
  // 模型没填的新渠道一律按图片渠道处理——新增渠道时路由往往只有一条 OpenAI Chat，
  // 按众数推导会让每个图片渠道都要手工改一次主端点。
  const textChannel = modelList.length > 0 && !imageOnlyChannel

  // 协议接管时，五个默认入口即使没写路由也在服务；把它们并进「入口去向」，
  // 否则表格里只有一条，读者会以为其余四条不生效。协议关闭时服务的就是路由表，
  // 计数必须跟着同一个集合走，否则会出现「5 个入口」对着一张 1 行的表。
  const servedEntries = useMemo(() => {
    const declaredEntries = derivations.map((row) => row.incomingPath)
    if (!protocolOn) return declaredEntries
    // 五个默认入口按协议里的固定顺序排（generations → edits → chat → responses →
    // gemini），不跟随路由表的书写顺序。否则同一条链路会因为「先加了哪几条路由」
    // 排出不同的入口顺序：4 条路由的渠道把 Responses 顶到最后，3 条路由的渠道
    // 又把它排在 Gemini 前面。路由表里的其它入口（tools/search 等）附在末尾。
    const extras = declaredEntries.filter(
      (entry) => !IMAGE_PROTOCOL_DEFAULT_ENTRIES.some((path) => path === entry)
    )
    return [...IMAGE_PROTOCOL_DEFAULT_ENTRIES, ...extras]
  }, [derivations, protocolOn])

  // 协议接管、路由表里却没有的那几条：列表里补成只读行。数字与行数同源，
  // 否则「5 个入口」只能靠页脚那串小字去解释。
  const protocolOnlyEntries = useMemo(
    () =>
      protocolOn
        ? servedEntries.filter(
            (entry) => !derivations.some((row) => row.incomingPath === entry)
          )
        : [],
    [derivations, protocolOn, servedEntries]
  )

  const [advancedOpen, setAdvancedOpen] = useState(false)
  // 落点单元格平时是「跟随主端点」，点了才变成输入框。用入口路径当键，
  // 同一入口的多条路由本来就共享一个落点。
  const [editingPath, setEditingPath] = useState<string | null>(null)

  const availablePaths = useMemo(
    () =>
      ADVANCED_CUSTOM_INCOMING_PATH_OPTIONS.filter(
        // 协议接管时按「实际服务的入口」过滤：五个默认入口已经接管，再加一条
        // 是死配置——保存后它永远不会被读到。
        (option) =>
          !(
            protocolOn
              ? servedEntries
              : derivations.map((row) => row.incomingPath)
          ).includes(option.value)
      ),
    [derivations, protocolOn, servedEntries]
  )

  const setEnabled = (next: boolean) => {
    setKeepOpen(next)
    setEditingPath(null)
    if (next) {
      // 打开时先看路由里已有的 generations 落点，再看这个渠道是不是图片渠道，
      // 最后才沿用众数：图片渠道不能把 chat 路径写进主端点，协议会折回别处，
      // 页面存的地址和请求实际发的地址就不是同一个。
      const fallback =
        resolveDefaultPrimaryEndpoint(props.routes, { textChannel }) ||
        DEFAULT_PRIMARY_ENDPOINT
      // 空路由表要先种一条派生，否则打开开关后保存会被「至少一条路由」拦住。
      const seeded = seedPrimaryRoute(props.routes, fallback)
      props.onPrimaryEndpointChange?.(fallback)
      props.onChange(
        applyPrimaryEndpoint(seeded, fallback, { deriveToEmpty: true })
      )
      if (!props.imageProtocol && looksLikeImagePath(fallback)) {
        // 布局从现有路由推断：edits 已经指向 /images/edits 说明上游是双端点，
        // 否则按单端点（图片内联进 JSON）处理。猜错的话在「协议细节」里能改。
        const editsRow = derivations.find(
          (row) => row.incomingPath === '/v1/images/edits'
        )
        const editsUpstream = (editsRow?.upstreamPath || '').replace(/\/+$/, '')
        const dual = editsUpstream.endsWith('/v1/images/edits')
        props.onImageProtocolChange?.({
          enabled: true,
          upstream: dual
            ? IMAGE_PROTOCOL_UPSTREAMS[1].value
            : IMAGE_PROTOCOL_UPSTREAMS[0].value,
        })
      }
      return
    }
    // 关闭：先把「跟随主端点」的路由写实，再清掉声明，配置仍然可跑。
    props.onChange(applyPrimaryEndpoint(props.routes, declared))
    props.onPrimaryEndpointChange?.('')
    props.onImageProtocolChange?.(null)
  }

  const setPath = (value: string) => {
    setKeepOpen(true)
    const next = value.trim()
    props.onChange(
      applyPrimaryEndpoint(props.routes, next, { deriveToEmpty: true })
    )
    props.onPrimaryEndpointChange?.(next)
    // 以前这里在「输入值不像图片路径」时直接清掉 image_protocol —— 但输入过程会经过
    // 空串和半截路径（`/`、`/v1/im`），等于用户刚改一个字就把协议丢了，填回去也不会恢复。
    // 现在保留用户的输入：协议开不开由开关决定，页面只说明这种组合会折叠到哪里。
  }

  // 形状错误只报第一条：两条同时出现时，用户会以为要同时满足两个条件。
  // 「末段必须是 generations」只对图片渠道成立：纯 chat 渠道主端点写
  // /v1/chat/completions 是合法的（后端只校验形状），报红等于让用户去修一个
  // 并不存在的问题。
  let pathError: string | null = null
  if (declared && !declared.startsWith('/')) {
    pathError = t('Primary endpoint must be a path starting with /.')
  } else if (
    declared &&
    (imageChannel || looksLikeImagePath(declared)) &&
    !declared.endsWith('/generations')
  ) {
    pathError = t(
      'This path does not end with generations, so image requests will not land where the protocol expects.'
    )
  }

  // 只声明图片模型、且还没有任何主端点配置的渠道，是「图片渠道的默认值不顺手」那一类：
  // 空着就是哑管道，用户得自己摸索出主端点 + 协议两件事。这里给一条可见的建议，
  // 而不是在建渠道时静默写配置——静默写入会让「同时服务 chat 的渠道」被折叠掉。
  const protocolSummary = protocolOn
    ? `${t('Image protocol on')} · ${t(upstreamLayoutLabel)}`
    : ''

  // 数据流的第三段：上游是谁。只去掉协议头，保留 host 后面的路径段——
  // 有些渠道的 base_url 带 /v1，砍掉就会让人以为请求打到别的目录。
  const upstreamTarget = upstreamEndpointLabel(props.baseUrl)

  // 图生图的落点预览：显式覆盖优先，否则按后端 `deriveEditPath` 的同一规则算，
  // 卡片上写的路径就是请求真的会去的路径。前端只做预览，保存后仍以后端为准。
  const editPathPreview =
    (props.imageProtocol?.edit_path || '').trim() ||
    deriveEditPathPreview(primary)

  return (
    <div
      className='flex flex-col gap-3'
      data-apiduo={apiduoBlockMark('channel:primary-endpoint')}
    >
      <section className='overflow-hidden rounded-lg border'>
        <div className='flex items-start justify-between gap-4 px-4 py-3'>
          <div className='space-y-0.5'>
            <p
              className='apiduo-text text-sm font-medium'
              data-apiduo={apiduoBlockMark('channel:primary-endpoint')}
            >
              {t('Primary endpoint')}
            </p>
            <p className='text-muted-foreground text-xs'>
              {enabled
                ? t(
                    'However many endpoints the upstream has, they all converge here; every downstream entry is converted from it.'
                  )
                : t(
                    'Off: every entry forwards on its own route, exactly like new-api.'
                  )}
            </p>
          </div>
          <Switch
            checked={enabled}
            aria-label={t('Primary endpoint')}
            onCheckedChange={setEnabled}
          />
        </div>

        {enabled ? (
          <div className='space-y-1.5 border-t px-4 py-3'>
            {/* 收敛契约，读法是一条从左到右的句子：
                  上游（无论几个端点）──收口──▶ 主端点 ──转换──▶ 下游（n 个入口）
                顺序刻意不是请求方向：用户要理解的是「一个契约两头派生」，
                写成 下游→主端点→上游 会让人以为下游才是源头。 */}
            <div className='grid grid-cols-1 gap-x-2 gap-y-1.5 lg:grid-cols-[minmax(0,1fr)_auto_minmax(0,1.3fr)_auto_minmax(0,1fr)] lg:items-end'>
              {/* 上游 */}
              <div className='min-w-0'>
                <p className='text-muted-foreground text-[11px] leading-4'>
                  {t('Upstream')}
                </p>
                <div className='flex h-8 min-w-0 items-center gap-1.5'>
                  <p
                    className={cn(
                      'min-w-0 truncate font-mono text-xs',
                      upstreamTarget ? '' : 'text-muted-foreground italic'
                    )}
                    title={props.baseUrl || undefined}
                  >
                    {upstreamTarget || t('Not set')}
                  </p>
                  {/* 上游格直接标出「几个端点」：它们全部收口到主端点。
                      点一下展开协议细节去改形态。 */}
                  {protocolOn ? (
                    <button
                      type='button'
                      className='focus-visible:ring-ring/50 shrink-0 rounded-md outline-none focus-visible:ring-3'
                      title={t(
                        'Open the protocol details to change how image-to-image reaches the upstream.'
                      )}
                      onClick={() => setAdvancedOpen(true)}
                    >
                      <Badge variant='outline' className='font-normal'>
                        {dualEndpoint ? t('Two endpoints') : t('One endpoint')}
                      </Badge>
                    </button>
                  ) : null}
                </div>
              </div>

              <div className='flex flex-col items-center justify-end lg:pb-2'>
                <span className='text-muted-foreground/80 text-[10px] leading-3'>
                  {t('Converge')}
                </span>
                <ArrowRight
                  className='text-muted-foreground/50 size-4 rotate-90 lg:rotate-0'
                  aria-hidden='true'
                />
              </div>

              {/* 主端点：唯一契约 */}
              <div className='min-w-0'>
                <p className='text-muted-foreground text-[11px] leading-4'>
                  {t('Primary endpoint')}
                </p>
                <Input
                  value={declared}
                  spellCheck={false}
                  placeholder={derived || '/v1/images/generations'}
                  className='mt-1 h-8 font-mono'
                  onChange={(event) => setPath(event.target.value)}
                />
              </div>

              <div className='flex flex-col items-center justify-end lg:pb-2'>
                <span className='text-muted-foreground/80 text-[10px] leading-3'>
                  {t('Convert')}
                </span>
                <ArrowRight
                  className='text-muted-foreground/50 size-4 rotate-90 lg:rotate-0'
                  aria-hidden='true'
                />
              </div>

              {/* 下游 */}
              <div className='min-w-0'>
                <p className='text-muted-foreground text-[11px] leading-4'>
                  {t('Downstream')}
                </p>
                <p className='flex h-8 min-w-0 items-center truncate text-xs font-medium'>
                  {t('{{count}} entries', { count: servedEntries.length })}
                </p>
              </div>
            </div>
            {declared ? null : (
              <p className='text-muted-foreground text-xs'>
                {t(
                  'Not pinned yet: the value above is derived from the route table. Typing here pins it for this channel.'
                )}
              </p>
            )}
            {pathError ? (
              <p className='text-destructive text-xs'>{pathError}</p>
            ) : null}
          </div>
        ) : null}

        {enabled ? (
          <Collapsible open={advancedOpen} onOpenChange={setAdvancedOpen}>
            <CollapsibleTrigger
              render={
                <button
                  type='button'
                  className='hover:bg-muted/50 focus-visible:ring-ring/50 flex min-h-11 w-full items-center justify-between gap-3 border-t px-4 py-2.5 text-left outline-none focus-visible:ring-3'
                />
              }
            >
              <span className='inline-flex items-center gap-2'>
                <ChevronRight
                  className={cn(
                    'text-muted-foreground size-4 transition-transform',
                    advancedOpen && 'rotate-90'
                  )}
                  aria-hidden='true'
                />
                <span className='text-sm font-medium'>
                  {t('Protocol details')}
                </span>
              </span>
              <span className='text-muted-foreground text-xs'>
                {protocolSummary}
              </span>
            </CollapsibleTrigger>

            <CollapsibleContent className='border-t'>
              <div className='space-y-4 p-4'>
                <div className='flex items-start justify-between gap-3'>
                  <div className='space-y-0.5'>
                    <p className='text-sm'>{t('Image protocol')}</p>
                    <p className='text-muted-foreground text-xs'>
                      {t(
                        'Fold image entries into one canonical request before sending.'
                      )}
                    </p>
                  </div>
                  <Switch
                    checked={protocolOn}
                    aria-label={t('Image protocol')}
                    disabled={!protocolOn && !looksLikeImagePath(declared)}
                    onCheckedChange={(checked) => {
                      props.onImageProtocolChange?.(
                        checked
                          ? {
                              enabled: true,
                              upstream: IMAGE_PROTOCOL_UPSTREAMS[1].value,
                            }
                          : null
                      )
                    }}
                  />
                </div>

                {protocolOn &&
                declared !== '' &&
                !looksLikeImagePath(declared) ? (
                  <p className='text-muted-foreground text-xs'>
                    {t(
                      'This endpoint is not an image path, so the protocol keeps folding image entries to /v1/images/generations; the other entries still forward here.'
                    )}
                  </p>
                ) : null}

                {protocolOn ? null : (
                  <p className='bg-muted/50 text-muted-foreground rounded-md border px-3 py-2 text-[11px] leading-relaxed'>
                    {t(
                      'Off means forwarding only: chat entries no longer return a chat.completion, and every entry goes out on its own route with the body untouched.'
                    )}
                  </p>
                )}

                {protocolOn ? (
                  <div className='space-y-3'>
                    {/* 两张卡画的是「主端点在上游落成几条路」。
                        不按「文生图 / 图生图」组织——那是下游视角，
                        会把「上游几条路」和「客户端调了哪个接口」混成一层。 */}
                    <div className='space-y-1.5'>
                      <p className='text-xs'>
                        {t('How does the primary endpoint land upstream?')}
                      </p>
                      <div
                        role='radiogroup'
                        aria-label={t('Upstream layout')}
                        className='grid grid-cols-1 gap-2 sm:grid-cols-3'
                      >
                        {IMAGE_SHAPE_CARDS.map((card) => {
                          const checked = upstreamLayout === card.value
                          return (
                            <button
                              key={card.value}
                              type='button'
                              role='radio'
                              aria-checked={checked}
                              onClick={() => {
                                props.onImageProtocolChange?.({
                                  ...props.imageProtocol,
                                  enabled: true,
                                  upstream: card.value,
                                })
                              }}
                              className={cn(
                                // 三张卡等高：内容按列排，行区固定预留两条，
                                // 否则「1 条路」与「2 条路」的说明文字起始位置错开。
                                'focus-visible:ring-ring/50 flex h-full flex-col rounded-lg border p-3 text-left outline-none transition-colors focus-visible:ring-3',
                                checked
                                  ? 'border-primary bg-primary/5'
                                  : 'hover:border-foreground/25'
                              )}
                            >
                              <span className='flex items-start gap-2'>
                                <span
                                  className={cn(
                                    'mt-1 flex size-3.5 shrink-0 items-center justify-center rounded-full border',
                                    checked
                                      ? 'border-primary'
                                      : 'border-muted-foreground/50'
                                  )}
                                  aria-hidden='true'
                                >
                                  {checked ? (
                                    <span className='bg-primary size-1.5 rounded-full' />
                                  ) : null}
                                </span>
                                <span className='min-w-0'>
                                  <span className='block text-xs font-medium'>
                                    {t(card.title)}
                                  </span>
                                  <span className='text-muted-foreground block text-[11px]'>
                                    {t(card.subtitle)}
                                  </span>
                                </span>
                              </span>

                              {/* 一行一条上游路径。标签说「什么时候走它」，
                                  不是「客户端调了哪个接口」——后者属于下游那一层。
                                  行区固定两行高：单端点卡只有一行，不预留就会让下方
                                  说明比双端点卡高出一行，三张卡的正文对不齐。 */}
                              <span className='mt-2.5 grid min-h-[3.25rem] content-start gap-1'>
                                {card.rows.map((row) => {
                                  let target = primary
                                  if (row.target === 'edit') {
                                    target = editPathPreview
                                  } else if (row.target === 'gemini') {
                                    target = t('Built from Base URL')
                                  }
                                  return (
                                    <span
                                      key={row.label}
                                      className='flex min-w-0 items-center gap-1.5 text-[11px]'
                                    >
                                      <span className='text-muted-foreground w-16 shrink-0 truncate'>
                                        {t(row.label)}
                                      </span>
                                      <ArrowRight
                                        className='text-muted-foreground/60 size-3 shrink-0'
                                        aria-hidden='true'
                                      />
                                      <span
                                        className={cn(
                                          'min-w-0 flex-1 truncate rounded border px-1 py-0.5 font-mono text-[10px]',
                                          row.target === 'edit'
                                            ? 'bg-primary/10'
                                            : 'bg-muted'
                                        )}
                                        title={target || undefined}
                                      >
                                        {target || t('Not set')}
                                      </span>
                                      <span className='text-muted-foreground shrink-0 text-[10px]'>
                                        {row.encoding}
                                      </span>
                                    </span>
                                  )
                                })}
                              </span>

                              <span className='text-muted-foreground mt-2 block text-[11px] leading-relaxed'>
                                {t(card.note)}
                              </span>
                            </button>
                          )
                        })}
                      </div>
                    </div>

                    {dualEndpoint ? (
                      <div className='space-y-1'>
                        <div className='flex items-baseline justify-between gap-2'>
                          <p className='text-xs'>{t('Image-to-image path')}</p>
                          <span className='text-muted-foreground text-[11px]'>
                            {t('Derived automatically')}
                          </span>
                        </div>
                        <Input
                          value={props.imageProtocol?.edit_path || ''}
                          spellCheck={false}
                          className='font-mono'
                          placeholder={editPathPreview || t('Not set')}
                          onChange={(event) => {
                            props.onImageProtocolChange?.({
                              ...props.imageProtocol,
                              enabled: true,
                              edit_path: event.target.value,
                            })
                          }}
                        />
                        <p className='text-muted-foreground text-[11px] leading-relaxed'>
                          {t(
                            'Left empty, the last segment of the primary endpoint is swapped from generations to edits. Fill it in only when the upstream path differs.'
                          )}
                        </p>
                      </div>
                    ) : null}

                    <div className='space-y-2 rounded-md border p-2.5'>
                      <div className='flex items-start justify-between gap-3'>
                        <div className='min-w-0'>
                          <p className='text-xs'>{t('Pipeline enhancement')}</p>
                          <p className='text-muted-foreground text-[11px] leading-relaxed'>
                            {t(
                              'Runs extra models after the base generation. Clients still send one request and receive one image.'
                            )}
                          </p>
                        </div>
                        <Switch
                          checked={enhanceOn}
                          aria-label={t('Pipeline enhancement')}
                          onCheckedChange={(checked) => {
                            if (!checked) {
                              updateEnhance({ enabled: false })
                              return
                            }
                            updateEnhance({
                              enabled: true,
                              steps:
                                enhanceSteps.length > 0
                                  ? enhanceSteps
                                  : [
                                      {
                                        model: '',
                                        size: 'target',
                                        prompt: 'none',
                                      },
                                    ],
                            })
                          }}
                        />
                      </div>

                      {enhanceOn ? (
                        <div className='space-y-2'>
                          <div className='grid grid-cols-3 gap-2'>
                            <label className='space-y-1'>
                              <span className='text-[11px]'>
                                {t('Output cap (long edge)')}
                              </span>
                              <Input
                                type='number'
                                min={0}
                                value={enhance?.max_output || ''}
                                placeholder={t('0 = unlimited')}
                                onChange={(event) =>
                                  updateEnhance({
                                    max_output: Number(event.target.value) || 0,
                                  })
                                }
                              />
                            </label>
                            <label className='space-y-1'>
                              <span className='text-[11px]'>
                                {t('Base max size (long edge)')}
                              </span>
                              <Input
                                type='number'
                                min={0}
                                value={enhance?.base_max_size || ''}
                                placeholder={t('0 = unset')}
                                onChange={(event) =>
                                  updateEnhance({
                                    base_max_size:
                                      Number(event.target.value) || 0,
                                  })
                                }
                              />
                            </label>
                            <label className='space-y-1'>
                              <span className='text-[11px]'>
                                {t('Chain timeout (s)')}
                              </span>
                              <Input
                                type='number'
                                min={0}
                                value={enhance?.timeout_seconds || ''}
                                placeholder='90'
                                onChange={(event) =>
                                  updateEnhance({
                                    timeout_seconds:
                                      Number(event.target.value) || 0,
                                  })
                                }
                              />
                            </label>
                          </div>
                          <label className='block space-y-1'>
                            <span className='text-[11px]'>
                              {t('Output area limit (pixels)')}
                            </span>
                            <Input
                              type='number'
                              min={0}
                              step={1}
                              value={enhance?.max_output_pixels || ''}
                              placeholder={t('0 = unlimited')}
                              onChange={(event) =>
                                updateEnhance({
                                  max_output_pixels:
                                    Number(event.target.value) || 0,
                                })
                              }
                            />
                          </label>
                          <p className='text-muted-foreground text-[11px] leading-relaxed'>
                            {t(
                              'The long-edge cap scales both sides proportionally. Requests still above the optional area limit are rejected before base generation. Upscaling follows the actual base image ratio; it does not crop or stretch.'
                            )}
                          </p>
                          <p className='text-muted-foreground text-[11px] leading-relaxed'>
                            {t(
                              'Base max size is what the base model can produce. A larger request is sent at this size and the gap is closed by the steps; the scale factor is derived from the actual output, never configured.'
                            )}
                          </p>

                          {enhanceSteps.map((step, index) => (
                            <div
                              key={enhanceStepKeys[index]}
                              className='space-y-1 rounded border p-2'
                            >
                              <div className='flex items-center gap-2'>
                                <Input
                                  value={step.model || ''}
                                  spellCheck={false}
                                  className='font-mono'
                                  placeholder={t(
                                    'Model name, e.g. super-resolution'
                                  )}
                                  onChange={(event) =>
                                    updateStep(index, {
                                      model: event.target.value,
                                    })
                                  }
                                />
                                <Input
                                  value={step.group || ''}
                                  spellCheck={false}
                                  className='w-40 shrink-0 font-mono'
                                  placeholder={t('Group (optional)')}
                                  onChange={(event) =>
                                    updateStep(index, {
                                      group: event.target.value,
                                    })
                                  }
                                />
                                <Button
                                  type='button'
                                  variant='ghost'
                                  size='sm'
                                  onClick={() => {
                                    setEnhanceStepKeys((keys) => [
                                      ...keys.filter((_, i) => i !== index),
                                      crypto.randomUUID(),
                                    ])
                                    updateEnhance({
                                      steps: enhanceSteps.filter(
                                        (_, i) => i !== index
                                      ),
                                    })
                                  }}
                                >
                                  {t('Remove')}
                                </Button>
                              </div>
                              <div className='flex flex-wrap items-center gap-1'>
                                {(
                                  [
                                    ['target', t('Target size')],
                                    ['none', t('Keep input size')],
                                  ] as const
                                ).map(([value, label]) => (
                                  <Button
                                    key={value}
                                    type='button'
                                    size='sm'
                                    variant={
                                      (step.size || 'target') === value
                                        ? 'default'
                                        : 'outline'
                                    }
                                    onClick={() =>
                                      updateStep(index, { size: value })
                                    }
                                  >
                                    {label}
                                  </Button>
                                ))}
                                <span className='text-muted-foreground mx-1 text-[11px]'>
                                  |
                                </span>
                                {(
                                  [
                                    ['none', t('No prompt')],
                                    ['client', t("Client's prompt")],
                                    ['fixed', t('Fixed text')],
                                  ] as const
                                ).map(([value, label]) => (
                                  <Button
                                    key={value}
                                    type='button'
                                    size='sm'
                                    variant={
                                      (step.prompt || 'none') === value
                                        ? 'default'
                                        : 'outline'
                                    }
                                    onClick={() =>
                                      updateStep(index, { prompt: value })
                                    }
                                  >
                                    {label}
                                  </Button>
                                ))}
                              </div>
                              {(step.prompt || 'none') === 'fixed' ? (
                                <Input
                                  value={step.prompt_value || ''}
                                  placeholder={t(
                                    'Instruction sent to this model'
                                  )}
                                  onChange={(event) =>
                                    updateStep(index, {
                                      prompt_value: event.target.value,
                                    })
                                  }
                                />
                              ) : null}
                            </div>
                          ))}

                          {enhanceSteps.length < MAX_ENHANCE_STEPS ? (
                            <Button
                              type='button'
                              variant='outline'
                              size='sm'
                              onClick={() =>
                                updateEnhance({
                                  steps: [
                                    ...enhanceSteps,
                                    {
                                      model: '',
                                      size: 'target',
                                      prompt: 'none',
                                    },
                                  ],
                                })
                              }
                            >
                              {t('Add a step')}
                            </Button>
                          ) : null}
                        </div>
                      ) : null}
                    </div>
                  </div>
                ) : null}
              </div>
            </CollapsibleContent>
          </Collapsible>
        ) : null}
      </section>

      {enabled ? (
        <section className='rounded-lg border'>
          <div className='flex flex-wrap items-center justify-between gap-2 px-4 py-3'>
            <div className='flex items-center gap-2'>
              <p className='text-sm font-medium'>{t('Entries')}</p>
              <Badge variant='outline'>{servedEntries.length}</Badge>
            </div>
            <Combobox
              options={availablePaths.map((option) => ({
                value: option.value,
                label: t(option.label),
              }))}
              value=''
              placeholder={t('Add route')}
              disabled={availablePaths.length === 0}
              className='h-8 w-full sm:w-[13rem]'
              onValueChange={(incomingPath) => {
                if (typeof incomingPath !== 'string') return
                props.onChange(
                  addDerivation(props.routes, incomingPath, primary)
                )
              }}
            />
          </div>

          {derivations.length === 0 && protocolOnlyEntries.length === 0 ? (
            <p className='text-muted-foreground border-t px-4 py-3 text-xs'>
              {t('No derived endpoints yet.')}
            </p>
          ) : (
            <div className='divide-y border-t'>
              {/* 单一列表：顺序完全由 servedEntries 决定。分成「先渲染路由行、
                  再渲染只读行」两段时，只读行永远沉底，4 条路由的渠道就会把
                  Responses 排到 Gemini 后面，与 3 条路由的渠道正好相反。 */}
              {servedEntries.map((entry) => {
                const row = derivations.find(
                  (item) => item.incomingPath === entry
                )
                if (row) {
                  return (
                    <DerivationRow
                      key={entry}
                      row={row}
                      primary={primary}
                      protocolOn={protocolOn}
                      editing={editingPath === row.incomingPath}
                      onStartEdit={() => setEditingPath(row.incomingPath)}
                      onStopEdit={() => setEditingPath(null)}
                      onPatch={(patch) =>
                        props.onChange(
                          patchDerivation(props.routes, row.incomingPath, patch)
                        )
                      }
                      onRemove={() =>
                        props.onChange(
                          removeDerivation(props.routes, row.incomingPath)
                        )
                      }
                    />
                  )
                }
                // 协议接管但没有路由的入口：只读行。结构必须与 DerivationRow
                // 逐列对齐；只读性由「没有操作按钮 + 破折号」表达，不换位置去说。
                return (
                  <div
                    key={entry}
                    className={ENTRY_ROW_GRID}
                    title={t(
                      'The image protocol serves this entry without a route; there is nothing to edit here.'
                    )}
                  >
                    <div className='min-w-0'>
                      <p className='truncate text-xs font-medium'>
                        {t(getAdvancedCustomIncomingPathLabel(entry))}
                      </p>
                      <p className='text-muted-foreground truncate font-mono text-[11px]'>
                        {entry}
                      </p>
                    </div>
                    <div className='flex min-w-0 items-center gap-1.5'>
                      <span className='text-muted-foreground inline-flex min-w-0 items-center gap-1.5 text-[11px]'>
                        <ArrowRight
                          className='size-3 shrink-0'
                          aria-hidden='true'
                        />
                        <span className='truncate'>
                          {t('Primary endpoint')}
                        </span>
                        <Badge
                          variant='outline'
                          className='text-muted-foreground shrink-0 font-normal'
                        >
                          {isConversationalEntry(entry)
                            ? t('Turned into an image task')
                            : t('Protocol')}
                        </Badge>
                      </span>
                    </div>
                    {/* 操作列留一个破折号：这行没有路由记录，改不了也删不掉。
                        空白会被读成「渲染漏了」，破折号是表格里的「本条无操作」。 */}
                    <div
                      className='text-muted-foreground/50 flex items-center justify-end pr-3 text-[11px]'
                      aria-hidden='true'
                    >
                      —
                    </div>
                  </div>
                )
              })}
            </div>
          )}

          {/* 协议关闭时只有一句「按各自路由原样转发」：逐入口的处理已经写在行里，
              页脚再列一遍等于把同一件事说两次。 */}
          {protocolOn ? null : (
            <p className='text-muted-foreground border-t px-4 py-2 text-[11px] leading-relaxed'>
              {t(
                'Image protocol is off: the entries below forward on their own routes, unchanged.'
              )}
            </p>
          )}
        </section>
      ) : (
        <section className='rounded-lg border border-dashed p-4'>
          <p className='text-sm'>{t('Nothing is folded while this is off.')}</p>
          <p className='text-muted-foreground mt-1 text-xs leading-relaxed'>
            {t(
              'Every entry keeps its own upstream in the route table and requests are forwarded unchanged — the same behaviour as new-api. Turn the switch on to declare one address for all of them.'
            )}
          </p>
          {imageOnlyChannel ? (
            <div className='mt-3 border-t border-dashed pt-3'>
              <p className='text-xs'>
                {t('This channel only declares image models ({{models}}).', {
                  models: modelList.join(', '),
                })}
              </p>
              <Button
                type='button'
                variant='outline'
                size='sm'
                className='mt-2'
                onClick={() => setEnabled(true)}
              >
                {t('Set up as an image channel')}
              </Button>
              <p className='text-muted-foreground mt-2 text-[11px] leading-relaxed'>
                {t(
                  'Fills in a primary endpoint and one upstream path; both stay editable.'
                )}
              </p>
            </div>
          ) : null}
        </section>
      )}
    </div>
  )
}

/**
 * 对话类入口：chat 与 responses 都不是图片入口，协议会把它们转成一次出图请求。
 * 后端是两个折叠函数（canonicalFromChat / canonicalFromResponses），但站在客户端
 * 看是同一件事：发的是对话，收回的是图。所以两行挂同一个徽标。
 *
 * 之前只认 chat，responses 落到「协议接管」——同一张表里，同样的处理被写成了
 * 两个不同的标签，还额外用副标题解释了一遍（而那句副标题说的「先转成出图任务」
 * 与后端「不经过 chat 直接折成 canonical」也不符）。
 */
function isConversationalEntry(incomingPath: string): boolean {
  const path = incomingPath.replace(/\/+$/, '')
  return path.endsWith('/v1/chat/completions') || path.endsWith('/v1/responses')
}

/**
 * 后端 `deriveEditPath` 的前端镜像：末段 `/generations` 换成 `/edits`。
 * 末段不是 generations 时返回空串——后端在这种配置下会直接报错，
 * 这里不猜路径，让上面的形状提示去说为什么。
 */
function deriveEditPathPreview(primary: string): string {
  const trimmed = (primary || '').trim().replace(/\/+$/, '')
  const suffix = '/generations'
  if (!trimmed.endsWith(suffix)) return ''
  return `${trimmed.slice(0, -suffix.length)}/edits`
}

/**
 * 把渠道的 base_url 压成「数据流第三段」能放下的样子：去掉协议头，保留路径段。
 *
 * 不直接用 host 是有原因的：有些上游的接口根在子路径上（`https://api.x.com/v1`），
 * 只显示 host 会让人以为请求打到站点根。解析失败时退回原串裁掉协议头——
 * 这一格是给人看的，不是给请求用的，宁可粗糙也不要空着。
 */
function upstreamEndpointLabel(baseUrl?: string): string {
  const raw = (baseUrl || '').trim()
  if (!raw) return ''
  const withoutScheme = raw.replace(/^[a-z][a-z0-9+.-]*:\/\//i, '')
  const [hostAndPath] = withoutScheme.split(/[?#]/)
  return hostAndPath.replace(/\/+$/, '')
}

/**
 * 图片协议自己接管的入口：两个图片入口 + 对话（对话会被转成出图任务）。
 * 与后端 `ImageProtocolConfig.ServesPath` 保持同一判断，chat 那一条来自
 * `prepareImageProtocol` 的 `RelayModeChatCompletions` 分支——它不看主端点是不是
 * 图片路径，只要协议开着就折叠。
 */
/**
 * 图片协议默认接管的入口。判据与后端 `ImageProtocolConfig.ServesPath` 一一对应：
 * 五个入口不看路由表，只要协议开启就接管。这里列出来是为了让「不需要写路由」
 * 这件事在页面上可见——路由表里没有它们，不代表渠道不服务它们。
 */
const IMAGE_PROTOCOL_DEFAULT_ENTRIES = [
  '/v1/images/generations',
  '/v1/images/edits',
  '/v1/chat/completions',
  '/v1/responses',
  '/v1beta/models/{model}:generateContent',
] as const

function isFoldedByImageProtocol(incomingPath: string): boolean {
  const path = incomingPath.replace(/\/+$/, '')
  if (IMAGE_PROTOCOL_DEFAULT_ENTRIES.some((entry) => entry === path)) {
    return true
  }
  if (path.endsWith('/v1/chat/completions')) return true
  return (
    path.includes(':generateContent') || path.includes(':streamGenerateContent')
  )
}

function DerivationRow(props: {
  row: RouteDerivation
  primary: string
  protocolOn: boolean
  editing: boolean
  onStartEdit: () => void
  onStopEdit: () => void
  onPatch: (patch: {
    upstreamPath?: string
    converter?: string
    passThrough?: boolean
  }) => void
  onRemove: () => void
}) {
  const { t } = useTranslation()
  const { row } = props
  const converterOptions = getAdvancedCustomConverterOptions(row.incomingPath)
  // 图片协议一旦开启，它自己按 canonical 请求选端点：图片入口与对话入口的
  // upstream_path 全部不参与决策（端点来自主端点 + 从端点推导）。这时行里再显示
  // 一个「落点」，说的就是一件不会发生的事——端到端实测过：给 chat 配
  // /v1/chat/completions，请求仍然打在主端点上。
  const foldedByProtocol =
    props.protocolOn && isFoldedByImageProtocol(row.incomingPath)
  const overridden = !row.followsPrimary
  const showInput = !foldedByProtocol && (props.editing || overridden)
  // 转换器与透传收进菜单：这两个字段在「路由转发」页签里已经有一整行可编辑，
  // 在这里再摆两列，等于让同一份配置在页面上出现两次。
  const hasAdvanced = row.converter !== 'none' || row.passThrough
  // 协议接管时这两个字段不参与决策：转换器改出来的是请求体，随后被
  // prepareImageProtocol 的 plan.Body 整份覆盖，发出去的端点也来自 plan。
  // 让它们保持可点，等于允许运营配一个「看着生效、实际不生效」的值——
  // 而这正是这排徽标被投诉「乱」的来源。锁在菜单层：读得到当前值，改不动。
  const converterLocked = foldedByProtocol

  // 落点单元格三态：协议接管 / 可编辑输入 / 跟随主端点。写成变量而不是嵌套三元，
  // 一是 lint 禁止，二是这三态各自有完整说明，塞进一个表达式读不出主次。
  const followCell = (
    <button
      type='button'
      className='text-muted-foreground hover:text-foreground hover:bg-muted/60 focus-visible:ring-ring/50 inline-flex min-w-0 items-center gap-1.5 rounded-md px-1.5 py-1 text-[11px] outline-none focus-visible:ring-3'
      title={t('Click to give this entry its own upstream.')}
      onClick={props.onStartEdit}
    >
      <ArrowRight className='size-3 shrink-0' aria-hidden='true' />
      <span className='truncate'>{t('Primary endpoint')}</span>
    </button>
  )

  const editCell = (
    <>
      <Input
        autoFocus={props.editing}
        value={overridden ? row.upstreamPath : ''}
        placeholder={props.primary || '/v1/images/generations'}
        className='h-8 min-w-0 font-mono text-xs'
        onChange={(event) =>
          props.onPatch({ upstreamPath: event.target.value })
        }
        onKeyDown={(event) => {
          if (event.key === 'Enter') props.onStopEdit()
          if (event.key === 'Escape') props.onStopEdit()
        }}
      />
      <Button
        type='button'
        variant='ghost'
        size='icon'
        className='text-muted-foreground size-8 shrink-0'
        aria-label={t('Follows primary')}
        onClick={() => {
          props.onPatch({ upstreamPath: '' })
          props.onStopEdit()
        }}
      >
        <CornerDownRight className='size-3.5' aria-hidden='true' />
      </Button>
    </>
  )

  const foldedCell = (
    <span
      className='text-muted-foreground inline-flex min-w-0 items-center gap-1.5 text-[11px]'
      title={t(
        'The image protocol picks the endpoint itself; this entry does not use its own upstream.'
      )}
    >
      <ArrowRight className='size-3 shrink-0' aria-hidden='true' />
      <span className='truncate'>{t('Primary endpoint')}</span>
      {/* 两个徽标各说一件事：这条被怎么处理（转出图 / 协议），以及「存了覆盖值但
          不会生效」。不能让后者顶掉前者——恰好是存了失效覆盖的行，最需要知道它被
          协议接管了，否则看不懂为什么改不动。
          文字色压到与「主端点」同档：它是备注（为什么改不动），不是状态重点。 */}
      <Badge
        variant='outline'
        className='text-muted-foreground shrink-0 font-normal'
      >
        {isConversationalEntry(row.incomingPath)
          ? t('Turned into an image task')
          : t('Protocol')}
      </Badge>
      {overridden ? (
        <Badge variant='outline' className='shrink-0'>
          {t('Override ignored')}
        </Badge>
      ) : null}
    </span>
  )

  let landingCell = followCell
  if (foldedByProtocol) landingCell = foldedCell
  else if (showInput) landingCell = editCell

  return (
    <div className={ENTRY_ROW_GRID}>
      <div className='min-w-0'>
        <p className='flex items-center gap-1.5 truncate text-xs font-medium'>
          {t(getAdvancedCustomIncomingPathLabel(row.incomingPath))}
          {row.routeIndexes.length > 1 ? (
            <Badge variant='outline' className='shrink-0'>
              ×{row.routeIndexes.length}
            </Badge>
          ) : null}
        </p>
        <p className='text-muted-foreground truncate font-mono text-[11px]'>
          {row.incomingPath || '—'}
        </p>
      </div>

      <div className='flex min-w-0 items-center gap-1.5'>
        {landingCell}
        {/* 协议接管时不再展示转换器/透传徽标：它讲的是一个不生效的配置。
            存量渠道可能带着旧值，点开菜单能看到当前值并知道为什么是灰的。 */}
        {hasAdvanced && !converterLocked ? (
          <Badge variant='secondary' className='shrink-0'>
            {row.converter !== 'none'
              ? t(converterLabel(row.converter))
              : t('Pass through')}
          </Badge>
        ) : null}
      </div>

      <div className='flex items-center justify-end gap-1'>
        <Popover>
          <PopoverTrigger
            render={
              <Button
                type='button'
                variant='ghost'
                size='icon'
                className='text-muted-foreground size-7'
                aria-label={t('Actions')}
              />
            }
          >
            <MoreHorizontal className='size-4' aria-hidden='true' />
          </PopoverTrigger>
          <PopoverContent
            align='end'
            side='bottom'
            sideOffset={6}
            className='w-[min(18rem,calc(100vw-2rem))] space-y-3 p-3'
          >
            <div className='space-y-1'>
              <p className='text-xs font-medium'>{t('Converter')}</p>
              <Select
                value={row.converter}
                disabled={converterLocked}
                onValueChange={(value) => {
                  if (typeof value !== 'string') return
                  props.onPatch({
                    converter: value,
                    passThrough: value === 'none' ? row.passThrough : false,
                  })
                }}
              >
                <SelectTrigger size='sm' className='w-full'>
                  <span className='truncate'>
                    {t(converterLabel(row.converter))}
                  </span>
                </SelectTrigger>
                <SelectContent alignItemWithTrigger={false}>
                  <SelectGroup>
                    {converterOptions.map((option) => (
                      <SelectItem key={option.value} value={option.value}>
                        {t(option.label)}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
            </div>
            <label className='flex items-center justify-between gap-2 text-xs'>
              <span>{t('Pass through')}</span>
              <Switch
                checked={row.passThrough}
                disabled={converterLocked || row.converter !== 'none'}
                onCheckedChange={(checked) =>
                  props.onPatch({ passThrough: checked })
                }
              />
            </label>
            <p className='text-muted-foreground text-[11px] leading-relaxed'>
              {converterLocked
                ? t(
                    'The image protocol serves this entry: the converter and passthrough here have no effect. Clear legacy values in the Forwarding Routes tab.'
                  )
                : t(
                    'The same fields are editable in the Forwarding Routes tab.'
                  )}
            </p>
          </PopoverContent>
        </Popover>

        <Button
          type='button'
          variant='ghost'
          size='icon'
          className='text-muted-foreground size-7'
          aria-label={t('Remove derived endpoint')}
          onClick={props.onRemove}
        >
          <Trash2 className='size-3.5' aria-hidden='true' />
        </Button>
      </div>
    </div>
  )
}
