import { expect, test } from '@playwright/test'
import { assertNoHorizontalOverflow, attachPageGuard, enableDeveloperMode, seedMemory } from './helpers'

test.describe('09 · Product Storyline, Quickstart, Notebooks & Prose-First Inspector', () => {
  test('enforces Notes | Test AI | Check Proof | Store nav order, live Quickstart card, inline notebook picker + pill bar, prose-first MemoryTree, Test AI->Check Proof tamper banner, and Store Launchpad', async ({
    page,
    request
  }) => {
    const guard = attachPageGuard(page)
    await page.setViewportSize({ width: 1440, height: 900 })
    await page.goto('/')

    // 1. Top nav matches story order: Notes | Test AI | Check Proof | Store, landing on Notes (#1)
    const navButtons = page.locator('header nav button.nav-tab')
    await expect(navButtons).toHaveCount(4)
    await expect(navButtons.nth(0)).toHaveText('Notes')
    await expect(navButtons.nth(0)).toHaveAttribute('aria-current', 'page')
    await expect(navButtons.nth(1)).toHaveText('Test AI')
    await expect(navButtons.nth(2)).toHaveText('Check Proof')
    await expect(navButtons.nth(3)).toHaveText('Store')

    // 2. Quickstart Storyline Card appears on fresh/uncompleted node and Try an example note works
    const qsCard = page.getByTestId('quickstart-story-card')
    if (await qsCard.isVisible()) {
      await expect(page.getByTestId('quickstart-beat-1')).toBeVisible()
      await expect(page.getByTestId('quickstart-beat-2')).toBeVisible()
      await expect(page.getByTestId('quickstart-beat-3')).toBeVisible()

      const prefillBtn = page.getByRole('button', { name: /Try an example note/i })
      if (await prefillBtn.isVisible()) {
        await prefillBtn.click()
        await expect(page.locator('#remember-input')).toHaveValue(/\$500 refund/i)
      }

      // Dismiss persists across full page reload
      await page.getByTestId('quickstart-dismiss-btn').click()
      await expect(qsCard).toHaveCount(0)
      await page.reload()
      await expect(page.getByTestId('quickstart-story-card')).toHaveCount(0)
    }

    // 3. Inline target notebook picker creates a brand-new named notebook directly from Capture Omnibar
    const nbSelect = page.getByTestId('capture-notebook-select')
    await expect(nbSelect).toBeVisible()
    await nbSelect.selectOption('__new__')
    const newNbIn = page.getByTestId('capture-new-notebook-input')
    await expect(newNbIn).toBeVisible()
    await newNbIn.fill('e2e-story-nb')

    await page.locator('#remember-input').fill('Storyline rule: always seal release notes before handing off to QA.')
    await page.getByRole('button', { name: /^Save$/i }).first().click()
    await expect(page.getByTestId('memory-body')).toContainText('Storyline rule: always seal release notes')

    // Seed a second notebook so the always-visible Notebook Pill Bar renders with >1 notebook
    await seedMemory(request, {
      memory: 'e2e-ops-nb',
      text: 'Production deploys require a clean smoke check and rollback tag.'
    })
    await page.reload()

    // Enable Developer / Technical mode so footer, Git branch switcher, and quick Test button render inline
    await enableDeveloperMode(page)

    const pillBar = page.getByTestId('notebook-pill-bar')
    await expect(pillBar).toBeVisible()
    await pillBar.getByRole('button', { name: /e2e story nb/i }).click()
    await expect(page.getByTestId('memory-body')).toContainText('Storyline rule: always seal release notes')

    // 4. Prose-first MemoryTree: memory-body MUST sit strictly ABOVE memory-market-footer
    const bodyBox = await page.getByTestId('memory-body').boundingBox()
    const mktBox = await page.getByTestId('memory-market-footer').boundingBox()
    expect(bodyBox, 'memory-body bounding box missing').not.toBeNull()
    expect(mktBox, 'memory-market-footer bounding box missing').not.toBeNull()
    expect(
      bodyBox!.y,
      `Expected memory-body (y=${bodyBox!.y}) above memory-market-footer (y=${mktBox!.y})`
    ).toBeLessThan(mktBox!.y)

    // Progressive Git disclosure button expands branch controls cleanly
    const gitToggle = page.getByTestId('memory-git-toggle')
    if (await gitToggle.isVisible()) {
      await gitToggle.click()
      await expect(page.getByLabel('Switch branch')).toBeVisible()
      await expect(page.getByRole('button', { name: /\+ Branch/i })).toBeVisible()
    }

    // 5. Lock e2e-story-nb -> "Test AI" button in MemoryTree jumps directly to scoped Test AI
    const lockBtn = page.getByRole('button', { name: /Lock now/i }).first()
    if (await lockBtn.isVisible()) {
      await lockBtn.click()
      await expect(page.locator('.toast')).toContainText(/Locked/i)
    }
    await page.getByTestId('memory-test-playground-btn').click()
    await expect(page).toHaveURL(/\/playground/)

    // 6. Ask in Test AI -> click View proof -> Check Proof -> Simulate a fake edit banner
    await page.locator('#pg-chat-question').fill('What is the storyline rule for release notes?')
    await page.getByRole('button', { name: 'Ask', exact: true }).click()
    const tamperJumpBtn = page.getByTestId('turn-inspect-tamper-btn').first()
    await expect(tamperJumpBtn).toBeVisible()
    await tamperJumpBtn.click()
    await expect(page).toHaveURL(/\/verify\//)
    await expect(page.locator('.ok-title')).toContainText(/Verified|Saved locally/i)
    await page.getByRole('button', { name: /Simulate a fake edit/i }).click()
    await expect(page.getByTestId('tamper-demo-banner')).toBeVisible()
    await expect(page.getByTestId('tamper-demo-banner')).toContainText(/Rejected: Tampering detected/i)
    await page.getByTestId('tamper-demo-banner').getByRole('button', { name: /Undo fake edit/i }).click()
    await expect(page.getByTestId('tamper-demo-banner')).toHaveCount(0)

    // 7. Store zero-hub Launchpad switches cleanly to Selling
    await page.goto('/market')
    const launchpad = page.getByTestId('market-launchpad')
    await expect(launchpad).toBeVisible()
    await page.getByTestId('market-launchpad-my-packs-btn').click()
    await expect(page.getByRole('tab', { name: /Selling/i })).toHaveAttribute('aria-selected', 'true')

    // 8. Zero horizontal overflow on desktop & mobile
    await page.goto('/')
    await assertNoHorizontalOverflow(page, 'storyline-desktop')
    await page.setViewportSize({ width: 390, height: 844 })
    await assertNoHorizontalOverflow(page, 'storyline-mobile')

    guard.assertClean()
  })
})
