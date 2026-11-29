import {
  AudioLines,
  FileText,
  Image as ImageIcon,
  Type,
  Video,
  type LucideIcon,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

import { MODALITY_LABEL } from '../lib/catalog'
import type { Modality } from '../types'

const MODALITY_ICON: Record<Modality, LucideIcon> = {
  text: Type,
  image: ImageIcon,
  audio: AudioLines,
  video: Video,
  file: FileText,
}

export interface ModalityGlyphProps {
  modality: Modality
  className?: string
}

/** The bare glyph, for dense rows such as the capability matrix. */
export function ModalityGlyph(props: ModalityGlyphProps) {
  const { t } = useTranslation()
  const Icon = MODALITY_ICON[props.modality]
  return (
    <Icon
      className={props.className}
      aria-label={t(MODALITY_LABEL[props.modality])}
    />
  )
}

/** The glyph in a filled square, for the input → output flow. */
export function ModalityBadge(props: ModalityGlyphProps & { out?: boolean }) {
  const { t } = useTranslation()
  const label = t(MODALITY_LABEL[props.modality])
  return (
    <span
      title={label}
      className={cn(
        'inline-flex size-[18px] items-center justify-center rounded',
        props.out
          ? 'bg-foreground text-background'
          : // 输入侧加一圈描边：不加的话 `bg-muted/70` 在深色卡片/表格里几乎看不见，
            // 同一列里就成了「一个飘着的图标 + 一个白色方块」两套东西。
            'border-border/70 bg-muted/70 text-muted-foreground border'
      )}
    >
      <ModalityGlyph modality={props.modality} className='size-3' />
    </span>
  )
}
