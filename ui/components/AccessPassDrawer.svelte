<script lang="ts">
  import { DropdownMenu } from 'bits-ui'
  import {
    CheckCircle2,
    Copy,
    Download,
    FolderTree,
    KeyRound,
    MoreHorizontal,
    Play,
    Plus,
    ShieldOff,
    UserCheck
  } from '../lib/icons'
  import { toast } from 'svelte-sonner'
  import {
    issueKeyRing,
    listAccessPasses,
    resolveBfingerHandle,
    revokeAccessPass,
    setLawBookDomains,
    type AccessPassRecord,
    type DomainEdge
  } from '../lib/judgeApi'
  import { formatDateShort, folderLabelForDomain, privacyLabelForTier } from '../lib/humanize'
  import { shortHash } from '../lib/format'
  import SideDrawer from './ui/SideDrawer.svelte'
  import Button from './ui/Button.svelte'
  import ConfirmDialog from './ui/ConfirmDialog.svelte'
  import XRayAccordion from './ui/XRayAccordion.svelte'

  interface Props {
    open: boolean
    onOpenChange: (open: boolean) => void
    ledger: string
    currentEpoch: number
    domains: DomainEdge[]
    onDomainsUpdated: () => void
    onTestPassInCheck: (pass: AccessPassRecord) => void
  }

  let {
    open = $bindable(),
    onOpenChange,
    ledger,
    currentEpoch,
    domains,
    onDomainsUpdated,
    onTestPassInCheck
  }: Props = $props()

  let passes = $state<AccessPassRecord[]>([])
  let busy = $state(false)
  let creating = $state(false)
  let revokeTarget = $state<AccessPassRecord | null>(null)
  let issuedCredential = $state<{
    label: string
    shard: string
    passId?: string
    principalPubHex: string
    issuerPubHex: string
    clearanceRoot: string
    sealedEnvelopeHex?: string
    keyRing?: Record<string, unknown>
  } | null>(null)

  // Create Pass 3-step form
  let passLabel = $state('Finance Analyst Pass')
  let recipientHandle = $state('')
  let resolvedPubHex = $state('')
  let resolveNote = $state('')
  let allowPublic = $state(true)
  let allowTeam = $state(true)
  let allowConfidential = $state(false)
  let selectedDomains = $state<string[]>(['general'])
  let durationPreset = $state<'today' | '30d' | '1y' | 'custom'>('30d')
  let customEndEpoch = $state(1)

  // Quick folder adder
  let showAddFolder = $state(false)
  let newParentFolder = $state('finance')
  let newChildFolder = $state('finance/europe')

  const allFolders = $derived.by(() => {
    const set = new Set<string>(['general'])
    for (const e of domains ?? []) {
      if (e.parent) set.add(e.parent)
      if (e.child) set.add(e.child)
    }
    return Array.from(set)
  })

  function childFoldersOf(parent: string): string[] {
    return (domains ?? []).filter((e) => e.parent === parent).map((e) => e.child)
  }

  async function refreshPasses() {
    try {
      const res = await listAccessPasses(ledger)
      passes = res.passes ?? []
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    }
  }

  $effect(() => {
    if (open) {
      customEndEpoch = Math.max(currentEpoch, 1)
      void refreshPasses()
    }
  })

  async function lookupHandle() {
    const clean = recipientHandle.trim()
    if (!clean) {
      resolvedPubHex = ''
      resolveNote = ''
      return
    }
    try {
      const res = await resolveBfingerHandle(clean)
      const pub = res.identityPub || res.pubHex || ''
      if (pub) {
        resolvedPubHex = pub
        resolveNote = `Verified identity found for ${clean}`
      } else {
        resolvedPubHex = ''
        resolveNote = 'Handle not published yet. Pass will be created for local sharing.'
      }
    } catch {
      resolvedPubHex = ''
      resolveNote = 'Could not resolve online handle. Pass will be created for local sharing.'
    }
  }

  function toggleFolder(folder: string) {
    if (selectedDomains.includes(folder)) {
      const next = selectedDomains.filter((d) => d !== folder)
      selectedDomains = next.length > 0 ? next : ['general']
    } else {
      selectedDomains = [...selectedDomains, folder]
    }
  }

  async function handleAddFolderEdge() {
    const p = newParentFolder.trim().toLowerCase()
    const c = newChildFolder.trim().toLowerCase()
    if (!p || !c || p === c) return
    busy = true
    try {
      const merged = [...(domains ?? []), { parent: p, child: c }]
      await setLawBookDomains(ledger, merged)
      toast.success(`Added folder ${folderLabelForDomain(c)} under ${folderLabelForDomain(p)}`)
      showAddFolder = false
      onDomainsUpdated()
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      busy = false
    }
  }

  async function handleCreatePass() {
    busy = true
    try {
      const tiers: number[] = []
      if (allowPublic) tiers.push(0)
      if (allowTeam) tiers.push(25)
      if (allowConfidential) tiers.push(80)
      if (tiers.length === 0) tiers.push(0)

      const nowSec = Math.floor(Date.now() / 1000)
      const expiresAtUnix =
        durationPreset === 'today'
          ? nowSec + 24 * 3600
          : durationPreset === '30d'
            ? nowSec + 30 * 24 * 3600
            : durationPreset === '1y'
              ? nowSec + 365 * 24 * 3600
              : 0

      const minEp = 1
      const maxEp =
        durationPreset === 'custom'
          ? Math.max(minEp, customEndEpoch)
          : Math.max(currentEpoch || 1, 1)

      const cleanPub = resolvedPubHex.trim().toLowerCase()
      const res = await issueKeyRing({
        label: passLabel.trim() || 'Access Pass',
        recipientHandle: recipientHandle.trim() || undefined,
        principalPubHex: cleanPub || undefined,
        expiresAtUnix: expiresAtUnix || undefined,
        sealForRecipient: Boolean(cleanPub),
        grants: [
          {
            shard: ledger,
            minEpoch: minEp,
            maxEpoch: maxEp,
            allowedTiers: tiers,
            allowedDomains: selectedDomains.length > 0 ? selectedDomains : ['general']
          }
        ]
      })
      const krObj: Record<string, unknown> = { ...res }
      delete krObj.passId
      delete krObj.sealedEnvelopeHex
      issuedCredential = {
        label: passLabel.trim() || 'Access Pass',
        shard: ledger,
        passId: res.passId,
        principalPubHex: cleanPub || res.scope?.principalPubHex || '',
        issuerPubHex: res.issuerPubHex || '',
        clearanceRoot: res.clearanceRoot || '',
        sealedEnvelopeHex: res.sealedEnvelopeHex || undefined,
        keyRing: res.sealedEnvelopeHex ? undefined : krObj
      }
      toast.success(`Issued non-custodial pass "${passLabel.trim() || 'Access Pass'}"`)
      creating = false
      await refreshPasses()
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      busy = false
    }
  }

  async function confirmRevoke() {
    if (!revokeTarget) return
    busy = true
    try {
      await revokeAccessPass({
        shard: ledger,
        passId: revokeTarget.id,
        memberPubHex: revokeTarget.recipientPubHex || undefined
      })
      toast.success(`Revoked "${revokeTarget.label}"`)
      revokeTarget = null
      await refreshPasses()
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      busy = false
    }
  }

  async function copyText(text: string, label: string) {
    try {
      await navigator.clipboard.writeText(text)
      toast.success(`${label} copied`)
    } catch {
      toast.error('Clipboard copy unavailable')
    }
  }

  function downloadPortableCredential() {
    if (!issuedCredential) return
    const bundle = {
      version: 1,
      serverUrl: typeof window !== 'undefined' ? window.location.origin : '',
      shard: issuedCredential.shard,
      issuerPubHex: issuedCredential.issuerPubHex,
      principalPubHex: issuedCredential.principalPubHex,
      clearanceRoot: issuedCredential.clearanceRoot,
      ...(issuedCredential.sealedEnvelopeHex
        ? { sealedEnvelopeHex: issuedCredential.sealedEnvelopeHex }
        : { keyRing: issuedCredential.keyRing })
    }
    const blob = new Blob([JSON.stringify(bundle, null, 2)], { type: 'application/json' })
    const url = URL.createObjectURL(blob)
    const slug = issuedCredential.label.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '') || 'agent'
    const a = document.createElement('a')
    a.href = url
    a.download = `${slug}.cred.json`
    a.click()
    URL.revokeObjectURL(url)
    toast.success(`Downloaded ${slug}.cred.json`)
  }

  function formatPassLevels(tiers: number[]): string {
    const labels = Array.from(new Set(tiers.map(privacyLabelForTier)))
    return labels.join(' + ')
  }
