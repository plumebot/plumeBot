import { api } from './useApi.js'

export async function fetchGroupSummaries(opts = {}) {
  const p = new URLSearchParams()
  if (opts.q) p.set('q', opts.q)
  if (opts.scope && opts.scope !== 'all') p.set('scope', opts.scope)
  const qs = p.toString()
  const d = await api('/groups/summary' + (qs ? '?' + qs : ''), { quiet: !!opts.quiet })
  return {
    items: d?.items || [],
    total: Number(d?.total || 0),
    private_fact_member_count: Number(d?.private_fact_member_count || 0),
    private_fact_count: Number(d?.private_fact_count || 0),
    private_state_sessions: d?.private_state_sessions || [],
    private_sessions: d?.private_sessions || [],
  }
}

export async function fetchFactMembers(groupId, opts = {}) {
  const p = new URLSearchParams()
  p.set('group_id', groupId ?? '')
  if (opts.q) p.set('q', opts.q)
  const d = await api('/member-facts/members?' + p.toString(), { quiet: !!opts.quiet })
  return d?.items || []
}

export async function saveGroupRemark(groupId, remark) {
  return api('/groups/' + encodeURIComponent(groupId) + '/remark', {
    method: 'PUT',
    body: { remark: String(remark ?? '').trim() },
  })
}

export async function saveMemberRemark(groupId, userId, remark) {
  return api('/members/remark', {
    method: 'PUT',
    body: {
      group_id: String(groupId ?? '').trim(),
      user_id: String(userId ?? '').trim(),
      remark: String(remark ?? '').trim(),
    },
  })
}

export async function syncDirectoryName({ targetType, groupId = '', userId = '' }) {
  return api('/directory/sync', {
    method: 'POST',
    body: {
      target_type: String(targetType ?? '').trim(),
      group_id: String(groupId ?? '').trim(),
      user_id: String(userId ?? '').trim(),
    },
  })
}

export function groupPrimaryLabel(g) {
  if (!g) return ''
  return (g.remark || g.name || g.group_id || '').trim()
}

export function groupHasAlias(g) {
  if (!g) return false
  return !!(g.remark || g.name)
}

export function memberPrimaryLabel(m) {
  if (!m) return ''
  return (m.remark || m.display_name || m.user_id || '').trim()
}

export function sessionPrimaryLabel(s) {
  if (!s) return ''
  return (s.remark || s.display_name || s.key || '').trim()
}

export function matchText(text, query) {
  const q = String(query || '').trim().toLowerCase()
  if (!q) return true
  return String(text || '').toLowerCase().includes(q)
}
