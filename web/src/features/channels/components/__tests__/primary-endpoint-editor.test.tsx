import { fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { expect, test, vi } from 'vitest'

import type { ImageProtocolSettings } from '../../lib/image-protocol-settings'
import { PrimaryEndpointEditor } from '../primary-endpoint-editor'

test('editing the pipeline area policy preserves the edge policy and steps', async () => {
  const user = userEvent.setup()
  const change = vi.fn()
  const protocol: ImageProtocolSettings = {
    enabled: true,
    upstream: 'ark',
    enhance: {
      enabled: true,
      max_output: 8192,
      max_output_pixels: 100000000,
      base_max_size: 4096,
      steps: [{ model: 'super-resolution', size: 'target', group: 'internal' }],
    },
  }
  render(
    <PrimaryEndpointEditor
      routes={[]}
      models='image-model'
      primaryEndpoint='/v1/images/generations'
      imageProtocol={protocol}
      onChange={() => {}}
      onImageProtocolChange={change}
    />
  )
  await user.click(screen.getByRole('button', { name: /Protocol details/ }))
  const field = await screen.findByRole('spinbutton', {
    name: 'Output area limit (pixels)',
  })
  expect(field).toHaveValue(100000000)
  fireEvent.change(field, { target: { value: '80000000' } })
  expect(change).toHaveBeenLastCalledWith({
    ...protocol,
    enhance: { ...protocol.enhance, max_output_pixels: 80000000 },
  })
  fireEvent.change(field, { target: { value: '' } })
  expect(change).toHaveBeenLastCalledWith({
    ...protocol,
    enhance: { ...protocol.enhance, max_output_pixels: 0 },
  })
})

function TwoStepHarness() {
  const [protocol, setProtocol] = useState<ImageProtocolSettings | null>({
    enabled: true,
    upstream: 'ark',
    enhance: {
      enabled: true,
      steps: [{ model: 'first-step' }, { model: 'second-step' }],
    },
  })
  return (
    <PrimaryEndpointEditor
      routes={[]}
      primaryEndpoint='/v1/images/generations'
      imageProtocol={protocol}
      onChange={() => {}}
      onImageProtocolChange={setProtocol}
    />
  )
}

test('removing a pipeline step keeps the following editable row intact', async () => {
  const user = userEvent.setup()
  render(<TwoStepHarness />)
  await user.click(screen.getByRole('button', { name: /Protocol details/ }))
  const second = await screen.findByDisplayValue('second-step')
  await user.click(screen.getAllByRole('button', { name: 'Remove' })[0])
  expect(screen.queryByDisplayValue('first-step')).toBeNull()
  expect(screen.getByDisplayValue('second-step')).toBe(second)
  await user.type(second, '-edited')
  expect(screen.getByDisplayValue('second-step-edited')).toBe(second)
})
