import { expect, test } from '@playwright/test'
import { assertNoHorizontalOverflow, attachPageGuard } from './helpers'

test.describe('08 · Telemetry Metrics & Full Mobile 390x844 Responsive Sweep', () => {
  test('Telemetry shows Local (Memory), ARC empty state, Probe hubs, and all 3-tab views + /welcome + /market + sheets + /verify have zero mobile overflow', async ({
    page
  }) => {
    const guard = attachPageGuard(page)

    // 1. Desktop Telemetry check
    await page.setViewportSize({ width: 1440, height: 900 })
    await page.goto('/telemetry')
    await expect(page.getByRole('heading', { name: /Hubs & Node Metrics/i })).toBeVisible()
    await expect(page.locator('.tel-sub')).toContainText('Local (Memory)')
    await expect(page.locator('text=/No external ARC broadcasters configured/i')).toBeVisible()

    const probeResp = page.waitForResponse((r) => r.url().includes('/v1/hubs/probe') && r.request().method() === 'POST')
    await page.getByRole('button', { name: 'Probe hubs' }).click()
    expect((await probeResp).status()).toBe(200)

    await page.getByRole('tab', { name: /Alert Rules/i }).click()
    await expect(page.locator('text=NektarPendingAnchorsStuck')).toBeVisible()
    await page.getByRole('tab', { name: /Prometheus/i }).click()
    await expect(page.locator('text=nektar_')).toBeVisible()
    await page.getByRole('tab', { name: /Overview/i }).click()
    await assertNoHorizontalOverflow(page, 'telemetry-desktop')

    // 2. Full Mobile 390x844 Responsive Sweep across every route and sheet
    await page.setViewportSize({ width: 390, height: 844 })

    const routes: Array<{ path: string; name: string }> = [
      { path: '/', name: 'mobile-spaces' },
      { path: '/apps', name: 'mobile-apps' },
      { path: '/verify/', name: 'mobile-verify-spa' },
      { path: '/welcome', name: 'mobile-welcome' },
      { path: '/market', name: 'mobile-market' },
      { path: '/telemetry', name: 'mobile-telemetry' }
    ]

    for (const rt of routes) {
      await page.goto(rt.path)
      await assertNoHorizontalOverflow(page, rt.name)
    }

    const tblBox = await page.locator('.hubs-tbl').first().boundingBox()
    expect(tblBox).not.toBeNull()
    expect(tblBox!.x + tblBox!.width).toBeLessThanOrEqual(392)

    await page.goto('/')

    // Wallet sheet on mobile
    await page.getByTestId('header-wallet-btn').click()
    await expect(page.locator('.sheet')).toBeVisible()
    await assertNoHorizontalOverflow(page, 'mobile-wallet-sheet')
    await page.locator('.sheet .close-btn').click()

    // Settings sheet (collapsed + expanded) on mobile
    await page.getByTestId('header-settings-btn').click()
    await expect(page.locator('.sheet')).toBeVisible()
    await assertNoHorizontalOverflow(page, 'mobile-settings-collapsed')
    await page.getByTestId('advanced-compliance-toggle').click()
    await assertNoHorizontalOverflow(page, 'mobile-settings-expanded')
    await page.locator('.sheet .close-btn').click()

    // Standalone GET /verify HTML portal on mobile
    await page.goto('/verify')
    await assertNoHorizontalOverflow(page, 'mobile-standalone-verify')
    const tokBox = await page.locator('#tok').boundingBox()
    expect(tokBox).not.toBeNull()
    expect(tokBox!.width).toBeGreaterThan(220)

    guard.assertClean()
  })
})
