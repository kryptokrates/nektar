import { expect, test } from '@playwright/test'
import { assertNoHorizontalOverflow, attachPageGuard, seedMemory } from './helpers'

test.describe('05 · Market Discover, Publishing, Hub Validation & Orders', () => {
  test('renders zero-hub Store Launchpad, validates + Add hub URLs, publishes/edits/unpublishes Memory Packs, and renders Wanted & Orders tabs cleanly', async ({
    page,
    request
  }) => {
    const guard = attachPageGuard(page)
    await seedMemory(request, {
      memory: 'deploy-checklist',
      text: 'Always run database migrations with lock_timeout=30s and verify rollback scripts before release.',
      level: 0
    })

    await page.setViewportSize({ width: 1440, height: 900 })
    await page.goto('/market')

    // 1. Discover tab shows zero-hub Store Launchpad
    await expect(page.getByRole('tab', { name: /Discover/i })).toHaveAttribute('aria-selected', 'true')
    await expect(page.getByTestId('market-launchpad')).toBeVisible()

    // 2. Connect a hub rejects invalid URL with visible inline error (not a silent no-op)
    await page.getByTestId('market-launchpad-add-hub-btn').click()
    const hubForm = page.getByTestId('add-hub-form')
    await expect(hubForm).toBeVisible()
    await hubForm.locator('input').fill('not-a-url')
    await hubForm.getByRole('button', { name: /Connect hub/i }).click()
    await expect(page.getByTestId('add-hub-error')).toContainText(/http:\/\/ or https:\/\//i)
    await hubForm.getByRole('button', { name: 'Cancel' }).click()

    // 3. Publishing: Publish -> Auto-generate safe preview -> Publish to Store -> Edit -> Save changes -> Unpublish
    await page.getByTestId('market-launchpad-my-packs-btn').click()
    await expect(page.getByRole('tab', { name: /Publishing/i })).toHaveAttribute('aria-selected', 'true')

    const privCard = page.getByTestId('pub-private-deploy-checklist')
    await expect(privCard).toBeVisible()
    await privCard.getByRole('button', { name: 'Publish', exact: true }).click()

    const editor = page.getByTestId('shelf-editor-deploy-checklist')
    await expect(editor).toBeVisible()
    await editor.locator('button', { hasText: /Auto-generate/i }).click()
    await editor.getByLabel('Unlock price (sats)').fill('250')
    await editor.getByRole('button', { name: /Publish to Store/i }).click()
    await expect(page.locator('.toast')).toContainText(/Listed|Published/i)

    const liveCard = page.getByTestId('pub-live-deploy-checklist')
    await expect(liveCard).toBeVisible()
    await liveCard.getByRole('button', { name: 'Edit', exact: true }).click()
    await page.getByTestId('shelf-editor-deploy-checklist').getByRole('button', { name: /Save changes/i }).click()
    await expect(page.locator('.toast')).toContainText(/Updated/i)

    await liveCard.getByRole('button', { name: 'Unpublish', exact: true }).click()
    await expect(page.locator('.toast')).toContainText(/Removed|Unpublished/i)

    // 4. Wanted, Hubs & Orders tabs render cleanly
    await page.getByRole('tab', { name: /Wanted/i }).click()
    await expect(page.locator('main')).toBeVisible()
    await page.getByRole('tab', { name: /Hubs/i }).click()
    await expect(page.getByTestId('market-hubs-tab')).toBeVisible()
    await page.getByRole('tab', { name: /Orders/i }).click()
    await expect(page.getByTestId('market-settlements-tab')).toBeVisible()

    await assertNoHorizontalOverflow(page, 'market-desktop')
    guard.assertClean()
  })
})
