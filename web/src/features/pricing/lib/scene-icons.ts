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
import {
  Brain,
  Code2,
  Eye,
  FileText,
  Image as ImageIcon,
  LayoutGrid,
  MessageSquare,
  Sparkles,
  Video,
  Volume2,
  Wrench,
  type LucideIcon,
} from 'lucide-react'

/**
 * The glyph shown before a scene's label.
 *
 * Stored as a name, not a component: the config is JSON written by an operator.
 * An unknown name renders nothing rather than breaking the row — the backend
 * only checks the shape, so a typo degrades instead of failing the save.
 */
export const SCENE_ICONS: Record<string, LucideIcon> = {
  grid: LayoutGrid,
  code: Code2,
  message: MessageSquare,
  'file-text': FileText,
  brain: Brain,
  eye: Eye,
  image: ImageIcon,
  video: Video,
  audio: Volume2,
  sparkles: Sparkles,
  wrench: Wrench,
}

/** Names shown in the editor's picker, in a stable order. */
export const SCENE_ICON_NAMES = Object.keys(SCENE_ICONS)

/** Default glyph per built-in scene; a config icon overrides it. */
export const BUILTIN_SCENE_ICONS: Record<string, string> = {
  all: 'grid',
  code: 'code',
  chat: 'message',
  long: 'file-text',
  reason: 'brain',
  vision: 'eye',
  image: 'image',
  video: 'video',
  audio: 'audio',
  new: 'sparkles',
  tool: 'wrench',
}

export function resolveSceneIcon(name?: string): LucideIcon | undefined {
  return name ? SCENE_ICONS[name] : undefined
}
