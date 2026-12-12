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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, test } from 'vitest'

import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { Footer } from '../footer'

const originalConfig = useSystemConfigStore.getState().config
let queryClient: QueryClient | undefined

function renderFooterWithHtml(footerHtml: string): void {
  useSystemConfigStore.getState().setConfig({ footerHtml })
  queryClient = new QueryClient()
  queryClient.setQueryData(STATUS_QUERY_KEY, {})
  render(
    <QueryClientProvider client={queryClient}>
      <Footer footerAddon={<span>Existing footer addon</span>} />
    </QueryClientProvider>
  )
}

afterEach(() => {
  cleanup()
  queryClient?.clear()
  useSystemConfigStore.setState({ config: originalConfig })
  window.localStorage.clear()
})

describe('custom footer HTML', () => {
  test('footer HTML with an inline event handler renders without the handler', () => {
    renderFooterWithHtml(
      '<a href="https://example.com">Support</a><img src="x" onerror="alert(1)"><script>alert(1)</script><a href="javascript:alert(1)">Unsafe</a>'
    )

    expect(document.querySelector('footer img')).not.toBeNull()
    expect(document.querySelector('footer [onerror]')).toBeNull()
    expect(document.querySelector('footer script')).toBeNull()
    expect(screen.getByText('Unsafe')).not.toHaveAttribute('href')
  })

  test('footer link opening a new tab keeps target and gains noopener', () => {
    renderFooterWithHtml(
      '<a href="https://example.com/support" target="_blank">Support</a>'
    )

    const link = screen.getByRole('link', { name: 'Support' })
    expect(link).toHaveAttribute('target', '_blank')
    expect(link.getAttribute('rel')?.split(' ')).toEqual(
      expect.arrayContaining(['noopener', 'noreferrer'])
    )
  })

  test('footer HTML stays in the page DOM with anchors, attribution and the fork addon', () => {
    renderFooterWithHtml(
      '<p id="contact">Contact: <a href="https://example.com">example.com</a></p>'
    )

    expect(document.getElementById('contact')).toHaveTextContent(
      'Contact: example.com'
    )
    expect(screen.getByText('Existing footer addon')).toBeVisible()
    expect(screen.getByRole('link', { name: 'New API' })).toHaveAttribute(
      'href',
      'https://github.com/QuantumNous/new-api'
    )
  })
})
