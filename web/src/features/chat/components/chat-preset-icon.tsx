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
import { AppWindow, Globe, Send } from 'lucide-react'

import type { ChatLinkType } from '../lib/chat-links'

type ChatPresetIconProps = {
  type: ChatLinkType
  className?: string
}

/**
 * Tells a web chat entry apart from one that launches a local application.
 * A globe reads as "opens a page"; an app window reads as "launches something
 * installed"; a send arrow is the browser extension hand-off.
 */
export function ChatPresetIcon({ type, className }: ChatPresetIconProps) {
  if (type === 'web') {
    return <Globe className={className} aria-hidden='true' />
  }
  if (type === 'fluent') {
    return <Send className={className} aria-hidden='true' />
  }
  return <AppWindow className={className} aria-hidden='true' />
}
