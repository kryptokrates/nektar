import { expect, test } from '@playwright/test'
import { attachPageGuard } from './helpers'

test('creates typed facts with schema mismatch guidance, IF/THEN rules, and revocable Access Passes without Mangle syntax', async ({
  page
}) => {
  const guard = attachPageGuard(page)
  await page.setViewportSize({ width: 1280, height: 860 })
  await page.goto('/lawbook?ledger=builders-e2e')

  // Seed Verified Facts Book (which commits predicate_schema for favourite_phone & favourite_car)
  await page.getByRole('button', { name: /Verified Facts Book/i }).click()
  await expect(page.getByText(/Alice's favourite phone is iPhone 17/i)).toBeVisible()

  // Open Add Fact modal -> choose Saved fact (Mad-Libs sentence)
  await page.getByRole('button', { name: 'Add', exact: true }).click()
  await page.getByRole('button', { name: /Saved fact/i }).click()

  // Trigger friendly inline schema type-mismatch suggestion
  await page.getByLabel('Who / What').fill('Bob')
  await page.getByLabel('Relationship').fill('favourite_car')
  await page.getByLabel('Value').fill('iPhone 17')
  await expect(page.getByText(/smartphone, not a vehicle/i)).toBeVisible()

  // 1-click accept suggested relationship
  await page.getByRole('button', { name: /Use "favourite phone"/i }).click()
  await expect(page.getByText(/smartphone, not a vehicle/i)).toHaveCount(0)
  await page.getByRole('button', { name: 'Save Fact' }).click()
  await expect(page.getByText(/Bob's favourite phone is iPhone 17/i)).toBeVisible()

  // Open Add Rule modal -> create Approval rule via visual IF/THEN builder
  await page.getByRole('button', { name: '+ Add rule' }).click()
  await page.getByRole('button', { name: /Approval rule/i }).click()
  await expect(page.getByText(/Plain-English summary:/i)).toBeVisible()
  await page.getByRole('button', { name: 'Save Rule' }).click()
  await expect(page.getByText(/Allow approval when/i)).toBeVisible()

  // Open Access Passes drawer -> 3-click Create Pass -> 1-click Revoke
  await page.getByRole('button', { name: 'Access Passes' }).click()
  await page.getByRole('button', { name: 'Create Pass' }).click()
  await page.getByLabel('Pass name').fill('Auditor Preview Pass')
  await page.getByRole('button', { name: '30 Days' }).click()
  await page.getByRole('button', { name: 'Create Sealed Pass' }).click()
  await expect(page.getByRole('heading', { name: 'Auditor Preview Pass' })).toBeVisible()
  await expect(page.getByText('Active', { exact: true })).toBeVisible()

  // Revoke pass via ... menu + ConfirmDialog
  await page.getByRole('button', { name: 'Pass options' }).first().click()
  await page.getByRole('menuitem', { name: 'Revoke Pass' }).click()
  await page.getByRole('button', { name: 'Revoke Pass' }).click()
  await expect(page.getByText('Revoked', { exact: true })).toBeVisible()

  guard.assertClean()
})
