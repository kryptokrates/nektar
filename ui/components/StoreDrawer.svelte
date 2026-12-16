<script lang="ts">
  import { CheckCircle2, Download, ShieldAlert, ShoppingBag, Upload } from '../lib/icons'
  import { toast } from 'svelte-sonner'
  import {
    applyParameterizedPack,
    completeStoreOrder,
    createStoreOrder,
    discoverHubOffers,
    fundStoreOrder,
    importLawBookZip,
    installPackFromHub,
    listILangPacks,
    listStoreCatalog,
    publishDefaultPackToHub,
    publishStoreLawBook,
    queryPaidHubOffer,
    type ApplyPackResponse,
    type HubDiscoveredOffer,
    type ILangPackSpec,
    type LawBookListing,
    type QueryPaidHubOfferResult
  } from '../lib/judgeApi'
  import { formatFiatApprox } from '../lib/friendlyUx'
  import { fmtSats, shortHash } from '../lib/format'
  import SideDrawer from './ui/SideDrawer.svelte'
  import Button from './ui/Button.svelte'
  import ExpandableSection from './ui/ExpandableSection.svelte'

  interface Props {
    open: boolean
    onOpenChange: (open: boolean) => void
    activeLedger: string
    embedded?: boolean
    onImportedRulebook: (shard: string) => void
  }

  let {
    open = $bindable(),
    onOpenChange,
    activeLedger,
    embedded = false,
    onImportedRulebook
  }: Props = $props()

  let catalog = $state<LawBookListing[]>([])
  let verifiedPacks = $state<ILangPackSpec[]>([])
  let hubOffers = $state<HubDiscoveredOffer[]>([])
  let selectedOfferId = $state<string | null>(null)
  let offerQueryInput = $state<Record<string, string>>({})
  let offerBusyId = $state<string | null>(null)
  let lastOfferResult = $state<QueryPaidHubOfferResult | null>(null)
  let configuredHubs = $state<string[]>([])
  let selectedPackId = $state<string | null>(null)
  let packParams = $state<Record<string, Record<string, string>>>({})
  let packBusyId = $state<string | null>(null)
  let lastPackResult = $state<ApplyPackResponse | null>(null)
  let loading = $state(false)
  let unlockStage = $state<string | null>(null)
  let unlockError = $state('')
  let unlockedItem = $state<{ title: string; shard: string; zipBase64: string } | null>(null)

  // Author publish fields (collapsed)
  let pubTitle = $state('')
  let pubDesc = $state('')
  let pubPriceSats = $state(500)
  let pubBusy = $state(false)

  function ensurePackParamMap(p: ILangPackSpec): Record<string, string> {
    if (!packParams[p.id]) {
      const init: Record<string, string> = {}
      for (const spec of p.parameters ?? []) {
        init[spec.key] = p.defaultParams?.[spec.key] ?? spec.default
      }
      packParams[p.id] = init
    }
    return packParams[p.id]
  }

  async function refresh() {
    loading = true
    try {
      const [storeRes, packsRes, offersRes] = await Promise.all([
        listStoreCatalog().catch(() => ({ count: 0, listings: [] as LawBookListing[] })),
        listILangPacks({ includeHub: true }).catch(() => ({ ok: false, policyRoot: '', hubs: [] as string[], packs: [] as ILangPackSpec[] })),
        discoverHubOffers().catch(() => ({ ok: false, hubs: [] as string[], count: 0, offers: [] as HubDiscoveredOffer[] }))
      ])
      catalog = storeRes.listings ?? []
      verifiedPacks = packsRes.packs ?? []
      hubOffers = offersRes.offers ?? []
      configuredHubs = packsRes.hubs ?? offersRes.hubs ?? []
      for (const item of hubOffers) {
        if (!offerQueryInput[item.offer.id]) {
          offerQueryInput[item.offer.id] = item.offer.expectedOutcomes?.[0]?.queryAtom ?? ''
        }
      }
      for (const p of verifiedPacks) {
        ensurePackParamMap(p)
      }
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      loading = false
    }
  }

  async function handleInstallVerifiedPack(p: ILangPackSpec) {
    packBusyId = p.id
    lastPackResult = null
    try {
      const params = ensurePackParamMap(p)
      const res = await applyParameterizedPack(p.id, {
        shard: activeLedger,
        params,
        lang: 'en',
        seedStarterRules: true,
        runSelfTests: true
      })
      lastPackResult = res
      const passed = (res.selfTests ?? []).filter((t) => t.passed).length
      const total = (res.selfTests ?? []).length
      toast.success(`Installed "${p.label}" into ${activeLedger} (${passed}/${total} self-tests passed)`)
      onImportedRulebook(activeLedger)
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      packBusyId = null
    }
  }

  async function handleInstallFromHub(p: ILangPackSpec) {
    if (!p.hubUrl) return
    packBusyId = p.id
    try {
      const res = await installPackFromHub(p.hubUrl, p.id, activeLedger)
      toast.success(
        `Verified & installed "${p.label}" from Hub (${res.imported.importedFacts} facts, ${res.imported.importedRules} rules)`
      )
      onImportedRulebook(res.imported.shard)
      onOpenChange(false)
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      packBusyId = null
    }
  }

  async function handleRunPaidOfferQuery(item: HubDiscoveredOffer) {
    const q = (offerQueryInput[item.offer.id] ?? '').trim()
    if (!q) {
      toast.error('Enter a query atom first (e.g. from the Capability Manifest examples).')
      return
    }
    offerBusyId = item.offer.id
    lastOfferResult = null
    try {
      const res = await queryPaidHubOffer({
        hubUrl: item.hubUrl,
        offerId: item.offer.id,
        queryAtom: q,
        maxPriceSats: item.offer.verdictPriceSats
      })
      lastOfferResult = res.result
      toast.success(
        `${res.result.verdict} (${res.result.paidSats} sats · offline proof & RulesRoot verified)`
      )
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      offerBusyId = null
    }
  }

  async function handlePublishPackToHub(p: ILangPackSpec) {
    const targetHub = configuredHubs[0]
    if (!targetHub) {
      toast.error('No Hub configured for publishing.')
      return
    }
    packBusyId = p.id
    try {
      const params = ensurePackParamMap(p)
      const res = await publishDefaultPackToHub(p.id, { hubUrl: targetHub, params })
      toast.success(
        `Published "${p.label}" to ${res.published.hubUrl} (${res.published.selfTestsPassed} checks verified)`
      )
      await refresh()
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      packBusyId = null
    }
  }

  $effect(() => {
    if (open) {
      unlockStage = null
      unlockError = ''
      unlockedItem = null
      void refresh()
    }
  })

  async function unlockListing(item: LawBookListing) {
    unlockError = ''
    unlockedItem = null
    try {
      unlockStage = 'Verifying seller proof...'
      const order = await createStoreOrder(item.id)
      unlockStage = 'Securing payment escrow...'
      await fundStoreOrder(order.id)
      unlockStage = 'Unlocking & verifying Rulebook...'
      const done = await completeStoreOrder(order.id)
      if (!done.verified || !done.zipBase64) {
        unlockError = 'Blocked: the seller file failed proof verification. You were not charged.'
        unlockStage = null
        return
      }
      unlockStage = null
      unlockedItem = { title: item.title, shard: item.shard, zipBase64: done.zipBase64 }
      toast.success(`Unlocked "${item.title}"`)
    } catch (e) {
      unlockStage = null
      const msg = e instanceof Error ? e.message : String(e)
      unlockError = msg.toLowerCase().includes('verify')
        ? 'Blocked: the seller file failed proof verification. You were not charged.'
        : msg
    }
  }

  async function importUnlocked() {
    if (!unlockedItem) return
    try {
      const res = await importLawBookZip(unlockedItem.shard, unlockedItem.zipBase64)
      toast.success(`Imported ${res.importedFacts} facts and ${res.importedRules} rules`)
      onOpenChange(false)
      onImportedRulebook(res.shard)
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    }
  }

  async function handlePublish() {
    pubBusy = true
    try {
      const title = pubTitle.trim() || `${activeLedger} Rulebook`
      await publishStoreLawBook(activeLedger, title, Math.max(1, Math.round(pubPriceSats)), pubDesc.trim())
      toast.success(`Published "${title}" to the Rulebook Store`)
      pubTitle = ''
      pubDesc = ''
      await refresh()
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      pubBusy = false
    }
  }
