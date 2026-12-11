import type { DockClient, MarketTapeEvent, StageLens, State, UtilitySheet } from './types'
import type { ResolvedTheme, ThemePreference } from './theme'
import { operatorFetch, postJSON } from './api'
import { prettyMemoryName } from './format'
import { isDockLiveState } from './playground'

export function createAppEventSource(handlers: {
  onLiveChange: (live: boolean) => void
  onPulse: (event: string, tape?: MarketTapeEvent) => void
  onScheduleLoad: () => void
  onDockEvent?: () => void
}): EventSource {
  let hadDisconnect = false
  const es = new EventSource('/events')
  es.onopen = () => {
    handlers.onLiveChange(true)
    if (hadDisconnect) {
      hadDisconnect = false
      handlers.onScheduleLoad()
      handlers.onDockEvent?.()
    }
  }
  es.onmessage = (ev) => {
    try {
      const msg = JSON.parse(ev.data) as { event?: string; tape?: MarketTapeEvent }
      if (msg.event && msg.event !== 'connected') {
        handlers.onPulse(msg.event, msg.tape)
        handlers.onScheduleLoad()
        if (msg.event === 'dock_updated' || msg.event === 'dock_activity') {
          handlers.onDockEvent?.()
        }
      }
    } catch {
      handlers.onScheduleLoad()
    }
  }
  es.onerror = () => {
    hadDisconnect = true
    handlers.onLiveChange(false)
  }
  return es
}

export interface ToastUndoAction {
  label?: string
  run: () => void | Promise<void>
}

export interface AppActionDeps {
  showToast: (msg: string, isErr?: boolean, undo?: ToastUndoAction) => void
  askConfirm: (title: string, detail: string) => Promise<boolean>
  load: () => Promise<void>
  getState?: () => State | null
}

export interface AppCommandItem {
  id: string
  label: string
  hint: string
  group?: string
  run: () => void
}

export async function forgetMemoryAction(shard: string, seq: number, deps: AppActionDeps): Promise<void> {
  const snapshot = deps.getState?.()?.feed?.find((f) => f.shard === shard && f.seq === seq) ?? null
  const r = await postJSON('/v1/tools/forget', { shard, seq })
  if (!r.ok) {
    deps.showToast(r.data.error ?? `Forget failed (${r.status})`, true)
    return
  }
  await deps.load()
  if (snapshot?.text) {
    deps.showToast('Note removed', false, {
      label: 'Undo',
      run: async () => {
        const restore = await postJSON<{ ok?: boolean; error?: string }>('/v1/remember', {
          text: snapshot.text,
          shard: snapshot.shard,
          category: snapshot.modality || 'fact',
          clearanceLevel: snapshot.level ?? 25
        })
        if (!restore.ok) {
          deps.showToast(restore.data.error ?? 'Could not restore note', true)
          return
        }
        await deps.load()
        deps.showToast('Note restored')
      }
    })
  } else {
    deps.showToast('Note removed')
  }
}

export async function decideApprovalAction(id: string, approve: boolean, deps: AppActionDeps): Promise<void> {
  const r = await operatorFetch(
    'POST',
    `/v1/automation/approvals/${id}`,
    { approve },
    approve ? 'Approve pending trade' : 'Deny pending trade'
  )
  if (!r) return
  if (!r.ok) {
    const j = (await r.json().catch(() => ({}))) as { error?: string }
    deps.showToast(j.error ?? `Decision rejected (${r.status})`, true)
  } else {
    deps.showToast(approve ? 'Approved' : 'Denied')
    await deps.load()
  }
}

