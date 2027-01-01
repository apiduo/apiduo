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
import type {
  ChannelTypeSpec,
  ContactItem,
  ContactLayer,
  ContactSection,
  ContactTree,
} from './types'

export function clone<T>(v: T): T {
  return structuredClone(v)
}

export function randomId(prefix: string): string {
  return `${prefix}_${Math.random().toString(36).slice(2, 8)}${Date.now().toString(36).slice(-4)}`
}

export function defaultFieldsForType(spec: ChannelTypeSpec): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  for (const f of spec.fields) {
    if (f.type === 'switch') out[f.key] = false
    else if (f.type === 'number') out[f.key] = 0
    else if (f.type === 'select' && f.options?.length) out[f.key] = f.options[0][0]
    else if (f.key === 'qr_type') out[f.key] = 'livecode'
    else out[f.key] = ''
  }
  return out
}

export function createItemFromType(spec: ChannelTypeSpec): ContactItem {
  return {
    id: randomId('it'),
    type: spec.type,
    enabled: true,
    fields: defaultFieldsForType(spec),
  }
}

function emptyLayer(): ContactLayer {
  return { fields: {}, sections: {}, order: [] }
}

function ensureProfileLayer(tree: ContactTree, profileKey: string): ContactLayer {
  if (!tree.profiles) tree.profiles = {}
  if (!tree.profiles[profileKey]) tree.profiles[profileKey] = emptyLayer()
  const l = tree.profiles[profileKey]
  if (!l.fields) l.fields = {}
  if (!l.sections) l.sections = {}
  if (!l.order) l.order = []
  return l
}

export function ensureSiteLayer(tree: ContactTree, siteKey: string): ContactLayer {
  if (!tree.sites) tree.sites = {}
  if (!tree.sites[siteKey]) tree.sites[siteKey] = emptyLayer()
  const l = tree.sites[siteKey]
  if (!l.fields) l.fields = {}
  if (!l.sections) l.sections = {}
  if (!l.order) l.order = []
  return l
}

/**
 * 与 Go 端 mergeSections 完全一致的求值逻辑（供编辑器左侧无请求实时展示）。
 * 输出 origin: global | profile | site。
 */
export function resolveSections(
  tree: ContactTree,
  siteKey: string,
  profileKey: string
): ContactSection[] {
  const g = tree.global || emptyLayer()
  const p = tree.profiles?.[profileKey] || emptyLayer()
  const o = tree.sites?.[siteKey] || emptyLayer()
  const seen = new Set<string>()
  const out: ContactSection[] = []

  const push = (
    sec: ContactSection | null | undefined,
    origin: 'global' | 'profile' | 'site',
    overridden: boolean,
    isNewInSite: boolean
  ) => {
    if (!sec || seen.has(sec.id)) return
    seen.add(sec.id)
    out.push({
      ...clone(sec),
      items: (sec.items || []).map((it) => ({ ...it, fields: { ...it.fields } })),
      origin,
      overridden,
      is_new_in_site: isNewInSite,
    })
  }

  for (const id of orderedKeys(p.order || [], p.sections || {})) {
    if (o.sections && id in o.sections) push(o.sections[id], 'site', true, false)
    else push(p.sections?.[id], 'profile', false, false)
  }
  for (const id of orderedKeys(g.order || [], g.sections || {})) {
    if (seen.has(id)) continue
    if (p.sections && id in p.sections && p.sections[id] === null) continue
    if (o.sections && id in o.sections) push(o.sections[id], 'site', true, false)
    else push(g.sections?.[id], 'global', false, false)
  }
  for (const id of orderedKeys(o.order || [], o.sections || {})) {
    if (!seen.has(id)) push(o.sections?.[id], 'site', false, true)
  }
  return out
}

function orderedKeys(order: string[], m: Record<string, unknown>): string[] {
  const keys: string[] = []
  const used = new Set<string>()
  for (const k of order) {
    if (k in m && !used.has(k)) {
      used.add(k)
      keys.push(k)
    }
  }
  const rest = Object.keys(m)
    .filter((k) => !used.has(k))
    .sort()
  return [...keys, ...rest]
}

/**
 * 把对某个 Section 的修改写回当前层（默认写站点覆盖层 sites[siteKey]）。
 * 首次覆盖继承分组时执行「写时复制」：把合并后的该 Section 克隆到站点层，再应用修改。
 */
