import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { GlobalSettingsCard } from '../global-settings-card'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

test('saves the all-channel metrics switch independently of AWS metrics and passthrough', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const client = new QueryClient({
    defaultOptions: { mutations: { retry: false } },
  })
  const actions = document.createElement('div')
  document.body.append(actions)
  const view = render(
    <QueryClientProvider client={client}>
      <SettingsPageProvider actionsContainer={actions}>
        <GlobalSettingsCard
          defaultValues={{
            global: {
              channel_usage_metrics_enabled: false,
              aws_usage_metrics_enabled: true,
              aws_passthrough_compatibility_enabled: false,
              pass_through_request_enabled: false,
              aws_beta_filter_enabled: true,
              aws_beta_blacklist: '[]',
              aws_context_management_auto_beta: true,
              aws_context_management_beta_models: '[]',
              thinking_model_blacklist: '[]',
              chat_completions_to_responses_policy: '{}',
              azure_force_background_enabled: false,
              claude5_compat: '{}',
            },
            general_setting: {
              ping_interval_enabled: false,
              ping_interval_seconds: 60,
            },
          }}
        />
      </SettingsPageProvider>
    </QueryClientProvider>
  )
  try {
    const user = userEvent.setup()
    const metrics = screen.getByRole('switch', {
      name: 'Enable RPM/TPM Metrics for All Channels',
    })
    expect(metrics).toHaveAttribute('aria-checked', 'false')
    await user.click(metrics)
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith('/api/option/', {
        key: 'global.channel_usage_metrics_enabled',
        value: true,
      })
    )
    expect(put).toHaveBeenCalledTimes(1)
    expect(
      screen.getByRole('switch', { name: 'Enable AWS RPM/TPM Metrics' })
    ).toHaveAttribute('aria-checked', 'true')
  } finally {
    view.unmount()
    actions.remove()
    client.clear()
  }
})
