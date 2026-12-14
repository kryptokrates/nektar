<script lang="ts">
  import {
    ArrowRight,
    BookCheck,
    Clock,
    Plus,
    ShieldAlert,
    ShieldCheck,
    ShoppingBag,
    Upload,
    Wallet
  } from '../lib/icons'
  import { STARTER_TEMPLATES, type StarterTemplateSpec } from '../lib/starters'

  interface Props {
    ledger: string
    busy?: boolean
    onSeedTemplate: (tpl: StarterTemplateSpec) => void
    onImportZip: () => void
    onOpenStore: () => void
    onAddManual: () => void
  }

  let { ledger, busy = false, onSeedTemplate, onImportZip, onOpenStore, onAddManual }: Props = $props()
</script>

<section class="py-6 sm:py-10">
  <div class="mx-auto max-w-[700px] text-center">
    <h1 class="m-0 text-[28px] sm:text-[32px] font-bold tracking-tight text-[var(--ink)]">
      Start your first Rulebook
    </h1>
    <p class="mt-3 mb-0 text-[15px] text-[var(--mut)] leading-relaxed">
      Pick a ready-made safety template to protect <strong class="font-semibold text-[var(--ink2)]">{ledger}</strong> in one click, then test your first rule right away.
    </p>
  </div>

  <div class="mt-8 grid grid-cols-1 gap-5 md:grid-cols-2 lg:grid-cols-3">
    {#each STARTER_TEMPLATES as tpl}
      <button
        type="button"
        disabled={busy}
        onclick={() => onSeedTemplate(tpl)}
        class="group flex flex-col justify-between rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-6 text-left shadow-[var(--shadow-card)] hover:border-[var(--amber)] cursor-pointer transition-colors duration-150 disabled:opacity-50"
      >
        <div>
          <div class="mb-4 flex items-center justify-between gap-2">
            <div class="inline-flex h-11 w-11 items-center justify-center rounded-xl bg-[var(--amber-soft)] text-[var(--amber)]">
              {#if tpl.icon === 'shield'}
                <ShieldCheck size={22} />
              {:else if tpl.icon === 'clock'}
                <Clock size={22} />
              {:else if tpl.icon === 'alert'}
                <ShieldAlert size={22} />
              {:else if tpl.icon === 'wallet'}
                <Wallet size={22} />
              {:else}
                <BookCheck size={22} />
              {/if}
            </div>
            <span class="rounded-full border border-[var(--line)] bg-[var(--surf2)] px-2.5 py-0.5 text-[11.5px] font-medium text-[var(--mut)]">
              {tpl.category}
            </span>
          </div>
          <h2 class="m-0 text-[17px] font-semibold text-[var(--ink)]">{tpl.title}</h2>
          <p class="mt-2 mb-0 text-[14.5px] text-[var(--mut)] leading-relaxed">
            {tpl.description}
          </p>
        </div>

        <div class="mt-6 flex items-center gap-1.5 text-[13px] font-semibold text-[var(--amber)] group-hover:translate-x-0.5 transition-transform duration-150">
          <span>Use this rulebook</span>
          <ArrowRight size={15} />
        </div>
      </button>
    {/each}
  </div>

  <div class="mt-8 flex flex-wrap items-center justify-center gap-x-6 gap-y-3 text-[14px]">
    <button
      type="button"
      disabled={busy}
      onclick={onAddManual}
      class="inline-flex items-center gap-1.5 border-0 bg-transparent text-[var(--mut)] hover:text-[var(--ink)] cursor-pointer"
    >
      <Plus size={15} />
      <span>Start from scratch</span>
    </button>
    <button
      type="button"
      disabled={busy}
      onclick={onImportZip}
      class="inline-flex items-center gap-1.5 border-0 bg-transparent text-[var(--mut)] hover:text-[var(--ink)] cursor-pointer"
    >
      <Upload size={15} />
      <span>Import a .zip Rulebook</span>
    </button>
    <button
      type="button"
      disabled={busy}
      onclick={onOpenStore}
      class="inline-flex items-center gap-1.5 border-0 bg-transparent text-[var(--mut)] hover:text-[var(--ink)] cursor-pointer"
    >
      <ShoppingBag size={15} />
      <span>Browse Rulebook Store</span>
    </button>
  </div>
</section>
