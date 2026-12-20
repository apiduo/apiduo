function hashString(input: string): string {
  let hash = 0
  if (!input) return '0'

  for (let i = 0; i < input.length; i += 1) {
    const chr = input.charCodeAt(i)
    hash = (hash << 5) - hash + chr
    hash |= 0
  }

  return hash.toString(36)
}

/**
 * Generate a unique key for an announcement
 * Prefer backend id, fall back to a content hash so edits register
 */
export function getAnnouncementKey(item: {
  id?: unknown
  updatedAt?: unknown
  publishDate?: unknown
  content?: unknown
  extra?: unknown
  type?: unknown
  title?: unknown
  link?: unknown
}): string {
  if (!item) return ''

  if (item.id !== undefined && item.id !== null) {
    // 公告改过内容要重新变未读。updatedAt 是版本键；没有它的存量数据必须
    // 保持原来的 key —— 否则升级当天所有公告会集体重新弹一次。
    const version =
      typeof item.updatedAt === 'string' ? item.updatedAt.trim() : ''
    return version ? `id:${item.id}:${version}` : `id:${item.id}`
  }

  const trimmed = (value: unknown) =>
    typeof value === 'string' ? value.trim() : ''
  const fingerprint = JSON.stringify({
    publishDate: (item?.publishDate as string) || '',
    content: trimmed(item.content),
    extra: trimmed(item.extra),
    type: (item?.type as string) || '',
    title: trimmed(item.title),
    link: trimmed(item.link),
  })
  return `hash:${hashString(fingerprint)}`
}
