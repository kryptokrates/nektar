import { expect, type Page } from '@playwright/test'

export interface PageGuard {
  errors: string[]
  httpFailures: string[]
  allowStatus: (urlSubstring: string, status: number) => void
  assertClean: () => void
}

/**
 * Attaches strict console, pageerror, and HTTP >= 400 guards to a Playwright Page.
 * Any unexpected console error, uncaught exception, or 4xx/5xx API response fails the test.
 */
export function attachPageGuard(page: Page): PageGuard {
  const errors: string[] = []
  const httpFailures: string[] = []
  const allowed: Array<{ match: string; status: number }> = []

  page.on('pageerror', (err) => {
    errors.push(`pageerror: ${err.message}`)
  })
  page.on('console', (msg) => {
    if (msg.type() === 'error') {
      errors.push(`console.error: ${msg.text()}`)
    }
  })
  page.on('response', (res) => {
    const status = res.status()
    if (status >= 400) {
      const url = res.url()
      const ok = allowed.some((a) => url.includes(a.match) && a.status === status)
      if (!ok) {
        httpFailures.push(`${res.request().method()} ${url} -> ${status}`)
      }
    }
  })

  return {
    errors,
    httpFailures,
    allowStatus(urlSubstring: string, status: number) {
      allowed.push({ match: urlSubstring, status })
    },
    assertClean() {
      expect(httpFailures, `Unexpected HTTP >= 400 responses:\n${httpFailures.join('\n')}`).toEqual([])
      expect(errors, `Unexpected browser errors:\n${errors.join('\n')}`).toEqual([])
    }
  }
}

export async function assertNoHorizontalOverflow(page: Page, label: string, maxPx = 2) {
  const metrics = await page.evaluate(() => ({
    scrollWidth: document.documentElement.scrollWidth,
    innerWidth: window.innerWidth,
    overflow: document.documentElement.scrollWidth - window.innerWidth
  }))
  expect(
    metrics.overflow,
    `${label}: horizontal overflow ${metrics.overflow}px (scrollWidth=${metrics.scrollWidth}, innerWidth=${metrics.innerWidth})`
  ).toBeLessThanOrEqual(maxPx)
}
