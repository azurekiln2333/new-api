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
import { zodResolver } from '@hookform/resolvers/zod'
import { Loader2, Lock } from 'lucide-react'
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import type { z } from 'zod'

import { Dialog } from '@/components/dialog'
import { PasswordInput } from '@/components/password-input'
import {
  PasswordConfirmationStatus,
  PasswordStrength,
} from '@/components/password-strength'
import { Turnstile } from '@/components/turnstile'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  register,
  validateInvitationCode,
  wechatLoginByCode,
} from '@/features/auth/api'
import { LegalConsent } from '@/features/auth/components/legal-consent'
import { OAuthProviders } from '@/features/auth/components/oauth-providers'
import { registerFormSchema } from '@/features/auth/constants'
import { useAuthRedirect } from '@/features/auth/hooks/use-auth-redirect'
import { useEmailVerification } from '@/features/auth/hooks/use-email-verification'
import { useTurnstile } from '@/features/auth/hooks/use-turnstile'
import {
  getAffiliateCode,
  saveAffiliateCode,
} from '@/features/auth/lib/storage'
import {
  getInvitedCodeFromLocation,
  MAX_INVITATION_CODE_LENGTH,
} from '@/features/invitation-codes/lib/invitation-link'
import { useStatus } from '@/hooks/use-status'
import { handleServerError } from '@/lib/handle-server-error'
import { AuthOperationError } from '@/lib/secure-verification'
import { createServerError } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

/** Result of the read-only invitation probe; `unknown` is a failed request. */
type InvitationCheckStatus =
  | 'idle'
  | 'checking'
  | 'valid'
  | 'invalid'
  | 'unknown'

/** Delay before a typed code is checked, so each keystroke is not a request. */
const INVITATION_CHECK_DEBOUNCE_MS = 500