</script>

{#snippet storeBody()}
  <div class="space-y-6">
    {#if unlockStage}
      <div class="rounded-2xl border border-[var(--amber-line)] bg-[var(--amber-soft)] px-4 py-3.5 text-[14px] font-medium text-[var(--amber-ink)]">
        {unlockStage}
      </div>
    {/if}

    {#if unlockError}
      <div class="flex items-start gap-2.5 rounded-2xl border border-[var(--bad-line)] bg-[var(--bad-soft)] px-4 py-3.5 text-[14px] text-[var(--bad-ink)]">
        <ShieldAlert size={18} class="shrink-0 mt-0.5" />
        <span>{unlockError}</span>
      </div>
    {/if}

    {#if unlockedItem}
      <div class="rounded-2xl border border-[var(--ok-line)] bg-[var(--ok-soft)] p-5 space-y-3">
        <div class="flex items-center gap-2 text-[15px] font-semibold text-[var(--ok-ink)]">
          <CheckCircle2 size={18} />
          <span>Ready: {unlockedItem.title}</span>
        </div>
        <p class="m-0 text-[14px] text-[var(--ok-ink)]/90">
          Every signature and proof passed offline verification.
        </p>
        <Button variant="primary" size="sm" onclick={importUnlocked}>
          <Download size={15} />
          <span>Import into My Rulebooks</span>
        </Button>
      </div>
    {/if}

    {#if hubOffers.length > 0}
      <section class="space-y-3">
        <div>
          <h3 class="m-0 text-[15px] font-semibold text-[var(--ink)]">
            Pay-Per-Use External Offers (Hub · BRC-105)
          </h3>
          <p class="m-0 mt-0.5 text-[13px] text-[var(--mut)]">
            Proprietary Rulebooks stay on the provider node (no .zip sold). Inspect the signed Capability Manifest before paying per check.
          </p>
        </div>

        {#if lastOfferResult}
          <div class="rounded-2xl border border-[var(--ok-line)] bg-[var(--ok-soft)] p-4 space-y-1.5 text-[13px] text-[var(--ok-ink)]">
            <div class="font-semibold">
              {lastOfferResult.verdict} — paid {fmtSats(lastOfferResult.paidSats)} sats · offline proof & RulesRoot matched ✓
            </div>
            {#if lastOfferResult.receiptToken}
              <div class="mono text-[12px] break-all">{lastOfferResult.receiptToken}</div>
            {/if}
          </div>
        {/if}

        <div class="space-y-2.5">
          {#each hubOffers as item (item.offer.id)}
            {@const off = item.offer}
            {@const openManifest = selectedOfferId === off.id}
            <article class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-4 space-y-3">
              <div class="flex items-start justify-between gap-3">
                <div class="min-w-0">
                  <div class="flex flex-wrap items-center gap-2">
                    <h4 class="m-0 text-[15px] font-semibold text-[var(--ink)]">{off.title}</h4>
                    <span class="rounded-full border border-[var(--line)] bg-[var(--surf2)] px-2 py-0.5 text-[11px] font-medium text-[var(--mut)]">
                      {fmtSats(off.verdictPriceSats)} sats / check · {off.paymentProtocol}
                    </span>
                  </div>
                  <p class="m-0 mt-1 text-[13px] text-[var(--mut)]">
                    Provider: {off.providerHandle || shortHash(off.providerPubHex)} · RulesRoot {shortHash(off.rulesRoot)} · {off.aboxMode}
                  </p>
                </div>
                <Button
                  variant="secondary"
                  size="sm"
                  onclick={() => (selectedOfferId = openManifest ? null : off.id)}
                >
                  {openManifest ? 'Hide Manifest' : 'Inspect Manifest'}
                </Button>
              </div>

              {#if openManifest}
                <div class="pt-2 border-t border-[var(--line)] space-y-3">
                  {#if off.queryCapabilities?.length}
                    <div class="rounded-xl border border-[var(--line)] bg-[var(--surf2)]/60 p-3 space-y-1.5">
                      <p class="m-0 text-[12px] font-semibold text-[var(--ink2)]">
                        Queryable Capabilities (Tier ≤ L{off.maxPublicTier}):
                      </p>
                      {#each off.queryCapabilities as cap}
                        <p class="m-0 text-[12.5px] text-[var(--mut)]">
                          • <span class="mono text-[var(--ink)]">{cap.predicate}/{cap.arity}</span> — {cap.plainSummary}
                        </p>
                      {/each}
                    </div>
                  {/if}

                  {#if off.expectedOutcomes?.length}
                    <div class="rounded-xl border border-[var(--line)] bg-[var(--surf2)]/40 p-3 space-y-1">
                      <p class="m-0 text-[12px] font-semibold text-[var(--ink2)]">Expected Verdicts Contract:</p>
                      {#each off.expectedOutcomes as ex}
                        <p class="m-0 text-[12px] text-[var(--mut)]">
                          • <strong>{ex.expectedVerdict}</strong>: <span class="mono">{ex.queryAtom}</span> ({ex.label})
                        </p>
                      {/each}
                    </div>
                  {/if}

                  <p class="m-0 text-[11.5px] text-[var(--mut)] leading-relaxed">{off.honestyBoundary}</p>

                  <div class="flex flex-col sm:flex-row gap-2">
                    <input
                      value={offerQueryInput[off.id] ?? ''}
                      oninput={(e) => {
                        offerQueryInput[off.id] = e.currentTarget.value
                      }}
                      placeholder="Ground Mangle query atom..."
                      class="h-9 flex-1 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[13px] mono"
                    />
                    <Button
                      variant="primary"
                      size="sm"
                      disabled={offerBusyId === off.id}
                      onclick={() => handleRunPaidOfferQuery(item)}
                    >
                      {offerBusyId === off.id ? 'Paying & verifying...' : `Run Paid Check (${fmtSats(off.verdictPriceSats)} sats)`}
                    </Button>
                  </div>
                </div>
              {/if}
            </article>
          {/each}
        </div>
      </section>
    {/if}

    {#if verifiedPacks.length > 0}
      <section class="space-y-3">
        <div class="flex items-center justify-between gap-2">
          <div>
            <h3 class="m-0 text-[15px] font-semibold text-[var(--ink)]">
              Verified Default & Hub Rulebooks
            </h3>
            <p class="m-0 mt-0.5 text-[13px] text-[var(--mut)]">
              Pre-audited templates with simple knobs, 1:1 plain-language rules, and built-in self-tests.
            </p>
          </div>
          {#if configuredHubs.length > 0}
            <span class="shrink-0 rounded-full border border-[var(--line)] bg-[var(--surf2)] px-2.5 py-0.5 text-[11.5px] text-[var(--mut)]">
              Hubs: {configuredHubs.length}
            </span>
          {/if}
        </div>

        {#if lastPackResult?.selfTests?.length}
          <div class="rounded-2xl border border-[var(--ok-line)] bg-[var(--ok-soft)] p-4 space-y-2">
            <div class="flex items-center gap-2 text-[14px] font-semibold text-[var(--ok-ink)]">
              <CheckCircle2 size={16} />
              <span>
                {lastPackResult.pack.label}: {lastPackResult.selfTests.filter((t) => t.passed).length}/{lastPackResult.selfTests.length} verification checks passed
              </span>
            </div>
            <ul class="m-0 pl-4 space-y-1 text-[12.5px] text-[var(--ok-ink)]/90">
              {#each lastPackResult.selfTests as tc}
                <li>
                  <strong>{tc.actual}</strong> — {tc.label}
                </li>
              {/each}
            </ul>
          </div>
        {/if}

        <div class="space-y-2.5">
          {#each verifiedPacks as p (p.id)}
            {@const isExpanded = selectedPackId === p.id}
            {@const pVals = packParams[p.id] ?? {}}
            <article class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-4 space-y-3">
              <div class="flex items-start justify-between gap-3">
                <div class="min-w-0">
                  <div class="flex flex-wrap items-center gap-2">
                    <h4 class="m-0 text-[15px] font-semibold text-[var(--ink)]">{p.label}</h4>
                    <span class="rounded-full border border-[var(--line)] bg-[var(--surf2)] px-2 py-0.5 text-[11px] font-medium text-[var(--mut)]">
                      {p.source === 'hub' ? `Hub · ${p.hubUrl?.replace(/^https?:\/\//, '')}` : 'Verified Default'}
                    </span>
                  </div>
                  <p class="m-0 mt-1 text-[13px] text-[var(--mut)] leading-relaxed">{p.summary}</p>
                </div>
                <Button
                  variant="secondary"
                  size="sm"
                  onclick={() => (selectedPackId = isExpanded ? null : p.id)}
                >
                  {isExpanded ? 'Hide' : 'Configure'}
                </Button>
              </div>

              {#if isExpanded}
                <div class="pt-2 border-t border-[var(--line)] space-y-3">
                  {#if p.parameters?.length}
                    <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
                      {#each p.parameters as spec}
                        <label class="flex flex-col gap-1">
                          <span class="text-[12.5px] font-medium text-[var(--ink2)]">{spec.label}</span>
                          {#if spec.kind === 'enum' && spec.options?.length}
                            <select
                              value={pVals[spec.key] ?? spec.default}
                              onchange={(e) => {
                                packParams[p.id] = { ...pVals, [spec.key]: e.currentTarget.value }
                              }}
                              class="h-9 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[13.5px]"
                            >
                              {#each spec.options as opt}
                                <option value={opt}>{opt.toUpperCase()}</option>
                              {/each}
                            </select>
                          {:else}
                            <input
                              type={spec.kind === 'integer' ? 'number' : 'text'}
                              min={spec.min}
                              max={spec.max}
                              value={pVals[spec.key] ?? spec.default}
                              oninput={(e) => {
                                packParams[p.id] = { ...pVals, [spec.key]: e.currentTarget.value }
                              }}
                              class="h-9 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[13.5px]"
                            />
                          {/if}
                        </label>
                      {/each}
                    </div>
                  {/if}

                  {#if p.explainedRules?.length}
                    <div class="rounded-xl border border-[var(--line)] bg-[var(--surf2)]/60 p-3 space-y-1.5">
                      <p class="m-0 text-[12px] font-semibold text-[var(--ink2)]">
                        Exact 1:1 compiled rules ({p.explainedRules.length}):
                      </p>
                      {#each p.explainedRules.slice(0, 3) as ex}
                        <p class="m-0 text-[12.5px] text-[var(--mut)] leading-snug">
                          • {ex.plainSentence}
                        </p>
                      {/each}
                    </div>
                  {/if}

                  <div class="flex flex-wrap items-center gap-2">
                    <Button
                      variant="primary"
                      size="sm"
                      disabled={packBusyId === p.id}
                      onclick={() => handleInstallVerifiedPack(p)}
                    >
                      <CheckCircle2 size={14} />
                      <span>
                        {packBusyId === p.id ? 'Installing & verifying...' : `Install & Verify in "${activeLedger}"`}
                      </span>
                    </Button>
                    {#if p.source === 'hub' && p.hubUrl}
                      <Button
                        variant="secondary"
                        size="sm"
                        disabled={packBusyId === p.id}
                        onclick={() => handleInstallFromHub(p)}
                      >
                        <Download size={14} />
                        <span>Pull Signed .zip from Hub</span>
                      </Button>
                    {:else if configuredHubs.length > 0}
                      <Button
                        variant="secondary"
                        size="sm"
                        disabled={packBusyId === p.id}
                        onclick={() => handlePublishPackToHub(p)}
                      >
                        <Upload size={14} />
                        <span>Publish to Hub</span>
                      </Button>
                    {/if}
                  </div>
                </div>
              {/if}
            </article>
          {/each}
        </div>
      </section>
    {/if}

    {#if loading}
      <p class="text-[14px] text-[var(--mut)]">Loading verified Rulebooks...</p>
    {:else if catalog.length === 0}
      <div class="rounded-2xl border border-dashed border-[var(--line2)] bg-[var(--surf2)]/40 p-8 text-center">
        <div class="mx-auto mb-3 flex h-11 w-11 items-center justify-center rounded-xl bg-[var(--surf)] text-[var(--amber)] border border-[var(--line)]">
          <ShoppingBag size={20} />
        </div>
        <p class="m-0 text-[15px] font-semibold text-[var(--ink)]">No published Rulebooks yet</p>
        <p class="mt-1.5 mb-0 text-[14px] text-[var(--mut)]">
          Publish your own verified Rulebook below, or connect to a hub to browse community catalogs.
        </p>
      </div>
    {:else}
      <div class="space-y-3">
        {#each catalog as item (item.id)}
          <article class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-5 shadow-xs space-y-3">
            <div class="flex items-start justify-between gap-3">
              <div class="min-w-0">
                <h3 class="m-0 text-[16px] font-semibold text-[var(--ink)]">{item.title}</h3>
                <p class="mt-1 mb-0 text-[13px] text-[var(--mut)]">
                  By {item.sellerHandle || item.manifest.issuerHandle || `author ${shortHash(item.sellerPub)}`} ✓
                </p>
              </div>
              <span
                title={`${fmtSats(item.priceSats)} sats`}
                class="shrink-0 rounded-xl bg-[var(--surf2)] px-3 py-1 text-[14px] font-semibold text-[var(--ink)] num"
              >
                {formatFiatApprox(item.priceSats)}
              </span>
            </div>
            {#if item.description}
              <p class="m-0 text-[14px] text-[var(--ink2)]">{item.description}</p>
            {/if}
            <p class="m-0 text-[13px] text-[var(--mut)]">
              Includes {item.manifest.ruleCount} rules and {item.manifest.factCount} verified facts
            </p>
            <Button variant="primary" size="sm" disabled={Boolean(unlockStage)} onclick={() => unlockListing(item)}>
              Unlock Rulebook
            </Button>
          </article>
        {/each}
      </div>
    {/if}

    <ExpandableSection label="Publish current Rulebook" hint={`Share "${activeLedger}"`}>
      <div class="pt-3 space-y-3">
        <label class="flex flex-col gap-1">
          <span class="text-[13px] text-[var(--mut)]">Listing title</span>
          <input
            bind:value={pubTitle}
            placeholder={`e.g. Spending Guard (${activeLedger})`}
            class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px]"
          />
        </label>
        <label class="flex flex-col gap-1">
          <span class="text-[13px] text-[var(--mut)]">Short description</span>
          <input
            bind:value={pubDesc}
            placeholder="Plain-English summary for buyers"
            class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px]"
          />
        </label>
        <label class="flex flex-col gap-1">
          <span class="text-[13px] text-[var(--mut)]">
            Price ({formatFiatApprox(pubPriceSats)} · {fmtSats(pubPriceSats)} sats)
          </span>
          <input
            type="number"
            min="1"
            bind:value={pubPriceSats}
            class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px] num"
          />
        </label>
        <Button variant="secondary" size="sm" disabled={pubBusy} onclick={handlePublish}>
          <Upload size={14} />
          <span>{pubBusy ? 'Publishing...' : 'Publish Signed Rulebook'}</span>
        </Button>
      </div>
    </ExpandableSection>
  </div>
{/snippet}

{#if embedded}
  {@render storeBody()}
{:else}
  <SideDrawer
    bind:open
    {onOpenChange}
    title="Rulebook Store"
    description="Verified Rulebooks checked automatically before you pay."
  >
    {@render storeBody()}
  </SideDrawer>
{/if}
