type Member = { id: string; server_ids?: string[] }
type Inventory = { servers: Member[]; server_groups: Member[] }

export function groupIndex(p: Inventory, edit?: Member) {
  const servers = new Set(p.servers.map(s => s.id))
  const groups = new Map(p.server_groups.map(g => [g.id, g.server_ids]))
  if (edit) groups.set(edit.id, edit.server_ids)
  function expand(root: string) {
    const seen = new Set<string>()
    const leaves: string[] = []
    function visit(id: string, depth: number): boolean {
      if (seen.has(id)) return false
      seen.add(id)
      if (servers.has(id)) {
        leaves.push(id)
        return true
      }
      const members = groups.get(id)
      return depth <= 16 && !!members?.length && members.every(child => visit(child, depth + 1))
    }
    return visit(root, 1) ? leaves : null
  }
  return { expand, valid: () => Array.from(groups.keys()).every(id => expand(id) !== null) }
}