export function SignUpForm({
  className,
  ...props
}: React.HTMLAttributes<HTMLFormElement>) {
  const { t } = useTranslation()
  const [isLoading, setIsLoading] = useState(false)
  const [verificationCode, setVerificationCode] = useState('')
  const invitedCode = useMemo(() => getInvitedCodeFromLocation(), [])
  // Limit the controlled value from first paint so a pasted code cannot grow
  // past the server's 64-character bound, even before a keystroke is seen.
  const [invitationCode, setInvitationCode] = useState(() =>
    invitedCode.slice(0, MAX_INVITATION_CODE_LENGTH)
  )
  const [invitationCheck, setInvitationCheck] = useState<{
    code: string
    status: Exclude<InvitationCheckStatus, 'idle'>
  } | null>(null)
  const invitationCheckAbort = useRef<AbortController | null>(null)
  const [agreedToLegal, setAgreedToLegal] = useState(false)
  const [wechatCode, setWeChatCode] = useState('')
  const [isWeChatDialogOpen, setIsWeChatDialogOpen] = useState(false)
  const [isWeChatSubmitting, setIsWeChatSubmitting] = useState(false)
  const [turnstileWidgetKey, setTurnstileWidgetKey] = useState(0)
  const legalConsentErrorMessage = t('Please agree to the legal terms first')

  const { status } = useStatus()
  const inviteEnabled = status?.invite_register_enabled === true
  const registrationEnabled =
    status?.register_enabled !== false || inviteEnabled
  const passwordRegistrationEnabled =
    status?.register_enabled !== false &&
    status?.password_register_enabled !== false
  const invitationReady = !inviteEnabled || invitationCode.trim().length > 0
  // Only an explicit "invalid" answer blocks submission; idle, pending and
  // failed probes leave the existing fill-then-submit flow untouched.
  const invitationInvalid =
    invitationCheck?.code === invitationCode.trim() &&
    invitationCheck.status === 'invalid'
  const {
    isTurnstileEnabled,
    turnstileSiteKey,
    turnstileToken,
    setTurnstileToken,
    validateTurnstile,
  } = useTurnstile()
  const { redirectToLogin, handleLoginResult } = useAuthRedirect()
  const {
    isSending: isSendingCode,
    secondsLeft,
    isActive,
    sendCode,
  } = useEmailVerification({
    turnstileToken,
    validateTurnstile,
  })

  const form = useForm<z.infer<typeof registerFormSchema>>({
    resolver: zodResolver(registerFormSchema),
    defaultValues: {
      username: '',
      email: '',
      password: '',
      confirmPassword: '',
    },
  })

  const passwordValue = useWatch({ control: form.control, name: 'password' })
  const confirmationValue = useWatch({
    control: form.control,
    name: 'confirmPassword',
  })
  const emailValue = form.watch('email')
  const emailVerificationRequired = !!status?.email_verification
  const hasUserAgreement = Boolean(status?.user_agreement_enabled)
  const hasPrivacyPolicy = Boolean(status?.privacy_policy_enabled)
  const requiresLegalConsent = hasUserAgreement || hasPrivacyPolicy
  const oauthRegisterEnabled =
    status?.oauth_register_enabled ??
    status?.data?.oauth_register_enabled ??
    true
  const hasWeChatLogin = Boolean(status?.wechat_login)
  const turnstileReady = !isTurnstileEnabled || Boolean(turnstileToken)

  const wechatQrCodeUrl = useMemo(() => {
    return (
      status?.wechat_qrcode ||
      status?.wechat_qr_code ||
      status?.wechat_qrcode_image_url ||
      status?.wechat_qr_code_image_url ||
      status?.wechat_account_qrcode_image_url ||
      status?.WeChatAccountQRCodeImageURL ||
      status?.data?.wechat_qrcode ||
      status?.data?.WeChatAccountQRCodeImageURL ||
      ''
    )
  }, [status])

  useEffect(() => {
    if (requiresLegalConsent) {
      setAgreedToLegal(false)
    } else {
      setAgreedToLegal(true)
    }
  }, [requiresLegalConsent])

  useEffect(() => {
    const aff = new URLSearchParams(window.location.search).get('aff')?.trim()
    if (aff) {
      saveAffiliateCode(aff)
    }
  }, [])

  // Probe the code the user typed or the link carried. The probe is read-only;
  // the authoritative check and the single-use claim stay in register(). A
  // pending request is aborted when the code changes so a stale answer can
  // never label the current value. A link-supplied code is checked as soon as
  // the form knows invitation registration is on; a typed code waits for the
  // input to settle (or for the user to leave the field).
  useEffect(() => {
    if (!inviteEnabled) return
    const code = invitationCode.trim()
    invitationCheckAbort.current?.abort()
    if (code === '') return
    const controller = new AbortController()
    invitationCheckAbort.current = controller
    setInvitationCheck({ code, status: 'checking' })
    const request = { code, signal: controller.signal }
    if (invitedCode !== '') {
      void runInvitationCheck(request)
      return () => {
        if (!controller.signal.aborted) controller.abort()
        if (invitationCheckAbort.current === controller) {
          invitationCheckAbort.current = null
        }
      }
    }
    const timer = window.setTimeout(() => {
      void runInvitationCheck(request)
    }, INVITATION_CHECK_DEBOUNCE_MS)
    return () => {
      window.clearTimeout(timer)
      if (!controller.signal.aborted) controller.abort()
      if (invitationCheckAbort.current === controller) {
        invitationCheckAbort.current = null
      }
    }
  }, [inviteEnabled, invitationCode, invitedCode])

  async function runInvitationCheck(request: {
    code: string
    signal: AbortSignal
  }) {
    try {
      const valid = await validateInvitationCode(request.code, request.signal)
      setInvitationCheck({
        code: request.code,
        status: valid ? 'valid' : 'invalid',
      })
    } catch {
      if (request.signal.aborted) return
      // A failed or throttled request is never reported as a valid code, and
      // it must not block a submission the server can still judge.
      setInvitationCheck({ code: request.code, status: 'unknown' })
    }
  }

  function checkInvitationOnBlur() {
    const code = invitationCode.trim()
    if (!inviteEnabled || code === '') return
    // Skip only a settled answer for this exact code; a failed probe may be
    // retried when the user leaves the field again.
    if (
      invitationCheck?.code === code &&
      (invitationCheck.status === 'valid' ||
        invitationCheck.status === 'invalid')
    ) {
      return
    }
    invitationCheckAbort.current?.abort()
    const controller = new AbortController()
    invitationCheckAbort.current = controller
    setInvitationCheck({ code, status: 'checking' })
    void runInvitationCheck({ code, signal: controller.signal })
  }

  async function onSubmit(data: z.infer<typeof registerFormSchema>) {
    if (requiresLegalConsent && !agreedToLegal) {
      toast.error(legalConsentErrorMessage)
      return
    }

    if (!passwordRegistrationEnabled || !invitationReady) return
    if (invitationInvalid) {
      toast.error(t('Invitation code is invalid or unavailable'))
      return
    }

    // Validate email verification if required
    if (emailVerificationRequired) {
      if (!data.email) {
        toast.error(t('Please enter your email'))
        return
      }
      if (!verificationCode) {
        toast.error(t('Please enter the verification code'))
        return
      }
    }

    if (!validateTurnstile()) return

    setIsLoading(true)
    try {
      const res = await register({
        username: data.username,
        password: data.password,
        email: data.email || undefined,
        verification_code: verificationCode || undefined,
        aff_code: getAffiliateCode(),
        invitation_code: invitationCode.trim() || undefined,
        turnstile: turnstileToken,
      })

      if (res?.success) {
        toast.success(t('Account created! Please sign in'))
        redirectToLogin()
      } else {
        handleServerError(createServerError(res, t('Failed to create account')))
      }
    } catch (error) {
      handleServerError(
        AuthOperationError.from(error, t('Failed to create account'))
      )
    } finally {
      setIsLoading(false)
    }
  }

  async function handleSendVerificationCode() {
    if (await sendCode(emailValue || '')) {
      setTurnstileToken('')
      setTurnstileWidgetKey((current) => current + 1)
    }
  }

  const handleOpenWeChatDialog = () => {
    if (requiresLegalConsent && !agreedToLegal) {
      toast.error(legalConsentErrorMessage)
      return
    }

    setIsWeChatDialogOpen(true)
  }

  const handleWeChatDialogChange = (open: boolean) => {
    setIsWeChatDialogOpen(open)
    if (!open) {
      setWeChatCode('')
      setIsWeChatSubmitting(false)
    }
  }

  async function handleWeChatLogin() {
    if (!wechatCode.trim()) {
      toast.error(t('Please enter the verification code'))
      return
    }

    if (invitationInvalid) {
      toast.error(t('Invitation code is invalid or unavailable'))
      return
    }
    setIsWeChatSubmitting(true)
    try {
      const res = await wechatLoginByCode(
        wechatCode,
        invitationCode.trim() || undefined
      )
      if (res?.success) {
        handleWeChatDialogChange(false)
        if (await handleLoginResult(res.data)) {
          toast.success(t('Signed in via WeChat'))
        }
      } else {
        handleServerError(createServerError(res, t('Login failed')))
      }
    } catch (error: unknown) {
      handleServerError(
        new AuthOperationError(t('Login failed'), undefined, { cause: error })
      )
    } finally {
      setIsWeChatSubmitting(false)
    }
  }

  let verificationCodeAction: ReactNode = t('Send code')
  if (isActive) {
    verificationCodeAction = t('Resend ({{seconds}}s)', {
      seconds: secondsLeft,
    })
  } else if (isSendingCode) {
    verificationCodeAction = <Loader2 className='h-4 w-4 animate-spin' />
  }

  // A code carried by the registration link is locked, so the invitee cannot
  // edit or delete it before submitting. Without the link the field keeps its
  // original free-form behavior.
  const invitationLocked = invitedCode !== ''
  const invitationStatus = invitationCheck?.status ?? 'idle'
  const invitationStatusText: Record<InvitationCheckStatus, string> = {
    idle: invitationLocked
      ? t('This invitation code comes from your registration link')
      : '',
    checking: t('Checking invitation code...'),
    valid: t('Invitation code is valid'),
    invalid: t('Invitation code is invalid or unavailable'),
    unknown: t('Unable to check the invitation code right now'),
  }

  if (!registrationEnabled) {
    return (
      <p role='status'>
        {t('New user registration has been disabled by administrator')}
      </p>
    )
  }

  return (
    <Form {...form}>
      <form
        onSubmit={form.handleSubmit(onSubmit)}
        className={cn('grid gap-4', className)}
        {...props}
      >
        {inviteEnabled && (
          <div className='grid gap-2'>
            <div className='flex items-center gap-1.5'>
              <Label htmlFor='invitation-code'>{t('Invitation code')}</Label>
              {invitationLocked && (
                <span
                  className='text-muted-foreground inline-flex items-center gap-1 text-xs'
                  data-slot='invitation-locked'
                >
                  <Lock aria-hidden='true' className='size-3' />
                  {t('Code locked')}
                </span>
              )}
            </div>
            <Input
              id='invitation-code'
              value={invitationCode}
              onChange={(event) =>
                setInvitationCode(
                  event.target.value.slice(0, MAX_INVITATION_CODE_LENGTH)
                )
              }
              onBlur={checkInvitationOnBlur}
              maxLength={MAX_INVITATION_CODE_LENGTH}
              autoComplete='off'
              readOnly={invitationLocked}
              aria-readonly={invitationLocked || undefined}
              aria-invalid={invitationInvalid || undefined}
              aria-describedby='invitation-code-status'
              className={cn(
                invitationLocked &&
                  'bg-muted/50 focus-visible:ring-0 read-only:cursor-default'
              )}
              placeholder={
                invitationLocked ? undefined : t('Enter your invitation code')
              }
              required
            />
            <p
              id='invitation-code-status'
              role='status'
              aria-live='polite'
              className={cn(
                'min-h-4 text-xs',
                invitationStatus === 'valid' && 'text-success',
                invitationStatus === 'invalid' && 'text-destructive',
                (invitationStatus === 'checking' ||
                  invitationStatus === 'unknown') &&
                  'text-muted-foreground'
              )}
            >
              {invitationStatusText[invitationStatus]}
            </p>
          </div>
        )}
        {passwordRegistrationEnabled && (
          <>
            {/* Username Field */}
            <FormField
              control={form.control}
              name='username'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Username')}</FormLabel>
                  <FormControl>
                    <Input placeholder={t('Enter your username')} {...field} />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />

            {/* Password Field */}
            <FormField
              control={form.control}
              name='password'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Password')}</FormLabel>
                  <FormControl describedBy='sign-up-password-strength'>
                    <PasswordInput
                      placeholder={t('Enter password (8–128 characters)')}
                      autoComplete='new-password'
                      {...field}
                    />
                  </FormControl>
                  <PasswordStrength
                    id='sign-up-password-strength'
                    value={passwordValue}
                  />
                  <FormMessage />
                </FormItem>
              )}
            />

            {/* Confirm Password Field */}
            <FormField
              control={form.control}
              name='confirmPassword'
              render={({ field, fieldState }) => (
                <FormItem>
                  <FormLabel>{t('Confirm password')}</FormLabel>
                  <FormControl describedBy='sign-up-password-confirmation-status'>
                    <PasswordInput
                      placeholder={t('Confirm password')}
                      autoComplete='new-password'
                      {...field}
                    />
                  </FormControl>
                  <PasswordConfirmationStatus
                    id='sign-up-password-confirmation-status'
                    password={passwordValue}
                    confirmation={confirmationValue}
                    hasFieldError={!!fieldState.error}
                  />
                  <FormMessage />
                </FormItem>
              )}
            />

            {/* Email Verification Section */}
            {emailVerificationRequired && (
              <>
                {/* Email Field */}
                <FormField
                  control={form.control}
                  name='email'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>
                        {t('Email (required for verification)')}
                      </FormLabel>
                      <FormControl>
                        <Input
                          placeholder={t('name@example.com')}
                          type='email'
                          {...field}
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />

                {/* Verification Code Field */}
                <div className='flex items-end gap-2'>
                  <div className='flex-1'>
                    <Input
                      placeholder={t('Verification code')}
                      value={verificationCode}
                      onChange={(e) => setVerificationCode(e.target.value)}
                    />
                  </div>
                  <Button
                    variant='outline'
                    type='button'
                    disabled={
                      isLoading ||
                      isSendingCode ||
                      isActive ||
                      !emailValue ||
                      !turnstileReady ||
                      !invitationReady
                    }
                    onClick={handleSendVerificationCode}
                  >
                    {verificationCodeAction}
                  </Button>
                </div>
              </>
            )}
          </>
        )}
        {/* Turnstile */}
        {isTurnstileEnabled && (
          <div className='mt-2'>
            <Turnstile
              key={turnstileWidgetKey}
              siteKey={turnstileSiteKey}
              onVerify={setTurnstileToken}
            />
          </div>
        )}
        <LegalConsent
          status={status}
          checked={agreedToLegal}
          onCheckedChange={setAgreedToLegal}
          className='mt-1'
        />
        {/* Submit Button */}
        {passwordRegistrationEnabled && (
          <Button
            type='submit'
            className='mt-2 w-full justify-center gap-2'
            disabled={
              isLoading ||
              (requiresLegalConsent && !agreedToLegal) ||
              !turnstileReady ||
              !invitationReady ||
              invitationInvalid
            }
          >
            {isLoading ? <Loader2 className='h-4 w-4 animate-spin' /> : null}
            {t('Create account')}
          </Button>
        )}
        {oauthRegisterEnabled && (
          <OAuthProviders
            status={status}
            disabled={
              isLoading ||
              !invitationReady ||
              invitationInvalid ||
              (requiresLegalConsent && !agreedToLegal)
            }
            invitationCode={invitationCode.trim() || undefined}
            onWeChatLogin={hasWeChatLogin ? handleOpenWeChatDialog : undefined}
            isWeChatLoading={isWeChatSubmitting}
            className='pt-2'
          />
        )}
      </form>

      {hasWeChatLogin && (
        <Dialog
          open={isWeChatDialogOpen}
          onOpenChange={handleWeChatDialogChange}
          title={t('WeChat sign in')}
          description={t(
            'Scan the QR code to follow the official account and reply with “验证码” to receive your verification code.'
          )}
          contentClassName='max-w-sm'
          headerClassName='text-left'
          contentHeight='auto'
          bodyClassName='space-y-4'
          footer={
            <>
              <Button
                type='button'
                variant='outline'
                onClick={() => handleWeChatDialogChange(false)}
                disabled={isWeChatSubmitting}
              >
                {t('Cancel')}
              </Button>
              <Button
                type='button'
                onClick={handleWeChatLogin}
                disabled={
                  isWeChatSubmitting ||
                  !wechatCode.trim() ||
                  invitationInvalid ||
                  (requiresLegalConsent && !agreedToLegal)
                }
                className='gap-2'
              >
                {isWeChatSubmitting ? (
                  <Loader2 className='h-4 w-4 animate-spin' />
                ) : null}
                {t('Confirm')}
              </Button>
            </>
          }
        >
          {wechatQrCodeUrl ? (
            <div className='flex justify-center'>
              <img
                src={wechatQrCodeUrl}
                alt={t('WeChat login QR code')}
                className='h-40 w-40 rounded-md border object-contain'
              />
            </div>
          ) : (
            <p className='text-muted-foreground text-sm'>
              {t('QR code is not configured. Please contact support.')}
            </p>
          )}
          <div className='grid gap-2'>
            <Label htmlFor='wechat-code'>{t('Verification code')}</Label>
            <Input
              id='wechat-code'
              placeholder={t('Enter the verification code')}
              value={wechatCode}
              onChange={(event) => setWeChatCode(event.target.value)}
              autoComplete='one-time-code'
            />
          </div>
        </Dialog>
      )}
    </Form>
  )
}
