import assert from 'node:assert/strict'
import test from 'node:test'
import { overnightSummary } from './overnightModel.ts'

test('隔夜美股一句话：纳指100、费城半导体与中概股涨跌家数', () => {
  const groups = [
    { key: 'index', label: '主要指数', items: [{ code: 'SPX', name: '标普500', pct: 0.31 }, { code: 'NDX', name: '纳斯达克100', pct: 1.234 }, { code: 'SOX', name: '费城半导体', pct: -0.5 }] },
    { key: 'china', label: '中概股', items: [{ code: 'BABA', name: '阿里巴巴', pct: 2 }, { code: 'PDD', name: '拼多多', pct: -1 }, { code: 'JD', name: '京东', pct: 0 }] },
  ]
  assert.equal(overnightSummary(groups), '纳指100 +1.23%；费城半导体 −0.50%；中概股 1 涨 1 跌（平均 +0.33%）')
})

test('缺哪项不写哪项，没有数据返回空串', () => {
  assert.equal(overnightSummary([{ key: 'index', label: '主要指数', items: [{ code: 'SPX', name: '标普500', pct: -0.2 }] }]), '标普500 −0.20%')
  assert.equal(overnightSummary([]), '')
})
