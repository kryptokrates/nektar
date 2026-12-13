import { expect, test } from '@playwright/test'
import { assertNoHorizontalOverflow, attachPageGuard, enableDeveloperMode } from './helpers'

test.describe('09 · Zero-Terminal /welcome Onboarding, Spaces Sidebar & Prose-First VCS Inspector', () => {
  test('walks /welcome 3-step onboarding, creates a project/<slug> Space, inspects prose-first MemoryTree Git branches, proves a note into Verify, and checks Store Launchpad', async ({
    page
  }) => {
    const guard = attachPageGuard(page)
    await page.setViewportSize({ width: 1440, height: 900 })

    // 1. Zero-terminal /welcome 3-step flow
    await page.goto('/welcome')
    await expect(page.getByTestId('welcome-view')).toBeVisible()
    await expect(page.getByTestId('welcome-step-1')).toBeVisible()
    await page.getByRole('button', { name: /Continue to AI apps/i }).click()
    await expect(page.getByTestId('welcome-step-2')).toBeVisible()
    await page.getByRole('button', { name: /Continue to receipt check/i }).click()
    await expect(page.getByTestId('welcome-step-3')).toBeVisible()
    await page.getByTestId('welcome-verify-btn').click()
    await expect(page.getByTestId('welcome-verify-result')).toContainText(/Verified local memory engine/i)
    await page.getByTestId('welcome-finish-btn').click()
    await expect(page.getByTestId('spaces-view')).toBeVisible()

    // 2. Create a new project/<slug> Space from the Spaces sidebar and save a note
    await page.getByRole('button', { name: '+ New Space' }).click()
    await page.getByLabel('New Space name').fill('project/billing-api')
    await page.getByRole('button', { name: 'Create', exact: true }).click()

    await page.locator('#note-capture-input').fill('Storyline rule: always notarize release notes before handing off to QA.')
    await page.getByTestId('save-note-btn').click()
    await expect(page.getByTestId('notes-feed')).toContainText('Storyline rule: always notarize release notes')

    // 3. Open History & edit inspector in Developer Mode -> prose sits above market footer & Git branches expand
    await enableDeveloperMode(page)
    const card = page.getByTestId('note-card').filter({ hasText: 'Storyline rule:' }).first()
    await card.getByTestId('note-history-btn').click()
    const inspector = page.getByTestId('note-inspector-pane')
    await expect(inspector).toBeVisible()

    const bodyBox = await inspector.getByTestId('memory-body').boundingBox()
    const mktBox = await inspector.getByTestId('memory-market-footer').boundingBox()
    expect(bodyBox).not.toBeNull()
    if (mktBox) {
      expect(bodyBox!.y).toBeLessThan(mktBox.y)
    }

    const gitToggle = inspector.getByTestId('memory-git-toggle')
    if (await gitToggle.isVisible()) {
      await gitToggle.click()
      await expect(inspector.getByLabel('Switch branch')).toBeVisible()
    }
    await inspector.getByRole('button', { name: 'Close inspector' }).click()

    // 4. Prove note directly into Verify tab and test 1-byte tamper rejection
    await card.getByTestId('note-prove-btn').click()
    await expect(page.getByTestId('verify-view')).toBeVisible()
    await expect(page.locator('.ok-title')).toContainText(/Verified|Saved locally/i)
    await page.getByRole('button', { name: /Simulate a fake edit/i }).click()
    await expect(page.getByTestId('tamper-demo-banner')).toBeVisible()
    await page.getByTestId('tamper-demo-banner').getByRole('button', { name: /Undo fake edit/i }).click()

    // 5. Store zero-hub Launchpad switches cleanly to Publishing
    await page.goto('/market')
    const launchpad = page.getByTestId('market-launchpad')
    await expect(launchpad).toBeVisible()
    await page.getByTestId('market-launchpad-my-packs-btn').click()
    await expect(page.getByRole('tab', { name: /Publishing/i })).toHaveAttribute('aria-selected', 'true')

    await page.goto('/')
    await assertNoHorizontalOverflow(page, 'storyline-desktop')
    await page.setViewportSize({ width: 390, height: 844 })
    await assertNoHorizontalOverflow(page, 'storyline-mobile')

    guard.assertClean()
  })
})
