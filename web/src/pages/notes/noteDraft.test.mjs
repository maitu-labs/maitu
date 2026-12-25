import assert from 'node:assert/strict'
import test from 'node:test'
import { savedDraft } from './noteDraft.ts'

test('保存只关闭提交过的版本，后续输入保留并沿用新建笔记的 id', () => {
  const original = { id: 0, title: '', content: '', tags: '', target: 'general' }
  const sent = { original, draft: { ...original, title: '计划' } }
  const saved = { ...sent.draft, id: 7 }
  assert.equal(savedDraft(sent, sent, saved), null)
  const changed = { original, draft: { ...sent.draft, content: '追加', tags: '观察' } }
  const result = savedDraft(changed, sent, saved)
  assert.deepEqual(result.draft, { ...changed.draft, id: 7 })
  assert.equal(result.original, saved)
  assert.equal(savedDraft(result, result, { ...result.draft }), null)
})

test('另一篇新建笔记同样是 id 0，也不能被旧保存回调改动', () => {
  const original = { id: 0, title: '', content: '', tags: '', target: 'general' }
  const sent = { original, draft: { ...original, title: '甲' } }
  const other = { original: { ...original }, draft: { ...original, title: '乙' } }
  assert.equal(savedDraft(other, sent, { ...sent.draft, id: 8 }), other)
  assert.equal(savedDraft(null, sent, { ...sent.draft, id: 8 }), null)
})
