import assert from 'node:assert/strict'
import test from 'node:test'
import {
  MCP_TOKEN_PLACEHOLDER,
  mcpTokenState,
  remoteClaudeCodeCommand,
  remoteMCPServersJSON,
  remoteMCPURL,
  remoteURLAccepted,
  validateIssueForm,
} from './mcpRemote.ts'

test('remote templates use the page origin and placeholders, never a real token', () => {
  const url = remoteMCPURL('https://mt.example.com/')
  assert.equal(url, 'https://mt.example.com/api/mcp')
  const parsed = JSON.parse(remoteMCPServersJSON(url))
  assert.deepEqual(parsed, {
    mcpServers: {
      'maitu-remote': { command: 'mt', args: ['mcp', '-remote', url], env: { MT_MCP_TOKEN: MCP_TOKEN_PLACEHOLDER } },
    },
  })
  assert.equal(remoteClaudeCodeCommand(url), 'claude mcp add maitu-remote -- mt mcp -remote https://mt.example.com/api/mcp -token-file "<令牌文件路径>"')
  assert.doesNotMatch(remoteMCPServersJSON(url) + remoteClaudeCodeCommand(url), /mt_[0-9a-f]{16,}/)
})

test('remote URL acceptance mirrors mt mcp -remote: https or loopback http only', () => {
  assert.equal(remoteURLAccepted('https://mt.example.com/api/mcp'), true)
  assert.equal(remoteURLAccepted('http://127.0.0.1:8080/api/mcp'), true)
  assert.equal(remoteURLAccepted('http://localhost:8080/api/mcp'), true)
  assert.equal(remoteURLAccepted('http://[::1]:8080/api/mcp'), true)
  assert.equal(remoteURLAccepted('http://192.168.1.5:8080/api/mcp'), false)
  assert.equal(remoteURLAccepted('http://mt.example.com/api/mcp'), false)
  assert.equal(remoteURLAccepted('not a url'), false)
})

test('token state and issue form validation', () => {
  const now = new Date('2026-12-09T08:00:00Z')
  assert.equal(mcpTokenState({ revoked: true, expiresAt: '' }, now), 'revoked')
  assert.equal(mcpTokenState({ revoked: false, expiresAt: '' }, now), 'active')
  assert.equal(mcpTokenState({ revoked: false, expiresAt: '2026-12-10T08:00:00Z' }, now), 'active')
  assert.equal(mcpTokenState({ revoked: false, expiresAt: '2026-12-09T07:59:59Z' }, now), 'expired')
  assert.match(validateIssueForm('  ', 'pw'), /名称/)
  assert.match(validateIssueForm('x'.repeat(41), 'pw'), /40/)
  assert.match(validateIssueForm('laptop', ''), /口令/)
  assert.equal(validateIssueForm('办公室笔记本', 'pw'), '')
})
