import { createServer } from 'node:http'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type ProviderRequest = {
  path: string
  authorization: string | undefined
  body: string
}

test('R65 channel test prints the upstream result in one line and opens details from the cell', async ({
  page,
}) => {
  test.setTimeout(120_000)
  const credential = 'r65-result-cell-fixture-credential'
  const requests: ProviderRequest[] = []
  const upstreamMessage = 'r65 fixture upstream rejected this model'
  const provider = createServer((request, response) => {
    const chunks: Buffer[] = []
    request.on('data', (chunk: Buffer) => chunks.push(chunk))
    request.on('end', () => {
      requests.push({
        path: request.url ?? '',
        authorization: request.headers.authorization,
        body: Buffer.concat(chunks).toString('utf8'),
      })
      if (request.url !== '/v1/chat/completions' || request.method !== 'POST') {
        response.writeHead(404).end()
        return
      }
      response.writeHead(400, { 'Content-Type': 'application/json' })
      response.end(
        JSON.stringify({
          error: {
            message: upstreamMessage,
            type: 'invalid_request_error',
            code: 'model_not_found',
          },
        })
      )
    })
  })
  await new Promise<void>((resolve, reject) => {
    provider.once('error', reject)
    provider.listen(0, '127.0.0.1', resolve)
  })
  let channelId: number | undefined
  try {
    const address = provider.address()
    if (!address || typeof address === 'string') {
      throw new Error('The fixture upstream needs a loopback port')
    }
    await loginAsRoot(page)
    const channelName = `r65-result-cell-${Date.now()}`
    const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: {
        mode: 'single',
        channel: {
          name: channelName,
          type: 1,
          status: 1,
          key: credential,
          models: 'gpt-4o-mini',
          group: 'default',
          base_url: `http://127.0.0.1:${address.port}`,
          setting: JSON.stringify({ supported_endpoints: ['chat'] }),
        },
      },
    })
    channelId = created.data?.ids[0]
    expect(channelId).toBeGreaterThan(0)

    await page.addInitScript(() => {
      window.localStorage.setItem('channels:view-mode', 'table')
    })
    await page.goto(`/channels/?filter=${encodeURIComponent(channelName)}`)
    const channelRow = page.getByRole('row').filter({ hasText: channelName })
    await expect(channelRow).toHaveCount(1)
    await channelRow
      .getByRole('button', { name: 'Open menu', exact: true })
      .click()
    await page
      .getByRole('menuitem', { name: 'Test Connection', exact: true })
      .click()

    const testDialog = page.getByRole('dialog', {
      name: `Test Channel Connection: ${channelName}`,
      exact: true,
    })
    const modelRow = testDialog
      .getByRole('row')
      .filter({ hasText: 'gpt-4o-mini' })
    await expect(modelRow).toHaveCount(1)
    await modelRow
      .getByRole('button', { name: 'Test Connection', exact: true })
      .click()

    // The result column itself carries the response: no separate Details
    // button and no stacked failure lines. The captured 400 body is the
    // sanitised upstream error envelope, so its message is what the column
    // prints.
    const resultCell = testDialog.getByTestId('channel-test-result-gpt-4o-mini')
    await expect(resultCell).toContainText(upstreamMessage)
    await expect(
      testDialog.getByRole('button', { name: 'Details', exact: true })
    ).toHaveCount(0)
    await expect(modelRow.getByText('HTTP 400', { exact: true })).toBeVisible()
    const cellStyle = await resultCell.evaluate((element) => {
      const style = window.getComputedStyle(element)
      return {
        whiteSpace: style.whiteSpace,
        overflow: style.overflow,
        textOverflow: style.textOverflow,
        lines: (element.textContent ?? '').split(/\r?\n/).length,
      }
    })
    expect(cellStyle.whiteSpace).toBe('nowrap')
    expect(cellStyle.overflow).toBe('hidden')
    expect(cellStyle.textOverflow).toBe('ellipsis')
    expect(cellStyle.lines).toBe(1)
    expect(requests).toHaveLength(1)
    expect(requests[0]).toMatchObject({
      path: '/v1/chat/completions',
      authorization: `Bearer ${credential}`,
    })
    expect(requests[0].body).toContain('gpt-4o-mini')

    // Clicking anywhere on the cell opens the existing response-details dialog.
    const openDetails = testDialog.getByRole('button', {
      name: 'Response details: gpt-4o-mini',
      exact: true,
    })
    await openDetails.click()
    const details = page.getByRole('dialog', {
      name: 'Response details',
      exact: true,
    })
    await expect(
      details.getByText('Sanitized response body', { exact: true })
    ).toBeVisible()
    await expect(
      details.getByText('Upstream HTTP status', { exact: true })
    ).toBeVisible()
    await expect(details.locator('pre code')).toContainText(upstreamMessage)
    await expect(details.locator('pre code')).toContainText('model_not_found')
    await details.getByRole('button', { name: 'Close', exact: true }).click()
    await expect(details).toHaveCount(0)
    await expect(testDialog).toBeVisible()

    // Keyboard users reach the same action without any pointer: focus the row
    // selection checkbox and Tab forward. The model and status cells hold no
    // focusable element, so the next stop in the row is the result cell.
    const rowCheckbox = modelRow.getByRole('checkbox', {
      name: 'Select model gpt-4o-mini',
      exact: true,
    })
    await rowCheckbox.focus()
    await expect(rowCheckbox).toBeFocused()
    await page.keyboard.press('Tab')
    await expect(openDetails).toBeFocused()
    await page.keyboard.press('Enter')
    const keyboardDetails = page.getByRole('dialog', {
      name: 'Response details',
      exact: true,
    })
    await expect(keyboardDetails).toBeVisible()
    await keyboardDetails
      .getByRole('button', { name: 'Close', exact: true })
      .click()
    await expect(keyboardDetails).toHaveCount(0)
  } finally {
    if (channelId !== undefined) {
      await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
    }
    await new Promise<void>((resolve, reject) =>
      provider.close((error) => (error ? reject(error) : resolve()))
    )
  }
})
