import { expect, test } from '@playwright/test'
import { assertNoHorizontalOverflow, attachPageGuard } from './helpers'

test.describe('01 · 3-Tab Invisible Shell, Extensions Gating, Theme & Command Palette', () => {
  test('renders 3-tab Spaces · Apps · Verify with Store & Wallet hidden when extensions are off, lazy-loads extensions on demand, switches theme, and opens Command Palette', async ({
    page
  }) => {
    const guard = attachPageGuard(page)
    await page.setViewportSize({ width: 1440, height: 900 })

    // 1. Default memory-first mode (extensions disabled): strictly 3 tabs (Spaces · Apps · Verify), zero Wallet pill, zero Store tab
    await page.addInitScript(() => {
      try {
        if (localStorage.getItem('nektar.extensions') === null) {
          localStorage.setItem('nektar.extensions', '0')
        }
      } catch {}
    })
    await page.goto('/')

    await expect(page.locator('.wordmark')).toHaveText('nektar')
    await expect(page.locator('.offline-label')).toHaveCount(0)
    const navTabs = page.locator('header nav button.nav-tab')
    await expect(navTabs).toHaveCount(3)
    await expect(navTabs.nth(0)).toContainText('Spaces')
    await expect(navTabs.nth(1)).toContainText('Apps')
    await expect(navTabs.nth(2)).toContainText('Verify')
    await expect(page.getByTestId('header-wallet-btn')).toHaveCount(0)

    // 2. Enable Extensions in Settings -> reveals Store tab and Wallet button dynamically
    await page.getByTestId('header-settings-btn').click()
    const sheet = page.locator('.sheet')
    await expect(sheet).toBeVisible()
    await sheet.getByTestId('settings-toggle-extensions').check()
    await sheet.getByTestId('toggle-developer-mode').check()
    await sheet.locator('.close-btn').click()

    await expect(navTabs).toHaveCount(4)
    await expect(navTabs.nth(3)).toContainText('Store')
    await expect(page.getByTestId('header-wallet-btn')).toBeVisible()

    // 3. Theme toggle flips CSS background cleanly
    const getBg = () => page.evaluate(() => getComputedStyle(document.body).backgroundColor)
    const getTheme = () => page.evaluate(() => document.documentElement.dataset.theme)

    const initialTheme = await getTheme()
    const initialBg = await getBg()

    await page.getByTestId('header-theme-btn').click()
    await expect.poll(getTheme).not.toBe(initialTheme)
    await expect.poll(getBg).not.toBe(initialBg)

    await page.getByTestId('header-theme-btn').click()
    await expect.poll(getTheme).toBe(initialTheme)
    await expect.poll(getBg).toBe(initialBg)

    // 4. Lazy-loaded WalletSheet opens cleanly when Extensions are enabled
    await page.getByTestId('header-wallet-btn').click()
    await expect(page.locator('.sheet')).toContainText('Your Wallet')
    await expect(page.locator('.sheet')).toContainText('Daily spending used')
    await page.locator('.sheet .close-btn').click()

    // 5. Command Palette searches "metrics" and navigates to lazy-loaded /telemetry
    await page.getByTestId('header-palette-btn').click()
    const palInput = page.locator('.pal input, .cmd-in, input[placeholder*="Jump"], input[placeholder*="Search"]').first()
    await expect(palInput).toBeVisible()
    await palInput.fill('metrics')
    await page.locator('button', { hasText: 'Node metrics & health' }).first().click()
    await expect(page).toHaveURL(/\/telemetry/)
    await expect(page.getByRole('heading', { name: /Hubs & Node Metrics/i })).toBeVisible()

    await assertNoHorizontalOverflow(page, 'shell-desktop')
    guard.assertClean()
  })
})
