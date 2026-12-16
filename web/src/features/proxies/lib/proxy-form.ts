import { z } from 'zod'

export const proxyFormSchema = z
  .object({
    name: z.string().trim().min(1, 'Name is required').max(100),
    protocol: z.enum(['http', 'https', 'socks5', 'socks5h']),
    host: z.string().trim().min(1, 'Host is required').max(255),
    port: z.number().int().min(1).max(65535),
    username: z.string().max(255),
    password: z.string().max(8192),
    clear_username: z.boolean(),
    clear_password: z.boolean(),
    status: z.enum(['active', 'disabled']),
    expires_at: z.date().optional(),
    expiry_warn_days: z.number().int().min(0).max(36500),
    fallback_mode: z.enum(['none', 'direct', 'proxy']),
    backup_proxy_id: z.number().int().nonnegative(),
  })
  .refine(
    (value) => value.fallback_mode !== 'proxy' || value.backup_proxy_id > 0,
    {
      path: ['backup_proxy_id'],
      message: 'Select a backup proxy',
    }
  )
export type ProxyFormValues = z.infer<typeof proxyFormSchema>
