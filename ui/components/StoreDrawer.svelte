<script lang="ts">
  import { CheckCircle2, Download, ShieldAlert, ShoppingBag, Upload } from '../lib/icons'
  import { toast } from 'svelte-sonner'
  import {
    completeStoreOrder,
    createStoreOrder,
    fundStoreOrder,
    importLawBookZip,
    listStoreCatalog,
    publishStoreLawBook,
    type LawBookListing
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
  let loading = $state(false)
  let unlockStage = $state<string | null>(null)
  let unlockError = $state('')
  let unlockedItem = $state<{ title: string; shard: string; zipBase64: string } | null>(null)

  // Author publish fields (collapsed)
  let pubTitle = $state('')
  let pubDesc = $state('')
  let pubPriceSats = $state(500)
  let pubBusy = $state(false)

  async function refresh() {
    loading = true
    try {
      const res = await listStoreCatalog()
      catalog = res.listings ?? []
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      loading = false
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
