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
import { useEffect, useState } from 'react'
import type { IconBaseProps, IconType } from 'react-icons'

/* APIDUO:react-icon-buckets:BEGIN */
import {
  REACT_ICON_BUCKETS,
  reactIconBucketKey,
} from '@/generated/react-icons'
/* APIDUO:react-icon-buckets:END */

/* APIDUO:react-icon-buckets:BEGIN */
type IconPackModule = Record<string, unknown>
type IconPackLoader = () => Promise<IconPackModule>
type IconPackId = string
/* APIDUO:react-icon-buckets:END */
/* APIDUO:react-icon-buckets:BEGIN */
const ICON_PACK_CACHE = new Map<string, Promise<IconPackModule>>()
/* APIDUO:react-icon-buckets:END */

/* APIDUO:react-icon-buckets:BEGIN */
const ICON_PACK_CANDIDATES: Array<[RegExp, IconPackId[]]> = [
  [/^Ai[A-Z0-9]/, ['ai']],
  [/^Bi[A-Z0-9]/, ['bi']],
  [/^Bs[A-Z0-9]/, ['bs']],
  [/^Cg[A-Z0-9]/, ['cg']],
  [/^Ci[A-Z0-9]/, ['ci']],
  [/^Di[A-Z0-9]/, ['di']],
  [/^Fa[A-Z0-9]/, ['fa6', 'fa']],
  [/^Fc[A-Z0-9]/, ['fc']],
  [/^Fi[A-Z0-9]/, ['fi']],
  [/^Gi[A-Z0-9]/, ['gi']],
  [/^Go[A-Z0-9]/, ['go']],
  [/^Gr[A-Z0-9]/, ['gr']],
  [/^Hi[A-Z0-9]/, ['hi2', 'hi']],
  [/^Im[A-Z0-9]/, ['im']],
  [/^Io[A-Z0-9]/, ['io5', 'io']],
  [/^Lia[A-Z0-9]/, ['lia']],
  [/^Lu[A-Z0-9]/, ['lu']],
  [/^Md[A-Z0-9]/, ['md']],
  [/^Pi[A-Z0-9]/, ['pi']],
  [/^Ri[A-Z0-9]/, ['ri']],
  [/^Rx[A-Z0-9]/, ['rx']],
  [/^Si[A-Z0-9]/, ['si']],
  [/^Sl[A-Z0-9]/, ['sl']],
  [/^Tb[A-Z0-9]/, ['tb']],
  [/^Tfi[A-Z0-9]/, ['tfi']],
  [/^Ti[A-Z0-9]/, ['ti']],
  [/^Vsc[A-Z0-9]/, ['vsc']],
  [/^Wi[A-Z0-9]/, ['wi']],
]
/* APIDUO:react-icon-buckets:END */

function normalizeIconName(name: string | null | undefined): string | null {
  const trimmed = name?.trim()
  if (!trimmed || !/^[A-Z][A-Za-z0-9]*$/.test(trimmed)) return null
  return trimmed
}

function getCandidatePacks(iconName: string): IconPackId[] {
  return (
    ICON_PACK_CANDIDATES.find(([pattern]) => pattern.test(iconName))?.[1] ?? []
  )
}

/* APIDUO:react-icon-buckets:BEGIN */
function loadIconBucket(
  cacheKey: string,
  loader: IconPackLoader
): Promise<IconPackModule> {
  const cached = ICON_PACK_CACHE.get(cacheKey)
  if (cached) return cached

  const promise = loader()
  ICON_PACK_CACHE.set(cacheKey, promise)
  return promise
}
/* APIDUO:react-icon-buckets:END */

function isIconComponent(value: unknown): value is IconType {
  return typeof value === 'function'
}

/* APIDUO:react-icon-buckets:BEGIN */
async function resolveReactIcon(iconName: string): Promise<IconType | null> {
  const bucket = reactIconBucketKey(iconName)
  for (const packId of getCandidatePacks(iconName)) {
    const loader = REACT_ICON_BUCKETS[packId]?.[bucket]
    if (!loader) continue
    try {
      const icon = (await loadIconBucket(`${packId}:${bucket}`, loader))[
        iconName
      ]
      if (isIconComponent(icon)) return icon
    } catch {
      // Missing chunks or unknown packs should behave the same as unknown names.
    }
  }
  return null
}
/* APIDUO:react-icon-buckets:END */

type ReactIconByNameProps = IconBaseProps & {
  name?: string | null
}

type ResolvedIconState = {
  iconName: string
  Icon: IconType | null
}

export function ReactIconByName({ name, ...props }: ReactIconByNameProps) {
  const iconName = normalizeIconName(name)
  const [resolvedIcon, setResolvedIcon] = useState<ResolvedIconState | null>(
    null
  )

  useEffect(() => {
    let cancelled = false

    if (!iconName) return

    void resolveReactIcon(iconName).then((Icon) => {
      if (!cancelled) setResolvedIcon({ iconName, Icon })
    })

    return () => {
      cancelled = true
    }
  }, [iconName])

  if (!iconName || resolvedIcon?.iconName !== iconName || !resolvedIcon.Icon) {
    return null
  }

  const Icon = resolvedIcon.Icon

  return <Icon {...props} />
}
