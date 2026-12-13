import { expect, test } from '@playwright/test'
import { assertNoHorizontalOverflow, attachPageGuard, seedGroundedReceipt, seedMemory } from './helpers'

test.describe('04 · Verify Tab, .receipt.json Bundle, Tamper Rejection & Invalid Proof Handling', () => {
  test('verifies grounded receipt & standalone .receipt.json bundle, fails closed on Simulate a fake edit, restores clean proof, and rejects invalid tokens honestly', async ({
    page,
    request
  }) => {
    const guard = attachPageGuard(page)
    guard.allowStatus('/v1/verify/nektarr1.badtoken', 400)
    const seeded = await seedMemory(request, {
      memory: 'invoice-credit-sla',
      text: 'Account #4821 is approved for a $500 billing credit under voucher policy v2.3.'
    })
    const { receiptToken } = await seedGroundedReceipt(
      request,
      'Account #4821 is approved for a $500 billing credit under voucher policy v2.3.',
      'invoice-credit-sla',
      seeded.seq
    )

    await page.setViewportSize({ width: 1440, height: 900 })
    await page.goto('/')
    await page.getByTestId('nav-tab-verify').click()

    // 1. Check valid proof code
    const verifyIn = page.locator('#verify-input')
    await verifyIn.fill(receiptToken)
    await page.getByRole('button', { name: /^Check proof$/i }).click()
    await expect(page.locator('.ok-title')).toContainText(/Verified|Saved locally/i)
    await expect(page.getByRole('button', { name: /^(Download proof|Proof)$/i })).toBeEnabled()

    // 2. "Simulate a fake edit" MUST fail verification (verdict red) & show visual diff
    await page.getByRole('button', { name: /Simulate a fake edit/i }).click()
    await expect(page.locator('.ok-bar.bad')).toBeVisible()
    await expect(page.locator('.ok-title')).toContainText(/Tampering detected/i)
    await expect(page.getByTestId('tamper-demo-banner')).toContainText(/Before:.*Fake edit:/i)
    await expect(page.getByRole('button', { name: /^(Download proof|Proof)$/i })).toBeDisabled()

    // 3. Undo fake edit returns to valid verdict
    await page.getByRole('button', { name: /Undo fake edit/i }).first().click()
    await expect(page.locator('.ok-title')).toContainText(/Verified|Saved locally/i)
    await expect(page.getByRole('button', { name: /^(Download proof|Proof)$/i })).toBeEnabled()

    // 4. Invalid proof code reports "Invalid proof code" honestly
    await verifyIn.fill('nektarr1.badtoken')
    await page.getByRole('button', { name: /^Check proof$/i }).click()
    await expect(page.locator('.ok-title')).toContainText(/Invalid proof code/i)
    await expect(page.getByRole('button', { name: /^(Download proof|Proof)$/i })).toBeDisabled()
    guard.errors.splice(
      0,
      guard.errors.length,
      ...guard.errors.filter((e) => !e.includes('400'))
    )

    // 5. Standalone /verify HTML portal loads cleanly & verifies hash token
    await page.goto('about:blank')
    await page.goto(`/verify#${encodeURIComponent(receiptToken)}`)
    await expect(page.locator('#out')).toBeVisible()
    await expect(page.locator('#out')).toContainText(/billing credit/i)

    await assertNoHorizontalOverflow(page, 'verify-desktop')
    guard.assertClean()
  })
})
