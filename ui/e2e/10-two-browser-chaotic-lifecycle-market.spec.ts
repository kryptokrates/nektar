import { expect, test, type Page } from '@playwright/test'
import { execFileSync, spawn, type ChildProcess } from 'node:child_process'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { assertNoHorizontalOverflow, attachPageGuard, enableDeveloperMode } from './helpers'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(__dirname, '..', '..')

interface ClusterInfo {
  hubUrl: string
  sellerUrl: string
  buyerUrl: string
}

async function bustAndRefreshBuyerMarket(buyerPage: Page, buyerUrl: string) {
  const probeRes = await buyerPage.request.post(`${buyerUrl}/v1/hubs/probe`, {
    headers: { 'X-Nektar-CSRF': '1', 'Content-Type': 'application/json' },
    data: {}
  })
  expect(probeRes.ok(), `buyer /v1/hubs/probe failed: ${probeRes.status()}`).toBeTruthy()
  await buyerPage.goto(`${buyerUrl}/market`)
  await expect(buyerPage.getByRole('tab', { name: /Browse/i })).toBeVisible()
}

test.describe('10 · Two-Browser Chaotic Memory Lifecycle, Publish/Unpublish/Pause & Cross-Node Trade', () => {
  let clusterProc: ChildProcess | null = null
  let clusterBin = ''
  let cluster: ClusterInfo

  test.beforeAll(async () => {
    const ext = process.platform === 'win32' ? '.exe' : ''
    clusterBin = path.join(os.tmpdir(), `nektar-e2e-cluster-${Date.now()}${ext}`)
    execFileSync('go', ['build', '-o', clusterBin, './internal/e2e/cluster'], {
      cwd: repoRoot,
      stdio: 'pipe'
    })

    clusterProc = spawn(
      clusterBin,
      ['--hub-listen', '127.0.0.1:0', '--seller-listen', '127.0.0.1:0', '--buyer-listen', '127.0.0.1:0'],
      {
        cwd: repoRoot,
        stdio: ['pipe', 'pipe', 'pipe']
      }
    )

    cluster = await new Promise<ClusterInfo>((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error('Timed out waiting for E2E cluster readiness')), 30_000)
      let buf = ''
      let errBuf = ''
      clusterProc!.stderr?.on('data', (chunk) => {
        errBuf += chunk.toString()
      })
      clusterProc!.stdout?.on('data', (chunk) => {
        buf += chunk.toString()
        const lines = buf.split(/\r?\n/)
        buf = lines.pop() ?? ''
        for (const line of lines) {
          const trimmed = line.trim()
          if (!trimmed.startsWith('{')) continue
          try {
            const parsed = JSON.parse(trimmed) as { ready?: boolean; hubUrl?: string; sellerUrl?: string; buyerUrl?: string }
            if (parsed.ready && parsed.hubUrl && parsed.sellerUrl && parsed.buyerUrl) {
              clearTimeout(timer)
              resolve({ hubUrl: parsed.hubUrl, sellerUrl: parsed.sellerUrl, buyerUrl: parsed.buyerUrl })
              return
            }
          } catch {}
        }
      })
      clusterProc!.once('exit', (code) => {
        clearTimeout(timer)
        reject(new Error(`Cluster exited early with code ${code}: ${errBuf}`))
      })
    })
  })

  test.afterAll(async () => {
    if (clusterProc) {
      try {
        clusterProc.stdin?.end()
      } catch {}
      try {
        clusterProc.kill()
      } catch {}
      clusterProc = null
    }
    if (clusterBin) {
      try {
        fs.rmSync(clusterBin, { force: true })
      } catch {}
    }
  })

  test('executes chaotic versioning, secret-scrub block, publish/unlist/pause/reprice sync across a remote Hub, and full Buyer unlock/verify flow in 2 browsers', async ({
    browser
  }) => {
    test.setTimeout(90_000)

    const sellerCtx = await browser.newContext({ viewport: { width: 1440, height: 900 } })
    const buyerCtx = await browser.newContext({ viewport: { width: 1440, height: 900 } })
    const sellerPage = await sellerCtx.newPage()
    const buyerPage = await buyerCtx.newPage()

    const sellerGuard = attachPageGuard(sellerPage)
    const buyerGuard = attachPageGuard(buyerPage)
    sellerGuard.allowStatus('/v1/tools/sellCapsule', 400)

    try {
      // =========================================================================
      // ACT I — Browser 1 (Seller): Chaotic memory registration, claim surgery,
      // branching, multi-revision diffs, retraction & secret-tainted decoy
      // =========================================================================
      await sellerPage.goto(`${cluster.sellerUrl}/`)
      await expect(sellerPage.locator('.wordmark')).toHaveText('nektar')
      await enableDeveloperMode(sellerPage)

      // 1. Save multi-claim chaos-db-ha v1 into a custom notebook via Capture Omnibar
      await sellerPage.getByTestId('capture-notebook-select').selectOption('__new__')
      await sellerPage.getByTestId('capture-new-notebook-input').fill('chaos-db-ha')
      await sellerPage
        .locator('#remember-input')
        .fill('Primary Postgres failover uses a 45s fence timeout. Standby nodes use async replication.')
      await sellerPage.getByRole('button', { name: /^Save$/i }).first().click()
      await expect(sellerPage.getByTestId('memory-body')).toContainText('45s fence timeout')

      // 2. Claim-level surgery: mark sentence #2 outdated, then edit sentence #1
      const claims = sellerPage.getByTestId('claim-row')
      await expect(claims).toHaveCount(2)
      await claims.nth(1).locator('button.claim-btn').click()
      await sellerPage.getByTestId('claim-actions').getByRole('button', { name: 'Mark outdated' }).click()
      await expect(sellerPage.getByTestId('memory-body')).toContainText('Outdated')

      await claims.first().locator('button.claim-btn').click()
      await sellerPage.getByTestId('claim-actions').getByRole('button', { name: 'Edit sentence' }).click()
      await sellerPage
        .locator('input[placeholder*="Enter updated sentence"]')
        .fill('Primary Postgres failover uses a 15s synchronous fence timeout.')
      await sellerPage.getByRole('button', { name: 'Save change' }).click()
      await expect(sellerPage.getByTestId('memory-body')).toContainText('0 active sentences')
      const newClaimRow = sellerPage.locator('button.mem-row', { hasText: /15s synchronous fence timeout/i }).first()
      await expect(newClaimRow).toBeVisible()
      await newClaimRow.click()
      await expect(sellerPage.getByTestId('memory-body')).toContainText('15s synchronous fence timeout.')

      // 3. Git branch creation ("hotfix-quorum") + 2 chaotic edits + Compare diff + Revision History + Lock
      const gitToggle = sellerPage.getByTestId('memory-git-toggle')
      if (await gitToggle.isVisible()) {
        await gitToggle.click()
      }
      await sellerPage.getByRole('button', { name: /\+ Branch/i }).click()
      await sellerPage.locator('#new-branch-in').fill('hotfix-quorum')
      await sellerPage.getByRole('button', { name: 'Create branch' }).click()
      await expect(sellerPage.getByLabel('Switch branch')).toHaveValue('hotfix-quorum')

      await sellerPage.getByRole('button', { name: /^Edit$/i }).first().click()
      await sellerPage
        .locator('#mem-edit-text')
        .fill('Chaos HA v2: enforce 15s synchronous fence timeout with quorum witness.')
      await sellerPage.locator('#mem-edit-msg').fill('v2 quorum witness')
      await sellerPage.getByRole('button', { name: 'Save version' }).click()
      await expect(sellerPage.getByTestId('memory-body')).toContainText('Replaced')
      const v2Row = sellerPage.locator('button.mem-row', { hasText: /Chaos HA v2:/i }).first()
      await expect(v2Row).toBeVisible()
      await v2Row.click()
      await expect(sellerPage.getByTestId('memory-body')).toContainText('Chaos HA v2:')

      await sellerPage.getByRole('button', { name: /^Edit$/i }).first().click()
      await sellerPage
        .locator('#mem-edit-text')
        .fill('Chaos HA v3 final: enforce 15s synchronous fence timeout with 2-of-3 quorum witness before VIP cutover.')
      await sellerPage.locator('#mem-edit-msg').fill('v3 final cutover rule')
      await sellerPage.getByRole('button', { name: 'Save version' }).click()
      await expect(sellerPage.getByTestId('memory-body')).toContainText('Replaced')
      const v3Row = sellerPage.locator('button.mem-row', { hasText: /Chaos HA v3 final:/i }).first()
      await expect(v3Row).toBeVisible()
      await v3Row.click()
      await expect(sellerPage.getByTestId('memory-body')).toContainText('2-of-3 quorum witness before VIP cutover.')

      // Verify Compare & Revision History toggle work cleanly on multi-revision chain
      const compareBtn = sellerPage.getByRole('button', { name: 'Compare', exact: true })
      if (await compareBtn.isVisible()) {
        await compareBtn.click()
        await expect(sellerPage.locator('.compare-box .diff-view')).toBeVisible()
        await compareBtn.click()
      }
      await sellerPage.getByTestId('revision-history-toggle').click()
      await expect(sellerPage.locator('.git-tree .git-row').first()).toBeVisible()

      // Lock chaos-db-ha on-chain
      const lockBtn = sellerPage.getByRole('button', { name: /Lock now/i }).first()
      if (await lockBtn.isVisible()) {
        await lockBtn.click()
        await expect(sellerPage.locator('.toast')).toContainText(/Locked/i)
      }

      // 4. Create decoy notebook & mark it outdated (keeps history)
      await sellerPage.getByTestId('capture-notebook-select').selectOption('__new__')
      await sellerPage.getByTestId('capture-new-notebook-input').fill('scratch-notes')
      await sellerPage.locator('#remember-input').fill('Temporary staging host 10.0.4.99 pending decommission.')
      await sellerPage.getByRole('button', { name: /^Save$/i }).first().click()
      await expect(sellerPage.getByTestId('memory-body')).toContainText('Temporary staging host')
      await sellerPage.getByRole('button', { name: /Technical details/i }).click()
      await sellerPage.getByTestId('retract-memory-btn').click()
      await expect(sellerPage.locator('.toast')).toContainText(/Marked outdated/i)

      // 5. Create secret-tainted decoy notebook (must fail closed on Store listing)
      await sellerPage.getByTestId('capture-notebook-select').selectOption('__new__')
      await sellerPage.getByTestId('capture-new-notebook-input').fill('leaky-creds')
      await sellerPage
        .locator('#remember-input')
        .fill('Prod deploy token ghp_abcdefghijklmnopqrstuvwxyz1234567890 do not publish.')
      await sellerPage.getByRole('button', { name: /^Save$/i }).first().click()
      await expect(sellerPage.getByTestId('memory-body')).toContainText('Prod deploy token')

      // =========================================================================
      // ACT II — Browser 1 & Browser 2 both connect to the shared remote source
      // =========================================================================
      await sellerPage.getByRole('button', { name: 'Store', exact: true }).click()
      await expect(sellerPage.getByTestId('market-launchpad')).toBeVisible()
      await sellerPage.getByTestId('market-launchpad-add-hub-btn').click()
      await sellerPage.getByTestId('add-hub-form').locator('input').fill(cluster.hubUrl)
      await sellerPage.getByTestId('add-hub-form').getByRole('button', { name: /Connect source/i }).click()
      await expect(sellerPage.locator('.toast')).toContainText(/Connected source|Connected/i)

      await buyerPage.goto(`${cluster.buyerUrl}/market`)
      await expect(buyerPage.getByTestId('market-launchpad')).toBeVisible()
      await buyerPage.getByTestId('market-launchpad-add-hub-btn').click()
      await buyerPage.getByTestId('add-hub-form').locator('input').fill(cluster.hubUrl)
      await buyerPage.getByTestId('add-hub-form').getByRole('button', { name: /Connect source/i }).click()
      await expect(buyerPage.locator('.toast')).toContainText(/Connected source|Connected/i)
      await expect(buyerPage.locator('.offer-list [role="option"]')).toHaveCount(0)

      // =========================================================================
      // ACT III — Secret-scrub block, List (210 sats), Unlist, Re-list,
      // Pause via MemoryTree footer switch, Re-activate at 45 sats
      // =========================================================================
      await sellerPage.getByRole('tab', { name: /Selling/i }).click()

      // 1. Fail-closed secret scrubbing blocks publishing leaky-creds
      const leakyRow = sellerPage.locator('.plain-row', { hasText: /leaky creds/i }).first()
      await expect(leakyRow).toBeVisible()
      await leakyRow.getByRole('button', { name: /Sell…/i }).click()
      const leakyEditor = sellerPage.getByTestId('shelf-editor-leaky-creds')
      await leakyEditor.getByLabel('Unlock price (sats)').fill('35')
      await leakyEditor.getByRole('button', { name: /Save & list/i }).click()
      await expect(sellerPage.locator('.toast.err, .toast')).toContainText(/secret|PII|blocked|scrub/i)
      // Remove expected HTTP 400 console entry from sellerGuard so zero UNEXPECTED errors remain
      sellerGuard.errors.splice(
        0,
        sellerGuard.errors.length,
        ...sellerGuard.errors.filter((e) => !e.includes('status of 400'))
      )

      await bustAndRefreshBuyerMarket(buyerPage, cluster.buyerUrl)
      await expect(buyerPage.locator('.offer-list [role="option"]')).toHaveCount(0)

      // 2. List chaos-db-ha at 210 sats (above 50 sats newcomer sandbox cap -> shows Over your spend limit on Buyer)
      const chaosRow = sellerPage.locator('.plain-row', { hasText: /chaos db ha/i }).first()
      await chaosRow.getByRole('button', { name: /Sell…/i }).click()
      const chaosEditor = sellerPage.getByTestId('shelf-editor-chaos-db-ha')
      await chaosEditor.locator('button', { hasText: /Auto-generate safe preview/i }).click()
      await chaosEditor.getByLabel('Unlock price (sats)').fill('210')
      await chaosEditor.getByRole('button', { name: /Save & list/i }).click()
      await expect(sellerPage.locator('.toast')).toContainText(/Listed/i)

      await expect
        .poll(
          async () => {
            await bustAndRefreshBuyerMarket(buyerPage, cluster.buyerUrl)
            return await buyerPage.locator('.offer-row', { hasText: /chaos db ha/i }).count()
          },
          { timeout: 12_000, intervals: [300, 600, 1000] }
        )
        .toBe(1)
      const offer210 = buyerPage.locator('.offer-row', { hasText: /chaos db ha/i }).first()
      await expect(offer210).toContainText('210 sats')
      await expect(offer210).toContainText('Over your spend limit')

      // 3. Remove from Selling -> immediately disappears on Buyer
      await sellerPage.locator('.plain-row', { hasText: /chaos db ha/i }).first().getByRole('button', { name: 'Remove' }).click()
      await expect(sellerPage.locator('.toast')).toContainText(/Removed/i)

      await expect
        .poll(
          async () => {
            await bustAndRefreshBuyerMarket(buyerPage, cluster.buyerUrl)
            return await buyerPage.locator('.offer-row', { hasText: /chaos db ha/i }).count()
          },
          { timeout: 12_000, intervals: [300, 600, 1000] }
        )
        .toBe(0)

      // 4. Switch Seller back to Notes -> open chaos-db-ha -> re-list at 45 sats via MemoryTree footer
      await sellerPage.getByRole('button', { name: 'Notes', exact: true }).click()
      await sellerPage.getByTestId('notebook-pill-bar').getByRole('button', { name: /chaos db ha/i }).click()
      await sellerPage.locator('button.mem-row', { hasText: /Chaos HA v3 final/i }).first().click()
      await expect(sellerPage.getByTestId('memory-body')).toContainText('2-of-3 quorum witness')
      const mktFooter = sellerPage.getByTestId('memory-market-footer')
      await expect(mktFooter).toBeVisible()
      await mktFooter.getByRole('button', { name: /Sell in Store|Edit price/i }).click()
      await mktFooter.getByLabel('Price (sats)').fill('45')
      await mktFooter.getByLabel('Reuse rights').selectOption('distill_resellable')
      await mktFooter.getByRole('button', { name: /Lock & list in Store|Save price/i }).click()
      await expect(sellerPage.locator('.toast')).toContainText(/Listed in Store \(45 sats\)/i)

      // 5. Pause via MemoryTree footer switch -> disappears on Buyer
      const footerSwitch = mktFooter.getByRole('switch')
      await expect(footerSwitch).toHaveAttribute('aria-checked', 'true')
      await footerSwitch.click()
      await expect(footerSwitch).toHaveAttribute('aria-checked', 'false')

      await expect
        .poll(
          async () => {
            await bustAndRefreshBuyerMarket(buyerPage, cluster.buyerUrl)
            return await buyerPage.locator('.offer-row', { hasText: /chaos db ha/i }).count()
          },
          { timeout: 12_000, intervals: [300, 600, 1000] }
        )
        .toBe(0)

      // 6. Toggle back ON -> re-appears on Buyer at 45 sats!
      await footerSwitch.click()
      await expect(footerSwitch).toHaveAttribute('aria-checked', 'true')

      await expect
        .poll(
          async () => {
            await bustAndRefreshBuyerMarket(buyerPage, cluster.buyerUrl)
            return await buyerPage.locator('.offer-row', { hasText: /chaos db ha/i }).count()
          },
          { timeout: 12_000, intervals: [300, 600, 1000] }
        )
        .toBe(1)
      const offer45 = buyerPage.locator('.offer-row', { hasText: /chaos db ha/i }).first()
      await expect(offer45).toContainText('45 sats')
      await offer45.click()

      // =========================================================================
      // ACT IV — Browser 2 (Buyer): Disconnect/Reconnect Wallet, Save Limits,
      // Atomic Unlock (45 sats), Rate Helpful, Inspect Bought Provenance & Receipt
      // =========================================================================
      await buyerPage.getByTestId('header-wallet-btn').click()
      const walletSheet = buyerPage.locator('.sheet')
      await expect(walletSheet).toBeVisible()
      const disconnectBtn = walletSheet.getByRole('button', { name: 'Disconnect' })
      if (await disconnectBtn.isVisible()) {
        await disconnectBtn.click()
        await expect(walletSheet.getByText('Not connected', { exact: true })).toBeVisible()
      }
      await walletSheet.locator('.close-btn').click()
      await expect(walletSheet).toHaveCount(0)

      // Disconnected wallet gate is enforced on offer inspector
      await expect(buyerPage.getByTestId('inspector-brc100-gate')).toBeVisible()
      await buyerPage.getByTestId('inspector-brc100-gate').getByRole('button', { name: 'Connect wallet' }).click()

      const reconnectSheet = buyerPage.locator('.sheet')
      await expect(reconnectSheet).toBeVisible()
      await reconnectSheet.getByRole('button', { name: /Connect BSV Desktop/i }).click()
      await expect(reconnectSheet.getByText('Connected ✓', { exact: true })).toBeVisible()
      await reconnectSheet.getByRole('button', { name: 'Balanced' }).click()
      await reconnectSheet.getByRole('button', { name: 'Save limits' }).click()
      await expect(buyerPage.locator('.toast')).toContainText(/Spending limits updated/i)
      await reconnectSheet.locator('.close-btn').click()

      // Execute real cross-node atomic buy!
      const unlockBtn = buyerPage.getByRole('button', { name: /Unlock knowledge pack \(45 sats\)/i })
      await expect(unlockBtn).toBeVisible()
      await unlockBtn.click()

      const unlockedCard = buyerPage.getByTestId('inspector-unlocked-card')
      await expect(unlockedCard).toBeVisible({ timeout: 20_000 })
      await expect(unlockedCard).toContainText('45 sats')

      // Rate helpful (EigenTrust)
      await unlockedCard.getByRole('button', { name: 'Helpful', exact: true }).click()
      await expect(unlockedCard.getByRole('button', { name: /Helpful ✓/i })).toBeVisible()

      // Jump to bought memory & verify Bought filter pill + final v3 prose + .bought-strip
      await unlockedCard.getByRole('button', { name: /Open in Notes/i }).click()
      const boughtPill = buyerPage.locator('button.ob-btn.has-bought')
      await expect(boughtPill).toBeVisible()
      await expect(boughtPill).toContainText(/Bought\s+[1-9]\d*/i)
      await boughtPill.click()
      await buyerPage.locator('button.mem-row', { hasText: /2-of-3 quorum witness|Chaos HA v3 final/i }).first().click()
      await expect(buyerPage.getByTestId('memory-body')).toContainText('2-of-3 quorum witness before VIP cutover')
      await expect(buyerPage.locator('.bought-strip')).toContainText('-45 sats')

      // Test in Test AI -> Check Proof
      const directTestBtn = buyerPage.getByTestId('memory-test-playground-btn')
      if (await directTestBtn.isVisible()) {
        await directTestBtn.click()
      } else {
        await buyerPage.getByTestId('memory-more-menu-btn').click()
        await buyerPage.getByRole('menuitem', { name: /Ask AI about this/i }).click()
      }
      await expect(buyerPage).toHaveURL(/\/playground/)
      await buyerPage
        .locator('#pg-chat-question')
        .fill('What fence timeout and quorum witness are required before VIP cutover?')
      await buyerPage.getByRole('button', { name: 'Ask', exact: true }).click()
      const inspectTamperBtn = buyerPage.getByTestId('turn-inspect-tamper-btn').first()
      await expect(inspectTamperBtn).toBeVisible({ timeout: 15_000 })
      await inspectTamperBtn.click()
      await expect(buyerPage).toHaveURL(/\/verify\//)
      await expect(buyerPage.locator('.ok-title')).toContainText(/Verified|Signed|Saved locally/i)

      // Check Browser 1 (Seller) Orders tab confirms +45 sats earned!
      await sellerPage.goto(`${cluster.sellerUrl}/market`)
      await sellerPage.getByRole('tab', { name: /Orders/i }).click()
      await expect(sellerPage.locator('.kpi-strip')).toContainText('+45 sats')
      await expect(sellerPage.locator('.plain-row', { hasText: /Sold/i }).first()).toContainText('+45 sats')

      await assertNoHorizontalOverflow(sellerPage, 'two-browser-seller')
      await assertNoHorizontalOverflow(buyerPage, 'two-browser-buyer')
      sellerGuard.assertClean()
      buyerGuard.assertClean()
    } finally {
      await sellerCtx.close()
      await buyerCtx.close()
    }
  })
})
