// Provider types that run a CLI agent logged in on this machine (Claude Code,
// Google Antigravity's agy) instead of an HTTP API: no base URL or API key.
// Mirrors config.IsLocalCLIProvider in Go.
export function isLocalCliType(type) {
  return ['claude_subscription', 'claude_sub', 'claude-subscription', 'antigravity', 'agy'].includes(type)
}
