import { createServer } from 'node:http'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type KeyStatusFixture = { index: number; id: string; rev: number }
type KeyStatusResponseFixture = { revision: number; keys: KeyStatusFixture[] }

/**
 * R73 manual-test key selection: the result names the key that served the
 * test, and when no key can serve the model the console translates the
 * server's structured reason codes instead of printing the English sentence.
 */
test('manual channel test names the used key and translates per-key reasons on desktop and mobile', async ({
  page,
}) => {
  test.setTimeout(180_000)
  const credential = 'r73-test-key-fixture-credential'
  const provider = createServer((request, response) => {
    request.resume()
    request.on('end', () => {
      if (request.url !== '/v1/chat/completions' || request.method !== 'POST') {
        response.writeHead(404).end()
        return
      }
      response.writeHead(200, { 'Content-Type': 'application/json' })
      response.end(
        JSON.stringify({
          id: 'r73-fixture-completion',
          object: 'chat.completion',
          model: 'gpt-4o-mini',
          choices: [
            {
              index: 0,
              message: { role: 'assistant', content: 'fixture reply' },
              finish_reason: 'stop',
            },
          ],
          usage: {
            prompt_tokens: 12,
            completion_tokens: 5,
            total_tokens: 17,
          },
        })
      )
    })
  })
  await new Promise<void>((resolve, reject) => {
    provider.once('error', reject)
    provider.listen(0, '127.0.0.1', resolve)
  })
  const createdChannelIds: number[] = []
  try {
    const address = provider.address()
    if (!address || typeof address === 'string') {
      throw new Error('The fixture upstream needs a loopback port')
    }
    await loginAsRoot(page)

    const createChannel = async () => {
      const channelName = `r73-manual-test-key-${Date.now()}-${createdChannelIds.length}`
      const created = await apiRequest<{ ids: number[] }>(
        page,
        '/api/channel/',
        {
          method: 'POST',
          data: {
            mode: 'multi_to_single',
            multi_key_mode: 'polling',
            channel: {
              name: channelName,
              type: 1,
              status: 1,
              key: `${credential}\nr73-fixture-other-key`,
              models: 'gpt-4o-mini',
              group: 'default',
              base_url: `http://127.0.0.1:${address.port}`,
              setting: JSON.stringify({ supported_endpoints: ['chat'] }),
            },
          },
        }
      )
      const channelId = created.data?.ids[0]
      if (!channelId) throw new Error('The fixture channel was not created')
      createdChannelIds.push(channelId)
      const listed = await apiRequest<KeyStatusResponseFixture>(
        page,
        '/api/channel/multi_key/manage',
        {
          method: 'POST',
          data: { channel_id: channelId, action: 'get_key_status' },
        }
      )
      const serving = listed.data?.keys.find((key) => key.index === 1)
      const sibling = listed.data?.keys.find((key) => key.index === 0)
      if (!serving || !sibling) throw new Error('Two key allocations are required')
      await apiRequest(page, '/api/channel/multi_key/manage', {
        method: 'POST',
        data: {
          channel_id: channelId,
          action: 'set_key_name',
          key_entry_id: serving.id,
          expected_rev: serving.rev,
          name: 'fixture-team-b',
        },
      })
      // Only the named key #2 serves gpt-4o-mini, so an unnamed manual test
      // must select it and report it.
      await apiRequest(page, '/api/channel/multi_key/manage', {
        method: 'POST',
        data: {
          channel_id: channelId,
          action: 'set_key_models',
          key_entry_id: sibling.id,
          expected_rev: sibling.rev,
          models: ['gpt-4.1-mini'],
          scope_mode: 'allowlist',
        },
      })
      return { channelId, channelName, serving }
    }

    const openDialog = async (channelId: number, channelName: string) => {
      await page.goto(`/channels/?filter=${encodeURIComponent(channelName)}`)
      // The row id exists in both the card and the table layout, so the locator
      // does not depend on which view the console remembered.
      const channelRow = page.locator(`[data-sortable-id="channel:${channelId}"]`)
      await expect(channelRow).toHaveCount(1)
      await channelRow
        .getByRole('button', { name: 'Open menu', exact: true })
        .click()
      await page
        .getByRole('menuitem', { name: 'Test Connection', exact: true })
        .click()
      return page.getByRole('dialog', {
        name: `Test Channel Connection: ${channelName}`,
        exact: true,
      })
    }

    for (const viewport of [
      { width: 1440, height: 900 },
      { width: 390, height: 844 },
    ]) {
      await page.setViewportSize(viewport)
      const { channelId, channelName, serving } = await createChannel()
      const dialog = await openDialog(channelId, channelName)
      const row = dialog.getByRole('row').filter({ hasText: 'gpt-4o-mini' })
      await expect(row).toHaveCount(1)
      await row
        .getByRole('button', { name: 'Test Connection', exact: true })
        .click()
      // The selected key is named in the result cell; the credential never is.
      await expect(
        dialog.getByTestId('channel-test-key-gpt-4o-mini')
      ).toContainText('Key #2 (fixture-team-b)')
      await expect(row).not.toContainText(credential)

      // Disabling the only serving key by hand leaves no testable key. The
      // console shows the translated classes and their key numbers instead of
      // the server's English sentence.
      const current = await apiRequest<KeyStatusResponseFixture>(
        page,
        '/api/channel/multi_key/manage',
        {
          method: 'POST',
          data: { channel_id: channelId, action: 'get_key_status' },
        }
      )
      const reloaded = current.data?.keys.find((key) => key.index === 1)
      if (!reloaded) throw new Error('The serving key must still exist')
      expect(reloaded.id).toBe(serving.id)
      await apiRequest(page, '/api/channel/multi_key/manage', {
        method: 'POST',
        data: {
          channel_id: channelId,
          action: 'disable_key',
          key_entry_id: reloaded.id,
          expected_rev: reloaded.rev,
          expected_revision: current.data?.revision,
        },
      })
      await row
        .getByRole('button', { name: 'Test Connection', exact: true })
        .click()
      const summary = dialog.getByTestId('channel-test-result-gpt-4o-mini')
      await expect(summary).toContainText('These keys do not allow model')
      await expect(summary).toContainText('Key #1')
      await expect(summary).toContainText('Disabled by an administrator: Key #2')
      await expect(summary).not.toContainText(
        'no enabled key serves this request'
      )
      // The dialog renders the footer Close button before the sr-only icon
      // button of the same name, so the footer is addressed explicitly.
      await dialog
        .locator('[data-slot="dialog-footer"]')
        .getByRole('button', { name: 'Close', exact: true })
        .click()
      await expect(dialog).toHaveCount(0)
    }
  } finally {
    for (const channelId of createdChannelIds) {
      await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
    }
    await new Promise<void>((resolve, reject) =>
      provider.close((error) => (error ? reject(error) : resolve()))
    )
  }
})
