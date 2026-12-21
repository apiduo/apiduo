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
/**
 * The SVG gradient every apiduo mark-stroked icon references.
 *
 * Lucide icons draw with `stroke="currentColor"`, which always ends up as one
 * flat colour — on the settings sidebar that colour sits one shade from the
 * selected state's, which is exactly the sameness the mark is trying to break.
 * Referencing a gradient instead gives the icon the same two-stop sweep as the
 * marked text, so icon and label read as one marked unit.
 *
 * SVG paint servers resolve against the document, not the element: the
 * `<defs>` block must exist exactly once somewhere in the tree. It is mounted
 * once in the authenticated layout, which wraps every surface that marks an
 * icon. The stops read the theme variables, so a deployment that re-tunes
 * `--primary` recolours the mark with it.
 */
export function ApiduoMarkDefs() {
  return (
    <svg
      aria-hidden='true'
      focusable='false'
      width='0'
      height='0'
      style={{ position: 'absolute' }}
    >
      <defs>
        <linearGradient id='apiduo-mark-grad' x1='0' y1='0' x2='1' y2='1'>
          <stop offset='0' style={{ stopColor: 'var(--apiduo-ink)' }} />
          <stop offset='1' style={{ stopColor: 'var(--primary)' }} />
        </linearGradient>
      </defs>
    </svg>
  )
}
