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
  Box,
  Coins,
  Globe,
  Image as ImageIcon,
  Layers,
  Music,
  Sparkles,
  Video,
  Zap,
} from 'lucide-react'

export function DomainIcon(props: { icon: string; className?: string }) {
  const cls = props.className
  switch (props.icon) {
    case 'wallet':
      return <Coins className={cls} />
    case 'zap':
      return <Zap className={cls} />
    case 'image':
      return <ImageIcon className={cls} />
    case 'video':
      return <Video className={cls} />
    case 'box':
      return <Box className={cls} />
    case 'music':
      return <Music className={cls} />
    case 'sparkles':
      return <Sparkles className={cls} />
    case 'layers':
      return <Layers className={cls} />
    default:
      return <Globe className={cls} />
  }
}
