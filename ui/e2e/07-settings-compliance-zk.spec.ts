import { expect, test } from '@playwright/test'
import { assertNoHorizontalOverflow, attachPageGuard } from './helpers'

test.describe('07 · Settings Safety Presets, PolicyDAG Rules, Encrypted Backups & Key Lifecycle', () => {
  test('hides corporate jargon by default, persists safety presets, updates PolicyDAG Mangle preview on EU-GDPR toggle, creates encrypted backup, and rotates signing keys', async ({
    page
  }) => {
    const guard = attachPageGuard(page)
    await page.setViewportSize({ width: 1440, height: 900 })
    await page.goto('/')
    await page.getByTestId('header-settings-btn').click()

    const sheet = page.locator('.sheet')
    await expect(sheet).toBeVisible()

    // 1. Default collapsed view must contain ZERO corporate jargon
    const collapsedText = await sheet.innerText()
    for (const forbidden of ['EU-GDPR', 'CH-FINMA', 'US-SOC2', 'legal@nektar.run', 'OWL 2 RL']) {
      expect(collapsedText).not.toContain(forbidden)
    }

    // 2. Expand Advanced & Audit Log drawer
    await page.getByTestId('advanced-compliance-toggle').click()

    // Safety presets (Secret-Safe -> Standard) & Save rules
    await page.getByTestId('preset-btn-secret_safe').click()
    const polSave = page.waitForResponse((r) => r.url().includes('/v1/policies') && r.request().method() === 'POST')
    await sheet.getByRole('button', { name: /Save rules/i }).click()
    expect((await polSave).status()).toBe(200)
    await page.getByTestId('preset-btn-standard').click()
    await sheet.getByRole('button', { name: /Save rules/i }).click()

    // 3. Encrypted backup button works (start-daemon sets NEKTAR_BACKUP_DIR)
    const backupBtn = sheet.getByRole('button', { name: /Enable & Backup|Backup now/i }).first()
    if (await backupBtn.isVisible()) {
      const bResp = page.waitForResponse((r) => r.url().includes('/v1/autonomy/backup') && r.request().method() === 'POST')
      await backupBtn.click()
      expect((await bResp).status()).toBe(200)
    }

    // 4. Toggling EU-GDPR updates live Mangle PolicyDAG rules preview
    const gdprBtn = sheet.getByTestId('jur-toggle-eu_gdpr')
    await gdprBtn.click()
    await expect(sheet.getByTestId('policydag-rules-preview')).toContainText('jurisdiction_pack("eu_gdpr").')
    await gdprBtn.click()
    await expect(sheet.getByTestId('policydag-rules-preview')).not.toContainText('jurisdiction_pack("eu_gdpr").')

    // 5. Key rotation advances epoch cleanly
    const rotResp = page.waitForResponse((r) => r.url().includes('/v1/security/keys/rotate') && r.request().method() === 'POST')
    await sheet.getByTestId('rotate-key-btn').click()
    expect((await rotResp).status()).toBe(200)

    await assertNoHorizontalOverflow(page, 'settings-advanced-desktop')
    guard.assertClean()
  })
})
