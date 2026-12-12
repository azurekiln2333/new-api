import { AxiosError } from 'axios'
import { expect, it } from 'vitest'

import { getCredentialRequestErrorMessage } from '../credential-files'

const translate = (key: string) => key

it('translates a bounded fixed JSON attachment error without exposing unknown bodies', async () => {
  const fixed = new AxiosError(
    'Request failed',
    'ERR_BAD_REQUEST',
    undefined,
    undefined,
    {
      status: 400,
      statusText: 'Bad Request',
      headers: { 'content-type': 'application/json' },
      config: {} as never,
      data: new Blob(
        ['{"success":false,"message":"Invalid credential file"}'],
        { type: 'application/json' }
      ),
    }
  )
  await expect(
    getCredentialRequestErrorMessage(fixed, translate)
  ).resolves.toBe('Invalid credential file')

  const unknown = new AxiosError(
    'Request failed',
    'ERR_BAD_REQUEST',
    undefined,
    undefined,
    {
      status: 400,
      statusText: 'Bad Request',
      headers: { 'content-type': 'application/json' },
      config: {} as never,
      data: new Blob(['{"message":"token=synthetic-provider-secret"}'], {
        type: 'application/json',
      }),
    }
  )
  await expect(
    getCredentialRequestErrorMessage(unknown, translate)
  ).resolves.toBeNull()
})

it('does not inspect non-JSON or oversized binary error responses', async () => {
  const binary = new AxiosError(
    'Request failed',
    'ERR_BAD_REQUEST',
    undefined,
    undefined,
    {
      status: 500,
      statusText: 'Internal Server Error',
      headers: { 'content-type': 'application/octet-stream' },
      config: {} as never,
      data: new Blob(['private bytes']),
    }
  )
  const oversized = new AxiosError(
    'Request failed',
    'ERR_BAD_REQUEST',
    undefined,
    undefined,
    {
      status: 500,
      statusText: 'Internal Server Error',
      headers: { 'content-type': 'application/json' },
      config: {} as never,
      data: new Blob([new Uint8Array((64 << 10) + 1)]),
    }
  )
  await expect(
    getCredentialRequestErrorMessage(binary, translate)
  ).resolves.toBeNull()
  await expect(
    getCredentialRequestErrorMessage(oversized, translate)
  ).resolves.toBeNull()
})
