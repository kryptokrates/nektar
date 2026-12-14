import { expect, test } from '@playwright/test'
import { assertNoHorizontalOverflow, attachPageGuard } from './helpers'

test('renders Step 0 Welcome Screen, seeds AI Spending Guard in 1 click, and keeps Layer 1 jargon-free', async ({
  page
}) => {
  const guard = attachPageGuard(page)
  await page.setViewportSize({ width: 1280, height: 860 })
  await page.goto('/')

  // Decluttered single-line 4-tab header
  await expect(page.getByRole('button', { name: 'Rules', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Check', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'History', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Verify', exact: true })).toBeVisible()

  // Layer 1 Zero-Jargon invariant: no raw crypto/Datalog labels on initial load
  const bodyText = await page.locator('body').innerText()
  for (const banned of ['ABoxRoot', 'RulesRoot', 'PolicyDAG', 'KeyRing', 'PostStateRoot', '0 sats']) {
    expect(bodyText).not.toContain(banned)
  }

  // Step 0 Welcome Starter Cards (5 plain-English safety rulebooks)
  await expect(page.getByRole('heading', { name: 'Start your first Rulebook' })).toBeVisible()
  await expect(page.getByRole('button', { name: /Everyday Computer Safety/i })).toBeVisible()
  await expect(page.getByRole('button', { name: /Overnight & Background Guard/i })).toBeVisible()
  await expect(page.getByRole('button', { name: /Web & Chat Protection/i })).toBeVisible()
  await expect(page.getByRole('button', { name: /Spending Limit Guard/i })).toBeVisible()
  await expect(page.getByRole('button', { name: /Shared Notes Guard/i })).toBeVisible()

  // 1-click seed Spending Limit Guard
  await page.getByRole('button', { name: /Spending Limit Guard/i }).click()
  await expect(page.getByText('Your Rulebook is ready')).toBeVisible()
  await expect(page.getByText(/Allow spending when/i)).toBeVisible()

  // Command Palette (Ctrl+K)
  await page.keyboard.press('Control+k')
  await expect(page.getByPlaceholder(/Jump to Rules, Check/i)).toBeVisible()
  await page.keyboard.press('Escape')

  // Theme switch inside More Menu
  await page.getByRole('button', { name: 'More options' }).click()
  await page.getByRole('menuitem', { name: /Switch to Dark Mode/i }).click()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  await page.getByRole('button', { name: 'More options' }).click()
  await page.getByRole('menuitem', { name: /Switch to Light Mode/i }).click()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light')

  await assertNoHorizontalOverflow(page, 'onboarding-desktop')
  guard.assertClean()
})
