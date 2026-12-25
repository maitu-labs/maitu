import { resolveHash } from '../../navigationModel'

export function predictRoute(hash: string) {
  const route = resolveHash(hash)
  const [slug = '', raw = ''] = route.page === 'predict' ? route.rest : []
  const id = slug === 'acct' && /^\d+$/.test(raw) ? Number(raw) : 0
  return { slug, accountId: Number.isSafeInteger(id) ? id : 0 }
}
