<script lang="ts">
  import { SvelteFlow, Background, Controls, type Node, type Edge } from '@xyflow/svelte'
  import '@xyflow/svelte/dist/style.css'
  import type { DerivationStep } from '../lib/judgeApi'
  import { humanizeAtom, humanizeQuery, humanizeRuleClause } from '../lib/humanize'

  interface Props {
    proof: DerivationStep
  }

  let { proof }: Props = $props()

  function buildGraph(root: DerivationStep): { nodes: Node[]; edges: Edge[] } {
    const nodes: Node[] = []
    const edges: Edge[] = []
    const levelCounts = new Map<number, number>()
    let seq = 0

    function nextPos(depth: number): { x: number; y: number } {
      const idx = levelCounts.get(depth) ?? 0
      levelCounts.set(depth, idx + 1)
      return { x: idx * 270, y: depth * 125 }
    }

    function walk(step: DerivationStep, depth: number, isRoot: boolean): string {
      const id = `n-${++seq}`
      const label = isRoot
        ? `Verdict: ${humanizeQuery(step.derivedAtom)}`
        : step.ruleText
          ? humanizeRuleClause(step.ruleText).title
          : humanizeQuery(step.derivedAtom)

      nodes.push({
        id,
        position: nextPos(depth),
        data: { label },
        style: isRoot
          ? 'background:#ecfdf3;border:2px solid #15803d;color:#065f46;border-radius:12px;padding:10px 14px;font-size:13px;font-weight:600;width:230px;'
          : 'background:#fffbeb;border:1px solid #d97706;color:#92400e;border-radius:12px;padding:10px 14px;font-size:13px;width:230px;'
      })

      for (const prem of step.premises ?? []) {
        if (prem.step) {
          const childId = walk(prem.step, depth + 1, false)
          edges.push({
            id: `e-${childId}-${id}`,
            source: childId,
            target: id,
            animated: isRoot
          })
        } else {
          const leafId = `n-${++seq}`
          const h = humanizeAtom(prem.atom)
          const text = prem.negated
            ? `Checked absent: ${h.title.replace(' is blocked', ' is NOT blocked')}`
            : h.title
          nodes.push({
            id: leafId,
            position: nextPos(depth + 1),
            data: { label: text },
            style: prem.negated
              ? 'background:#fef2f2;border:1px solid #dc2626;color:#991b1b;border-radius:12px;padding:10px 14px;font-size:13px;width:230px;'
              : 'background:#ffffff;border:1px solid #cbd5e1;color:#111827;border-radius:12px;padding:10px 14px;font-size:13px;width:230px;'
          })
          edges.push({
            id: `e-${leafId}-${id}`,
            source: leafId,
            target: id
          })
        }
      }
      return id
    }

    walk(root, 0, true)
    return { nodes, edges }
  }

  let nodes = $state.raw<Node[]>([])
  let edges = $state.raw<Edge[]>([])

  $effect(() => {
    const built = buildGraph(proof)
    nodes = built.nodes
    edges = built.edges
  })
</script>

<div class="h-[460px] w-full overflow-hidden rounded-2xl border border-[var(--line2)] bg-[var(--bg)]">
  <SvelteFlow bind:nodes bind:edges fitView nodesConnectable={false} elementsSelectable={true}>
    <Background gap={18} />
    <Controls showLock={false} />
  </SvelteFlow>
</div>
