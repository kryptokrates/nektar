import { expect, test } from '@playwright/test'
import { assertNoHorizontalOverflow, attachPageGuard } from './helpers'

test('surfaces BRC-179 Allowed Capabilities, Spend Vaults & Limits, attended ESCALATE banner, and amber BRC-326 uncertain-delivery UI', async ({
  page
}) => {
  const guard = attachPageGuard(page)
  await page.setViewportSize({ width: 1280, height: 860 })
  await page.goto('/')

  // 1. Settings -> Allowed Node Capabilities (BRC-179 pinned profile + Layer-3 manifest X-Ray)
  await page.getByRole('button', { name: 'More options' }).click()
  await page.getByRole('menuitem', { name: /Settings & Safety Stop/i }).click()
  await expect(page.getByTestId('settings-capabilities-card')).toBeVisible()
  await expect(page.getByTestId('capability-pin-badge')).toContainText('Pinned & Verified')
  await page.getByTestId('toggle-manifest-inspect').click()
  await expect(page.getByTestId('brc179-manifest-xray')).toContainText('bsv-capability-manifest/v1')
  await expect(page.getByTestId('brc179-manifest-xray')).toContainText('nektar.judge-mcp.adjudicate')
  await page.getByRole('dialog').getByRole('button', { name: 'Close drawer' }).click()

  // 2. Spend Vaults & Limits drawer opens cleanly from More menu
  await page.getByRole('button', { name: 'More options' }).click()
  await page.getByRole('menuitem', { name: /Spend Vaults & Limits/i }).click()
  await expect(page.getByRole('heading', { name: 'Spend Vaults & Limits' })).toBeVisible()
  await page.getByRole('dialog').getByRole('button', { name: 'Close drawer' }).click()

  // 3. Simulate a live pending ESCALATE referral + BRC-326 Decline (permission-denied) vs Uncertain Delivery (amber check-first)
  const fakeEscId = 'esc-e2e-demo1'
  let decided = false
  await page.route('**/v1/escalations**', async (route) => {
    if (route.request().method() === 'GET') {
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          count: decided ? 0 : 1,
          escalations: decided
            ? []
            : [
                {
                  id: fakeEscId,
                  kind: 'vault_cosign',
                  status: 'pending',
                  vaultId: 'demo-vault-1000',
                  accountId: 1,
                  originToken: '02aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
                  shard: 'default',
                  escalationKind: 'over_per_tx_and_off_allowlist',
                  escalationReason: 'over per-tx cap and off-allowlist destination(s)',
                  amountSats: 1500,
                  feeSats: 250,
                  destSummary: '1A1zP1eP5QGefi2DMPTfTL5SLmv7DivfNa',
                  policyDigestHex: 'deadbeef',
                  requestSha256: 'cafebabe',
                  createdAt: Math.floor(Date.now() / 1000),
                  expiresAt: Math.floor(Date.now() / 1000) + 900
                }
              ]
        })
      })
      return
    }
    if (route.request().method() === 'POST' && route.request().url().includes('/decide')) {
      decided = true
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          status: 'denied',
          escalation: { id: fakeEscId, status: 'denied' },
          failure: {
            schema: 'brc-326/failure/v1',
            class: 'permission-denied',
            fault: 'user',
            retry: 'unsafe',
            code: 'ERR_OPERATOR_DECLINED',
            source: 'operator-decision',
            title: 'Declined by Operator',
            guidance: 'An operator explicitly declined this escalated spend request.'
          }
        })
      })
      return
    }
    await route.continue()
  })

  await page.getByRole('button', { name: 'Check', exact: true }).click()
  await expect(page.getByTestId('escalation-queue-banner')).toBeVisible()
  await expect(page.getByText(/Over single-transaction limit AND new destination/i)).toBeVisible()

  // Clicking Decline surfaces BRC-326 `permission-denied` (explicitly NOT policy-blocked, zero Retry button!)
  await page.getByRole('button', { name: 'Decline', exact: true }).click()
  await expect(page.getByTestId('brc326-banner-permission-denied')).toBeVisible()
  await expect(page.getByTestId('brc326-banner-permission-denied')).toContainText('Declined by Operator')
  await expect(page.getByRole('button', { name: 'Try Again' })).toHaveCount(0)

  // 4. Simulate an uncertain-delivery vault reservation in Spend Vaults drawer -> amber banner, exact txid, zero blind Retry, safe Check Chain & Reconcile!
  const fakeTxID = 'abcd'.repeat(16)
  let reconciled = false
  await page.route('**/v1/vaults', async (route) => {
    if (route.request().method() === 'GET') {
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          count: 1,
          vaults: [
            {
              id: 'vault-uncertain-e2e',
              shard: 'default',
              agentPubHex: '02' + '11'.repeat(32),
              judgePubHex: '03' + '22'.repeat(32),
              lockingScriptHex: '5221' + '11'.repeat(33) + '52ae',
              predicate: 'can_spend_sats',
              prohibitionPredicate: 'forbid_spend_sats',
              balanceSats: 4150,
              txid: '99'.repeat(32),
              vout: 1,
              spent: false,
              spendCount: 1,
              spendPolicyAccountId: 1,
              spendPolicyDigestHex: 'aa'.repeat(32),
              spendPolicyEnvelope: { payload: { per_tx_cap: 1000, period_cap: 5000, period_window_s: 3600, total_budget: 10000, max_fee: 500, rate_limit: 10, rate_window_s: 60, cb_burst_per_s: 3, escalate_over_per_tx: true, escalate_off_allowlist: false, dest_allowlist: ['p2pkh:' + '33'.repeat(20)], purpose: 'test', issued_at: 1700000000, nonce: '0011223344556677' } },
              updatedAt: Math.floor(Date.now() / 1000)
            }
          ]
        })
      })
      return
    }
    await route.continue()
  })
  await page.route('**/v1/vaults/vault-uncertain-e2e/policy', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        accountId: 1,
        originToken: '02' + '11'.repeat(32),
        policyDigestHex: 'aa'.repeat(32),
        issuedAt: 1700000000,
        nonce: '0011223344556677',
        perTxCap: 1000,
        maxFee: 500,
        expiryEpoch: 0,
        escalateOverPerTx: true,
        escalateOffAllowlist: false,
        spentTotal: reconciled ? 850 : 1700,
        totalBudget: 10000,
        periodSpent: reconciled ? 850 : 1700,
        periodCap: 5000,
        rateCount: 1,
        rateLimit: 10,
        frozen: false,
        uncertainReservations: reconciled
          ? []
          : [{ seq: 2, debit: 850, createdAtMs: Date.now(), settled: true, uncertain: true, txid: fakeTxID }]
      })
    })
  })
  await page.route('**/v1/vaults/vault-uncertain-e2e/reconcile/2', async (route) => {
    const body = route.request().postDataJSON() as Record<string, unknown> | null
    // Assert primary visible CTA strictly sends automatic check (no manualConfirm override!)
    expect(body?.manualConfirm).toBeUndefined()
    reconciled = true
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        vaultId: 'vault-uncertain-e2e',
        seq: 2,
        txid: fakeTxID,
        outcome: 'not_found_rolled_back'
      })
    })
  })

  await page.getByRole('button', { name: 'History', exact: true }).click()
  await page.getByRole('button', { name: 'Spend Vaults' }).click()
  const uncBanner = page.getByTestId('brc326-banner-uncertain-delivery')
  await expect(uncBanner).toBeVisible()
  await expect(uncBanner).toContainText('Outcome Unknown — Check Transaction Before Retrying')
  await expect(uncBanner).toContainText('abcdabcdabcd')
  await expect(uncBanner.getByRole('button', { name: 'Try Again' })).toHaveCount(0)

  // Clicking primary Check Chain & Reconcile resolves cleanly!
  await uncBanner.getByRole('button', { name: /Check Chain & Reconcile/i }).click()
  await expect(uncBanner).toHaveCount(0)

  await assertNoHorizontalOverflow(page, 'vaults-brc326-desktop')
  guard.assertClean()
})
