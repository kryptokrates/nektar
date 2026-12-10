import { expect, test } from '@playwright/test'
import { assertNoHorizontalOverflow, attachPageGuard, seedGroundedReceipt, seedMemory } from './helpers'

test.describe('04 · Verify Lens, Cryptographic Tamper Rejection & Invalid Receipt Handling', () => {
  test('verifies latest receipt, FAILS closed on Tamper 1 byte, restores clean proof, and rejects invalid tokens honestly without blaming privacy lock', async ({
    page,
    request
  }) => {
    const guard = attachPageGuard(page)
    await seedMemory(request, {
      memory: 'invoice-credit-sla',
      text: 'Account #4821 is approved for a $500 billing credit under voucher policy v2.3.'
    })
    const { receiptToken } = await seedGroundedReceipt(
      request,
      'What billing credit was Account #4821 approved for under voucher policy v2.3?',
      'invoice-credit-sla'
    )

    await page.setViewportSize({ width: 1440, height: 900 })
    await page.goto('/')
    await page.getByRole('button', { name: 'Check Proof', exact: true }).click()

    // 1. Check valid proof code
    const verifyIn = page.locator('#verify-input')
    await verifyIn.fill(receiptToken)
    await page.getByRole('button', { name: /^Check proof$/i }).last().click()
    await expect(page.locator('.ok-title')).toContainText(/Verified|Saved locally/i)
    await expect(page.getByRole('button', { name: 'Download proof' })).toBeEnabled()

    // 2. "Simulate a fake edit" MUST fail verification (verdict red) & show visual diff!
    await page.getByRole('button', { name: /Simulate a fake edit/i }).click()
    await expect(page.locator('.ok-bar.bad')).toBeVisible()
    await expect(page.locator('.ok-title')).toContainText(/Tampering detected/i)
    await expect(page.locator('.ok-title')).not.toContainText(/Saved & never edited/i)
    await expect(page.getByTestId('tamper-demo-banner')).toContainText(/Before:|Fake edit:/i)
    await expect(page.getByRole('button', { name: 'Download proof' })).toBeDisabled()

    // 3. Undo fake edit returns to valid verdict
    await page.getByRole('button', { name: /Undo fake edit/i }).first().click()
    await expect(page.locator('.ok-title')).toContainText(/Verified|Saved locally/i)
    await expect(page.getByRole('button', { name: 'Download proof' })).toBeEnabled()

    // 4. Invalid proof code must report "Invalid proof code", NOT "Blocked · Private note"
    await verifyIn.fill('nektarr1.badtoken')
    await page.getByRole('button', { name: /^Check proof$/i }).last().click()
    await expect(page.locator('.ok-title')).toContainText(/Invalid proof code/i)
    await expect(page.locator('.ok-title')).not.toContainText(/Private note/i)
    await expect(page.getByTestId('four-point-trust')).not.toContainText(/above caller access/i)
    await expect(page.getByRole('button', { name: 'Download proof' })).toBeDisabled()

    // 5. Standalone /verify HTML page loads cleanly & verifies hash token
    await page.goto('/')
    await page.goto(`/verify#${encodeURIComponent(receiptToken)}`)
    await expect(page.locator('#out')).toBeVisible()
    await expect(page.locator('#out')).toContainText(/billing credit/i)

    await assertNoHorizontalOverflow(page, 'verify-desktop')
    guard.assertClean()
  })
})
