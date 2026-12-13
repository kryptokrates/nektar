import { expect, test } from '@playwright/test'
import { assertNoHorizontalOverflow, attachPageGuard } from './helpers'

test.describe('02 · Spaces Dual-Class Notes & Execution Traces, Preview as App, Import & Space Export', () => {
  test('saves Private and Locked notes, simulates Preview as App withholding Locked notes, renders hash-chained Execution Traces & Lineage diffs, edits via VCS inspector, and previews .zip/.md Space Export', async ({
    page,
    request
  }) => {
    const guard = attachPageGuard(page)
    await page.setViewportSize({ width: 1440, height: 900 })
    await page.goto('/')

    // 1. Save a Private note (L25) and a Locked note (L80) in Spaces
    const captureBox = page.locator('#note-capture-input')
    await captureBox.fill('Postgres migrations must run inside a single transaction with 30s lock timeout.')
    await page.getByTestId('save-note-btn').click()
    await expect(page.getByTestId('notes-feed')).toContainText('30s lock timeout')

    // Toggle composer privacy to Locked and save a secret/sensitive note
    await page.getByTestId('composer-privacy-toggle').getByRole('button', { name: 'Locked', exact: true }).click()
    await captureBox.fill('Staging database admin jump host port is 2222.')
    await page.getByTestId('save-note-btn').click()
    await expect(page.getByTestId('notes-feed')).toContainText('jump host port is 2222')

    // 2. "Preview as: [App]" simulates zero-LLM clearance and withholds the Locked note
    const previewSelect = page.getByTestId('preview-as-app-select')
    const optionCount = await previewSelect.locator('option').count()
    if (optionCount > 1) {
      const firstAppVal = await previewSelect.locator('option').nth(1).getAttribute('value')
      if (firstAppVal) {
        await previewSelect.selectOption(firstAppVal)
        await expect(page.getByTestId('preview-as-app-banner')).toContainText(/Locked note.*withheld/i)
        await expect(page.getByTestId('notes-feed')).not.toContainText('jump host port is 2222')
        await expect(page.getByTestId('notes-feed')).toContainText('30s lock timeout')
        await previewSelect.selectOption('')
      }
    }

    // 3. Seed an Execution Trace with unified diff + a session-linked Note and inspect Activity & Traces + Lineage drawer
    const diffText = '--- a/db/migrate.go\n+++ b/db/migrate.go\n@@ -10,1 +10,1 @@\n-const timeout = 5\n+const timeout = 30'
    const traceRes = await request.post('/v1/traces', {
      headers: { 'Content-Type': 'application/json', 'X-Nektar-CSRF': '1' },
      data: {
        space: 'personal',
        sessionId: 'sess-e2e-trace-1',
        client: 'dock:claude-code',
        eventKind: 'post_tool',
        toolName: 'Edit',
        summary: 'Updated db/migrate.go lock timeout to 30s',
        payloadBytes: Buffer.from(diffText, 'utf8').toString('base64')
      }
    })
    expect(traceRes.ok()).toBeTruthy()
    const traceBody = (await traceRes.json()) as { traceId?: string }
    const traceId = traceBody.traceId ?? ''
    expect(traceId).toBeTruthy()

    const linkedNoteRes = await request.post('/v1/remember', {
      headers: { 'Content-Type': 'application/json', 'X-Nektar-CSRF': '1' },
      data: {
        shard: 'personal',
        text: 'Confirmed db/migrate.go enforces the 30s lock timeout.',
        sessionId: 'sess-e2e-trace-1',
        derivedFromIds: [traceId]
      }
    })
    expect(linkedNoteRes.ok()).toBeTruthy()
    await page.reload()

    // Switch to Activity & Traces view and inspect unified diff
    await page.getByTestId('spaces-mode-toggle').getByRole('button', { name: /Activity & Traces/i }).click()
    await expect(page.getByTestId('space-trace-timeline')).toContainText('Updated db/migrate.go lock timeout to 30s')
    await page.getByTestId('trace-payload-toggle').first().click()
    await expect(page.getByTestId('trace-payload-view')).toContainText('+const timeout = 30')

    // Switch back to Notes and expand the note's Lineage drawer
    await page.getByTestId('spaces-mode-toggle').getByRole('button', { name: 'Notes', exact: true }).click()
    const linkedCard = page.getByTestId('note-card').filter({ hasText: 'Confirmed db/migrate.go' }).first()
    await linkedCard.getByTestId('note-lineage-toggle').click()
    await expect(linkedCard.getByTestId('note-lineage-drawer')).toContainText('Updated db/migrate.go lock timeout to 30s')

    // 4. Pause & Resume note visibility
    await linkedCard.getByTestId('note-pause-btn').click()
    await expect(linkedCard).toContainText('Paused')
    await linkedCard.getByTestId('note-pause-btn').click()

    // 5. Open History & edit inspector -> create v2 revision cleanly
    await linkedCard.getByTestId('note-history-btn').click()
    const inspector = page.getByTestId('note-inspector-pane')
    await expect(inspector).toBeVisible()
    await inspector.getByRole('button', { name: /^Edit( note)?$/i }).first().click()
    const editBox = inspector.locator('#mem-edit-text')
    await expect(editBox).toBeVisible()
    await editBox.fill('Confirmed db/migrate.go enforces the 30s lock timeout across all shards.')
    await inspector.getByRole('button', { name: 'Save version' }).click()
    await expect(inspector.getByTestId('memory-body')).toContainText(/across all shards|Replaced/i)
    await inspector.getByRole('button', { name: 'Close inspector' }).click()

    // 6. Export Space modal previews included notes + optional execution traces (.zip / .md) while withholding Locked notes
    await page.getByTestId('spaces-open-share-btn').click()
    const shareModal = page.getByTestId('share-pack-modal')
    await expect(shareModal).toBeVisible()
    await expect(shareModal.getByTestId('share-pack-preview')).toContainText(/Locked withheld/i)
    await shareModal.getByTestId('share-pack-with-traces').check()
    await expect(shareModal.getByTestId('share-pack-preview')).toContainText(/trace.*included/i)
    await shareModal.getByTestId('share-format-md').click()
    await expect(shareModal.getByTestId('share-pack-download-btn')).toContainText('Download .md')
    await shareModal.getByTestId('share-format-zip').click()
    await expect(shareModal.getByTestId('share-pack-download-btn')).toContainText('Download .zip')
    await shareModal.getByRole('button', { name: 'Close' }).click()

    await assertNoHorizontalOverflow(page, 'spaces-desktop')
    guard.assertClean()
  })
})
