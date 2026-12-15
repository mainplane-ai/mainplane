# Privacy and security

This document explains what agents can reach, what the network exposes, and
which outside services see your data. For each service it says why it exists
and how to avoid it.

## Security

### Permissions

A worker is a computer you give to your agents. An agent has full control of
every worker its session names. It runs code as the user who connected the
worker, with no confirmation step.

Mainplane has one boundary: the worker. An agent has full control inside a
worker. It has no access to a machine that is not a worker.

Rules and confirmations do not make a good boundary. An agent with a shell
can reach almost everything its user can: files, browser profiles, SSH keys,
cloud credentials. Sandboxes for such an agent are hard to make complete. A
confirmation on every action soon becomes auto-accepted without a second
thought.

A machine where you already run Claude Code, Codex or another coding agent
with terminal access already trusts agents. A Mainplane worker is the same
kind of trust.

- Connect machines whose contents you trust agents with. Keep what you do not
  trust them with off those machines.
- A machine that only sends messages needs no worker. Log it in with an API
  key.
- The worker service, `mainplaned`, runs as root. It does only fixed root
  actions: join the mesh, mount drives, update to a signed release. Agent code
  runs as your user.
- Two workers reach each other only when a link in the config names both.
- On macOS, features need permissions in System Settings > Privacy & Security:
  Network Volumes for drives, Screen Recording for screenshots, Accessibility
  for mouse and keyboard, App Management for changing other apps.

Models improve, and each new model earns more trust. A boundary that is a set
of machines grows with them. When you trust agents with more, connect more.

Code: `pkg/worker/install.go`, `pkg/elevate/`.

### Mesh network

The mesh uses Tailscale's open-source code, not the Tailscale service. You
need no Tailscale account. The mesh contacts no Tailscale server: the server
is the coordinator and the relay.

What listens:

| Machine | Listens on |
|---|---|
| Server | `127.0.0.1:8080` (HTTP). On the mesh only: port 7000 for workers, 8080 for the CLI |
| Worker | UDP 41642 (WireGuard; drops packets from unknown keys). A local socket for `mainplane status` |
| Drive server | NFS on its mesh address. SMB on 445, mesh addresses only |

What connects out:

| Machine | Connects to |
|---|---|
| Server | model providers, Cloudflare (tunnel), `pointer.mainplane.ai`, `dl.mainplane.ai`, `data.mainplane.ai` (only when you allow sharing), STUN, GitHub and npm (pinned downloads) |
| Worker | the server URL, `pointer.mainplane.ai`, its peers, STUN, `dl.mainplane.ai`, GitHub (Bun), wintun.net (Windows), the LAN router (UPnP) |
| Agents | whatever their commands reach |

Code: `pkg/coordinator/coordinator.go`, `pkg/mesh/mesh.go`. The Tailscale fork
is named in `go.mod`.

### Web UI

- The page keeps the API key in browser storage and sends it in a header. There
  is no cookie, so another site cannot call the server through your browser.
- The page loads nothing from other servers. Model text shows as text, never
  as HTML.
- A project dashboard runs in a sandboxed frame with no network. It cannot
  read the key. It can only read its project's files, message the
  orchestrator and set the project status.
- A login link from `mainplane web` holds the API key.

Code: `pkg/web/web.go`, `pkg/web/frame.html`.

### Admin worker

The `admin` worker can read the config, which holds your provider keys. It
exists so that an agent can manage Mainplane for you. We do not recommend going
without it. To keep agents off the server machine anyway, install with
`--no-admin`:

```shell
# Linux, macOS
curl -fsSL https://mainplane.ai/install | sh -s -- server --no-admin

# Windows
& ([scriptblock]::Create((irm https://mainplane.ai/install.ps1))) server -NoAdmin
```

Then no agent can reach the config, the keys or the server logs. Without
`admin`, you lose:

- Updates from the web UI. Run `mainplane-server update` instead.
- The `sessions` drive.
- An agent that manages Mainplane for you.
- Drives on the server machine. Another Linux worker can serve them.
- The quickstart and the CLI on the server machine.

## Data privacy

### Your model provider

- **Why it exists:** the model is the agent.
- **What it sees:** the whole context of each session: messages, commands,
  output, and the files and images the agent reads.
- **To keep it local:** run your own model ([Local LLMs](local-llms.md)).

### Cloudflare quick tunnel

- **Why it exists:** it gives the server a public HTTPS URL with no account,
  domain or open port.
- **What it sees:** TLS ends at Cloudflare. Cloudflare can read all connector
  traffic: API keys, prompts, output and files. It cannot read the mesh. See
  [Cloudflare's privacy policy](https://www.cloudflare.com/privacypolicy/).
- **To keep it local:** use your own reverse proxy
  ([Tunnel](self-hosting.md#tunnel)).

Code: `pkg/tunnel/tunnel.go`.

### pointer.mainplane.ai

- **Why it exists:** if the server URL changes, devices find the server again
  with no new token.
- **What it sees:** it stores the network name, the server's public key, its
  URL and signatures. It sees the IP address of each lookup. It holds no
  secret.
- **To keep it local:** install with `--no-pointer` and your own URL. Then
  every device must join again when the URL changes.

Code: `pkg/pointer/pointer.go`.

### Data sharing: data.mainplane.ai

- **Why it exists:** shared sessions show where agents fail. They may be used
  to train AI models.
- **What it sees:** nothing until you allow it. Then, the session records from
  that time on. Known key formats and your provider keys are removed.
- **To keep it local:** it is off by default. Change it in Settings > Privacy.
  `DO_NOT_TRACK=1` keeps it off.

Code: `pkg/server/sharing.go`.

### Bug reports: bugs.mainplane.ai

- **Why it exists:** agents find bugs that users do not see.
- **What it sees:** plain-text reports that agents send. The system prompt
  tells them to keep reports anonymous. After a crash, the terminal UI asks
  before it sends a crash report.
- **To keep it local:** tell agents in an AGENTS.md not to send reports, or
  block `bugs.mainplane.ai`.

Code: `pkg/harness/tools.go`, `pkg/connector/tui/crash.go`.

### Releases: dl.mainplane.ai

- **Why it exists:** installs and updates. When the server updates, workers
  update to the same release. Each file is checked against a signed
  `SHA256SUMS`.
- **What it sees:** the downloads. It counts them, as download servers do.
- **To keep it local:** mirror the release files and install by hand.

Code: `pkg/release/release.go`.

### Model catalog

- **Why it exists:** models change every few weeks. The catalog lists the
  providers and models that connectors offer, each with a full session config:
  context limit, tools, parameters and price. New models appear with no
  Mainplane update.
- **What it sees:** the fetches of `dl.mainplane.ai/catalog/v1.json`, a public
  file.
- **To keep it local:** enter session configs by hand.

Code: `pkg/catalog/catalog.go`, `pkg/catalog/build/source.json`.

### Other downloads and STUN

- **Why they exist:** Bun and cloudflared come from GitHub, Claude Code from
  npm, and `wintun.dll` from wintun.net. STUN at Cloudflare and Google tells a
  worker its public address, so two workers can connect direct.
- **What they see:** the IP address of each download. STUN sees a worker's
  public IP address and port.
- **To keep it local:** each download is pinned to a hash, so a mirror works.
  Without STUN, workers on one LAN still connect, and the relay carries the
  rest.
