# Self-hosting

```
 worker, CLI --https--> Cloudflare --> cloudflared --> 127.0.0.1:8080 harness
                 |
                 +-- pointer.mainplane.ai: harness key -> current URL, signed by the key
```

The harness opens no inbound port. It runs cloudflared as a child, and
cloudflared carries one public HTTPS URL, the harness URL, to the harness's
loopback port. Your own reverse proxy can carry it instead: see
[Your own URL](#your-own-url). Tokens
carry the harness key, not the URL. A worker or the CLI finds the URL through
`pointer.mainplane.ai`, and the harness proves its key there before a secret
goes to it.

## Get started

```shell
# Linux, macOS
curl -fsSL https://mainplane.ai/install | sh -s -- server

# Windows
& ([scriptblock]::Create((irm https://mainplane.ai/install.ps1))) server
```

The install prints a link and its QR code. Open the link in a browser, or
scan the code with a phone. The page connects a model provider, workers and
other devices. The link holds an API key: whoever has it controls the
harness. `mainplane web` prints it again.

In the terminal instead, run `mainplane` on the harness machine, or add
`quickstart` after `server` to open it right after the install.

## Without a terminal

With no terminal, as from a script, the install prints the link and the
lines that connect a worker. `mainplane-server join` prints those lines
again.

```shell
# Linux, macOS
curl -fsSL https://mainplane.ai/install | sh -s -- your-network XXXX-XXXX

# Windows
& ([scriptblock]::Create((irm https://mainplane.ai/install.ps1))) your-network XXXX-XXXX
```

Log in from anywhere. A logged-in machine can message agents. It needs no
worker. `mainplane-server key new <name>` prints these lines with a new key.

```shell
# Linux, macOS
curl -fsSL https://mainplane.ai/install | sh -s -- mp_key_...

# Windows
& ([scriptblock]::Create((irm https://mainplane.ai/install.ps1))) mp_key_...
```

Add an LLM key (`openai`, `anthropic` or `google`), then start a session on `admin`:

```shell
mainplane key openai sk-...
echo '{"model":"openai/gpt-6.2-sol","tools":"patch","context_limit":250000,"workers":[{"name":"admin"}],"params":{"reasoning":{"effort":"medium","summary":"auto"}}}' | mainplane new
```

It prints the session's id. `mainplane message <id> <text>` sends it a
message, and `mainplane tail <id>` shows the session.

## The temporary URL

`mainplane-server install` opens a Cloudflare quick tunnel: no account, no
domain, a name like `https://four-random-words.trycloudflare.com`.

- The URL holds across harness restarts while Cloudflare keeps the tunnel,
  about 10 minutes after its last connection. After a longer outage the
  harness gets a new URL and publishes it. Workers usually find it about a
  minute after the new tunnel starts.
- Cloudflare offers quick tunnels for testing and development, with no SLA.
- A quick tunnel carries at most 200 requests at once. Each worker holds two
  open (its map poll and its relay connection), so about 95 workers fit. For more, use your own domain.

## The config

`mainplane-server install` writes the config (`/var/lib/mainplane-server/config.json`
on Linux) with the provider keys set in the shell, or none. Installing again
keeps the config there as it is; `mainplane-server install <config.json>`
replaces it. Add keys there:

```
"providers": {"anthropic": {"shape": "anthropic", "key": "sk-ant-..."}}
```

or from any machine whose CLI is logged in: `mainplane key anthropic sk-ant-...`.
A provider's name is free; its `shape` is the API it speaks: `anthropic`,
`openai` (Responses), `google` (Gemini), `openai-chat` (Chat Completions) or
`bedrock` (with `region`, unless its `url` names the endpoint). Each takes an optional `url`, the base url the
vendor's official SDK takes, such as `https://openrouter.ai/api/v1` for
`openai-chat`; the harness appends the API path (`/chat/completions`). No `url`
is the vendor's own: `https://api.anthropic.com`, `https://api.openai.com/v1`
(`openai`, `openai-chat`), `https://generativelanguage.googleapis.com`,
`https://bedrock-runtime.<region>.amazonaws.com`. At OpenAI's own url, `openai`
and `chatgpt` step over a WebSocket that a session keeps while it runs. A step
that continues the previous one on it sends only the new input; any other sends
it all. A `session` names a header
the harness sends each session's first record id in, which a copy shares with
the session it copies, as it shares the prompt, for a server that routes its
prompt cache by one, such as `x-opencode-session` for OpenCode Go. Connectors offer the
models of the providers in the [catalog](https://dl.mainplane.ai/catalog/v1.json)
by its ids: `anthropic`, `openai`, `google`, `bedrock`, `openrouter`, `chatgpt`,
`claude-code`.
`MAINPLANE_CATALOG`, an https url or a file path in the environment of the harness
or a connector, makes it read that catalog instead.
OpenCode Go's one key serves four, one per API its models speak:
`opencode-go` (Chat Completions), `opencode-go-openai`, `opencode-go-anthropic`
and `opencode-go-google`; `mainplane key opencode-go <key>` sets all four. Install
takes keys from `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `GEMINI_API_KEY`,
`AWS_BEARER_TOKEN_BEDROCK` with `AWS_REGION`, and `OPENROUTER_API_KEY`.

A model server of your own, such as Ollama or vLLM, is a provider too. It
takes no key, and its `context_limit` is the context limit of a session on the
models the terminal app lists from it: see [Local LLMs](local-llms.md).

The `chatgpt` shape takes no key: it uses the plan of a ChatGPT account, through
OpenAI's [Sign in with ChatGPT](https://developers.openai.com/siwc/token-sharing-open-source)
for open-source apps. OpenAI allows this for a harness you host for yourself.
To sign in, run `mainplane signin chatgpt` on any machine whose CLI is logged
in, or pick ChatGPT subscription in the app's /providers. Open the URL it gives, allow
the access, and paste back the address of the page the browser lands on: a page
on 127.0.0.1 that does not load. The harness keeps the tokens in
`providers/chatgpt/chatgpt.json` next to its config and refreshes them itself.

The `claude-code` shape takes no key either: it uses the plan of a Claude account
through Anthropic's own Claude Code. The first time it is used, the harness
downloads a pinned Claude Code release from npm into `providers/<name>/`, checks
its integrity, and runs it once per step with the harness's tools; Claude Code
makes the request with its own login. Use it only on a harness you host for
yourself. To sign in, run `mainplane signin claude-code`, or pick Claude
subscription in the app's /providers. Open the URL it gives, sign in on
claude.ai, and paste back the address of the page the browser lands on: a page
on localhost that does not load. Claude Code keeps its login
itself, in that directory or the macOS keychain; the harness never reads it. Turn off extra usage on the
Claude account, so a step that the plan does not cover fails instead of billing.

`prompt` holds the end of the system prompt new sessions get, one string per
line: the AGENTS.md conventions, bug reports, and writing and coding
guidelines. The start, how the harness, tools, drives and mesh work, is part
of the release. With no `prompt`, each release's default applies. Once set,
even to `[]` for none, it is yours, and no update changes it. Edit it in the
app's /settings, or with `POST /settings` and `{"prompt":{"lines":[...]}}`
(`{"prompt":{"default":true}}` goes back to the default), rather than in this
file with its keys. A session keeps the prompt it was made with.

The harness applies providers, links and drives within seconds of a save, and
the prompt at the next new session; any other change applies at its next start.

The install also makes the machine a worker named `admin`, which runs code as
you, the user who installed (root, from a root shell with no sudo). The
config's directory is yours and root's (on Windows, yours, SYSTEM's and
Administrators'), so `admin`, and you without
sudo, read and edit the config and keys. On Linux and macOS the harness runs
as you. Sessions are in `sessions/` in that directory. `mainplane-server
uninstall` removes `admin` with the harness.

`sessions.cache` next to `sessions/` keeps what a start reads of each session
file, so a restart reads only the files that changed. It is never the truth:
an entry is used only while its file has the same size, times and inode. The
harness saves it after each start, every 5 minutes, and when it stops.
Deleting it is safe; the next start then reads every file, which takes
minutes with many sessions.

Every install prints the line that makes a machine a worker, with the
network name and device code, and a new api key named `default`, in the lines
that use them on any machine. The CLI on the harness's machine
logs in with that key, except after an install from a config file. The default keys from earlier installs keep working, so
a reinstall logs no connector out; `mainplane-server key revoke default`
revokes them all.

## Network name and device code

```
curl -fsSL https://mainplane.ai/install | sh -s -- sketchy-armadillo-431 K7QM-4ZTR
                                                   network name          device code
```

The first install gives the harness a random network name and a device code.
Both stay the same across installs. Type them on each machine you connect;
case does not matter, nor the hyphen in the code.

- `mainplane-server join` prints the lines again.
- `mainplane-server join cycle` makes a new device code. The one before joins
  no more. Workers that joined with it stay.
- `mainplane-server rename <name>` changes the network name, to your company's
  or project's, say: a-z, 0-9 and single `-`, 3 to 40 characters. A name
  another harness holds is refused. Workers stay.
- `mainplane worker token <name>` makes a one-time join token for one
  machine, such as a sandbox whose user has root and must not learn the
  device code. `mainplane worker <token>` or `mainplane install <token>` on
  that machine joins it as worker `<name>`, and spends the token. A worker
  with that name, online or not, refuses the join and spends the token too:
  `mainplane worker remove <name>` first. `mainplane worker token revoke
  <name>` revokes a token not yet spent.

The name is public on `pointer.mainplane.ai`; the code is the secret. The code
never leaves the machine: the machine and the harness run CPace, a password
exchange, with it, and only a machine that typed the right code gets the join
secret. A wrong guess learns nothing, and the harness counts every try
against the address it came from, 30 a minute. A name that is not renewed for
30 days is free for anyone to take; a harness renews its name every day.

## Your own domain

1. In the Cloudflare dashboard, open Zero Trust, Networks, Tunnels, and create
   a tunnel of type cloudflared. Copy its token from the install command it
   shows; do not run that command.
2. On the tunnel, add a public hostname, such as `harness.example.com`, with
   service `HTTP` and URL `localhost:8080`.
3. On the harness machine:

   ```
   mainplane-server tunnel https://harness.example.com <token>
   ```

The harness restarts on the new URL and publishes it. Workers and the CLI
follow, usually in about a minute, with no new tokens. The token is stored in
the harness config, which only root and you can read (on Windows, also SYSTEM
and Administrators). `mainplane-server tunnel quick`
goes back to a quick tunnel.

## Your own URL

Your own reverse proxy can carry the harness URL in place of a tunnel. Then
the harness starts no cloudflared and needs nothing from Cloudflare. Use it
when a network blocks the tunnel (cloudflared needs outbound port 7844), when
TLS must end on your own machine, or to reach the harness only through a
private network such as Tailscale, NetBird or a VPN.

```
 worker, CLI --https--> your proxy --> 127.0.0.1:8080 harness
                 |
                 +-- pointer.mainplane.ai: harness key -> https://mp.example.com
```

The proxy must:

- serve HTTPS on port 443, with a certificate every device's OS trusts, such
  as one from Let's Encrypt. On a private network, get it with a DNS
  challenge, or install your own CA on every device.
- pass every path to `http://127.0.0.1:8080`, with WebSocket upgrades: workers
  reach the coordinator and the relay only through them.
- keep an idle connection open for at least 120 seconds.
- set `X-Forwarded-For`. The harness counts refused credentials by its last
  address.

Every device, the harness machine too, must resolve the name and reach the
URL, and reach `pointer.mainplane.ai`. The pointer stores the URL, so the name
is public even when only your private network reaches it.

Caddy gets and renews a Let's Encrypt certificate itself and passes upgrades:

```
mp.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

On a tailnet with HTTPS on, `tailscale serve --bg 8080` serves the harness at
`https://<machine>.<tailnet>.ts.net` to the tailnet only. nginx needs the
upgrade headers and a longer timeout:

```
location / {
	proxy_pass http://127.0.0.1:8080;
	proxy_http_version 1.1;
	proxy_set_header Upgrade $http_upgrade;
	proxy_set_header Connection "upgrade";
	proxy_set_header Host $host;
	proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
	proxy_read_timeout 1h;
}
```

Install with the URL, so no quick tunnel starts:

```shell
# Linux, macOS
curl -fsSL https://mainplane.ai/install | sh -s -- server --url https://mp.example.com

# Windows
& ([scriptblock]::Create((irm https://mainplane.ai/install.ps1))) server -Url https://mp.example.com
```

`server quickstart --url <url>` (`-Url` on Windows) opens the quickstart
after. An installed harness moves to its own URL with
`mainplane-server url https://mp.example.com`, and back with
`mainplane-server tunnel quick`. Workers follow through the pointer.

Both check the URL as a worker would and fail within 20 seconds with the
likely cause: a name this machine cannot resolve, a certificate it does not
trust, nothing answering, a proxy that cannot reach the harness (502), or a
proxy that refuses WebSocket upgrades.

## Updating

Update from Settings > Update in the web interface, or with
`mainplane-server update` on the harness machine (with `sudo` on Linux and
macOS). Workers follow at
their next hello. A harness or worker on v0.6.8 or older stops a download
after 5 minutes, so on a link slower than about 110 kB/s it cannot update
itself. Update a Linux harness machine by hand (`arm64` for ARM), then the
other workers follow:

```shell
v=v0.6.9 a=amd64
for f in SHA256SUMS mainplane-server-linux-$a mainplane-linux-$a; do curl -fLO -C - https://dl.mainplane.ai/$v/$f; done
sha256sum -c --ignore-missing SHA256SUMS &&
  sudo install mainplane-server-linux-$a /usr/local/bin/mainplane-server &&
  sudo install mainplane-linux-$a /usr/local/bin/mainplane &&
  sudo systemctl restart mainplane-server mainplaned
```

## Air-gapped

Not supported yet. A harness and workers with no internet at all would need
these, which you would set up yourself:

- The pointer: a device finds the harness through `pointer.mainplane.ai` at
  join and when the URL changes.
- Releases: install, update and the model list come from `dl.mainplane.ai`,
  and Bun (the js interpreter) from GitHub. Mirror them and
  install by hand.
- Models: a model you run yourself, see [Local LLMs](local-llms.md).
- Direct paths: STUN uses Cloudflare's and Google's servers. Devices on one
  LAN still find each other, and the relay in the harness carries the rest.

## The mesh

```
 worker A (mainplaned, root)                harness (mainplane-server, no root)
 TUN: mainplane0 / Mainplane / utunN        coordinator, relay: behind the tunnel
 fd7c:9a2e:4b10::N, UDP 41642               own node "harness", userspace
 hosts block: names -> addresses            control on [harness]:7000, mesh only
        \______ WireGuard, direct or through the relay ______/
```

Every worker joins a WireGuard mesh that the harness coordinates. The worker
gets an interface of its own (`mainplane0` on Linux, `Mainplane` on Windows,
`utunN` on macOS), one IPv6 address in `fd7c:9a2e:4b10::/48`, and a block in
the hosts file with a short and a long name for each peer it may reach:
`linuxbox` and `linuxbox--home.mainplane.net`. The harness joins the same mesh
in userspace, as the node `harness`, and workers reach it at port 7000 there.
Nothing listens on that port outside the mesh.

- Who sees whom: the harness sees every worker and every worker sees the
  harness. Two workers see each other only when a link in the harness config
  names them: `"links": [["alexanders-mac-mini", "linuxbox"]]`. A peer
  outside a worker's map is not in its hosts block, and WireGuard drops its
  packets at both ends. A worker that runs untrusted work reaches none of your
  other machines unless you link it.
- A node that asks to be ephemeral when it registers, as a Tailscale
  `tsnet` node with `Ephemeral` set does, leaves the mesh 3 minutes after it
  goes quiet. `mainplane` never asks.
- The CLI on a worker reaches its harness over the mesh, not through the
  tunnel, when the worker follows the harness the CLI is logged in to.
- `mainplane worker remove <name>` takes a worker off the mesh within seconds:
  its peers lose it and its name, and the worker takes down its interface and
  hosts block. Its keys stay refused. To make it a worker again, run
  `mainplane uninstall` on it, then install again. `mainplane-server join
  cycle` refuses new joins with the code it had, and leaves the workers that
  joined with it.
- `mainplane uninstall` logs the worker out of its harness, so the machine
  installed again joins under its own name. A worker that could not log out,
  because its harness was out of reach or the worker was not running, stays
  registered, and the machine joins again as `<name>-2`:
  `mainplane worker remove <name>` before the install avoids it. A worker
  other than `admin` keeps its name while it is offline, until it is
  removed. A machine that came back as `<name>-2` gets its name back with
  `mainplane worker remove <name>`, then `mainplane worker rename <name>-2
  <name>`.
- `mainplane worker rename <name> <new>` renames a worker in place: it keeps
  its keys and address, and its peers and hosts blocks follow within seconds.
  Nothing else changes. Links, drives and sessions name workers, so they
  follow the name: the worker gets the links and drives of `<new>`, and
  sessions that named `<name>` find it not connected until their workers are
  set again. The new name is refused when a worker holds it, offline or not,
  and the worker is refused while the config names it as a drive's server.
  A renamed worker that logs out and joins again takes its hostname.
- Paths: two workers talk direct, UDP to UDP, when their NATs let them. This
  is usual on one LAN and common across the internet. When they cannot, their
  traffic goes through the relay in the harness, through the tunnel: it works,
  but is slower (about 40 ms more through a quick tunnel), and stops when the
  tunnel is down. The mesh keeps trying and moves to a direct path when one
  opens. `mainplane status` on a worker shows the harness the CLI is logged in
  to, the worker's name and address (`harness unresponsive` when its harness
  does not answer), and for each peer `direct <endpoint>`, `relay harness`, or `idle`
  (no traffic of late; the path is found when traffic starts). No
  inbound port is needed; a firewall that drops outbound UDP forces the relay.
- Root: the worker needs root or admin for its interface, routes and hosts
  file. The harness needs neither.
- Names and IPv6 only: a program another worker should reach must listen on
  `::`, not `0.0.0.0`, or the other worker gets "connection refused". Use
  names, not addresses.
- Tailscale on the same machine keeps working. The mesh has its own
  interface, route, UDP port and state, and changes no DNS settings. A mesh
  short name hides the same name from Tailscale's MagicDNS on that machine
  (the hosts file answers first). On Windows it is the other way round for
  names in both: Tailscale writes its names into the hosts file and Windows
  prefers its IPv4 address, so use the long name there.
- Windows: `mainplane install` downloads `wintun.dll`, the WireGuard project's
  signed TUN driver (the same one Tailscale ships), from wintun.net, pinned to
  a sha256. A worker started by hand, `mainplane worker <network> <device code>`, needs
  `wintun.dll` beside `mainplane.exe`.

## Drives

```
 harness config                     drive server (a Linux worker)        workers
 "drives": {                        knfsd, NFSv4, lease and grace 20 s   Linux   /drives/proj    NFSv4.2
   "proj": {"server": "linuxbox",   mainplane-smbd, SMB3, mesh only      macOS   /Volumes/proj   NFSv4.0
            "workers": ["*"]}       /srv/mainplane/proj, the operator's  Windows W:              SMB3
 }
```

A drive is one directory that many workers mount, with one copy on its
server. Nothing is shared until the harness config names a drive:

```
"drives": {
  "proj":     {"server": "linuxbox", "workers": ["admin", "alexanders-mac-mini"]},
  "sessions": {"workers": ["judge-1"]}
}
```

- The server is a Linux worker with apt (Debian or Ubuntu). With no Linux
  machine there are no drives: add a Linux worker, or use Mainplane cloud.
  Each drive names its one server; any number of workers can be servers.
- `"*"` is every persistent worker. An ephemeral worker must be named.
- A drive opens no path on the mesh by itself: its server and each worker
  that mounts it must be linked, and a link to `"*"`, such as
  `["linuxbox", "*"]`, links a worker with every persistent one.
  `PUT /drives/{name}` adds the links a drive needs and lists them in its
  reply, `{"linked": [["linuxbox", "*"]]}`. A config saved by hand with a
  drive whose links are missing is refused, and the config before it holds.
  On its first start after an update, the harness adds the missing links to
  the config and logs them.
- The first drive on a server installs `nfs-kernel-server` and `samba`. A
  machine that already exports anything over NFS, or has a program on port
  445, is refused, in `mainplane status` and the harness log. Samba's own
  services stay off; the drive's smbd, `mainplane-smbd`, takes connections from
  the mesh only. Every file on a drive belongs to the server's operator,
  whoever wrote it.
- Drives are mesh only: no mount over a LAN or Tailscale. NFS listens on the
  server's mesh address alone, and `rpcbind` and `rpc-statd`, which NFSv4 does
  not need, are masked while the machine serves drives.
- Workers mount at `/drives/<name>` (Linux), `/Volumes/<name>` (macOS, listed
  in Finder under the server's `<server>--<project>.mainplane.net`), and a
  letter from `W:` down (Windows, in the operator's session, listed in Explorer
  as `<name> (W:)`). The server mounts its own drives from its disk.
- The server puts `.VolumeIcon.icns` and `._.` at each drive's root, so macOS
  shows the drive with the Mainplane icon. It writes one only when it is
  missing, so an icon set in Get Info stays.
- `sessions` is the harness's `sessions/` directory, read-only, for workers
  named in it. Its server is `admin`, so it exists only on a Linux harness.
  Act on sessions through the API, not the files.
- While a server is out of reach, file operations on its drives wait. Drives
  stay mounted across restarts and updates. A worker removed from a drive, or
  from the mesh, or uninstalled, unmounts it. A server that serves nothing
  removes its exports and smbd; the packages and `/srv/mainplane` stay.
- Lock files on a drive with fcntl locks (`lockf(3)`, Python's `fcntl.lockf`),
  not `flock`: on a drive's server, `flock` does not see other workers' locks.
- Windows gets no oplocks on a drive, so it sees a change from another worker
  at its next read. The cost is that each open, unbuffered read or small write
  is a round trip to the server, while bulk copies run at link speed. Tools
  that do many small reads or writes, such as ffmpeg or Blender, should work in
  local scratch or temp and copy whole files to or from the drive.
- A Windows deny-write open stops only other Windows workers. Office's `~$`
  owner files are a convention: a macOS or Linux worker can still write the
  file. Byte-range locks do reach every worker.
- On macOS, FSEvents watchers (`fs.watch`, editors, dev servers) get no events
  for changes made on other workers; kqueue gets them after a few seconds. Poll,
  or run the watcher on the drive's server, where inotify sees every change.

## Agents and apps

```
 agent  agents/<id>.json            sessions S1 -> S2 -> S3     the last one is live
 app    apps/<name>/skill.md        + app.json: "url" or "run"  state in app-data/<name>/
 secret .secrets                    0600, {"NAME": "value"}     an app gets the names its app.json lists
```

A session ends at its context limit. An agent does not: it is an id, a
config and a list of apps over a chain of sessions. A message posted to an
agent lands on its live session, or on a new one when the live one should not
go on: its config changed, it is at `context_limit`, or its prompt cache is
cold and it is past `cold_limit`. The new session is told where the old
session's log is on its workers. Agents are for connectors that outlive a
context: a web UI, a chat channel, a scheduler. The terminal app and the
session verbs work on sessions, as before. A session an agent owns says so
in its `via`, `agent:<id>`, and the terminal app leaves those out of its list
unless /settings turns them on.

```
echo '{"name":"triage","config":{"model":"anthropic/claude-fable-5-2","workers":[{"name":"linuxbox"}],
  "context_limit":250000,"cold_limit":100000},"apps":["schedule","message"]}' | mainplane agent new
mainplane agent message <id> "watch the deploy and tell me when it is done"
mainplane agents
```

`mainplane agent` has `info`, `retry`, `stop`, `delete`, `name`, `config`,
`apps` and `instructions` too; each is one `/agents` route, listed in
`pkg/harness/http.go`. A change of config makes no session: the next message
does. A change of only the workers or the apps reaches the live session in
place. An agent's `usage` is the token count of all its sessions together,
less any session deleted since; `status`, `context_used` and `updated` are
its live session's.

An agent's `instructions` are text of at most 4 KiB that every session of the
agent starts with: its role, and what it must know wherever it works. They
are not config, so a change makes no session; the live session reads the new
text at its next step and is not woken.

```
mainplane agent instructions <id> < instructions.txt
```

The agent can also write its own, with the `orchestrate` app.

An app is something an agent can call. Every interpreter and job on a worker
has `MAINPLANE_URL`, the harness on the mesh, and `MAINPLANE_KEY`, a key for
that one session. The key reaches `GET /skills`, `GET /skills/<app>` and
`/apps/<app>/...`, only for the apps of the agent whose live session it is,
and it stops working when the agent moves to a new session or loses the app.
On a worker, `mainplane skill` lists the agent's apps, `mainplane skill <app>`
prints how to use one, and `mainplane app <app> <method> <path> [body]` calls it.

Five apps are built in:

- `schedule`: timers, once or on a cron, that message the agent later. They
  outlive sessions and harness restarts.
- `message`: one agent messages another by its id.
- `orchestrate`: an agent creates agents of its own, reads them and stops
  them, with the `/agents` routes under `/apps/orchestrate`, which show it
  only those agents. An agent it creates gets no worker and no app that it
  lacks itself, and `cold_limit` 100000 unless its config sets one. A config's
  unset `workers` are the caller's, and its unset `context_limit`, `tools`,
  `input` and `params` come from the model's catalog preset. Of itself it can change only its instructions.
- `continue`: an agent hands off to its next session at a point it picks.
  When its turn ends, the next session starts as at the context limit, with
  the handoff text as its first message.
- `project`: the project an agent is in: its status and line, the files of
  its dashboard, and the conversation of the user with the orchestrator
  ([web interface and projects](#web-interface-and-projects)).

More apps are folders in `apps/` beside the config. `skill.md` is what an
agent reads; its first line is `# <name>: <what it does>`. `app.json` is
optional:

```
{
  "url": "https://api.example.com",        proxy /apps/<name>/... to it, or
  "run": ["bun", "server.js"],             run this in the folder and proxy to 127.0.0.1:$PORT
  "secrets": ["EXAMPLE_KEY"],              names in .secrets: a run app's environment
  "headers": {"x-api-key": "$EXAMPLE_KEY"},  added to a url app's requests
  "entitlements": ["post", "list"],        what a run app may ask the harness with $MAINPLANE_APP_KEY
  "webhooks": true                         POST /webhooks/<name>/... reaches it with no key
}
```

- With neither `url` nor `run` the app is only its `skill.md`: text an agent reads.
- A `url` is `http` or `https` with a host, and an entitlement is `post` or
  `list`. An `app.json` that says otherwise is refused whole.
- The harness removes `Authorization` and every `X-Mainplane-*` header a
  caller sent, and sets `X-Mainplane-Agent` and `X-Mainplane-Session` to the
  agent and session it verified. A webhook has no `X-Mainplane-Agent`: the
  app checks the sender's signature itself.
- A `run` app starts with the harness once its secrets are all there, and is
  restarted when it exits. It listens on `127.0.0.1:$PORT`, trusts only
  requests whose `X-Mainplane-Proxy-Secret` is `$MAINPLANE_PROXY_SECRET`, and
  keeps its state in `$DATA_DIR`. Its environment has no provider key and no
  other app's secret.
- With `"post"` an app may post to an agent that has the app, as
  `via app:<name>`: `POST $MAINPLANE_URL/agents/<id>/records` with
  `Authorization: Bearer $MAINPLANE_APP_KEY`. With `"list"`, `GET /agents`
  gives it the agents that have the app.
- No route installs an app or reads a secret. `mainplane secret set <name>`
  reads the value from stdin; `mainplane secrets` lists the names;
  `mainplane apps` shows each app's status and the secrets it waits for;
  `mainplane app start <name>` runs an app added while the harness was up.

## Web interface and projects

```
 browser --navigation--> the page, at any path          key in localStorage, sent as a header
         --fetch-------> the API, same URLs             no cookie, no CORS
            page --postMessage--> dashboard frame       sandboxed: own origin, no network, no key
```

The harness serves a web interface at its own URL. Open the URL in a
browser and enter an API key, or run `mainplane web` on a machine whose CLI
is logged in: it prints a link that logs the browser in, and in a terminal
the link's QR code for a phone. The link holds the API key after a `#`, which
a browser sends to no server; the page saves the key and takes it out of the
address bar. Whoever has the link controls the harness.

A browser's navigation gets the page at every path. Every other request gets
the API as before, so workers, the CLI and scripts see no change. The page's
files are embedded in `mainplane-server` and served under `/web/<hash>/`. It
loads nothing from any other server.

The interface lists projects. A project is a name, one orchestrator agent,
the agents made under it (by the `via` chain, `agent:<id>`), a status with a
one-line note, and a dashboard. Creating one is one call:

```
POST /projects?via=<who>   {"name","note","config","apps"}
```

The web interface makes this call, and so does `mainplane project new`
(body from stdin) with the CLI's full key, as on the harness's machine. No
app makes a project: an agent needs that key to make one. A `config` needs
only `model`; omitted `context_limit`, `tools`, `input` and `params` come
from the model's preset.

It creates the orchestrator from `config` with `apps` plus `continue`,
`message`, `orchestrate`, `project` and `schedule`, saves the project as `open`, copies a
starter dashboard into its store, and posts the orchestrator its first
message, `via app:project`, which tells it its role. The user starts by
answering the orchestrator's reply. The other routes are listed in
`pkg/apps/project/project.go`.

- Status is `open` (you should look), `waiting` (on something outside) or
  `closed` (nothing needs you), each with a line of at most 100 characters.
  The orchestrator sets it with the `project` app. When you or another agent
  set it, the orchestrator gets a system note that it reads at its next step.
  The note does not wake it.
- The dashboard is a store of files in `app-data/project/<id>/` beside the
  config: `index.html` and whatever data it reads, at most 8 MiB a file and
  256 MiB a project. Any agent of the project writes it through the `project`
  app. The interface shows `index.html` in a sandboxed frame with an origin
  of its own and no network. The page asks the interface for what it needs
  by `postMessage`: list and read the store's files, message the
  orchestrator, set the status. `mainplane skill project` on a worker prints
  the calls.
- Deleting a project removes its record and its store. `?agents=1` deletes
  its agents too.

To build from source, run `go generate ./pkg/web` before `go build`: it
bundles the interface with esbuild, which `go run` fetches. A
`mainplane-server` built without it serves a page that says so.

## What Cloudflare can read

Through a tunnel, TLS ends at Cloudflare. Cloudflare can read all traffic between
connectors and the harness: api keys, prompts, command output, and files. It
cannot read the mesh or learn the device code: the code is never sent, the
join secret comes back sealed under a key only the CPace exchange gives, and
goes to the coordinator inside Noise, to a key the harness key vouches for,
and workers reach the harness and each other
inside WireGuard, relayed through the tunnel or direct. Through the relay it
sees how much encrypted traffic passes between which workers, and when. If
this is not acceptable, use [your own URL](#your-own-url).

The pointer stores only the harness key, the current URL, the network name,
and signatures. It cannot redirect workers: a record needs the harness key's
signature, a worker sends no secret until the harness at the URL proves the
key, and a harness with another key cannot finish the device code exchange.
