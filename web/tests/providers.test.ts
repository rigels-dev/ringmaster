import { test } from 'node:test'
import assert from 'node:assert/strict'
import { isLocalCliType } from '../utils/providers.js'

test('the CLI providers need no base URL or API key', () => {
  for (const t of ['claude_subscription', 'claude_sub', 'antigravity', 'agy']) {
    assert.equal(isLocalCliType(t), true, t)
  }
})

test('API providers are not CLI providers', () => {
  for (const t of ['openai', 'anthropic', '', undefined]) {
    assert.equal(isLocalCliType(t as any), false, String(t))
  }
})