export function buildAppCommands(ctx: {
  s: State | null
  dockedApps?: DockClient[]
  queuedCount?: number
  marketEnabled: boolean
  resolvedTheme: ResolvedTheme
  developerMode?: boolean
  selectLens: (l: StageLens) => void
  openSheet: (sh: UtilitySheet) => void
  selectNotebook: (repo: string) => void
  setTheme: (next: ThemePreference) => void
  onNewNote?: () => void
  onAskClient?: (clientId: string) => void
  onLockDrafts?: () => void
  onToggleDeveloperMode?: () => void
}): AppCommandItem[] {
  const { s, marketEnabled, resolvedTheme, developerMode } = ctx
  const queued = ctx.queuedCount ?? 0

  const connectedAis: DockClient[] = []
  const seenAi = new Set<string>()
  for (const app of ctx.dockedApps ?? []) {
    if (!app.docked && !isDockLiveState(app)) continue
    if (seenAi.has(app.id)) continue
    seenAi.add(app.id)
    connectedAis.push(app)
  }

  const quickActions: AppCommandItem[] = [
    ...(ctx.onNewNote
      ? [{ id: 'act-new-note', group: 'Quick actions', label: 'Write a new note', hint: 'Notes', run: () => ctx.onNewNote?.() }]
      : []),
    ...(queued > 0 && ctx.onLockDrafts
      ? [
          {
            id: 'act-lock-drafts',
            group: 'Quick actions',
            label: `Lock ${queued} ${queued === 1 ? 'draft' : 'drafts'} now`,
            hint: 'Lock',
            run: () => ctx.onLockDrafts?.()
          }
        ]
      : []),
    { id: 'l-playground', group: 'Quick actions', label: 'Ask your notes in Test AI', hint: 'Test AI', run: () => ctx.selectLens('playground') },
    { id: 'l-verify', group: 'Quick actions', label: 'Check a proof code or file', hint: 'Check Proof', run: () => ctx.selectLens('verify') }
  ]

  const aiActions: AppCommandItem[] = connectedAis.map((app) => ({
    id: `ask:${app.id}`,
    group: 'Ask a connected AI',
    label: `Ask ${app.label || app.id}…`,
    hint: isDockLiveState(app) ? 'Live' : 'Connected',
    run: () => (ctx.onAskClient ? ctx.onAskClient(app.id) : ctx.selectLens('playground'))
  }))

  const notebookItems: AppCommandItem[] = (s?.repos ?? []).slice(0, 10).map((r) => {
    const count = r.fragmentCount || r.commitCount
    return {
      id: `nb:${r.repo}`,
      group: 'Notebooks',
      label: prettyMemoryName(r.repo),
      hint: `${count} ${count === 1 ? 'note' : 'notes'}`,
      run: () => ctx.selectNotebook(r.repo)
    }
  })

  const navAndSettings: AppCommandItem[] = [
    { id: 'l-memories', group: 'Navigate & settings', label: 'Notes · All saved rules & history', hint: 'View', run: () => ctx.selectLens('memories') },
    ...(marketEnabled
      ? [{ id: 'l-market', group: 'Navigate & settings', label: 'Store · Browse knowledge packs', hint: 'View', run: () => ctx.selectLens('market') }]
      : []),
    { id: 'sh-apps', group: 'Navigate & settings', label: 'Connected AI apps & privacy', hint: 'Panel', run: () => ctx.openSheet('apps') },
    { id: 'sh-wallet', group: 'Navigate & settings', label: 'Wallet & spending limits', hint: 'Panel', run: () => ctx.openSheet('wallet') },
    { id: 'sh-settings', group: 'Navigate & settings', label: 'Settings & privacy rules', hint: 'Panel', run: () => ctx.openSheet('settings') },
    {
      id: 'theme-toggle',
      group: 'Navigate & settings',
      label: resolvedTheme === 'dark' ? 'Switch to Light theme' : 'Switch to Dark theme',
      hint: 'Theme',
      run: () => ctx.setTheme(resolvedTheme === 'dark' ? 'light' : 'dark')
    },
    {
      id: 'theme-system',
      group: 'Navigate & settings',
      label: 'Follow System appearance',
      hint: 'Theme',
      run: () => ctx.setTheme('system')
    },
    ...(ctx.onToggleDeveloperMode
      ? [
          {
            id: 'dev-mode-toggle',
            group: 'Navigate & settings',
            label: developerMode ? 'Turn off Developer / Technical mode' : 'Turn on Developer / Technical mode',
            hint: 'Mode',
            run: () => ctx.onToggleDeveloperMode?.()
          }
        ]
      : []),
    { id: 'l-metrics', group: 'Navigate & settings', label: 'Node metrics & health', hint: 'View', run: () => ctx.selectLens('metrics') }
  ]

  return [...quickActions, ...aiActions, ...notebookItems, ...navAndSettings]
}
