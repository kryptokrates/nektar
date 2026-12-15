<script lang="ts">
  import {
    AlertTriangle,
    CheckCircle2,
    FileArchive,
    FileCheck2,
    ShieldCheck,
    XCircle
  } from '../lib/icons'
  import { toast } from 'svelte-sonner'
  import {
    verifyAuditBundleHTTP,
    verifyInstanceDAGHTTP,
    verifyLawBookZipHTTP,
    verifyReceiptTokenHTTP,
    type VerifyResultPayload
  } from '../lib/judgeApi'
  import { companionApi } from '../lib/companionApi'
  import { formatDateShort, formatTimeShort, humanizeQuery, humanizeVerifyError } from '../lib/humanize'
  import { shortHash } from '../lib/format'
  import Button from './ui/Button.svelte'
  import Dropzone from './ui/Dropzone.svelte'
  import XRayAccordion from './ui/XRayAccordion.svelte'

  interface Props {
    initialToken?: string
    initialBundleJSON?: string
  }

  let { initialToken = '', initialBundleJSON = '' }: Props = $props()

  let pasteInput = $state('')
  let loadedReceipt = $state<{ name: string; json: Record<string, unknown> } | null>(null)
  let loadedZip = $state<{ name: string; base64: string; bytes?: Uint8Array } | null>(null)
  let zipReplayQuery = $state('')

  let busy = $state(false)
  let result = $state<VerifyResultPayload | null>(null)
  let resultKind = $state<'receipt' | 'lawbook' | 'instance' | 'token' | null>(null)
  let errorSummary = $state('')

  function bytesToBase64(buf: Uint8Array): string {
    let bin = ''
    for (let i = 0; i < buf.length; i++) bin += String.fromCharCode(buf[i])
    return btoa(bin)
  }

  async function verifyBundleAndOptionalZip(bundle: Record<string, unknown>, zipBase64?: string) {
    busy = true
    errorSummary = ''
    try {
      resultKind = 'receipt'
      result = await verifyAuditBundleHTTP(bundle, zipBase64)
    } catch (e) {
      result = { ok: false, verdict: 'red', reason: e instanceof Error ? e.message : String(e) }
      errorSummary = humanizeVerifyError(result.reason)
    } finally {
      busy = false
    }
  }

  async function verifyToken(token: string) {
    const clean = token.trim()
    if (!clean) return
    busy = true
    errorSummary = ''
    try {
      if (clean.startsWith('{')) {
        const parsed = JSON.parse(clean) as Record<string, unknown>
        if ('headMmrRoot' in parsed && 'vertices' in parsed) {
          resultKind = 'instance'
          result = await verifyInstanceDAGHTTP(parsed)
        } else {
          loadedReceipt = { name: 'Pasted receipt', json: parsed }
          await verifyBundleAndOptionalZip(parsed, loadedZip?.base64)
        }
      } else if (clean.includes('\n') && !clean.startsWith('nektarr1.') && !clean.startsWith('nektarp1.')) {
        // Multi-line Markdown with embedded nektarr1.* receipt callouts -> verify via companion if connected.
        resultKind = 'token'
        const mdRes = await companionApi.verifyMarkdown(clean)
        result = { ok: mdRes.ok, verdict: mdRes.verdict, reason: mdRes.reason, truthNote: mdRes.truthNote }
      } else {
        resultKind = 'token'
        let res = await verifyReceiptTokenHTTP(clean)
        if (!res.ok && clean.startsWith('nektarr1.')) {
          try {
            const comp = (await companionApi.verifyToken(clean)) as unknown as VerifyResultPayload
            if (comp && comp.ok) res = comp
          } catch {
            // Companion optional; keep primary Judge verification result
          }
        }
        result = res
      }
    } catch (e) {
      result = { ok: false, verdict: 'red', reason: e instanceof Error ? e.message : String(e) }
      errorSummary = humanizeVerifyError(result.reason)
    } finally {
      busy = false
    }
  }

  async function verifyZip(zipBase64: string, queryAtom = '', rawBytes?: Uint8Array) {
    busy = true
    errorSummary = ''
    try {
      resultKind = 'lawbook'
      result = await verifyLawBookZipHTTP(zipBase64, queryAtom.trim())
    } catch (e) {
      // If not a Law Book zip (nektar-lawbook/v1), fall back cleanly to Open Memory Archive zip via companion.
      if (rawBytes && !queryAtom.trim()) {
        try {
          const arcRes = await companionApi.verifyArchive(rawBytes)
          resultKind = 'lawbook'
          result = { ok: arcRes.ok, verdict: arcRes.verdict, reason: arcRes.reason, truthNote: arcRes.truthNote }
          return
        } catch {
          // fall through to primary error
        }
      }
      result = { ok: false, verdict: 'red', reason: e instanceof Error ? e.message : String(e) }
      errorSummary = humanizeVerifyError(result.reason)
    } finally {
      busy = false
    }
  }

  async function handleDroppedFiles(files: File[]) {
    errorSummary = ''
    let newReceipt = loadedReceipt
    let newZip = loadedZip
    let instanceDag: Record<string, unknown> | null = null

    for (const file of files) {
      const lower = file.name.toLowerCase()
      if (lower.endsWith('.zip')) {
        const buf = new Uint8Array(await file.arrayBuffer())
        newZip = { name: file.name, base64: bytesToBase64(buf), bytes: buf }
      } else {
        try {
          const text = (await file.text()).trim()
          if (text.startsWith('nektarr1.')) {
            pasteInput = text
            await verifyToken(text)
            return
          }
          const parsed = JSON.parse(text) as Record<string, unknown>
          if ('headMmrRoot' in parsed && 'vertices' in parsed) {
            instanceDag = parsed
          } else {
            newReceipt = { name: file.name, json: parsed }
          }
        } catch {
          result = { ok: false, verdict: 'red', reason: 'invalid json file' }
          errorSummary = humanizeVerifyError('invalid json')
          return
        }
      }
    }

    loadedReceipt = newReceipt
    loadedZip = newZip

    if (instanceDag) {
      busy = true
      try {
        resultKind = 'instance'
        result = await verifyInstanceDAGHTTP(instanceDag)
      } catch (e) {
        result = { ok: false, verdict: 'red', reason: e instanceof Error ? e.message : String(e) }
        errorSummary = humanizeVerifyError(result.reason)
      } finally {
        busy = false
      }
      return
    }

    if (newReceipt) {
      await verifyBundleAndOptionalZip(newReceipt.json, newZip?.base64)
      return
    }
    if (newZip) {
      await verifyZip(newZip.base64, zipReplayQuery, newZip.bytes)
    }
  }

  let handledInitBundle = ''
  $effect(() => {
    if (initialBundleJSON && initialBundleJSON !== handledInitBundle) {
      handledInitBundle = initialBundleJSON
      try {
        const parsed = JSON.parse(initialBundleJSON) as Record<string, unknown>
        loadedReceipt = { name: 'Current check proof', json: parsed }
        void verifyBundleAndOptionalZip(parsed, loadedZip?.base64)
      } catch {}
    }
  })

  let handledInitToken = ''
  $effect(() => {
    if (initialToken && initialToken !== handledInitToken) {
      handledInitToken = initialToken
      pasteInput = initialToken
      void verifyToken(initialToken)
    }
  })

  const stampState = $derived.by(() => {
    if (!result) return null
    const ok = Boolean(result.ok)
    if (!ok) {
      return {
        tone: 'bad' as const,
        headline: 'Tampered or Invalid',
        summary: errorSummary || humanizeVerifyError(String(result.reason || result.error || ''))
      }
    }
    if (result.attestationOnly && !result.independentReplay?.ok) {
      return {
        tone: 'warn' as const,
        headline: 'Signed Attestation Verified',
        summary: 'Signature is authentic. Drop the full Rulebook .zip file too if you want to replay this non-derivation independently.'
      }
    }
    if (result.verdict === 'amber') {
      return {
        tone: 'ok' as const,
        headline: '100% Authentic (Local Signed Proof)',
        summary: 'Signature and logic proof check out offline. Waiting to be sealed on Bitcoin.'
      }
    }
    return {
      tone: 'ok' as const,
      headline: '100% Authentic',
      summary: result.independentReplay?.ok
        ? `Receipt and full Rulebook replay both verified (${result.independentReplay.verdict}).`
        : 'All signatures, rules, and cryptographic checks passed locally.'
    }
  })

  const fourChecks = $derived.by(() => {
    if (!result || !result.ok) return []
    const pub = result.issuerPub || result.receipt?.issuerPub || ''
    const author =
      result.signerHandle ||
      result.manifest?.issuerHandle ||
      (pub ? `key ${shortHash(pub)}` : 'verified issuer key')
    const anchored =
      result.verdict === 'green' ||
      Boolean(result.receiptAnchored) ||
      Boolean(result.adjudication?.anchorTxid)
    const ts =
      result.adjudication?.timestampMs ||
      (result.receipt?.timestamp ? result.receipt.timestamp * 1000 : 0) ||
      (result.manifest?.createdAt ? result.manifest.createdAt * 1000 : 0)
    const timeNote = ts ? `${formatDateShort(ts)} at ${formatTimeShort(ts)}` : 'Verified'
    return [
      { ok: true, text: `Signature matches ${author}` },
      { ok: true, text: 'Math proof checks out offline' },
      {
        ok: anchored,
        text: anchored
          ? `Sealed on Bitcoin (${timeNote})`
          : `Signed locally (${timeNote} · not yet sealed on Bitcoin)`
      },
      {
        ok: !result.attestationOnly || Boolean(result.independentReplay?.ok),
        text:
          result.attestationOnly && !result.independentReplay?.ok
            ? 'Signed attestation only · add Rulebook .zip to independently confirm no rule was hidden'
            : 'No rules or blocks were hidden'
      }
    ]
  })
