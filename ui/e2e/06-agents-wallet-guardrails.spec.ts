import { expect, test } from '@playwright/test'
import { assertNoHorizontalOverflow, attachPageGuard, callMcpTool, seedMemory } from './helpers'

test.describe('06 · Apps Tab Controls, Test Connection, Wallet Guardrails & Access Audit', () => {
  test('Apps tab tests live connection, updates DockGrant controls, WalletSheet updates spend limits & kill switch, and access audit records MCP reads', async ({
    page,
    request
  }) => {
    const guard = attachPageGuard(page)
    await seedMemory(request, {
      memory: 'agent-ops',
      text: 'Use go test -count=1 ./internal/server/... before releasing backend changes.'
    })

    await callMcpTool(request, 'recall', { query: 'go test internal/server', limit: 3 }, 'Claude Code')

    await page.setViewportSize({ width: 1440, height: 900 })
    await page.goto('/apps')

    // 1. Global "Test Connection" button runs live MCP stdio + recall probe
    await expect(page.getByTestId('apps-view')).toBeVisible()
    const probeResp = page.waitForResponse((r) => r.url().includes('/v1/dock/probe') && r.request().method() === 'POST')
    await page.getByTestId('apps-global-test-connection-btn').click()
    expect((await probeResp).status()).toBe(200)
    await expect(page.getByTestId('apps-global-probe-result')).toContainText(/MCP stdio & recall healthy/i)

    // 2. WalletSheet via HeaderBar wallet button (start-daemon runs with --enable-market)
    await page.getByTestId('header-wallet-btn').click()
    const walletSheet = page.locator('.sheet')
    await expect(walletSheet).toBeVisible()
    await expect(walletSheet).toContainText('Daily spending used')

    await walletSheet.getByRole('button', { name: /Technical details/i }).click()
    await expect(walletSheet).toContainText('Broadcast cap')

    const maxDealIn = walletSheet.locator('label', { hasText: /Max per pack|Max per purchase/i }).locator('input')
    const maxDayIn = walletSheet.locator('label', { hasText: 'Max per day' }).locator('input')
    await maxDealIn.fill('450')
    await maxDayIn.fill('4500')
    const polResp = page.waitForResponse((r) => r.url().includes('/v1/policies') && r.request().method() === 'POST')
    await walletSheet.getByRole('button', { name: 'Save limits' }).click()
    expect((await polResp).status()).toBe(200)
    await expect(walletSheet).toContainText('4,500 sats')

    // Kill switch shows global paused strip -> Resume clears it
    await walletSheet.getByRole('button', { name: /Pause all spending/i }).click()
    await expect(page.locator('.strip.bad')).toContainText('All spending is paused.')
    await page.locator('.sheet .close-btn').click()
    await page.locator('.strip.bad').getByRole('button', { name: 'Resume' }).click()
    await expect(page.locator('.strip.bad')).toHaveCount(0)

    // 3. Settings -> Advanced & Audit Log -> Recent AI access log shows >= 1 recorded read
    await page.getByTestId('header-settings-btn').click()
    await page.getByTestId('advanced-compliance-toggle').click()
    await expect(page.getByTestId('access-audit-section')).toBeVisible()
    await expect(page.getByTestId('access-audit-row').first()).toBeVisible()
    expect(await page.getByTestId('access-audit-row').count()).toBeGreaterThanOrEqual(1)

    await assertNoHorizontalOverflow(page, 'agents-wallet-desktop')
    guard.assertClean()
  })
})
