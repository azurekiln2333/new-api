import { request, type FullConfig } from '@playwright/test'

type SetupResponse = {
  success?: boolean
  data?: {
    status?: boolean
  }
}

export default async function globalSetup(config: FullConfig) {
  const baseURL =
    process.env.E2E_BASE_URL ??
    (config.projects[0]?.use.baseURL as string | undefined) ??
    'http://localhost:3000'
  const password = process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!'
  const api = await request.newContext({ baseURL })

  try {
    const statusResponse = await api.get('/api/setup')
    if (!statusResponse.ok()) {
      throw new Error(`GET /api/setup failed with ${statusResponse.status()}`)
    }

    const status = (await statusResponse.json()) as SetupResponse
    if (status.data?.status === true) {
      return
    }
    if (status.data?.status !== false) {
      throw new Error('GET /api/setup returned an invalid setup status')
    }

    const initializeResponse = await api.post('/api/setup', {
      data: {
        username: 'root',
        password,
        confirmPassword: password,
        SelfUseModeEnabled: false,
        DemoSiteEnabled: false,
      },
    })
    if (!initializeResponse.ok()) {
      throw new Error(
        `POST /api/setup failed with ${initializeResponse.status()}`
      )
    }

    const initialized = (await initializeResponse.json()) as SetupResponse
    if (initialized.success !== true) {
      throw new Error('POST /api/setup did not initialize the system')
    }
  } finally {
    await api.dispose()
  }
}