</script>

<SideDrawer
  bind:open
  {onOpenChange}
  title="Access Passes"
  description="Control exactly which folders and privacy levels others can inspect."
>
  <div class="space-y-6">
    {#if !creating}
      <div class="flex items-center justify-between gap-3">
        <p class="m-0 text-[14px] text-[var(--mut)]">
          {passes.filter((p) => p.status === 'active').length} active pass(es) · Non-custodial
        </p>
        <Button
          variant="primary"
          size="sm"
          onclick={() => {
            issuedCredential = null
            creating = true
          }}
        >
          <Plus size={15} />
          <span>Create Pass</span>
        </Button>
      </div>

      {#if issuedCredential}
        <div class="rounded-2xl border border-[var(--ok-line)] bg-[var(--ok-soft)] p-4 space-y-3">
          <div class="flex items-start justify-between gap-3">
            <div>
              <p class="m-0 text-[14px] font-semibold text-[var(--ok-ink)]">
                Portable Credential Ready — Hand Off to Agent
              </p>
              <p class="mt-1 mb-0 text-[13px] text-[var(--ink2)]">
                Verification without custody: this server stored only public scope &amp; revocation state (zero decryption seeds).
              </p>
            </div>
            <button
              type="button"
              onclick={() => (issuedCredential = null)}
              class="border-0 bg-transparent text-[12px] font-medium text-[var(--mut)] hover:text-[var(--ink)] cursor-pointer"
            >
              Dismiss
            </button>
          </div>
          <div class="flex flex-wrap gap-2">
            <Button variant="primary" size="sm" onclick={downloadPortableCredential}>
              <Download size={14} />
              <span>Download .cred.json</span>
            </Button>
            {#if issuedCredential.sealedEnvelopeHex}
              <Button
                variant="secondary"
                size="sm"
                onclick={() => copyText(issuedCredential?.sealedEnvelopeHex || '', 'ECDH-sealed envelope')}
              >
                <Copy size={14} />
                <span>Copy Sealed Envelope</span>
              </Button>
            {/if}
          </div>
          <p class="m-0 text-[12px] text-[var(--mut)] mono break-all">
            {#if issuedCredential.sealedEnvelopeHex}
              Agent unseals with its own key: nektar clearance import-sealed -identity agent.identity.json -in pass.cred.json -o agent.cred.json
            {:else}
              ClearanceRoot: {shortHash(issuedCredential.clearanceRoot)}
            {/if}
          </p>
        </div>
      {/if}

      {#if passes.length === 0}
        <div class="rounded-2xl border border-dashed border-[var(--line2)] bg-[var(--surf2)]/40 p-8 text-center">
          <div class="mx-auto mb-3 flex h-11 w-11 items-center justify-center rounded-xl bg-[var(--surf)] text-[var(--amber)] border border-[var(--line)]">
            <KeyRound size={20} />
          </div>
          <p class="m-0 text-[15px] font-semibold text-[var(--ink)]">No Access Passes yet</p>
          <p class="mt-1.5 mb-4 text-[14px] text-[var(--mut)]">
            Create a scoped pass to share specific folders or preview what a team member can see.
          </p>
          <Button variant="secondary" size="sm" onclick={() => (creating = true)}>
            Create your first pass
          </Button>
        </div>
      {:else}
        <div class="space-y-3">
          {#each passes as pass (pass.id)}
            <article
              class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-4 shadow-xs space-y-3 {pass.status === 'revoked' ? 'opacity-65' : ''}"
            >
              <div class="flex items-start justify-between gap-3">
                <div class="min-w-0">
                  <div class="flex items-center gap-2">
                    <h3 class="m-0 text-[15px] font-semibold text-[var(--ink)] truncate">{pass.label}</h3>
                    <span
                      class="rounded-full px-2 py-0.5 text-[12px] font-medium {pass.status === 'active'
                        ? 'bg-[var(--ok-soft)] text-[var(--ok-ink)]'
                        : 'bg-[var(--bad-soft)] text-[var(--bad-ink)]'}"
                    >
                      {pass.status === 'active' ? 'Active' : 'Revoked'}
                    </span>
                  </div>
                  <p class="mt-1 mb-0 text-[13px] text-[var(--mut)]">
                    Can see: {formatPassLevels(pass.tiers)} · {pass.domains.map(folderLabelForDomain).join(', ')}
                  </p>
                  <p class="mt-0.5 mb-0 text-[13px] text-[var(--mut2)]">
                    {#if pass.recipientHandle}
                      For {pass.recipientHandle} ✓ ·
                    {:else if pass.recipientPubHex}
                      Holder {shortHash(pass.recipientPubHex)} ·
                    {:else}
                      Operator simulation pass ·
                    {/if}
                    {pass.expiresAtUnix ? `Valid until ${formatDateShort(pass.expiresAtUnix)}` : `Issued ${formatDateShort(pass.issuedAt)}`}
                  </p>
                </div>

                <DropdownMenu.Root>
                  <DropdownMenu.Trigger
                    aria-label="Pass options"
                    class="inline-flex h-8 w-8 items-center justify-center rounded-lg border border-[var(--line)] bg-[var(--surf)] text-[var(--mut)] hover:bg-[var(--surf2)] cursor-pointer"
                  >
                    <MoreHorizontal size={16} />
                  </DropdownMenu.Trigger>
                  <DropdownMenu.Portal>
                    <DropdownMenu.Content
                      sideOffset={4}
                      align="end"
                      class="z-70 min-w-[200px] rounded-xl border border-[var(--line2)] bg-[var(--popover-bg)] p-1.5 text-[var(--ink)] shadow-[var(--shadow-pop)]"
                    >
                      {#if pass.status === 'active'}
                        <DropdownMenu.Item
                          onSelect={() => {
                            onOpenChange(false)
                            onTestPassInCheck(pass)
                          }}
                          class="flex items-center gap-2 rounded-lg px-2.5 py-2 text-[14px] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
                        >
                          <Play size={14} class="text-[var(--amber)]" />
                          <span>Use in Check tab</span>
                        </DropdownMenu.Item>
                      {/if}
                      {#if pass.keyRing}
                        <DropdownMenu.Item
                          onSelect={() => copyText(JSON.stringify(pass.keyRing, null, 2), 'Access Pass')}
                          class="flex items-center gap-2 rounded-lg px-2.5 py-2 text-[14px] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
                        >
                          <Copy size={14} class="text-[var(--mut)]" />
                          <span>Copy Pass JSON</span>
                        </DropdownMenu.Item>
                      {/if}
                      {#if pass.sealedEnvelopeHex}
                        <DropdownMenu.Item
                          onSelect={() => copyText(pass.sealedEnvelopeHex || '', 'Sealed envelope')}
                          class="flex items-center gap-2 rounded-lg px-2.5 py-2 text-[14px] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
                        >
                          <Copy size={14} class="text-[var(--mut)]" />
                          <span>Copy Sealed Pass</span>
                        </DropdownMenu.Item>
                      {/if}
                      {#if pass.status === 'active'}
                        <DropdownMenu.Separator class="my-1 h-px bg-[var(--line)]" />
                        <DropdownMenu.Item
                          onSelect={() => (revokeTarget = pass)}
                          class="flex items-center gap-2 rounded-lg px-2.5 py-2 text-[14px] text-[var(--bad-ink)] cursor-pointer data-[highlighted]:bg-[var(--bad-soft)]"
                        >
                          <ShieldOff size={14} />
                          <span>Revoke Pass</span>
                        </DropdownMenu.Item>
                      {/if}
                    </DropdownMenu.Content>
                  </DropdownMenu.Portal>
                </DropdownMenu.Root>
              </div>

              <XRayAccordion title="Cryptographic pass details" subtitle="">
                <div class="space-y-1 text-[13px] text-[var(--mut)] mono">
                  <div>ClearanceRoot: {shortHash(pass.clearanceRoot)}</div>
                  <div>GGM Window: Epoch {pass.minEpoch} to {pass.maxEpoch}</div>
                  {#if pass.recipientPubHex}
                    <div>Principal: {shortHash(pass.recipientPubHex)}</div>
                  {/if}
                </div>
              </XRayAccordion>
            </article>
          {/each}
        </div>
      {/if}
    {:else}
      <!-- 3-Step Create Access Pass -->
      <div class="space-y-5">
        <div class="space-y-3">
          <h3 class="m-0 text-[15px] font-semibold text-[var(--ink)]">1. Who is this pass for?</h3>
          <label class="flex flex-col gap-1.5">
            <span class="text-[13px] font-medium text-[var(--mut)]">Pass name</span>
            <input
              bind:value={passLabel}
              placeholder="Finance Analyst Pass"
              class="h-11 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3.5 text-[15px] text-[var(--ink)]"
            />
          </label>
          <div class="flex gap-2">
            <input
              bind:value={recipientHandle}
              placeholder="Optional handle (e.g. bob@nektar.run)"
              class="h-10 flex-1 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3.5 text-[14px] text-[var(--ink)]"
            />
            <Button variant="secondary" size="sm" onclick={lookupHandle}>
              <UserCheck size={15} />
              <span>Lookup</span>
            </Button>
          </div>
          <label class="flex flex-col gap-1.5">
            <span class="text-[13px] font-medium text-[var(--mut)]">
              Agent public key (66-hex compressed secp256k1, recommended)
            </span>
            <input
              bind:value={resolvedPubHex}
              placeholder="02... (from `nektar clearance keygen`)"
              class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3.5 text-[13px] mono text-[var(--ink)]"
            />
            <span class="text-[12px] text-[var(--mut2)]">
              Holder-bound: the pass is ECDH-sealed to this key and authenticates over BRC-104 with zero server directory.
            </span>
          </label>
          {#if resolveNote}
            <p class="m-0 text-[13px] text-[var(--mut)]">{resolveNote}</p>
          {/if}
        </div>

        <div class="space-y-3 pt-4 border-t border-[var(--line)]">
          <h3 class="m-0 text-[15px] font-semibold text-[var(--ink)]">2. What can they see?</h3>
          <div class="grid grid-cols-3 gap-2.5">
            <label class="flex items-center gap-2 rounded-xl border border-[var(--line)] bg-[var(--surf2)]/50 px-3 py-2.5 cursor-pointer">
              <input type="checkbox" bind:checked={allowPublic} class="h-4 w-4 accent-[var(--amber)]" />
              <span class="text-[14px] font-medium text-[var(--ink)]">Public</span>
            </label>
            <label class="flex items-center gap-2 rounded-xl border border-[var(--line)] bg-[var(--surf2)]/50 px-3 py-2.5 cursor-pointer">
              <input type="checkbox" bind:checked={allowTeam} class="h-4 w-4 accent-[var(--amber)]" />
              <span class="text-[14px] font-medium text-[var(--ink)]">Team</span>
            </label>
            <label class="flex items-center gap-2 rounded-xl border border-[var(--line)] bg-[var(--surf2)]/50 px-3 py-2.5 cursor-pointer">
              <input type="checkbox" bind:checked={allowConfidential} class="h-4 w-4 accent-[var(--amber)]" />
              <span class="text-[14px] font-medium text-[var(--ink)]">Confidential</span>
            </label>
          </div>

          <div class="space-y-2 pt-1">
            <div class="flex items-center justify-between">
              <span class="text-[13px] font-medium text-[var(--mut)]">Folders</span>
              <button
                type="button"
                onclick={() => (showAddFolder = !showAddFolder)}
                class="inline-flex items-center gap-1 border-0 bg-transparent text-[13px] font-medium text-[var(--amber)] cursor-pointer"
              >
                <FolderTree size={14} />
                <span>Add subfolder</span>
              </button>
            </div>
            <div class="flex flex-wrap gap-2">
              {#each allFolders as folder}
                {@const children = childFoldersOf(folder)}
                <button
                  type="button"
                  onclick={() => toggleFolder(folder)}
                  class="inline-flex items-center gap-1.5 rounded-xl border px-3 py-1.5 text-[13px] font-medium cursor-pointer transition-colors duration-150 {selectedDomains.includes(folder)
                    ? 'border-[var(--amber)] bg-[var(--amber-soft)] text-[var(--ink)]'
                    : 'border-[var(--line)] bg-[var(--surf)] text-[var(--mut)]'}"
                >
                  {#if selectedDomains.includes(folder)}
                    <CheckCircle2 size={14} class="text-[var(--amber)]" />
                  {/if}
                  <span>{folderLabelForDomain(folder)}</span>
                  {#if children.length > 0 && selectedDomains.includes(folder)}
                    <span class="text-[12px] text-[var(--mut)]">(+{children.length})</span>
                  {/if}
                </button>
              {/each}
            </div>

            {#if showAddFolder}
              <div class="rounded-xl border border-[var(--line)] bg-[var(--surf2)]/50 p-3 space-y-2.5">
                <div class="grid grid-cols-2 gap-2">
                  <input
                    bind:value={newParentFolder}
                    placeholder="Parent (e.g. finance)"
                    class="h-9 rounded-lg border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[13px]"
                  />
                  <input
                    bind:value={newChildFolder}
                    placeholder="Subfolder (e.g. finance/europe)"
                    class="h-9 rounded-lg border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[13px]"
                  />
                </div>
                <Button variant="secondary" size="sm" disabled={busy} onclick={handleAddFolderEdge}>
                  Save folder link
                </Button>
              </div>
            {/if}
          </div>
        </div>

        <div class="space-y-3 pt-4 border-t border-[var(--line)]">
          <h3 class="m-0 text-[15px] font-semibold text-[var(--ink)]">3. How long does it work?</h3>
          <div class="grid grid-cols-4 gap-2">
            {#each [['today', 'Today'], ['30d', '30 Days'], ['1y', '1 Year'], ['custom', 'Custom']] as [key, lbl]}
              <button
                type="button"
                onclick={() => (durationPreset = key as typeof durationPreset)}
                class="h-10 rounded-xl border text-[13px] font-semibold cursor-pointer transition-colors duration-150 {durationPreset === key
                  ? 'border-[var(--amber)] bg-[var(--amber-soft)] text-[var(--ink)]'
                  : 'border-[var(--line)] bg-[var(--surf)] text-[var(--mut)]'}"
              >
                {lbl}
              </button>
            {/each}
          </div>
          {#if durationPreset === 'custom'}
            <label class="flex flex-col gap-1">
              <span class="text-[13px] text-[var(--mut)]">Maximum access epoch</span>
              <input
                type="number"
                min="1"
                bind:value={customEndEpoch}
                class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px] num"
              />
            </label>
          {/if}
        </div>

        <div class="flex items-center justify-end gap-3 pt-4 border-t border-[var(--line)]">
          <Button variant="secondary" onclick={() => (creating = false)}>Back</Button>
          <Button variant="primary" disabled={busy} onclick={handleCreatePass}>
            {busy ? 'Creating...' : 'Create Sealed Pass'}
          </Button>
        </div>
      </div>
    {/if}
  </div>
</SideDrawer>

<ConfirmDialog
  open={Boolean(revokeTarget)}
  title="Revoke this Access Pass?"
  description={`"${revokeTarget?.label || ''}" will immediately lose access to future updates and the Rulebook access window will rotate automatically.`}
  confirmLabel="Revoke Pass"
  destructive={true}
  {busy}
  onConfirm={confirmRevoke}
  onCancel={() => (revokeTarget = null)}
/>