</script>

<div class="page-column space-y-7">
  <div>
    <h1 class="m-0 text-[24px] font-bold tracking-tight text-[var(--ink)]">Verify a Proof</h1>
    <p class="mt-1 mb-0 text-[15px] text-[var(--mut)]">
      Drop any proof file or Rulebook archive to confirm it has never been altered.
    </p>
  </div>

  <!-- Full-Canvas Dropzone -->
  <Dropzone {busy} onFiles={handleDroppedFiles} />

  <!-- Loaded file pills -->
  {#if loadedReceipt || loadedZip}
    <div class="flex flex-wrap items-center gap-2.5 text-[13px]">
      {#if loadedReceipt}
        <span class="inline-flex items-center gap-1.5 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 py-1.5 text-[var(--ink)]">
          <FileCheck2 size={15} class="text-[var(--ok)]" />
          <span>{loadedReceipt.name}</span>
        </span>
      {/if}
      {#if loadedZip}
        <span class="inline-flex items-center gap-1.5 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 py-1.5 text-[var(--ink)]">
          <FileArchive size={15} class="text-[var(--amber)]" />
          <span>{loadedZip.name}</span>
        </span>
      {/if}
      <button
        type="button"
        onclick={() => {
          loadedReceipt = null
          loadedZip = null
          result = null
          errorSummary = ''
        }}
        class="border-0 bg-transparent text-[13px] text-[var(--mut)] hover:text-[var(--ink)] cursor-pointer"
      >
        Clear files
      </button>
    </div>
  {/if}

  <!-- Single Clean Paste Input -->
  <div class="flex flex-col gap-3 sm:flex-row">
    <input
      bind:value={pasteInput}
      placeholder="Or paste a nektarr1... verification code here"
      onkeydown={(e) => e.key === 'Enter' && verifyToken(pasteInput)}
      class="h-12 flex-1 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-4 text-[15px] text-[var(--ink)] placeholder:text-[var(--mut2)]"
    />
    <Button variant="primary" size="lg" disabled={busy || !pasteInput.trim()} onclick={() => verifyToken(pasteInput)}>
      <ShieldCheck size={18} />
      <span>Check Code</span>
    </Button>
  </div>

  <!-- Optional Offline Question Replay when a .zip Rulebook is loaded -->
  {#if loadedZip && resultKind === 'lawbook'}
    <div class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-5 space-y-3">
      <p class="m-0 text-[15px] font-semibold text-[var(--ink)]">
        Replay a specific question against this Rulebook offline
      </p>
      <div class="flex flex-col gap-2.5 sm:flex-row">
        <input
          bind:value={zipReplayQuery}
          placeholder='e.g. can_spend("agent-1", "eur", 4500)'
          class="h-10 flex-1 rounded-xl border border-[var(--line2)] bg-[var(--surf2)]/40 px-3.5 text-[14px] text-[var(--ink)] mono"
        />
        <Button
          variant="secondary"
          size="sm"
          disabled={busy || !zipReplayQuery.trim()}
          onclick={() => loadedZip && verifyZip(loadedZip.base64, zipReplayQuery)}
        >
          Replay Offline
        </Button>
      </div>
    </div>
  {/if}

  <!-- Instant Green / Red / Amber Stamp Result -->
  {#if result && stampState}
    <section
      aria-live="polite"
      class="rounded-2xl border p-7 shadow-[var(--shadow-card)] space-y-5 {stampState.tone === 'ok'
        ? 'border-[var(--ok-line)] bg-[var(--ok-soft)]'
        : stampState.tone === 'warn'
          ? 'border-[var(--amber-line)] bg-[var(--amber-soft)]'
          : 'border-[var(--bad-line)] bg-[var(--bad-soft)]'}"
    >
      <div class="flex items-start gap-4">
        <div
          class="flex h-12 w-12 shrink-0 items-center justify-center rounded-2xl {stampState.tone === 'ok'
            ? 'bg-[var(--ok)] text-white'
            : stampState.tone === 'warn'
              ? 'bg-[var(--amber)] text-white'
              : 'bg-[var(--bad)] text-white'}"
        >
          {#if stampState.tone === 'ok'}
            <CheckCircle2 size={26} />
          {:else if stampState.tone === 'warn'}
            <AlertTriangle size={24} />
          {:else}
            <XCircle size={26} />
          {/if}
        </div>
        <div>
          <h2 class="m-0 text-[24px] font-bold tracking-tight text-[var(--ink)]">
            {stampState.headline}
          </h2>
          <p class="mt-1.5 mb-0 text-[15px] text-[var(--ink2)]">{stampState.summary}</p>
          {#if result.queryAtom}
            <p class="mt-2 mb-0 text-[14px] font-medium text-[var(--ink)]">
              Checked question: {humanizeQuery(String(result.queryAtom))}
              {#if result.adjudicationVerdict}
                ({result.adjudicationVerdict === 'PROVEN' ? 'Approved' : result.adjudicationVerdict === 'DENIED' ? 'Blocked' : 'Not Enough Proof'})
              {/if}
            </p>
          {:else if result.receipt?.answer}
            <p class="mt-2 mb-0 text-[14px] font-medium text-[var(--ink)]">
              Verified record: {result.receipt.answer}
            </p>
          {/if}
        </div>
      </div>

      {#if fourChecks.length > 0}
        <ul class="m-0 list-none space-y-2.5 rounded-xl border border-[var(--line)] bg-[var(--surf)]/85 p-4">
          {#each fourChecks as item}
            <li class="flex items-center gap-2.5 text-[15px] text-[var(--ink)]">
              {#if item.ok}
                <CheckCircle2 size={17} class="shrink-0 text-[var(--ok)]" />
              {:else}
                <AlertTriangle size={17} class="shrink-0 text-[var(--amber)]" />
              {/if}
              <span>{item.text}</span>
            </li>
          {/each}
        </ul>
      {/if}
    </section>

    <XRayAccordion title="Inspect full cryptographic bundle" subtitle="Raw verification report">
      <pre class="m-0 max-h-[360px] overflow-auto rounded-xl bg-[var(--code-bg)] p-3.5 text-[13px] text-[var(--code-ink)] mono whitespace-pre-wrap">{JSON.stringify(result, null, 2)}</pre>
    </XRayAccordion>
  {/if}
</div>
