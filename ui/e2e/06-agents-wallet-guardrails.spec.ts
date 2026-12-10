import { expect, test } from '@playwright/test'
import { assertNoHorizontalOverflow, attachPageGuard, callMcpTool, enableDeveloperMode, seedMemory } from './helpers'

test.describe('06 · Connected AI Apps, Wallet & Spending Limits', () => {
  test('AgentStatusStrip hides in Plain-Human mode and shows in Developer Mode, AppsSheet tests connection, WalletSheet updates limits & kill switch, and access audit records reads', async ({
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
    await page.goto('/')

    // 1. Default view hides AgentStatusStrip; enabling Developer Mode displays it cleanly
    await expect(page.locator('.agent-strip')).toHaveCount(0)
    await enableDeveloperMode(page)
    const strip = page.locator('.agent-strip')
    await expect(strip).toBeVisible()
    await strip.getByRole('button', { name: 'Manage' }).click()
    await expect(page.locator('.sheet')).toContainText('Connected AI apps')

    // Test connection in Connected AI apps sheet
    const probeResp = page.waitForResponse((r) => r.url().includes('/v1/dock/probe') && r.request().method() === 'POST')
    await page.getByRole('button', { name: /Test connection/i }).click()
    expect((await probeResp).status()).toBe(200)
    await expect(page.locator('.sheet')).toContainText(/Verified|Healthy|working/i)

    // Expand manual setup & copy snippet
    await page.locator('.sheet').getByRole('button', { name: /Manual & developer setup/i }).click()
    await expect(page.locator('.code-stack')).toBeVisible()
    await page.locator('.sheet .close-btn').click()

    // 2. WalletSheet via HeaderBar wallet button
    await page.getByTestId('header-wallet-btn').click()
    const walletSheet = page.locator('.sheet')
    await expect(walletSheet).toBeVisible()
    await expect(walletSheet).toContainText('Daily spending used')

    // Technical details shows distinct "Broadcast cap" label
    await walletSheet.getByRole('button', { name: /Technical details/i }).click()
    await expect(walletSheet).toContainText('Broadcast cap')

    // Update safety limits & save
    const maxDealIn = walletSheet.locator('label', { hasText: 'Max per purchase' }).locator('input')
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
    const auditSec = page.getByTestId('access-audit-section')
    await expect(auditSec).toBeVisible()
    await expect(page.getByTestId('access-audit-row').first()).toBeVisible()
    expect(await page.getByTestId('access-audit-row').count()).toBeGreaterThanOrEqual(1)

    await assertNoHorizontalOverflow(page, 'agents-wallet-desktop')
    guard.assertClean()
  })
})
