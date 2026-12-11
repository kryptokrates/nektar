export interface SpeechRecognitionAlternativeLike {
  transcript: string
}

export interface SpeechRecognitionResultLike {
  isFinal: boolean
  length: number
  [index: number]: SpeechRecognitionAlternativeLike | undefined
}

export interface SpeechRecognitionEventLike {
  resultIndex: number
  results: {
    length: number
    [index: number]: SpeechRecognitionResultLike | undefined
  }
}

export interface SpeechRecognitionErrorEventLike {
  error: string
  message?: string
}

export interface SpeechRecognitionInstance {
  continuous: boolean
  interimResults: boolean
  lang: string
  onstart: (() => void) | null
  onend: (() => void) | null
  onresult: ((ev: SpeechRecognitionEventLike) => void) | null
  onerror: ((ev: SpeechRecognitionErrorEventLike) => void) | null
  start(): void
  stop(): void
  abort(): void
}

export type SpeechRecognitionCtor = new () => SpeechRecognitionInstance

type SpeechWindow = {
  SpeechRecognition?: SpeechRecognitionCtor
  webkitSpeechRecognition?: SpeechRecognitionCtor
}

export function getSpeechRecognitionCtor(win?: SpeechWindow | null): SpeechRecognitionCtor | null {
  const target = win ?? (typeof window !== 'undefined' ? (window as unknown as SpeechWindow) : null)
  if (!target) return null
  return target.SpeechRecognition ?? target.webkitSpeechRecognition ?? null
}

export function isVoiceInputSupported(win?: SpeechWindow | null): boolean {
  return getSpeechRecognitionCtor(win) !== null
}

/**
 * Combines text that was already in the input box with finalized and live
 * interim speech fragments, keeping single-space separation clean.
 */
export function mergeVoiceTranscript(prefix: string, finalText: string, interimText = ''): string {
  const parts = [prefix.trim(), finalText.trim(), interimText.trim()].filter(Boolean)
  return parts.join(' ').replace(/\s+/g, ' ').trim()
}

export function describeVoiceError(code?: string): string {
  switch ((code || '').trim().toLowerCase()) {
    case 'not-allowed':
    case 'service-not-allowed':
      return 'Microphone permission was denied. Allow mic access in your browser settings.'
    case 'audio-capture':
      return 'No microphone was detected on this device.'
    case 'no-speech':
      return 'No speech detected — try speaking closer to your microphone.'
    case 'network':
      return 'Browser speech service is unavailable right now.'
    case 'aborted':
      return ''
    case 'unsupported':
      return 'Browser voice input is unavailable here — try Chrome, Edge, or Safari, or pair with local whisper.cpp.'
    default:
      return 'Voice dictation stopped unexpectedly. Please try again.'
  }
}
