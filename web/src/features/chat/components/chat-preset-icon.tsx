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
