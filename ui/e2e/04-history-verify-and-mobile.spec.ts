import { expect, test } from '@playwright/test'
import { assertNoHorizontalOverflow, attachPageGuard } from './helpers'

test('displays grouped History with time-travel replay, verifies authentic vs tampered proofs, and fits mobile 390x844', async ({
  page
}) => {
  const guard = attachPageGuard(page)
  await page.setViewportSize({ width: 1280, height: 860 })
  await page.goto('/lawbook?ledger=verify-e2e')

  // Seed & run 1 check so we have both a History row and a real proof receipt
  await page.getByRole('button', { name: /AI Spending Guard/i }).click()
  await page.getByRole('button', { name: /Try Your First Check/i }).click()
  await page.getByRole('button', { name: 'Check Decision' }).click()
  await expect(page.getByRole('heading', { name: /Approved: €4,500 spend for agent-1/i })).toBeVisible()

  // Jump straight to Verify Tab with current receipt -> instant authentic 4-checkmark stamp!
  await page.getByRole('button', { name: /Check in Verify Tab/i }).click()
  await expect(page.getByRole('heading', { name: /100% Authentic/i })).toBeVisible()
  await expect(page.getByText(/Math proof checks out offline/i)).toBeVisible()
  await expect(page.getByText(/No rules or blocks were hidden/i)).toBeVisible()

  // Test tampered receipt pasted into Verify -> 1 plain-English error sentence
  await page.getByPlaceholder(/Or paste a nektarr1/i).fill('{"v":2,"bundleHash":"0000","receipt":{"answer":"tampered"}}')
  await page.getByRole('button', { name: 'Check Code' }).click()
  await expect(page.getByRole('heading', { name: 'Tampered or Invalid' })).toBeVisible()

  // Check History tab -> grouped under Today -> open Receipt Detail drawer -> On-Chain Locks drawer
  await page.getByRole('button', { name: 'History', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'Today' })).toBeVisible()
  await page.getByRole('button', { name: /Approved: €4,500 spend for agent-1/i }).first().click()
  await expect(page.getByRole('heading', { name: 'Decision Receipt' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Re-run at this exact date' })).toBeVisible()
  await page.getByRole('dialog').getByRole('button', { name: 'Close drawer' }).click()

  await page.getByRole('button', { name: 'On-Chain Locks' }).click()
  await expect(page.getByRole('heading', { name: 'On-Chain Locks' })).toBeVisible()
  await page.getByRole('dialog').getByRole('button', { name: 'Close drawer' }).click()

  // Mobile 390x844 responsive check (zero horizontal overflow across all 4 tabs)
  await page.setViewportSize({ width: 390, height: 844 })
  for (const tab of ['Rules', 'Check', 'History', 'Verify']) {
    await page.getByRole('button', { name: tab, exact: true }).click()
    await assertNoHorizontalOverflow(page, `mobile-${tab.toLowerCase()}`)
  }

  guard.assertClean()
})
