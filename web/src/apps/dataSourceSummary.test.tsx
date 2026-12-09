// @vitest-environment jsdom

import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import { DataSourceSummary } from './DataSourceSummary'

afterEach(cleanup)

test('lists only the requested outputs with their exact units and scope', () => {
  render(
    <DataSourceSummary
      contract={{
        version: 1,
        kind: 'host_metrics',
        scope: 'operator',
        read: ['memory_used_bytes', 'memory_used_gb', 'network_last_hour'],
      }}
    />,
  )
  expect(screen.getByText('the memory used, in bytes')).toBeTruthy()
  expect(screen.getByText('the memory used, in GiB')).toBeTruthy()
  expect(screen.getByText('the network traffic received and sent over the last hour')).toBeTruthy()
  expect(screen.queryByText('the total memory, in bytes')).toBeNull()
  expect(screen.getByText(/Server-wide data, shown only to people who run this server/)).toBeTruthy()
})
