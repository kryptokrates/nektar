import assert from 'node:assert/strict'
import test from 'node:test'
import {
  describeVoiceError,
  getSpeechRecognitionCtor,
  isVoiceInputSupported,
  mergeVoiceTranscript,
  type SpeechRecognitionCtor
} from './voiceInput.ts'

test('mergeVoiceTranscript joins prefix, final, and interim speech cleanly', () => {
  assert.equal(mergeVoiceTranscript('', 'What is our refund limit'), 'What is our refund limit')
  assert.equal(
    mergeVoiceTranscript('Check policy:', 'refund limit', 'for customer 4821'),
    'Check policy: refund limit for customer 4821'
  )
  assert.equal(mergeVoiceTranscript('  Hello   ', '  world  ', '  '), 'Hello world')
  assert.equal(mergeVoiceTranscript('', '', 'listening now'), 'listening now')
})

test('getSpeechRecognitionCtor detects standard and webkit constructors', () => {
  const FakeCtor = function () {} as unknown as SpeechRecognitionCtor
  assert.equal(getSpeechRecognitionCtor({}), null)
  assert.equal(isVoiceInputSupported({}), false)
  assert.equal(getSpeechRecognitionCtor({ SpeechRecognition: FakeCtor }), FakeCtor)
  assert.equal(getSpeechRecognitionCtor({ webkitSpeechRecognition: FakeCtor }), FakeCtor)
  assert.equal(isVoiceInputSupported({ webkitSpeechRecognition: FakeCtor }), true)
})

test('describeVoiceError maps speech recognition errors to calm guidance', () => {
  assert.match(describeVoiceError('not-allowed'), /Microphone permission/i)
  assert.match(describeVoiceError('audio-capture'), /No microphone/i)
  assert.match(describeVoiceError('no-speech'), /No speech detected/i)
  assert.match(describeVoiceError('unsupported'), /whisper\.cpp/i)
  assert.equal(describeVoiceError('aborted'), '')
})
