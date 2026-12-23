import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import test from 'node:test'
import { authAfterUnauthorized } from './authState.ts'

test('a 401 never takes the setup page away', () => {
  assert.equal(authAfterUnauthorized('setup', true), 'setup')
})

test('a 401 before the login state is known waits for the answer', () => {
  assert.equal(authAfterUnauthorized('checking', false), 'checking')
  // 以前登录过的浏览器先按已登录渲染：口令被重设后，要等状态回来再决定去设口令页还是登录页。
  assert.equal(authAfterUnauthorized('in', false), 'checking')
})

test('an expired session goes back to the login page', () => {
  assert.equal(authAfterUnauthorized('in', true), 'out')
  assert.equal(authAfterUnauthorized('out', true), 'out')
})

test('App does not ask for the US market before login', async () => {
  const app = await readFile(new URL('./App.tsx', import.meta.url), 'utf8')
  assert.match(app, /useNavModules\(modules, auth === 'in'\)/)
})
