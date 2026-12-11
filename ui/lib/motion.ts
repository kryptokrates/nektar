import { cubicOut } from 'svelte/easing'
import type { FlyParams, SlideParams, FadeParams } from 'svelte/transition'

/**
 * Established UI motion primitives (Linear / Vercel / Emil Kowalski style):
 * - Brisk ease-out curves (140-220ms) for spatial clarity without sluggishness
 * - Honors OS `prefers-reduced-motion: reduce` for JS-driven Svelte transitions too
 */
export function prefersReducedMotion(): boolean {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
    return false
  }
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches
}

export function motionDuration(ms: number): number {
  return prefersReducedMotion() ? 0 : ms
}

export function panelFly(opts?: { y?: number; duration?: number; delay?: number }): FlyParams {
  const reduced = prefersReducedMotion()
  return {
    y: reduced ? 0 : (opts?.y ?? 6),
    duration: reduced ? 0 : (opts?.duration ?? 180),
    delay: reduced ? 0 : (opts?.delay ?? 0),
    easing: cubicOut
  }
}

export function accordionSlide(duration = 190): SlideParams {
  return {
    duration: motionDuration(duration),
    easing: cubicOut
  }
}

export function crispFade(duration = 150): FadeParams {
  return {
    duration: motionDuration(duration),
    easing: cubicOut
  }
}

export function sheetSlideX(opts?: { x?: number; duration?: number }): FlyParams {
  const reduced = prefersReducedMotion()
  return {
    x: reduced ? 0 : (opts?.x ?? 36),
    duration: reduced ? 0 : (opts?.duration ?? 210),
    opacity: reduced ? 1 : 0.35,
    easing: cubicOut
  }
}

/** Clamped cubic ease-out curve for rAF-driven numeric roll transitions. */
export function easeOutCubic(t: number): number {
  const clamped = Math.max(0, Math.min(1, t))
  return 1 - Math.pow(1 - clamped, 3)
}

/** Smoothly interpolates integer counters (e.g., sats headlines) with ease-out. */
export function interpolateNumber(from: number, to: number, progress: number): number {
  if (!Number.isFinite(from) || !Number.isFinite(to)) return Number.isFinite(to) ? Math.round(to) : 0
  if (progress <= 0) return Math.round(from)
  if (progress >= 1) return Math.round(to)
  const eased = easeOutCubic(progress)
  return Math.round(from + (to - from) * eased)
}

/** Computes SVG stroke-dashoffset for a radial auto-lock countdown ring. */
export function countdownStrokeOffset(remainingSec: number, totalSec: number, circumference: number): number {
  if (circumference <= 0) return 0
  if (totalSec <= 0) return 0
  const elapsed = Math.max(0, Math.min(totalSec, totalSec - remainingSec))
  const fractionLeft = 1 - elapsed / totalSec
  return Number((circumference * fractionLeft).toFixed(3))
}

export interface TamperToken {
  text: string
  changed: boolean
}

/** Highlights exact altered words between an original snippet and a simulated fake edit. */
export function diffTamperedTokens(before: string, after: string): TamperToken[] {
  if (!after) return []
  const stripEllipsis = (s: string) => s.replace(/(?:\.\.\.|…)+$/, '')
  const beforeWords = before.split(/(\s+)/)
  const afterWords = after.split(/(\s+)/).filter((tok) => tok.length > 0)
  const lastIdx = afterWords.length - 1
  return afterWords.map((tok, i) => {
    if (/^\s+$/.test(tok)) return { text: tok, changed: false }
    const orig = beforeWords[i] ?? ''
    if (i === lastIdx && /(?:…|\.\.\.)$/.test(tok)) {
      const cleanTok = stripEllipsis(tok)
      const cleanOrig = stripEllipsis(orig)
      if (cleanTok && cleanOrig && (cleanOrig.startsWith(cleanTok) || cleanTok.startsWith(cleanOrig))) {
        return { text: tok, changed: false }
      }
    }
    return { text: tok, changed: orig !== tok }
  })
}

