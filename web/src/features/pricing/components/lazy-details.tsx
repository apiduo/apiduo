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
import { lazy, Suspense, type ComponentProps } from 'react'

import { Skeleton } from '@/components/ui/skeleton'

const Drawer = lazy(() =>
  import('./model-details').then((module) => ({
    default: module.ModelDetailsDrawer,
  }))
)
const Performance = lazy(() =>
  import('./model-details-performance').then((module) => ({
    default: module.ModelDetailsPerformance,
  }))
)
const Api = lazy(() =>
  import('./model-details-api').then((module) => ({
    default: module.ModelDetailsApi,
  }))
)
const LatencyChart = lazy(() =>
  import('./model-details-trend-charts').then((module) => ({
    default: module.LatencyTrendChart,
  }))
)
const UptimeChart = lazy(() =>
  import('./model-details-trend-charts').then((module) => ({
    default: module.UptimeTrendChart,
  }))
)

export function ModelDetailsDrawer(props: ComponentProps<typeof Drawer>) {
  return (
    <Suspense
      fallback={
        <Skeleton className='fixed inset-y-0 right-0 z-50 w-full max-w-5xl' />
      }
    >
      <Drawer {...props} />
    </Suspense>
  )
}

export function ModelDetailsPerformance(
  props: ComponentProps<typeof Performance>
) {
  return (
    <Suspense fallback={<Skeleton className='h-64 w-full' />}>
      <Performance {...props} />
    </Suspense>
  )
}

export function ModelDetailsApi(props: ComponentProps<typeof Api>) {
  return (
    <Suspense fallback={<Skeleton className='h-64 w-full' />}>
      <Api {...props} />
    </Suspense>
  )
}

export function LatencyTrendChart(props: ComponentProps<typeof LatencyChart>) {
  return (
    <Suspense fallback={<Skeleton className='h-64 w-full sm:h-72' />}>
      <LatencyChart {...props} />
    </Suspense>
  )
}

export function UptimeTrendChart(props: ComponentProps<typeof UptimeChart>) {
  return (
    <Suspense fallback={<Skeleton className='h-56 w-full sm:h-64' />}>
      <UptimeChart {...props} />
    </Suspense>
  )
}
