// What the server last said of itself, for Settings and its gear, and what of it needs the user.

import { type Key, get } from "./api"
import { type AgentInfo, type ProviderInfo, paths } from "./api.gen"
import { type Read, soon } from "./providers"

export type Settings = { version: { current: string; latest?: string; notes?: string; update?: { version: string; error?: string } }; data_sharing?: { share: boolean; at?: string; via?: string }; prompt: { lines: string[]; default?: boolean } }
export type Worker = { name: string; refused?: string; drive_server?: boolean }
type Server = {
  settings: Settings // a read of it asks the release server too
  root: { name: string; network: string }
  workers: Worker[]
  keys: Key[]
  join: { join: string }
  agents: AgentInfo[]
  drives: { name: string; server: string }[]
}
const at: Record<keyof Server, string> = { settings: paths.Settings, root: paths.Root, workers: paths.Workers, keys: paths.Keys, join: paths.Join, agents: paths.Agents, drives: paths.Drives }

export const server = { providers: [] as ProviderInfo[], lost: false } as Partial<Server> & { providers: ProviderInfo[]; lost: boolean }
const changed = () => dispatchEvent(new Event("server"))

// read asks for parts of it and tells the page (the event "server"). An answer older than one that came is left.
// lost is a server that has not answered for 3 seconds: it restarts.
let asked = 0
const got: Record<string, number> = {}
export async function read(...parts: (keyof Server)[]) {
  const n = ++asked
  const late = setTimeout(() => { server.lost = true; changed() }, 3000)
  try {
    const answers = await Promise.all(parts.map(p => get(at[p])))
    parts.forEach((p, i) => { if (n > (got[p] ?? 0)) { got[p] = n; Object.assign(server, { [p]: answers[i] }) } })
    server.lost = false
  } finally { clearTimeout(late) }
  changed()
}
addEventListener("providers", e => { server.providers = (e as CustomEvent<Read>).detail.infos; changed() })

export const updating = () => !!server.settings?.version.update && !server.settings.version.update.error

// needs is each thing in Settings the user must act on: the route of its page, and why. The gear's dot and every
// badge are counts of it.
export function needs(): [string, string][] {
  const v = server.settings?.version
  return [
    ...(v?.latest && v.latest !== v.current && !updating() ? [["general/update", "update available"] as [string, string]] : []),
    ...[...new Set(server.providers.flatMap(p => p.accounts!.filter(soon).map(a => a.id)))].map(id => ["providers/" + id, "sign in again"] as [string, string]),
    ...(server.workers ?? []).filter(w => w.refused).map(w => ["workers/" + encodeURIComponent(w.name), "refused"] as [string, string]),
  ]
}
