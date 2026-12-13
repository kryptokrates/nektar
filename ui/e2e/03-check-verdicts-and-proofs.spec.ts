import { expect, test } from '@playwright/test'
import { attachPageGuard } from './helpers'

test('runs guided Check for Approved, Not Enough Proof, Blocked, Why steps, and lazy Visual Proof Tree', async ({
  page
}) => {
  const guard = attachPageGuard(page)
  await page.setViewportSize({ width: 1280, height: 860 })
  await page.goto('/lawbook?ledger=check-e2e')

  // Seed AI Spending Guard -> click Try Your First Check
  await page.getByRole('button', { name: /AI Spending Guard/i }).click()
  await page.getByRole('button', { name: /Try Your First Check/i }).click()

  // 1. Approved (€4,500 <= €5,000)
  await expect(page.getByRole('heading', { name: 'Check a Decision' })).toBeVisible()
  await page.getByRole('button', { name: 'Check Decision' }).click()
  await expect(page.getByRole('heading', { name: /Approved: €4,500 spend for agent-1/i })).toBeVisible()

  // Layer 2: Expand "Why this decision?"
  await page.getByRole('button', { name: /Why this decision\?/i }).click()
  await expect(page.getByText(/agent-1 has role Trader/i)).toBeVisible()
  await expect(page.getByText(/agent-1 is NOT blocked/i)).toBeVisible()

  // Layer 3: Open lazy-loaded Visual Proof Tree drawer
  await page.getByRole('button', { name: 'View Proof Tree' }).click()
  await expect(page.getByRole('heading', { name: 'Visual Proof Tree' })).toBeVisible()
  await expect(page.locator('.svelte-flow')).toBeVisible()
  await page.getByRole('dialog').getByRole('button', { name: 'Close drawer' }).click()

  // 2. Not Enough Proof (€9,000 > €5,000) — hard epistemic silence
  await page.getByLabel('Amount').fill('9000')
  await page.getByRole('button', { name: 'Check Decision' }).click()
  await expect(page.getByRole('heading', { name: /Could not approve: €9,000 spend for agent-1/i })).toBeVisible()
  await expect(page.getByText(/stayed silent instead of guessing/i)).toBeVisible()

  // 3. Block agent-1 via Rules -> Check again -> Blocked!
  await page.getByRole('button', { name: 'Rules', exact: true }).click()
  await page.getByRole('button', { name: 'Add', exact: true }).click()
  await page.getByRole('button', { name: /Block someone/i }).click()
  await page.getByLabel('Who to block').fill('agent-1')
  await page.getByRole('button', { name: 'Save Fact' }).click()
  await expect(page.getByText(/agent-1 is blocked/i)).toBeVisible()

  await page.getByRole('button', { name: 'Check', exact: true }).click()
  await page.getByLabel('Amount').fill('4500')
  await page.getByRole('button', { name: 'Check Decision' }).click()
  await expect(page.getByRole('heading', { name: /Blocked: €4,500 spend for agent-1/i })).toBeVisible()

  guard.assertClean()
})