export function writeSectionToLayer(
  tree: ContactTree,
  sectionId: string,
  profileKey: string,
  target: { kind: 'site'; siteKey: string } | { kind: 'profile' } | { kind: 'global' },
  updater: (cur: ContactSection) => ContactSection | null,
  seedWhenMissing?: ContactSection
): ContactTree {
  const next = clone(tree)
  const profileOfView =
    profileKey || inferProfileKey(next, target.kind === 'site' ? target.siteKey : 'main')

  let layer: ContactLayer
  if (target.kind === 'site') {
    layer = ensureSiteLayer(next, target.siteKey)
  } else if (target.kind === 'profile') {
    layer = ensureProfileLayer(next, profileOfView)
  } else {
    if (!next.global) next.global = emptyLayer()
    layer = next.global
  }
  const secs = layer.sections || (layer.sections = {})
  const ord = layer.order || (layer.order = [])

  if (!(sectionId in secs)) {
    const resolved = resolveSections(next, target.kind === 'site' ? target.siteKey : 'main', profileOfView)
    const found = resolved.find((s) => s.id === sectionId)
    if (found) {
      const clean = clone(found)
      delete clean.origin
      delete clean.overridden
      delete clean.is_new_in_site
      secs[sectionId] = clean
      if (target.kind === 'site' && layer.order && !ord.includes(sectionId)) {
        // keep original template order position; do not push duplicate to end
      }
    } else if (seedWhenMissing && seedWhenMissing.id === sectionId) {
      // Brand-new section that does not exist in any inherited layer: write it into the target layer.
      const seed = clone(seedWhenMissing)
      delete seed.origin
      delete seed.overridden
      delete seed.is_new_in_site
      secs[sectionId] = seed
      if (!ord.includes(sectionId)) ord.push(sectionId)
    } else {
      return next
    }
  }

  const currentSec = secs[sectionId]
  if (!currentSec) return next
  const updated = updater(clone(currentSec))
  if (updated === null) {
    delete secs[sectionId]
    layer.order = ord.filter((x) => x !== sectionId)
  } else {
    secs[sectionId] = updated
  }
  return next
}

function inferProfileKey(tree: ContactTree, siteKey: string): string {
  const fromSite = tree.sites?.[siteKey]?.fields?.profile
  if (typeof fromSite === 'string' && fromSite) return fromSite
  return siteKey === 'main' ? 'dev-api' : 'dev-api'
}

export function restoreSectionToInheritance(
  tree: ContactTree,
  siteKey: string,
  sectionId: string
): ContactTree {
  const next = clone(tree)
  const layer = next.sites?.[siteKey]
  if (layer?.sections && sectionId in layer.sections) {
    delete layer.sections[sectionId]
  }
  return next
}

export function isSectionOverridden(tree: ContactTree, siteKey: string, sectionId: string): boolean {
  const s = tree.sites?.[siteKey]?.sections
  return !!s && sectionId in s
}

export function newSection(id: string, title: string): ContactSection {
  return {
    id,
    title,
    desc: '',
    icon: 'layers',
    layout: 'cards',
    cols: 2,
    accent: 'brand',
    enabled: true,
    items: [],
  }
}

// 生成前端本地预览配置（调后端 /preview 之前立即可看，服务端 preview 接口返回权威净化版）
export function buildLocalPublicPreview(
  tree: ContactTree,
  siteKey: string,
  profileKey: string,
  forceEnable: boolean
): ContactPublicConfigLike {
  const sections = resolveSections(tree, siteKey, profileKey)
  const readTop = (key: string, def: unknown): unknown => {
    const chain = [
      tree.global?.fields?.[key],
      tree.profiles?.[profileKey]?.fields?.[key],
      tree.sites?.[siteKey]?.fields?.[key],
    ]
    let val = def
    for (const v of chain) if (v !== undefined) val = v
    return val
  }
  const enabled = forceEnable ? true : Boolean(readTop('enabled', false))
  return {
    enabled,
    title: String(readTop('title', 'Contact & support')),
    subtitle: String(readTop('subtitle', '')),
    reply_hours: String(readTop('reply_hours', '')),
    biz_sla: String(readTop('biz_sla', '')),
    fallback_email: String(readTop('fallback_email', '')),
    has_form: Boolean(
      (tree.sites?.[siteKey]?.fields?.inquiries as Record<string, unknown> | undefined)?.form_enabled ??
        (tree.global?.fields?.inquiries as Record<string, unknown> | undefined)?.form_enabled ??
        true
    ),
    placements: {
      home: true,
      contact_page: true,
      header_link: true,
      footer_icons: true,
      console_help: true,
      ...(readTop('placements', {}) as Record<string, boolean>),
    },
    sections: enabled
      ? sections
          .filter((s) => s.enabled)
          .map((s) => ({ ...s, items: s.items.filter((i) => i.enabled) }))
          .filter((s) => s.items.length > 0)
      : [],
  }
}

export interface ContactPublicConfigLike {
  enabled: boolean
  title: string
  subtitle: string
  reply_hours: string
  biz_sla: string
  fallback_email: string
  has_form: boolean
  placements: Record<string, boolean>
  sections: ContactSection[]
}
