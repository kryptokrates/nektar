import { expect, test } from '@playwright/test'
import { assertNoHorizontalOverflow, attachPageGuard } from './helpers'

test.describe('01 · Shell, Navigation, Theme & Command Palette', () => {
  test('renders 3 calm header controls by default, reveals Metrics/Theme/⌘K in Developer Mode, switches theme, and opens Command Palette', async ({
    page
  }) => {
    const guard = attachPageGuard(page)
    await page.setViewportSize({ width: 1440, height: 900 })
    await page.goto('/')

    // 1. Live SSE & Plain-Human default header (3 labeled utility buttons: AI Apps, Wallet, Settings)
    await expect(page.locator('.wordmark')).toHaveText('nektar')
    await expect(page.locator('.offline-label')).toHaveCount(0)
    await expect(page.getByTestId('header-agents-btn')).toContainText('AI Apps')
    await expect(page.getByTestId('header-wallet-btn')).toContainText('Wallet')
    await expect(page.getByTestId('header-settings-btn')).toContainText('Settings')
    await expect(page.getByRole('button', { name: /Metrics & telemetry/i })).toHaveCount(0)
    await expect(page.getByRole('button', { name: /Quick jump/i })).toHaveCount(0)

    // 2. Toggle Developer Mode ON via Settings and verify theme toggle visibly flips CSS background
    await page.getByTestId('header-settings-btn').click()
    await expect(page.locator('.sheet')).toBeVisible()
    await page.getByTestId('toggle-developer-mode').check()
    await page.locator('.sheet .close-btn').click()

    const getBg = () => page.evaluate(() => getComputedStyle(document.body).backgroundColor)
    const getTheme = () => page.evaluate(() => document.documentElement.dataset.theme)

    const initialTheme = await getTheme()
    const initialBg = await getBg()

    const themeBtn = page.getByRole('button', { name: /Switch to (light|dark) theme/i })
    await expect(themeBtn).toBeVisible()
    await themeBtn.click()
    await expect.poll(getTheme).not.toBe(initialTheme)
    await expect.poll(getBg).not.toBe(initialBg)

    // Toggle back to restore initial theme
    await page.getByRole('button', { name: /Switch to (light|dark) theme/i }).click()
    await expect.poll(getTheme).toBe(initialTheme)
    await expect.poll(getBg).toBe(initialBg)

    // 3. HeaderBar Wallet button opens WalletSheet cleanly
    await page.getByTestId('header-wallet-btn').click()
    const sheet = page.locator('.sheet')
    await expect(sheet).toBeVisible()
    await expect(sheet).toContainText('Your Wallet')
    await expect(sheet).toContainText('Daily spending used')
    await page.locator('.sheet .close-btn').click()
    await expect(sheet).toHaveCount(0)

    // 4. Command Palette searches "metrics" and navigates to /telemetry
    await page.getByRole('button', { name: /Quick jump/i }).click()
    const palInput = page.locator('.pal input, .cmd-in, input[placeholder*="Jump"], input[placeholder*="Search"]').first()
    await expect(palInput).toBeVisible()
    await palInput.fill('metrics')
    await expect(page.locator('text=Node metrics & health')).toBeVisible()
    await page.locator('button', { hasText: 'Node metrics & health' }).first().click()
    await expect(page).toHaveURL(/\/telemetry/)
    await expect(page.getByRole('heading', { name: /Hubs & Node Metrics/i })).toBeVisible()

    // 5. Command Palette closes cleanly on Escape
    await page.getByRole('button', { name: /Quick jump/i }).click()
    await page.keyboard.press('Escape')
    await expect(page.locator('.pal')).toHaveCount(0)

    await assertNoHorizontalOverflow(page, 'shell-desktop')
    guard.assertClean()
  })
})
