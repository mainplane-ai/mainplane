# Self-hosting

This document explains how a self-hosted Mainplane works. Use it to install
Mainplane, to change the setup, or to fit it to special requirements. The code
is open source. Each section links to the files that hold the details.

```
 connectors: web UI, terminal UI, CLI, phone
              |
              | HTTPS, the server URL (Cloudflare tunnel or your own proxy)
              v
 +-------------------------------+   HTTPS   +-----------------+
 | server (mainplane-server)     |---------->| model providers |
 | sessions, config, keys, mesh  |           +-----------------+
 +-------------------------------+
              |
              | mesh: WireGuard, private IPv6
     +--------+--------+
     v        v        v
  worker   worker   worker (mainplaned)
  agents run commands here
```

One server. Many workers. Connectors talk to the server. The server calls the
model and sends commands to the workers.

## FAQ

- **Does connector traffic go through Cloudflare?** Yes, by default. The quick
  tunnel ends TLS at Cloudflare. Traffic between the server and the workers is
  end-to-end encrypted, and Cloudflare cannot read it. See [Tunnel](#tunnel).
- **What does the login link grant?** Full control of Mainplane. It holds an
  API key. See [API key](#api-key).
- **Does the install need sudo or root?** It asks for sudo once. The worker
  service runs as root. Agent code runs as your user. See [Install](#install)
  and [Workers](#workers).

## Server

The server is the machine that runs `mainplane-server`. It is the control
plane. It holds every session, the config, the provider keys and the mesh.
Access to the server machine is access to everything.

Put the server on an always-on machine: a VPS, a Mac mini or a small home
server. Linux is best, because a Linux server can also host drives.

### Install

```shell
# Linux, macOS
curl -fsSL https://mainplane.ai/install | sh -s -- server

# Windows
& ([scriptblock]::Create((irm https://mainplane.ai/install.ps1))) server
```

- Run it as your normal user. It asks for sudo (Windows: the admin prompt)
  itself.
- In a root shell, it needs no sudo.
- Provider API keys set in the shell are saved in the config
  ([Providers](providers.md)).
- `quickstart` after `server` opens the terminal UI setup after the install.

Code: `install/install.sh`, `install/install.ps1`, `pkg/server/install.go`.

### Install output

- In a terminal, the install prints a login link and its QR code.
- With no terminal, as in an agent's shell, it prints the login link and the
  lines that connect a worker.
- The login link holds a full API key ([Credentials](#credentials)).
- `mainplane web` prints the link again. `mainplane-server join` prints the
  worker lines again.

Each install makes a new API key named `default`. Older `default` keys keep
working. `mainplane-server key revoke default` revokes all of them.

Code: `cmd/mainplane-server/main.go`.

### Config

The config is the configuration of the Mainplane server. It is one file:

| OS | Path |
|---|---|
| Linux | `/var/lib/mainplane-server/config.json` |
| macOS | `/Library/Application Support/mainplane-server/config.json` |
| Windows | `C:\ProgramData\mainplane-server\config.json` |

It holds the providers, the links between workers, the drives, the server URL
and the settings. Sessions are in `sessions/` in the same directory.

- Providers, links and drives apply when you save it. Most other changes
  apply at restart.
- An install again keeps the config.
- `mainplane-server install <config.json>` replaces it.

The first start of v0.7 rewrites a config from v0.6: each provider's key moves
into `accounts`. The old one stays beside it as `config.json.v0`, with its keys;
delete it when you are sure to stay. To go back to v0.6, put `config.json.v0`
back as `config.json`, then run `mainplane-server update v0.6.16`. Keys work
then, sign-ins must be done again, and accounts added since are lost.

Code: the `Config` type in `pkg/server/server.go`.

### Backups

Mainplane does not back up anything automatically. If you want your own
backups, the directory that holds `config.json` has your sessions, config and
keys. Drive files are on each drive's server.

### The admin worker

The install also makes the server machine a worker named `admin`. The name
`admin` is reserved for this machine. An agent with `admin` has elevated
privileges over the whole Mainplane server: it can edit the config, read the
logs and make keys.

- `admin` runs code as the user who installed.
- That user can read and edit the config, so `admin` can too.
- On Linux and macOS the server runs as that user. On Windows it runs as
  LocalSystem.
- `--no-admin` installs a server with no `admin` worker
  ([Privacy and security](privacy-and-security.md#admin-worker)).
- `mainplane-server uninstall` removes the server and `admin`. The config and
  sessions stay.

### Update

- Update from Settings > General > Update in the web UI. The `admin`
  worker runs it.
- Or run `mainplane-server update` on the server machine. It asks for sudo
  (Windows: the admin prompt) itself.
- Workers then update themselves to the server's release.

Code: `pkg/server/settings.go`, `pkg/worker/update.go`.

## Credentials

| Credential | Who holds it | What it grants |
|---|---|---|
| Network name and device code | each new worker, once | joins a machine to the mesh as a worker |
| API key (`mp_key_...`) | your devices: web UI, terminal UI, CLI | full control of Mainplane |
| Agent key (`MAINPLANE_KEY`) | each session of an agent, on its workers | the apps of that agent |

Code: `pkg/auth/auth.go`, `pkg/auth/code.go`.

### Network name and device code

```
curl -fsSL https://mainplane.ai/install | sh -s -- sketchy-armadillo-431 K7QM-4ZTR
                                                   network name          device code
```

The network name and device code join a machine as a worker. One line works
for every worker. The values stay the same across installs.

A worker can be controlled by agents. It cannot control Mainplane. So the
device code is lower risk than an API key.

- `mainplane-server join` prints the line.
- `mainplane-server join cycle` makes a new device code. Workers that joined
  stay.
- `mainplane-server rename <name>` changes the network name.
- `mainplane worker token <name>` makes a one-time token for one machine,
  such as a sandbox that must not learn the device code.

The network name is public. The device code is secret and never leaves the
machine: a password exchange (CPace) proves it, with 30 tries a minute.

### API key

An API key gives full control of Mainplane: sessions, agents, workers, the
config and messages. Give one to each device you control Mainplane from.

- `mainplane-server key new <name>` makes a key and prints its login lines.
- `mainplane-server key list` lists the keys.
- `mainplane-server key revoke <name>` revokes one.
- The web UI, Settings > Devices, shows each key with its last use, and
  revokes it.

A login link from `mainplane web` holds an API key.

Code: `pkg/server/api.go` (`/keys`).

### Agent key

Each session of an agent gets `MAINPLANE_KEY` on its workers. It reaches only
the apps of that agent. It stops working when the agent moves to its next
session. See [Agents and apps](agents-and-apps.md).

### Other secrets

The server directory also holds these:

- `harness.key`: the server's identity. Every token and the pointer record
  depend on it.
- Provider keys and subscription logins ([Providers](providers.md)).
- App secrets in `.secrets` ([Agents and apps](agents-and-apps.md)).
- The token of your own Cloudflare tunnel, if you use one.

## Workers

A worker is a machine that agents run commands on. Use any machine you trust
agents with: a laptop, a desktop, a VPS, a VM. A machine where you already run
a coding agent with shell access is a good candidate.

Connect a worker with the line from the server install:

```shell
# Linux, macOS
curl -fsSL https://mainplane.ai/install | sh -s -- your-network XXXX-XXXX

# Windows
& ([scriptblock]::Create((irm https://mainplane.ai/install.ps1))) your-network XXXX-XXXX
```

- It asks for sudo (Windows: the admin prompt) once, to install the service.
- The service `mainplaned` runs as root. Agent code runs as your user.
- The worker joins in under a minute. `mainplane workers` lists it.
- `mainplane uninstall` on the machine removes the worker.

Code: `pkg/worker/install.go`.

## Mesh network

Workers and the server join a private WireGuard mesh. The server coordinates
it. Mainplane does not use the Tailscale service, app or account, and does
not need them.

- Each worker gets an interface (`mainplane0`, `Mainplane` on Windows, `utunN`
  on macOS) and one IPv6 address in `fd7c:9a2e:4b10::/48`.
- Each worker gets names for its peers in its hosts file: `linuxbox` and
  `linuxbox--home.mainplane.net`. The short name is left out when it is
  the machine's own host name or the hosts file already has it, so existing
  names keep their address.
- A program another worker should reach must listen on `::`. Use names, not
  addresses.
- If you also run Tailscale, the mesh does not interfere with it. It has its
  own interface, route, port and state.
- A name in both networks goes to the mesh peer. On Windows it goes to the
  Tailscale peer. There, use the long name, `linuxbox--home.mainplane.net`.

Code: `pkg/mesh/mesh.go`, `pkg/mesh/hosts.go`.

### Links

Every worker reaches the server. Two workers reach each other only when a
link in the config names both, or for [file drives](#file-drives). This
isolates each worker from your other machines until you opt in:

```
"links": [["laptop", "linuxbox"]]
```

A link opens every port, both ways.

Code: `pkg/coordinator/coordinator.go`.

### Direct and relayed paths

Two workers connect direct over UDP when their NATs allow it. Otherwise
traffic goes through the relay in the server. The relay is slower and needs
the tunnel. `mainplane status` on a worker shows the path to each peer.

Code: `pkg/relay/relay.go`, `pkg/mesh/status.go`.

### Remove and rename

- `mainplane worker remove <name>` takes a worker off the mesh in seconds.
- `mainplane worker rename <name> <new>` renames it in place.

Code: `pkg/harness/http.go` (`/workers`).

### Tunnel

The server opens no inbound port. By default it runs a Cloudflare quick
tunnel, which gives it a public HTTPS URL. TLS ends at Cloudflare, so
Cloudflare can read connector traffic. It cannot read the mesh.

- The quick tunnel is free and needs no account or domain.
- Its URL can change after an outage.
- Cloudflare can take minutes to publish a new URL. The server waits for it.
- It carries about 95 workers at most.

**The pointer.** `pointer.mainplane.ai` maps the network name to the server's
key, and the key to its current URL. When the URL changes, every device finds
the server again with no new token. The pointer holds no secret: a device
sends nothing until the server proves its key.

**Your own domain.** Make a tunnel in Cloudflare Zero Trust, route your
hostname to `localhost:8080`, then:

```
mainplane-server tunnel https://server.example.com <token>
```

**Your own URL.** Your own reverse proxy can carry the URL instead. Then no
traffic goes through Cloudflare. The proxy must serve HTTPS on 443 with a
trusted certificate, pass every path to `http://127.0.0.1:8080` with WebSocket
upgrades, and keep idle connections for 120 seconds.

```
mp.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

```shell
curl -fsSL https://mainplane.ai/install | sh -s -- server --url https://mp.example.com
```

`mainplane-server url <url>` moves an installed server to its own URL.
`mainplane-server tunnel quick` goes back to a quick tunnel. Both check the
URL and say what is wrong.

**A tailnet URL.** The URL can be the server's name on your tailnet. Every
device and worker must then be on that tailnet.

```shell
tailscale serve --bg 8080
mainplane-server url https://linuxbox.tail1234.ts.net
```

Workers reach the server by the machine's routes, like any other app. A VPN
or exit node on a worker carries Mainplane's traffic too. A Windows worker does not work while it uses a Tailscale exit node.

**No Cloudflare and no pointer.** Use your own URL and install with
`--no-pointer`. Worker lines then carry the URL. If the URL changes, every
device must join again.

Code: `pkg/tunnel/tunnel.go`, `pkg/pointer/pointer.go`.

### Air-gapped

Not supported yet. It needs a pointer, a release mirror and local models of
your own.

## File drives

A drive is one directory that many workers mount. It has one copy, on its
server. A drive is set in the config:

```
"drives": {
  "proj": {"server": "linuxbox", "workers": ["*"]}
}
```

### Setup

1. Pick a Linux worker with apt (Debian or Ubuntu) as the drive server. It can
   be any worker. It does not need to be the Mainplane server.
2. Add the drive to the config, or call `PUT /drives/<name>`.
3. The first drive installs `nfs-kernel-server` and `samba` on the drive
   server.

`"*"` is every persistent worker.

### Mount points

| OS | Path | Protocol |
|---|---|---|
| Linux | `/drives/<name>` | NFSv4.2 |
| macOS | `/Volumes/<name>` | NFSv4.0 |
| Windows | `W:` and down | SMB3 |

The read-only `sessions` drive holds the server's session files. Only a Linux
`admin` serves it.

### Behavior

- Drives are reachable on the mesh only.
- A drive opens only file sharing, from its workers to its server: NFS (TCP
  2049) for Linux and macOS, SMB (TCP 445) for Windows. For anything else
  between them, add a [link](#links).
- Before v0.7.0 a drive added links to the config. They stay, with every port
  open, until you remove them.
- While the drive server is away, file operations wait.
- Use fcntl locks (`fcntl.lockf`), not `flock`.
- On Windows, each small read or write is a round trip. Work in a local
  folder and copy whole files.
- On macOS, FSEvents watchers do not see changes from other workers. Poll.

Code: `pkg/coordinator/drives.go`, `pkg/worker/drives_linux.go`.

## Connectors

A connector is how you reach Mainplane: the terminal UI, the web UI or the
CLI. Each is built on the server API, and you can build your own on it. Each
logs in with an API key.

Code: `pkg/api/routes.go`, `pkg/server/api.go`.

### Terminal UI

Run `mainplane` on any logged-in machine. On the server machine it is logged
in already.

To log in another machine, run the line that `mainplane-server key new <name>`
prints:

```shell
curl -fsSL https://mainplane.ai/install | sh -s -- mp_key_...
```

A machine that only sends messages needs no worker.

### Web UI

The server serves a web UI at its URL. Open the link from `mainplane web`, or
enter an API key. `mainplane web` also prints a QR code of the link, for a
phone. The web UI works as a PWA, for an app-like experience.

- The page files are built into `mainplane-server`. Nothing loads from other
  servers.
- The UI lists projects. A project is an orchestrator agent, the agents it
  makes, a status and a dashboard.
- Status is `open` (needs you), `waiting` or `closed`.
- The dashboard is a store of files that agents write through the `project`
  app. It runs in a sandboxed frame.

Code: `pkg/web/web.go`, `pkg/apps/project/project.go`.

### CLI

The CLI is not built for people. Agents can drive Mainplane with it: start
sessions, message them, make agents and projects, and manage workers.
`mainplane --help` lists every verb.

```shell
mainplane key openai sk-...
echo '{"model":"openai/gpt-6.2-sol","tools":"patch","context_limit":250000,"workers":[{"name":"admin"}]}' | mainplane new
mainplane message <id> "hello"
mainplane tail <id>
```

Code: `cmd/mainplane/main.go`, `cmd/mainplane/cli.go`.
