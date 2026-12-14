import { expect, test } from '@playwright/test'
import { assertNoHorizontalOverflow, attachPageGuard } from './helpers'

test('unified 5-tab Console exposes Brain tab, preserves SPA reloads on /brain, /verify, /telemetry, and verifies nektarr1.* token', async ({
  page
}) => {
  const guard = attachPageGuard(page)
  await page.setViewportSize({ width: 1280, height: 860 })
  await page.goto('/')

  // 5 calm primary tabs
  await expect(page.getByRole('button', { name: 'Brain', exact: true })).toBeVisible()

  // Navigate to Brain tab & verify clean SPA reload on /brain
  await page.getByRole('button', { name: 'Brain', exact: true }).click()
  await expect(page).toHaveURL(/\/brain$/)
  await expect(page.getByRole('heading', { name: 'Working Brain', exact: true })).toBeVisible()
  await page.reload()
  await expect(page.getByRole('heading', { name: 'Working Brain', exact: true })).toBeVisible()

  // Verify /telemetry SPA reload stays in the Console (does not dump Prometheus text)
  await page.goto('/telemetry')
  await expect(page.getByRole('button', { name: 'Rules', exact: true })).toBeVisible()

  // Verify /verify SPA reload stays in the Console (does not load legacy HTML)
  await page.goto('/verify')
  await expect(page.getByRole('button', { name: 'Verify', exact: true })).toBeVisible()

  // Mint a real PROVEN nektarr1.* receipt via the API and verify it through the Verify tab paste input!
  const mintRes = await page.evaluate(async () => {
    await fetch('/v1/lawbook/v6demo/facts', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Nektar-CSRF': '1' },
      body: JSON.stringify({ atoms: ['agent_role("a1", "trader")', 'tx_limit("eur", 5000)'] })
    })
    await fetch('/v1/lawbook/v6demo/rules', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Nektar-CSRF': '1' },
      body: JSON.stringify({
        rules: ['authorized_trader(A) :- agent_role(A, "trader").']
      })
    })
    const adj = await fetch('/v1/adjudicate', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Nektar-CSRF': '1' },
      body: JSON.stringify({ shard: 'v6demo', queryAtom: 'authorized_trader("a1")' })
    })
    return (await adj.json()) as { receiptToken?: string }
  })
  expect(mintRes.receiptToken).toMatch(/^nektarr1\./)

  const pasteBox = page.getByPlaceholder(/paste a nektarr1/i)
  await pasteBox.fill(mintRes.receiptToken || '')
  await page.getByRole('button', { name: 'Check Code', exact: true }).click()
  await expect(page.getByText(/100% Authentic/i).first()).toBeVisible({ timeout: 8000 })

  await assertNoHorizontalOverflow(page, 'unified-brain-and-verify')
  guard.assertClean()
})
