// What the server last said of itself, for Settings and its gear, and what of it needs the user.

import { type Key, get } from "./api"
import { type AgentInfo, type ProviderInfo, paths } from "./api.gen"
import { type Read, soon } from "./providers"

export type Settings = { version: { current: string; latest?: string; notes?: string; update?: { version: string; error?: string } }; data_sharing?: { share: boolean; at?: string; via?: string }; prompt: { lines: string[]; default?: boolean } }
export type Worker = { name: string; refused?: string; drive_server?: boolean }
export type Server = {
  settings: Settings // a read of it asks the release server too
  root: { name: string; network: string }
  workers: Worker[]
  keys: Key[]
  join: { join: string }
  agents: AgentInfo[]
  drives: { name: string; server: string }[]
}
const at: Record<keyof Server, string> = { settings: paths.Settings, root: paths.Root, workers: paths.Workers, keys: paths.Keys, join: paths.Join, agents: paths.Agents, drives: paths.Drives }

// server is what came of it. wrong is why a part did not.
export const server: Partial<Server> & { providers: ProviderInfo[]; lost: boolean; wrong: Partial<Record<keyof Server, string>> } = { providers: [], lost: false, wrong: {} }
const changed = () => dispatchEvent(new Event("server"))

// read asks for parts of it, and tells the page of each as it comes (the event "server"). Once a part is known, only the
// answer to its last ask counts: one from before a change may come after it. lost is a server that has not answered for 3 seconds: it restarts.
const asked: Partial<Record<keyof Server, number>> = {}
let late = 0 // the timer of that
export async function read(...parts: (keyof Server)[]) {
  late ||= window.setTimeout(() => { server.lost = true; changed() }, 3000)
  await Promise.all(parts.map(async p => {
    const n = asked[p] = (asked[p] ?? 0) + 1
    try {
      const answer = await get(at[p])
      clearTimeout(late)
      late = 0
      server.lost = false
      if (n < asked[p]! && server[p]) return
      Object.assign(server, { [p]: answer })
      delete server.wrong[p]
    } catch (e) {
      server.wrong[p] = (e as Error).message
      throw e
    } finally { changed() }
  }))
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
