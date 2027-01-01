# Changelog

One section per release, newest first. An `-rc` tag ships the section of the release it is a candidate for.

## v0.7.1

Settings in the web UI is new: each part has its own page, and each account shows its plan and how much of it is used (Claude, OpenCode Go, Grok).

- Settings: General, Providers, Workers, Devices, Instructions and Privacy are pages with their own path, so back, forward, reload and links work. Each account, worker and device has a page too. Update is under General
- Settings: a dial shows each limit of a plan, such as 5 hours and the week, with its percent and when it resets. A Claude account has numbers after its first step. ChatGPT tells no usage to other programs, so its accounts only link to the vendor's page
- Settings: an update, a sign-in that ends soon and a refused worker each put a red number on their section, and a dot on the gear
- Settings: of an install line or a login link only the secret is blurred. The login key for another device is made when you first click its QR code, its link or Copy
- Server: a quick tunnel that Cloudflare dropped, as after a network loss of more than 10 minutes, is replaced within a few minutes. Before, the server could stay unreachable for as long as the old name still resolved. The new URL can take some minutes more to work
- Server: only a newer release is offered as the update
- Providers: Claude and Gemini work behind a LiteLLM gateway with its default config, and GPT behind a gateway caches the system prompt. `docs/providers.md` has the commands. "Local server" in the list of providers to add is now "Model Server"
- Providers: an `openai-chat` provider at a URL that is not in the catalog no longer gets `prompt_cache_key`, and an `openai` provider at such a URL gets the system prompt as a developer message
- API: `GET /providers/{name}/usage?account=<id>` answers how much of its plan an account has used
- CLI: `--help` is never taken as a version or a name. `mainplane-server update --help`, `mainplane-server key new --help` and `mainplane name <id> --help` print the usage
- Claude subscription: Claude Code no longer asks for the account's claude.ai connectors at each step. They never worked in Mainplane

## v0.7.0

Several accounts for each provider, and much faster drives on macOS. Update the server before the clients (the CLI and the TUI on other machines).

- Accounts: a provider can have several keys or sign-ins. Settings > Providers in the web UI adds, names, orders and disconnects them. An agent stays on its account, a new agent takes its maker's, and anything else new takes the first. When a provider has more than one, choose the account in the model menu, under the effort
- Accounts: the first start of v0.7.0 moves the config to a new format and keeps the old one, with its keys, as `config.json.v0`. To go back to v0.6.16, put `config.json.v0` back as `config.json` first, then run `mainplane-server update v0.6.16`. Keys work then, sign-ins must be done again, and accounts added since are lost (`docs/self-hosting.md`)
- Accounts: `GET /providers` lists each provider's accounts, `PUT /providers/{name}` and the sign-in take the account they are for, and `PUT /providers/{name}/order` sets the order. A client that names no account sets the first
- macOS: folders on a far drive open much faster. In our test, 175 ms from the server, the Finder showed a folder of 1,000 files in about 20 seconds; before, it showed nothing within 4 minutes
- macOS: the worker's log is limited to 10 MB plus one older copy, and has a line a minute on drive speed while a drive is in use. The line has no file names and stays on the Mac
- Drives: a new drive opens only file sharing, from its workers to its server (NFS on TCP 2049 for Linux and macOS, SMB on TCP 445 for Windows). It gives no ssh or other ports between workers that have no link. For those, add a link: it opens every port, both ways, as before
- Drives: a drive no longer adds links to the config, and `PUT /drives/{name}` answers `{}`. Links that an older version added for a drive stay in your config, with every port open, until you remove them
- Install no longer fails when Cloudflare is slow to publish a new server's URL: the server keeps its quick tunnel for up to 30 minutes and install waits
- Install: on macOS and Linux, a refused install (such as over a broken config, or one from a newer release) no longer leaves a server that cannot start again
- Providers: a refused or incomplete sign-in code says so in one sentence, and the next try works. A page that is reloaded, or open twice, keeps the same sign-in link
- Providers: Claude Code is downloaded once for every sign-in, and Disconnect no longer deletes it
- Harness: a session whose provider or account was removed says so in the chat. After you pick another model, or add the provider again, it goes on
- Web: a project's agents list opens at once, and no longer lists the orchestrator. `GET /projects/{id}/agents` answers only each agent's id, name, model, status, updated and sessions; the rest is in `GET /agents/{id}`
- Usage: the use of a subscription (Claude, ChatGPT, X, OpenCode Go) shows as an estimate in dollars of the plan's fee, such as `~$3.10 plan usage`, in the web and the TUI. It is never part of the billed cost
- Catalog: Kimi K3.2 Flash on Moonshot, at effort high, is Moonshot's default
- Go API: `provider.ClaudeCode` and the functions in `provider.Logins` take the folder for programs after the sign-in's folder, and `provider.Config` has it as `Programs`
- Docs: `docs/self-hosting.md` says what Cloudflare cannot read, and `docs/providers.md` how a Claude plan is used

## v0.6.16

- Web: Settings > Providers says when a Claude subscription's sign-in expires, with Sign in again beside it. From three days before, a red dot shows on Settings, the Providers tab and the provider. `GET /providers` has the date as `sign_in_ends`
- Web: on a phone, coming back to a chat shows its end, not a place in the middle
- Web: on a phone, the one-line message box keeps its round ends when you tap it
- Drives: on a Linux drive server, a library update no longer restarts the file servers (needrestart defers them), which made open files fail on macOS and Windows workers. A security fix in Samba, or in a library the file servers use, reaches them at their next restart or a reboot
- Providers: OpenAI, ChatGPT and Meta get the `phase` of each earlier reply back, so GPT-6.2 and later keep their reasoning, and the prompt cache, from one run to the next. Replies saved before the update have no phase
- Providers: Qwen in the anthropic shape gets cache marks, so each step reads almost all of the earlier prompt from the cache. After the update, an idle agent on such a model continues in a new session at its next message
- Usage: the web and the TUI price a step with a long prompt at the model's higher tier, such as Claude Haiku 5.5 over 100k tokens and Grok 4.7 over 200k. A catalog preset's `cost` may have `tiers`, and session info has the usage of those steps as `long`
- Catalog: Kimi K3.2 Flash on OpenRouter. Cache writes are priced at the 1-hour rate for Claude on every provider and for Kimi K3.1 Pro on Moonshot. DeepSeek has its peak price, on its own API and on OpenCode Go, and GPT-6.2 Ultrafast its promotional price
- Web: the message box no longer has a dictation button

## v0.6.15

- Providers: `openai` and `chatgpt` send the system prompt as a developer message at the start of the input, so GPT-6.2 and later (Sol, Astra) read it from the cache. Before, these models billed the whole system prompt uncached on every step. An `openai` provider with a URL of its own is unchanged
- Providers: after the update, an idle agent on `openai` or `chatgpt` continues in a new session at its next message. Other sessions on GPT-6.2 and later write the cache once at their next step, and OpenAI drops their earlier hidden reasoning once (tested on Sol; Astra is assumed to do the same). Their messages and tool results stay
- Providers: `Request.Delta` gets the reply text from claude-code as it streams. `Provider.Run` has a new last parameter, `live Live`: a program that sets its own `Run` must add it
- Drives: a macOS worker mounts a drive with `port=2049` and `retrycnt=0`, so a first mount that the server refuses ends with its error instead of a second try that can panic the kernel
- Catalog: Claude Opus 5.6 and Sonnet 5.6 on Bedrock, and Kimi K3.2 Flash on OpenCode Go

## v0.6.14

- Web: a project's dashboard shows at once, and its pictures load as they come near the screen. The page reads an unchanged file once and keeps it, until Log Out clears it. An existing project keeps its own `index.html`: its first visit still waits for its pictures, and later visits are faster. `files/?bodies=1` no longer carries pictures
- Web: pictures you send show in the chat. Several in a row are a strip to swipe, and a tap shows one full screen
- Web: dictation no longer slows down and freezes after about a minute. It hears in segments of at most 40 s, and restarts a recognition that stops sending words
- Web: dictation puts a space between phrases in Safari, and none where the language or the punctuation wants none
- Harness: when a worker dials again, calls on its old connection end with `worker connection lost`, instead of waiting for a reply that never comes
- Harness: the system prompt says macOS privacy grants go to Mainplane (`/Applications/Mainplane.app`)
- Providers: claude-code replays the context when Claude Code does not find the turn to resume (`No message found with message.uuid`), instead of failing every later step of the session
- Mesh: a worker keeps UDP port 41642 when a network change comes while it starts another process, so a port forward or firewall rule for that port keeps working
- Catalog: Claude Opus 5.6 and Sonnet 5.6 on Anthropic, Claude Code and OpenRouter, and the X Subscription (Grok) with Grok 4.7 (needs v0.6.13 or later, see `docs/providers.md`)
- Catalog: Gemini Helium is the default of Google. Gemini 3.5 Flash-Lite is gone, and so is GLM-5.3 on Z.ai and OpenCode Go
- Catalog: `max_tokens` is 128,000 for Claude Opus 5.6, Opus 5.5 and Sonnet 5.5 on Anthropic
- Docs: `docs/self-hosting.md` says what to back up

## v0.6.13

- Mesh: a Windows worker no longer crashes and restarts every minute when Windows sends an IPv4 packet over 2016 bytes (such as a long mDNS query on a busy LAN) out the Mainplane adapter. Such a packet is dropped, and the adapter's IPv4 MTU is now 1280, so Windows fragments it first
- Server: the Linux service unit uses KillMode=mixed, so a stop signals the server alone and a restart no longer fails a claude-code step in flight. An update rewrites the unit (keeping User= and drop-ins in mainplane-server.service.d). Since the installed binary runs the update, an install gets the new unit at its next update, or at once with `mainplane-server update <its version>`
- Harness: an agent's next session made at a rollover is cut and resumed by a server restart, like any other session, instead of failing
- Providers: a new `xai-oauth` shape signs in to the X Subscription (Grok) with xAI's device sign-in (`mainplane signin <provider>`). The catalog does not list it yet. The openai envelope keeps xAI's `cost_in_usd_ticks` in a step's usage
- Tools: video.js downloads Mainplane's own LGPL ffmpeg build from dl.mainplane.ai, instead of a GPL build from PyPI
- Catalog: OpenRouter's Ergo 1.0 has no effort setting
- Docs: `docs/self-hosting.md` says a Windows worker does not work with a Tailscale exit node

## v0.6.12

- Mesh: a harness URL on the host's own tailnet (such as `tailscale serve`) now works for Linux, macOS and Windows workers. A VPN or exit node on a worker now carries Mainplane's control, relay and peer traffic, as it does for other apps. `docs/self-hosting.md` has a new part on tailnet URLs
- Mesh: after a server restart, a worker redials as soon as it sees the server's new node, instead of waiting for a keepalive, so workers come back faster
- Mesh: the server's node gets no relay map until its tunnel is up, so it no longer logs `websocket ... got 403` from stun.cloudflare.com
- Server: cloudflared stops before the server exits, so a stop or uninstall leaves no cloudflared process. The bundled cloudflared is now 2026.12.2
- Providers: a provider that never answers ends the step after about 5.5 min at Anthropic and OpenAI (60 s header wait per attempt) and 5 min elsewhere, instead of about 31 min. Each retry adds a note (`openai: no answer for 1m0s; retry 2 of 6`), and Retry-After waits are capped at 60 s
- Providers: claude-code accepts a call to a Mainplane tool by its bare name, so such a step no longer fails with `claude called its own tool`
- Harness: commands in a run get an empty stdin, so `ssh` without `-n`, `ffmpeg` and `rg` with no path no longer hang the run. In bash, a syntax error fails the run and keeps the shell, so the next run no longer says the environment was reset
- Harness: a call to a worker that is not connected says since when it is offline. The restart note no longer says that workers reconnect by themselves
- Harness: a job's end on an agent's old session is written as a note and does not step that session
- Harness: a worker scratch AGENTS.md that is the same as an earlier worker's shows as `same as worker <name>` at session start
- Harness: the system prompt says server, not harness, for the machine and program that run `mainplane-server`
- Apps: with `notify_on_stop`, an agent's maker gets a notice at every stop, not only the first, until it sets it to false. The notice says how a failed run ended
- Worker: on Linux, a worker that lacks `/dev/net/tun`, `CAP_NET_ADMIN` or `ip` names what is missing at start
- Tools: `<scratch>/js/video.js` turns a video into JPEG grids of frames for read, each tile labeled with its time. It downloads ffmpeg on first use
- Docs: `cdp.md` covers tabs in other browser profiles and says which calls take focus
- TUI: sessions load without media bodies, so a big session opens fast. A media line shows only its type
- Go API: `provider.Request` has optional `Delta` and `Created` callbacks for code that streams replies
- Catalog: Gemini Helium replaces Gemini 4 Hydrogen on google and openrouter. Muse Ember 1.1 replaces 1.0 as the openrouter default. openai adds GPT-6.3 Astra Persistent and audio input. Bedrock Ergo 1.0 has no effort setting. The anthropic default max_tokens is 64000

## v0.6.11

- Harness: a restart loop adds one restart note to a session, not one per start. The restart cache format changes, so the first start on this version reads every session file once
- Harness: the restart cache also keeps the agent files, so a start reads only those that changed
- Server: user-visible text and the journal log prefix say `server`, not `harness`, for the server (`harness:` log lines are now `server:`). "Harness" now means only the agent loop
- Server: a quick tunnel that cannot start (for example a 429 from trycloudflare) backs off from 5 s up to 10 min, instead of exiting the server. The reason is written to `tunnel-failed.txt`
- Web interface: Update Now runs in the background and shows how it went, so a slow link or a tunnel cut no longer fails it
- Web interface: dictation keeps listening until Stop, and the mic sits next to Send, as in Messages. When the microphone is denied, the mic hides and its note says where to turn it on
- Command line: `mainplane project new` makes a project, and `mainplane projects` lists them. `POST /projects` fills what the config leaves out from the model's preset
- Command line: `mainplane keys` lists the API keys with when each was made and last used
- Catalog: `MAINPLANE_CATALOG` (an https url or a file) replaces dl.mainplane.ai as the catalog source
- Catalog: adds MiniMax-M4-Highspeed. Drops OpenCode Go's Google provider (Gemini 4 Argon) and the deprecated Muse Spark 1.3 Contributor variant on meta and OpenCode Go (Muse Spark 1.3 itself stays)
- Providers: the openai envelope can run GPT-6.3 Astra's persistent reasoning mode. No preset lists it yet
- Mesh: a worker that rewrites the hosts file keeps its mode and owner, so a worker started under umask 077 no longer makes `/etc/hosts` unreadable
- Mesh: the hosts block leaves out a worker's short name when the machine already uses it, as its own host name or on another line
- Updates: a release's `SHA256SUMS` and its signature are fetched once per update, not twice. On Windows, the worker service restarts at once after an update
- Apps: a session key can read the design system at `/web/ds/` on the mesh
- Mesh: a node starts in about 0.1 s, not 3 s, on a host with IPv6 addresses but no IPv6 route
- Web interface: a page left open over an update gets the new home-screen manifest and icons, instead of a gray letter
- Providers: a ChatGPT sign-in with a Free plan says Free plans are not supported, instead of a bare `invalid_grant`
- Docs: the README, install scripts and docs are clearer for AI agents that set up Mainplane, with new docs for providers and for agents and apps

## v0.6.10

- Catalog: GPT-6.3 Astra replaces GPT-6.2 Astra on openai, chatgpt and openrouter. openai `gpt-6.2-astra:ultrafast` stays, since 6.3 has no Ultrafast tier
- Providers: the openai envelope (openai and chatgpt) sends MP3 and WAV audio as `input_audio`. The catalog does not list audio yet, so a session takes it only by setting `input` in its config
- Providers: a text tool result with bytes that are not UTF-8 goes as text, with those bytes shown as U+FFFD, instead of a "file not sent" stub
- Harness: agent stop and delete halt every session of the agent, not only the live one, so a job left by a rollover cannot step an old session
- Harness: a run, write or edit call with no worker argument says the argument is missing, instead of `unknown worker`
- Project app: a custom provider that does not list its models in time keeps its last list, so the models list no longer goes empty
- Install: `install.sh` and `install.ps1` run straight from the repo install the latest release, instead of failing with a 404
- Command line: `mainplane login` with a key whose harness the pointer does not know says so plainly, instead of a raw 404
- Agent prompt: facts about drive listings on macOS workers

## v0.6.9

- Harness: a start reads only the session files that changed since the last start, from a restart cache (`sessions.cache` next to `sessions/`). Before, a start read every session file twice, which took minutes on a large harness
- Releases: a download for an update fails only when no bytes arrive for a minute, so a slow link can finish
- Drives: the Linux drive server removes the `._` files that a Mac leaves on a drive when they hold only what macOS adds by itself. Each one made a Mac listing slower
- Web interface: glass where macOS, iOS and Messages have it (sidebar, menus, popovers, sheets, chat), and solid surfaces for tool calls and logs
- Project app: the conversation is read newest first and only as far back as it needs, so it loads faster
- Providers: Muse Ember 1.1 replaces 1.0 as the meta default
- npm and PyPI: the package pages show the full README and keywords

## v0.6.8

- Harness: a reply that a provider refuses for safety ends the session. The calls of that step still run and are recorded. A plain session then fails with an error. An agent continues in a new session, which is told that the last reply was refused
- Command line: `mainplane --version` and `mainplane -v` print the version
- Install: when the harness port is in use, `install.sh server` fails with the name and pid of the program that holds it, and says where to set another port
- macOS: `Mainplane.app` and its directories are readable by every user, also when the installing shell has `umask 077`
- Releases: a tag pushed again never replaces the files of a version that is already released
- Web interface: the composer has no band under it, and its field and + button use the new glass of the design system, matched to Messages. The update dot is a badge after the Update label and on the corner of the gear. On iPhone, the home-screen app no longer enlarges text, and the chat stays at its end after the app comes back
- Design system: a `glass` component for controls over content, plain CSS in every browser and a WebGPU shader inside `<mp-glass-host>`

## v0.6.7

- Web interface: a phone sheet let go follows the flick and does not bounce past its place. A long press marks no row and gives no haptic
- npm and PyPI: the package descriptions match the README

## v0.6.6

- Releases: `SHA256SUMS` carries a post-quantum ML-DSA-65 signature (`SHA256SUMS.mldsa.sig`), and binaries from this release on update only to a release with a valid one. Every earlier release has one too, so a worker can still move to an older version. The ed25519 `SHA256SUMS.sig` stays for a grace period, so older binaries can still update
- Install scripts: `install.sh` and `install.ps1` carry the release's hashes and check the binaries against them, instead of downloading `SHA256SUMS`. A copy from the GitHub release then catches a changed file on dl.mainplane.ai
- `install --no-admin`: removes the admin worker of this harness by the join token on disk, so it works when that worker is down or restarting. A worker of another harness is left alone. An unreadable token fails the install
- Clients: while the harness restarts, the web and terminal interfaces show "Mainplane server is restarting..." (or "No connection. Retrying..." when the device reaches nothing) and keep retrying, instead of a connection error
- Web interface: files dropped on a chat or project view attach to its composer. Phone sheets slide down to close and follow a pull down. Dictation says why it failed, can be stopped, and keeps text typed while listening. On desktop, chat bubbles and replies use up to 62% of the width
- Mesh: the admin worker reaches the relay on the harness's loopback listener instead of through the tunnel
- Project app: the orchestrator can rename its project with `PUT /name`
- Providers: audio and video count toward the 10 MB per request with PDFs (on Gemini, which takes them inline). A file past it goes as a text stub that names its type
- Catalog: adds Qwen4 35B-A3B (OpenRouter)
- Windows binaries and LICENSE: copyright Mainplane, Inc.

## v0.6.5

- macOS drives: Mac workers mount drives with `nocallback`, so the drive server never opens a callback connection to the Mac. A macOS kernel bug in those callback sockets panicked M6 Macs a few seconds after a new callback connection
- PDFs: the anthropic, claude-code and openai (Responses) envelopes take `application/pdf` and send a PDF as a document or file part, in a message or a tool result. Before, these models got its raw bytes as text. A PDF the envelope does not take, a PDF that would take the request's PDFs past 10 MB in total, or any other record the envelope does not take that is not UTF-8 text goes as a short text stub with its record id and size
- Configs: a preset's input types that the envelope does not take are dropped instead of refused. A config with no preset is still refused
- Catalog: adds GLM-5.4 (Z.ai, OpenRouter, OpenCode Go) and MiniMax-M4 (MiniMax, OpenRouter, OpenCode Go). GLM-5.3 and MiniMax-M3 stay

## v0.6.4

- Web interface on a phone: a chat opens on its last 50 records and loads earlier ones as you scroll up. Images are left out of the chat's reads (it never drew them), so a session full of screenshots opens fast. The records routes take `?before=n`, and `/sessions/{id}/records` takes `?tail=`
- Jobs: a job's message says how many lines its log tail cut, as a run's result does. Before, the cut was silent
- apply_patch: two Update File sections for one path apply in order. Before, only the last one was kept
- Agents: when an agent is deleted, the agents it made go to its maker, so a project's Stop and Delete still reach them
- orchestrate: a PUT of an agent's config fills what it leaves out from the model's preset, as a create does. Before, a PUT without `context_limit` was refused, and one without `input` gave the next session no media input
- Workers: a frame's header line is bounded at 1 MiB, and the harness waits at most a minute for a new connection's hello
- Catalog: adds Amazon Ergo 1.0 (OpenRouter, Bedrock) and StepFun Step-5 (OpenRouter, OpenCode Go). Drops Gemini 4 Carbon, whose price rose above Gemini 4 Neon's

## v0.6.3

- ChatGPT provider: a token refused with 401 before its saved expiry, as after a plan change, is refreshed once and the step is sent again. A refresh the sign-in endpoint refuses ends with: sign in again with `mainplane signin <provider>`, or /providers in the terminal app. Before, every step failed with `token_expired` until a new sign-in
- Claude Code provider: an image over the 5 MiB of base64 that `claude -p` takes is re-encoded under it. Before, `claude -p` refused it
- Windows workers without `pwsh`: the AGENTS.md listing at session start runs on Windows PowerShell (`powershell`)
- Web interface: the first chat load during a session rollover no longer skips a saved user message
- Web interface: a failed send puts its text back in the composer, ahead of a newer draft. Before, the newer draft replaced it
- Web interface on a phone: a kept project's chat out of view takes no room, so the chat or dashboard shown starts under the header. Several photos picked at once on iOS reach the composer. Before, none did
- Web interface: math renders on a page left open over a harness update, and inline math of one TeX command followed by a digit (`$\sim$0.4`) is math
- Dashboards: `mainplane.call("download", {file})` saves a file of the project's store. A dashboard shows its page again when a load works after a failed one

## v0.6.2

- Join tokens: `mainplane worker token <name>` makes a one-time join token bound to one worker name (`POST /workers/tokens`). The machine joins with `mainplane worker <token>` or `mainplane install <token>`. The token is spent at the join, and a spent one is refused like a wrong secret. A token for a name a worker already holds, online or offline, is refused at the join and spent too: `mainplane worker remove <name>` first. `mainplane worker token revoke <name>` (`DELETE /workers/tokens/{name}`) revokes one not yet spent. Before, the only way to stop a machine that had read the device code from joining more machines was `mainplane-server join cycle`, which changes the code for everyone
- Links: the config's links are the one rule of who sees whom on the mesh. Before, a drive also let its server and each worker that mounts it see each other. `PUT /drives/{name}` now adds the links a drive needs and lists them in its reply (`{"linked": [...]}`). A config saved by hand with a drive whose links are missing is refused at reload. At start the harness adds the missing links to the config file and logs them, so an older config keeps the same reachability. A link to `"*"` links a worker with every persistent worker
- Web interface: Settings > Devices lists the logged-in devices, one row per API key, with when each was added and last used, and revokes one (`GET /keys`, `DELETE /keys/{name}`). The key of this browser and the harness's `default` key cannot be revoked there
- Web interface: a settings gear replaces the Edit menu. A red dot on it and on the Update tab shows while an update waits
- Web interface: on a desktop, `/` shows the last project, not an empty page. A chat opened again is padded for its composer, so its end is no longer under it. A tall picture in a dashboard opens at full width and scrolls, at once and in one lightbox
- Install: `mainplane-server install` ends on the link that logs a browser in, with its QR code, and `In the terminal instead: mainplane`. With no terminal it prints the link and the worker lines. A worker install on a terminal says `This machine is worker <name>.` once it has joined. The README starts on the web interface
- Agents: a new context limit set with `PUT /agents/{id}/config` goes into the live session in place, and the model reads `Context limit changed to <n>.` at its next step. Before, the model kept the old limit
- Harness: a session whose config names a worker that left the harness or was removed goes on. The model reads that the worker is gone, a call to it fails at once, and a step after a restart no longer waits up to 5 minutes for it. A worker that is only offline is still `not connected`
- Sessions: a config record leaves a session's status as it was. Before, changing the workers of a failed session made it read as open
- macOS workers: a worker taken off a drive unmounts it first and forces it off when a normal unmount fails, then removes its Finder Favorite. A command stuck on a stale mount no longer stops the worker's drive rounds for good
- API: the new package `pkg/api` owns the HTTP API's paths and wire types. The CLI, the connector and the web interface (`api.gen.ts`) use it
- Catalog: the deprecated Mistral Medium 2604 preset is gone
- Docs: the README and `docs/privacy-and-security.md` say that Mainplane is its own harness, what a worker on your own computer can reach, how the network works, and which macOS permissions a worker uses (App Management only for agents that update or delete other apps)

## v0.6.1

- macOS workers run from `/Applications/Mainplane.app`, with `/usr/local/bin/mainplane` a link into it. Privacy settings and their prompts now show Mainplane with its icon, and the grants hold across updates. A worker moves into the app at its first start after this update. Each Mac must grant once again: until someone clicks Allow in that Mac's Network Volumes dialog, its drives wait. Accessibility and Screen Recording need a new grant too. The old "mainplane" rows can be removed. Releases add `mainplane-darwin-<arch>.app.zip`. A Mac worker in the app can still move to a release before v0.6.1, which has no app, as it does when it joins an older harness: it goes back to the bare binary
- Web interface: Settings has Workers and Devices tabs, after Providers. Workers lists the connected workers and has the one-line install of a new worker. Devices makes a login link and QR code for another device; the key is made only when you click Show Login Link. Before, both were only in onboarding
- Web interface: New project has the tabs of project settings: General, Workers and Apps, with the tab in the path (`/new/workers`). The apps that every orchestrator gets are no longer shown as locked boxes, and the Apps tab shows only when there is a choice. Stop All Agents (in a project's menu and in its settings) stops every agent of a project, after it removes their schedule timers and orchestrate watches, so only a new message wakes them (`POST /projects/{id}/stop`)
- Web interface in Firefox: the hairline under the tab bar (Dashboard, Chat and the tabs of settings sheets), between rows of file lists, tables and needs cards, and around menus and the model picker now shows. Firefox does not draw a box-shadow of 0.5 px, so they are borders now
- Web interface on a phone: Return in the composer is a new line, and only the send button sends. The page follows the visual viewport only while a field has focus, so the project list of a home-screen app scrolls again
- Tunnel: when Cloudflare drops the harness's quick tunnel, as it does after about 10 minutes offline, the harness gets a new one about a minute after the network is back. Before, it stayed on the dead URL until cloudflared was killed
- Harness: a prompt that shrinks after a cache miss, because the vendor rebuilt the thinking in it, no longer fails the session with "The provider cut the context" (seen on GPT-6.2 Sol and Claude Code Opus)
- Linux workers: the mesh rule comes back within milliseconds when systemd-networkd removes it. Before, the worker was off the mesh for up to 14 minutes after a networkd restart. The install keeps needrestart from restarting `mainplaned`, which killed every run and job after a library update
- Drives: Windows sees dot files (`.git`, `.env`) and can write them, a file made on Windows gets mode 644, not 744, and a drive with only SMB clients gets no NFS export. On macOS a drive shows the Mainplane icon in Finder, and the worker waits 30 s, not 5 s, before macOS marks a drive not responding, so a wake from sleep no longer shows "Server connections interrupted"
- Drives on macOS: the worker adds a Finder sidebar Favorite for each drive it mounts, for the user at the screen, so a drive is one click away in every Finder window and Open/Save dialog. It adds one once: a Favorite the user removes is not added again, and one the user already had is kept. When a drive leaves the worker's config, the Favorite the worker added goes too. It asks for no permission
- Harness: a worker update no longer logs "update failed:" with no reason when the worker's drives report right after it connects. The update worked; the harness took the drive report for the worker's answer
- macOS and Linux updates leave no `mainplane.old-<n>` beside the binary, and remove the ones earlier updates left
- macOS 12 workers work (runs and reads failed on `env -C`). install.sh on macOS older than 12 says that Mainplane needs macOS 12 or later
- Windows harness install: Dir and its children are owned by Administrators, and a link or junction under Dir is refused
- Terminal app: it works on the Linux text console (`TERM=linux`), with a theme and glyphs it can draw. Alt+P and Alt+N go to the previous and next session on every terminal
- Windows release binaries are EV-signed on stable tags only. `-rc` tags are signed with Artifact Signing
- README: the web interface and `mainplane web`, with a screenshot

## v0.6.0

- Agents: an agent is an id, a config and a list of apps over a chain of sessions, so it outlives a context limit. A message to an agent (`POST /agents/{id}/records`, `mainplane agent message`) lands on its live session, or on a new session when the live one should not go on: its config changed, it is at `context_limit`, or its prompt cache is cold and it is past the new `cold_limit`. A session that passes its limit mid-task hands off to the next one. The new session is told where the old session's log is on its workers. Agents are for connectors that outlive a context: a web UI, a chat channel, a scheduler. Eleven `/agents` routes, with `mainplane agents` and `mainplane agent new|info|message|retry|stop|delete|name|config|apps|instructions`. An agent's `usage` is the sum over its sessions, less any session deleted since
- Apps: something an agent calls from a worker. Every interpreter and job has `MAINPLANE_URL` and `MAINPLANE_KEY`, a key for that one session, which reaches only the apps of the agent whose live session it is. On a worker, `mainplane skill` lists the agent's apps and `mainplane app <app> <method> <path>` calls one, with no login. An app is a folder in `apps/` beside the config: a `skill.md` alone, or with an `app.json` that names a `url` the harness proxies to or a `run` command the harness runs and restarts. An app can take webhooks at `POST /webhooks/<name>/...`, and a `run` app can post to the agents that have it. `mainplane apps` shows each app's kind and status. The self-hosting guide has the `app.json` fields
- Secrets for apps: `mainplane secret set <name>` reads a value from stdin into `.secrets` on the harness. No route and no verb reads a value back. An app gets only the secrets its `app.json` lists, and a `run` app's environment has no provider key
- Built-in apps: `schedule` sets timers that message the agent later, once or on a cron, across sessions and harness restarts. `message` lets one agent message another by its id. `orchestrate` lets an agent create agents of its own and read, change and stop them with the `/agents` routes under `/apps/orchestrate`; an agent it creates gets no worker and no app that it lacks itself, and a `cold_limit` of 100000 unless its config sets one
- Sessions: record 1 of a state file has `via`, who made the session. A session of an agent says `agent:<id>`, and `GET /sessions?plain=1` leaves those out. `DELETE /sessions/{id}` answers 409 for an agent's live session
- Terminal app: the session list leaves out the sessions of agents. "Sessions of agents" in /settings shows them for that run of the app
- Local models: the new `docs/local-llms.md` says how to run a session on a model server of your own (Ollama, LM Studio, llama.cpp, vLLM). A provider with a url needs no key, and `mainplane provider <name> <shape> <url> [key]` adds a provider the catalog does not have. When a server past its context window cuts the prompt, as Ollama does, the step fails with an error that says so; before, the session went on with part of the conversation missing
- Terminal app: `/model` lists the models of a local server under Custom, after the catalog's models. The list comes from the server itself (`GET /providers/{name}/models`, for `openai-chat` providers the catalog does not have). A provider's new `context_limit` in the config is the context limit of sessions on its models, 30,000 when unset
- Web interface: the harness serves a web interface at its own URL. A browser's navigation gets the page; every other request gets the API as before. Log in with an API key, or with the link and QR code that the new `mainplane web` prints. The key is sent in a header, with no cookie and no CORS. `GET /` also returns the harness's `url`
- Projects: the web interface lists projects. A project is one orchestrator agent, the agents made under it, a status (`open`, `waiting`, `closed`) with a one-line note, and a dashboard. `POST /projects` creates the orchestrator and posts it a first message that gives it its role. The new built-in app `project` lets a project's agents set the status and write the dashboard's files; the interface shows the dashboard in a sandboxed frame with an origin of its own. A status set by the user leaves the orchestrator a note and does not wake it. See "Web interface and projects" in `docs/self-hosting.md`
- Agent instructions: an agent has `instructions`, text of at most 4 KiB that every session of the agent starts with, so its role survives a new session. Set them at create (`"instructions"` in the `POST /agents` body), with `PUT /agents/{id}/instructions` or `mainplane agent instructions <id>`, or in the web interface. A change makes no new session: the live session reads the new text at its next step. With the `orchestrate` app an agent sets the instructions of the agents it created, and its own
- Web interface: rebuilt on the design system, for phone and desktop. Phone: a Messages-style project list with search, pins and a bubble for a pinned project that needs you, a project header whose title menu holds Dashboard, Chat, Agents, Settings, Pin and Delete, sheets from the bottom, and swipes between list, dashboard and chat. Chat: grouped bubbles, tool calls folded into one "Ran N commands" line, a typing bubble while the agent works, a composer with files, photos, paste and dictation, and a draft kept per chat. The model picker lists connected models by provider with their effort. `GET /models` carries each model's provider and settings
- Design system: the new package `pkg/design` has the tokens (`tokens.json`, generated into CSS, Swift and Kotlin), base styles, fonts and 47 components. The harness serves it at `/web/ds/1/` (`mainplane.css`, `mainplane.js`, fonts), with a gallery of every component in light and dark at `/web/ds/1/` and each one's markup at `/web/ds/1/components/<name>.html`
- Dashboards: a dashboard is a web page that reaches its own project. Its frame keeps an origin of its own, so the interface's key stays out of reach, and its policy now allows inline code, https scripts, styles, fonts, images and media, fetch and WebSocket to https and wss, and links that open a new tab. `mainplane.call` writes and deletes the project's files (new `PUT` and `DELETE /projects/{id}/files/{name}`), sends messages with JSON data, lists the agents with their last records (new `?tail=n` on `GET /agents/{id}/records`) and opens a chat or a file; `mainplane.watch` hears which files changed. The starter dashboard is built on the design system and shows needs, a timeline and cards; the `project` skill says how to use it
- Web interface speed: opening or switching a project takes 1-2 round trips instead of 8-10 (165-325 ms instead of 1.2-1.9 s at a 151 ms round trip). A project already visited keeps its dashboard and chat loaded. A sent message shows at once, a chat follows its agent with one call, responses are gzipped, and the model list is cached, so the New project and settings sheets open in well under a second instead of 10 s
- Web interface: agent messages render markdown with an in-house renderer (no raw HTML), in place of markdown-it: tables, code blocks with their language and Copy, quotes, links, and math typeset by Temml, loaded only when math shows
- Building from source: `go generate ./pkg/web` before `go build` bundles the web interface (`task web`)
- Catalog: Gemini 4 Carbon on Google and OpenRouter. GPT-6.2 on OpenAI and the ChatGPT subscription. Gemini 4 Neon on Google and OpenRouter, in place of Gemini 3.8 Flash. Tencent Hy4. Each provider defaults to its smallest model that every plan can use. OpenRouter models priced by time of day are priced at their peak
- Windows workers: a `powershell` interpreter (Windows PowerShell 5.1) beside `pwsh`
- Built-in app `continue`: an agent hands off to its next session at a point it picks. `POST /apps/continue/` takes the handoff text, at most 16 KiB. When the turn ends, the harness starts the next session as it does at the context limit, with the handoff as its first message. Every project orchestrator has the app
- Projects: `GET /apps/project/conversation` gives any agent of a project the user's messages and the orchestrator's text in the turns the user opened, across the orchestrator's sessions: the newest 10,000 tokens as plain text, and `?before=` for older ones
- `orchestrate`: a create's `config` that leaves fields out takes `workers` from the caller, and `context_limit`, `tools`, `input` and `params` from the model's catalog preset. Before, a config without `context_limit` was refused, and one without `workers` got none
- Web interface: among the open projects, one whose agents are working sorts after one that stopped. The starter dashboard's timeline marks the first step that is not done, highlighted when it waits, in place of a pointer row before it. A needs card answers with Reply in the chat box under the dashboard; the inline reply field is gone
- Web interface settings: harness Settings (in the Edit menu) has General (network name, version, Log Out), Update (version, release notes, Update Now), Providers, Instructions and Privacy. A project's settings are tabs: General, Workers, Apps, Instructions, Appearance and Usage, with the tab in the path. Rename a project from its menu (`PUT /projects/{id}/name`; the orchestrator gets a note) and give it an avatar, one of 8 colors with a monogram of at most 2 characters (`PUT /projects/{id}/avatar`). Usage (`GET /projects/{id}/usage`) gives each session's cost at today's list price, or says it is on a subscription. `GET /settings` has `version.notes`, the changelog section of the latest release, and `GET /` has the network `name`
- Web interface: Settings > Providers lists the connected providers, adds one from the catalog with a key, a local server or a subscription sign-in (ChatGPT and Claude show their sign-in steps as an animation), shows each one's models, and disconnects it (`DELETE /providers/{name}`, which also deletes a sign-in's saved tokens). The catalog's providers are at `GET /catalog/providers` of the `project` app. A new browser opens with onboarding, the terminal app's quickstart in the web: log in, connect a provider, data sharing, workers, a login link and QR code for another device, and a shared drive. A browser on a harness that already has a provider skips it after the login. `/welcome` opens it again
- Web interface: on a phone it installs to the home screen (manifest, icons and theme colors, no service worker), and its new login page has Scan QR Code, which reads a `mainplane web` link with the camera. A login link opened in a tab already on the page now logs in. Chat loads older sessions as you scroll up, and the next session's "Session continued" line shows the handoff. A page left open across a harness update reloads itself; before, its dashboard showed a 404. A single 401, such as one during a harness restart, no longer logs the page out: it asks again 2 s later and logs out only if the key is refused again. In dark mode a dashboard no longer flashes white
- Web interface on a phone: the composer sits right on the keyboard, a touch on Send keeps the keyboard up, and a swipe down or a tap on the chat puts it away. A chat never scrolls sideways: inline code, long words and links wrap, and code blocks and tables scroll inside themselves
- Web interface: an .html file of a project's store opens as a page, in a sandboxed frame with no network, in place of its source text
- Web interface: photos are shrunk in the browser to a JPEG of at most 2000 px (a HEIC too, where the browser can read it), and a message goes as one post per part, so a message with several phone photos no longer fails with "request too big". `POST /agents/{id}/records?more=1` adds records without waking the agent, and the last part wakes it once. A post over the harness's 8 MiB limit gets 413 with the limit, and the harness logs it. A message that fails shows `Not sent` with the reason and goes back into the composer
- Harness: an update restart no longer fails the sessions it cuts. After a restart a session waits up to 5 minutes for its workers to reconnect, and gets a note that the harness restarted, with both versions after an update. A step cut by the shutdown leaves the session open, not failed, and a smaller prompt after an update is no longer taken for a prompt the provider cut
- Drives: a Linux drive server serves NFS on its mesh address only. rpcbind, rpc.statd and rpc.mountd no longer listen (rpcbind and statd are masked while the machine serves drives), and the harness opens no peerapi port. Before, they listened on every interface, which faces the internet on a server with no firewall
- macOS: release binaries are signed with the Mainplane, Inc. Developer ID and notarized by Apple. The signing identity changes this once, so macOS asks again for the permissions it gave the old one, such as Network Volumes, Screen Recording and Accessibility. After that they hold across releases
- Windows: release binaries are signed with the Mainplane, Inc. EV code signing certificate, so Windows names Mainplane, Inc. as the publisher, in place of a personal identity
- Releases are built with Go 1.27.4, which fixes GO-2026-6859 in net/http

## v0.5.13

- Claude subscription (`claude-code`): a Claude Fable 5.2 session no longer fails for good at about 177k tokens with "Prompt is too long". Claude Code took 200k as the window of a model newer than itself and refused the prompt with no request. It is now told 1M, so the session's context limit ends a session first. The error now says that the context is past the model's window and to use /continue, without the result subtype `success`
- Providers: Mistral AI on its own API (`mistral`), with Mistral Large 4, Medium 3.5 and Small 4. A ChatGPT plan that does not include a model now says to try another one with /model
- Catalog: Claude Fable 5.2 replaces Fable 5.1 on the Claude API, the Claude subscription, Bedrock and OpenRouter. Adds Muse Ember on OpenRouter, MiniMax M3.1 Flash on OpenRouter and OpenCode Go, and Kimi K3.1 on Bedrock
- Drives: the drive server gives Windows no SMB oplocks. Windows now sees changes made from other workers, and macOS writes no longer stall 28-68 s while Windows polls a file. Windows no longer caches drive files, so small reads are slower
- Terminal app: the cache mark is a diamond in the muted color, filled where the cache is certain and hollow where it is only likely. In the sidebar it sits after the context, at the row's right edge

## v0.5.12

- Prompt caching is owned by the harness, set per vendor from measurements: cache fields in session params are refused. Claude (anthropic, bedrock, OpenRouter) caches for 1 hour: replayed over a month of real sessions, it cost less than the 5-minute TTL. A third cache mark keeps the conversation cached after a step with many parallel tool calls. OpenRouter Claude, Qwen and Kimi K3 on Moonshot now cache. Meta steps no longer fail with "invalid character 'D'"
- Step records: the cache header has `ttl`, `anchor` (start or end), `likely` (vendors that evict by load), `upstream` (OpenRouter) and `miss` (Claude's miss reason). `usage.vendor` keeps the vendor's cache-write split. Session info has `cache: {until, likely}`
- Terminal app: a white dot before the context count, in the sidebar and the status line, while the session's prompt cache is warm. It blinks in the last minute, faster in the last 10 s. With room the status line says `cache active`, or `cache likely` on ChatGPT, xAI, Meta and Gemini
- Terminal app: `/fork` works while the session steps, and `/btw <question>` opens a fork with the question in its input while the original keeps working
- `prompt` in config.json: the policy lines of the system prompt (AGENTS.md conventions, bug reports, writing and coding guidelines), editable in /settings. No field gives each release's default; `[]` gives the mechanics only
- openai and chatgpt on OpenAI's own endpoint step over the Responses WebSocket, 10-24% faster per step. Only a step that continues the previous one on the same socket, with the same request fields, sends just the new input. Any other step sends the full input: the first on a socket, one after a failure, and one on a replaced socket

## v0.5.11

- Install options for a more private harness, documented in the new `docs/privacy-and-security.md`. `--no-admin` (Windows: `-NoAdmin`) does not make the harness machine the worker `admin`, so no agent can read the config and the provider keys; on an existing install it also removes the `admin` worker. Update from /settings then says to run `mainplane-server update` on the harness's machine. `--no-pointer` (`-NoPointer`) never contacts pointer.mainplane.ai: join lines and api keys carry the harness URL (`mp_join_<key>.<secret>@https://<host>`), and devices with them must join again when the URL changes. Flags given to a later install are added to the kept config, never taken away
- Harness: a session can be copied at its tip while calls are open. The copy keeps every result that already arrived, and each open call gets the result `session was forked before this call returned`
- Terminal app: a poll error, such as `context deadline exceeded` after the machine sleeps, leaves the status line once the poll recovers
- System prompt: bug reporting is stated as a capability the agent has, not a request

## v0.5.10

- Terminal app: `/model` in an open session continues it in the new session, with a `[continue session <id>]` message, as `/config` does; before, the new session started blank. `/effort` opens `/config`, as an alias
- Providers: on a Claude subscription (`claude-code`), a tool call the model names without the `mcp__` prefix, such as `mainplane__run`, runs as that tool; before, it failed the session's step
- Patch tool: a blank line between `*** End of File` and `*** End Patch` no longer fails a correct end-of-file hunk
- Releases publish the npm and PyPI packages from a GitHub-hosted runner, in a job of their own that can be rerun alone

## v0.5.9

- Self-hosting at your own URL: `install --url https://<host>` (Windows: `-Url`), `server quickstart --url`, or `mainplane-server url <url>` on an installed harness runs it behind your own reverse proxy, with no cloudflared and nothing from Cloudflare. The config's new `url` field keeps it; `tunnel` stays for Cloudflare tunnels, and a config with both is refused. The proxy must serve HTTPS on 443 with a certificate every device trusts and pass WebSocket upgrades; the self-hosting guide has Caddy, nginx and Tailscale serve examples. With its own URL the harness says within 20 s what is wrong: a name that does not resolve, an untrusted certificate, nothing answering, a 5xx from the proxy, or a proxy that refuses WebSocket
- A harness URL that fails says why: when the pointer answers but the harness URL does not, login, worker join and a saved login name the cause (DNS, certificate, a Cloudflare tunnel that is not connected, a 5xx from the proxy, nothing answering). "Is this machine offline?" shows only when the pointer itself cannot be reached
- Workers: `mainplane worker rename <name> <new>` (`PUT /workers/{name}/name`) renames a worker in place, with its keys and mesh address. On Linux without systemd, as in most containers, `mainplane install` stops before anything is written and says to run `mainplane worker` by hand
- Harness: a background job that loses contact (its worker drops, or the harness restarts) is a system record that opens nothing and comes with the next message; a job that exits still opens its session. A session's .log copies to workers run one at a time, so an older copy never lands last
- Providers: images are fit to each vendor's limits when the request is built, once per image from its own record, so an image the harness accepted can no longer break later requests. At a session's image limit, later images are replaced by a note to continue in a new session. The catalog adds GPT-6.1 Terra on OpenAI, OpenRouter and the ChatGPT subscription
- Terminal app: markdown tables render in a box, with cells wrapped in their columns and rows stacked when the terminal is narrow. Shift+Enter makes a new line in Windows consoles. Ctrl+K deletes to the end of the line and Ctrl+E goes to it on every OS (Continue and Workers stay on `/continue`, `/workers` and Ctrl+P). Cmd+Delete deletes to the start of the line in Ghostty, iTerm2 and kitty. A startup reply that conhost sends without its ESC is no longer typed into the input
- `npx mainplane` and `uvx mainplane` run the CLI: the npm and PyPI packages download the release binary for the machine and check it against the release's SHA256SUMS

## v0.5.8

- Quickstart: the update and data sharing questions cover the screen, one at a time, instead of dimming the step behind them. A new session with nothing chosen, on a harness with no earlier session, takes its provider's middle model, such as Claude Sonnet 5.5 or GPT-6.1 Sol, marked in the catalog's new `self-hosted-default` group; before, it took Claude Opus 5.5 or the provider's first model. With an earlier session, a new one still takes that session's model. The first message typed is now "Quickly explain to me how Mainplane works, what computers you have access to, and what you can do with ASCII diagrams"
- Terminal app: /workers on a new session's screen sets the workers it is made with. A sent home draft no longer comes back on every new session. A message sent from a new session is posted even if the screen leaves before the session is made
- Workers and drives: an offline worker keeps its name until it is removed. A node that takes a name over takes its address too, so mounts of a reinstalled drive server reach it. A macOS worker refuses to start while another worker's utun holds the mesh route, and says how to clear a drive macOS will not unmount. Workers bound reads, frame lengths and long output lines, and reap killed interpreters
- Harness: stop kills on every worker the session ever listed. Frame writes to a worker that stopped reading are bounded. A config or auth table is never read half written. Deleting one session twice at once no longer deadlocks. Data sharing keeps its offsets after a failed post
- Providers: claude-code claims the turn it resumes, so two forks of one context do not race. Malformed stream events return errors instead of panicking
- Onboarding: a stale login says so, downloads say they start, and the connector finds the harness again when a call fails at its tunnel URL. Releases ship THIRD_PARTY_NOTICES

## v0.5.7

- The terminal app asks to update when the harness is behind the latest release: "Mainplane vX is available. Update now?" Enter updates the harness, waits for it to come back, then updates the app and opens it again. Esc skips that release until a newer one. /settings still updates anytime, and offers only a newer release, never an older one
- `POST /settings` answers a failed update with 500, not 502, since a proxy answers 502 while the harness restarts

## v0.5.6

- Data sharing permission: the quickstart, after the providers step, and the terminal app, on first open, ask "Help improve Mainplane": allow the use of your sessions to improve Mainplane and train AI models. Nothing is shared until the user allows it. When allowed, the harness sends the session records written after that to data.mainplane.ai, with provider keys and common key formats in text bodies replaced. With DO_NOT_TRACK set, there is no question and nothing is sent. The quickstart's line about anonymous usage data is gone
- /settings in the terminal app shows the harness version, updates the harness to the latest release, and turns data sharing on or off. `GET /settings` and `POST /settings` do the same over the API. An update is installed by the admin worker, checked against the release signature as worker updates are, and restarts the harness
- Subscription sign-in in the terminal app opens its dialog at once. The dialog shows the URL, to select and copy, with words for a browser on another machine: visit the URL, log in, paste the address it sends you to. The paste field shows the shape of that address. A browser on the app's machine still opens and ends the sign-in by itself. The quickstart's /providers shows the list of commands above the input, as in a session

## v0.5.5

- run takes `background: true`: the code runs as a job in a new interpreter process on the worker, with no shared state and no timeout, and its output goes to `<scratch>/jobs/<call id>.log`. The result comes at once with the job's pid and log path. When the job ends, a message via `job` brings its exit code, run time and the tail of its log, and opens a closed session like any message. A lost connection or a harness restart posts a message that the job may still be running. Stop ends a session's jobs on the workers connected at the time
- run takes an optional `timeout` in seconds. The default stays 10 minutes
- Each message the model sees begins with a line `via <via>`, who sent it. Before, the model never saw it
- Stop works on a session that is not stepping: it kills the session's interpreter processes on its connected workers and writes a system record naming who stopped it. Delete stops the session first and waits for its step to end, and a session past its context limit kills its processes. In the terminal app, /stop on an idle session does the same
- Harness API for setup: `GET /` adds `network` (`starting`, `ready`, or why the tunnel last stopped the harness), `GET /join` gives the network name and device code, `POST /keys {"name"}` makes an api key (409 when the name is in use), and `GET /drives`, `PUT /drives/{name} {"server","workers"}` and `DELETE /drives/{name}` change drives as a config save does. `PUT` refuses a server that is not connected or cannot serve drives. `GET /workers` shows `drive_server: true` for a worker that can serve drives: Debian or Ubuntu, with no other NFS export and port 445 free
- Server quickstart: `curl -fsSL https://mainplane.ai/install | sh -s -- server quickstart` (and the Windows line) installs the harness and opens the terminal app on the server machine, as its operator, for a guided setup: a provider, then optionally workers, the app on another device and a shared drive for all workers, then a new session with a first message typed. Each step is the words and the keys under them: Enter continues, Esc goes back. The server machine's CLI, TUI and admin worker reach the harness over loopback, so the TUI opens before the tunnel is up
- Subscriptions: `chatgpt`, a ChatGPT plan through Sign in with ChatGPT, and `claude-code`, a Claude Pro/Max plan through Anthropic's own `claude` binary (self-hosted only). Picking either in /providers opens the browser to sign in, and the app says Connected when it is done, with no paste. With the browser on another machine, paste the address the browser ends on. `mainplane signin <provider>` does the same from the CLI
- Providers: the HTTP shapes take an optional `url`, the base url of the vendor's SDK. The catalog adds 8 labs, OpenCode Go (one key across four shapes) and fast variants such as `provider/model:fast` with their own price. The alibaba provider is gone; Qwen stays through OpenCode Go and OpenRouter. openai-chat keeps and replays the reasoning OpenRouter and OpenCode Go stream (`reasoning`, `reasoning_details`)
- Terminal app: /providers (alias /connect) lists providers in sections, subscriptions first. Keys show as typed. The empty new session screen shows a biplane behind the wordmark that turns toward the mouse, and the model and context limit under the input; the animation stops while the terminal is out of focus. The light theme only recolors
- Fixes: a worker puts its mesh route and rule back after systemd-networkd removes them, and never removes another worker's. On Windows, an update no longer fails with "Access is denied" while a TUI runs from an old binary. Uninstalling the harness removes the old binaries its updates left beside the worker's, also when the worker uninstalls itself with an older release
- The release gate runs on machines of its own. It wipes each one first, then installs the previous release with two providers and a session, updates it to the new one and checks that both and the session survive

## v0.5.4

- macOS binaries are signed with one certificate, so a privacy grant to /usr/local/bin/mainplane (Network Volumes, Screen Recording, Accessibility) survives updates. Before, each release asked again, and a drive's first file access hung until someone answered the Network Volumes dialog on the Mac's screen
- On macOS 26.6, every run, read and write on a worker was killed at once (`signal: killed`, `exit -1`): the worker dropped to the operator with `chroot -u`, and macOS kills a hardened runtime binary under chroot. It now drops with `sudo -n -u` inside `launchctl asuser`
- The terminal app restores the terminal after a crash or hang and offers the report to bugs.mainplane.ai. Cmd+C copies without typing c, Enter sends a paste, drafts survive switching sessions, and the sidebar shows context used. New slash commands: /fork, /rollback (/revert, /rewind), /rename, /model, /stop, /info (/debug, /id), /exit (/quit). A command typed before text in the input runs, and the text stays; /new, /continue, /model and /fork take it to the new session. Ctrl+C with a selection copies, also after an earlier copy, and a session opening from the sidebar no longer flashes the home screen
- Terminal app: /goto (/jump, /timeline) scrolls to a message you sent, /log saves the session's .log file to ~/.mainplane/logs and copies its path, /delete deletes the session after asking, /info lists this machine's network, and Ctrl+Z undoes an edit in the input; Ctrl+Y, or Ctrl+Shift+Z where the terminal reports it, redoes. On Windows, Ctrl+Z froze the app's input
- `DELETE /sessions/{id}` and `mainplane delete <id>` delete a session's file for good; a stepping session is refused
- The session id is `MAINPLANE_SESSION` in each interpreter process, not in the prompt, and the prompt cache key is record 1's id, so a copied session builds the same request
- A session from an incompatible harness version says so and points to /continue
- Providers have a free name and a `shape`, the API they speak, so one harness can have several of a shape, such as OpenRouter and a vLLM server both `openai-chat`. A provider with no shape, as in a v0.5.3 config, takes its name as its shape, so a v0.5.3 config still loads; OpenRouter's catalog id is `openrouter`. `GET /providers` returns each one's name, shape and url, and `PUT /providers/{name}` takes `{"shape","url","region","key"}`; `mainplane key` fills shape and url in from the catalog
- The catalog, at dl.mainplane.ai/catalog/v1.json, lists the providers and a preset per model: a full session config with prices, input types and effort levels, for connectors to offer
- `POST /sessions` takes `tools` (`default` or `patch`) and `preset`; the harness no longer picks the tool set from the model's name
- Terminal app on the catalog: /model lists the catalog's models of the connected providers, by provider; /providers (/connect) connects one with its key; /config sets effort or edits the next session's full config as JSON, and on an open session continues in a new one. A new session with nothing chosen takes its preset from the newest session, else Claude Opus 5.5, else the first connected model. Session cost comes from the catalog's prices by default, not LiteLLM's, or from the cost set in /config's JSON; an unknown model costs $0. The catalog is fetched at every start and kept in ~/.mainplane/catalog.json

## v0.5.3

- `mainplane` with no verb opens the terminal app: `mainplane <id>` a session, none the home screen, and no login the login screen. A sidebar lists the sessions with their state and an unread dot, `/` above the input lists the slash commands (/new, /sessions, /continue, /workers, /help), and Ctrl+P lists every key
- A session can have a name, a name record any connector can set with `PUT /sessions/{id}/name`; `GET /sessions` returns it
- The AGENTS.md scan at session start runs on every worker in parallel, and a drive is scanned on the worker that serves it
- On macOS, the worker runs operator code in the user's login session, so screencapture, open and osascript reach the screen
- A worker that logs out, as uninstall does, or expires is dropped from `mainplane workers` at once; before, the harness held its connection for minutes, since a node that logged out sends no FIN
- `mainplane install` on a worker the harness removed joins again as a new node under its own name; before, it said installed and stayed refused
- A machine that joins again with new keys, as after a move to another harness and back, takes back its name from its old node once that node has been offline for 3 minutes, in place of `<name>-2`
- A pwsh run sends its code as one line of base64, which pwsh decodes as UTF-8 and dot-sources as one script block, and its output is UTF-8. `-Command -` read the code in the OEM code page and line by line, so non-ASCII text was garbled, blank lines in here-strings were dropped, and an unclosed block waited until the run timed out. A parse error now fails the run at once
- The system prompt says that edit matches old text byte for byte, so CRLF line endings must be in it, and that the calls of one step run serially, in order
- The session line names the media input types, or none, and the system prompt says that an image outside them comes back as raw bytes that fill context
- A stop answers a call that never started `not run`, where it said `stopped, effect unknown`
- `mainplane-server tunnel <url> <token>` refuses an empty token. It wrote the config and restarted the harness, which then failed on cloudflared in a loop
- `mainplane-server install` and `mainplane-server tunnel` fail at once with the tunnel's own error, such as `api.trycloudflare.com` refusing, when the harness cannot start its tunnel. Before, they waited 3 minutes and then showed a DNS error for the previous install's URL, and the real error was only in the service's log
- `install.sh` and `install.ps1` try each download up to three times, so one bad read no longer fails the install
- The release gate removes the admin AGENTS.md its harness install wrote, after the uninstall, which keeps it as the user's
- `mainplane update` is gone: the CLI follows its harness's release, at `mainplane login` and, on a worker, with the service, and no one picks one. A CLI on another release than its harness says `run mainplane login <api key> to become its release`

## v0.5.2

A machine joins with a network name and a device code, `curl -fsSL https://mainplane.ai/install | sh -s -- sketchy-armadillo-431 K7QM-4ZTR`, short enough to type, in place of a join token. Workers joined before stay. Install the harness again to see its name and code: its join tokens, and their entries in the auth table, are no longer read.

- The first `mainplane-server install` gives the harness a random network name, claimed on `pointer.mainplane.ai`, and an 8-character device code, and both stay across installs. `connect a worker:` is now `connect a device:`
- `mainplane-server join` prints the lines; `join cycle` makes a new code, and workers that joined with the one before stay; `mainplane-server rename <name>` changes the name, and a name another harness holds is refused. `join new`, `join revoke`, `join list` and ephemeral join secrets are gone
- The code never travels: the machine and the harness run CPace with it at `POST /join`, and the harness answers with the join secret sealed under the key they share. Every try counts against the address's 30 a minute. The join secret derives from the code, so a cycled code refuses it and no table holds it
- `install.sh` and `install.ps1` take `<network> <device code>` and no longer take a join token. `mainplane install` and `mainplane worker` take the same two
- A node is ephemeral when it asks to be at registration, as a `tsnet` node with `Ephemeral` does, not by its secret. The offnet workflow takes `network` and `code`, and uninstalls at the end
- `mainplane-server install` prints the join and login lines as soon as the harness answers on this machine, then waits behind `initializing network`, which ends in `done`, for the tunnel and the CLI login. The lines name no URL, so a worker installed meanwhile joins once the tunnel is up. The install waited for the tunnel before it printed anything, about 20 seconds on a first install
- On Windows, a worker that has not left the mesh 20 seconds after a stop logs every goroutine's stack and stops anyway, and uninstall removes what it left. Its service could stay in StopPending until killed, after its harness went away, and `mainplane uninstall` failed with `mainplaned did not stop in 30s`
- `mainplane uninstall` on macOS and Linux removes the status socket a killed worker left

## v0.5.1

- `mainplane-server install` on Linux or macOS with no harness there before makes the auth table the operator's. It was root's, so the harness refused every key and the install's own login failed with `GET /: 401 api key refused`

## v0.5.0

The harness install also makes its machine a worker, `admin`, and the harness's directory is split: config, keys, auth table, nodes, mesh and tunnel stay in it, and sessions move to `sessions/` under it. The `admin` config field is gone. A harness from before keeps its files in the directory its `admin` field names (`admin/` by default), which this one does not read: to keep its key, workers and sessions, stop it, move the files in that directory into the config's directory and each `.state` file into `sessions/`, run `mainplane uninstall` if the machine is a worker, so it joins again as `admin`, then run the harness install line again.

- `mainplane-server install` makes the machine a worker named `admin` while the tunnel starts, with the `mainplane` the install line downloads beside `mainplane-server`, which the worker install places as the machine's one CLI (on Windows only in Program Files: `install.ps1 server` no longer puts a second one in `LOCALAPPDATA`). It joins with a join secret named `admin` that no token shows, new at each install that joins it; an install again on a machine that is already `admin` keeps it as it is. `admin` is reserved like `harness`: a machine named admin joins as `admin-2`, and `mainplane-server join new admin` is refused
- `mainplane install <join token>` on a machine already a worker of that harness says `this machine is already worker <name> of this mainplane-server`, exits 0 and keeps its join token, with no sudo or UAC prompt
- The worker install line needs no sudo, `curl -fsSL .../install.sh | sh -s -- <join token>`: `mainplane install` asks for it itself. The install no longer says when the operator can use sudo
- `install.sh` and `install.ps1` take an api key, `curl -fsSL https://mainplane.ai/install | sh -s -- mp_key_...`, and log this user's CLI in, as them, not root. A machine that has a CLI, a worker's, a harness's or one installed before, uses it and gets no second copy; with no argument the script says where it is. Else `install.sh` places it in `/usr/local/bin` with sudo, so it works under `| sh`, and `install.ps1` for the user in `LOCALAPPDATA`. Any other argument is a usage error
- The harness's directory belongs to the user who installs: on Linux and macOS the harness runs as them, not root, and on Windows they are on its access list beside SYSTEM and Administrators. `admin`, whose code runs as them, and they without sudo, read and edit the config and keys
- Linux and macOS: the operator, the user the harness and `admin` run code as, is the user who ran sudo, or root in a root shell with no sudo, as on a fresh VPS. `install.sh` needs no sudo when run as root
- `mainplane-server install` with no config keeps an installed `config.json` exactly as it is; `mainplane-server install <config.json>` replaces it
- `mainplane-server uninstall` removes `admin`, and the CLI with it, with the harness
- `mainplane-server install` prints a new api key named `default` beside the default join token, each under what it does (`connect a worker:`, `log in:`) in the `mainplane.ai/install` lines that use it, one for Linux and macOS and one for Windows, not the lines of its own version. The default keys from earlier installs stay valid until `mainplane-server key revoke default`, so a reinstall logs no connector out. The CLI on the harness's machine logs in with it, except after an install from a config file, which only prints it; no key is named after the hostname
- `mainplane login` to the harness it is logged in to says `already logged in to this mainplane-server`, and to another one that it switched; it refuses a key the harness does not take. Then the CLI becomes the harness's release when it is another
- `mainplane key <provider> <key>` saves a provider key in the harness config from any logged-in machine (`PUT /providers/{name}`); the harness serves the provider at once, so a `mainplane new` right after it finds it
- `POST /sessions` with a model the harness cannot serve says why: not `provider/model`, an unknown provider (with the supported list), or a provider with no key (with the `mainplane key` line to set it)
- The model sees time and context: the system prompt states the session's start time and context limit, and every tool result ends with `time 3m12s context 48210`, the time since session start and the prompt tokens of the step that made the call. Both are built from the file, so the same file builds the same request bytes
- The system prompt and `cdp.md` are shorter and clearer. The system prompt says what the time and context note on each tool result means, and that a cut read keeps its head
- A stop's error says who stopped the session, and a retry of a failed session under its context limit adds the message `Continue` from `retry`, so the model goes on instead of stopping
- The worker list starts with `Workers:`, and with `Workers (changed):` when it changes mid-session. The AGENTS.md scan starts with one line, and the session line is only the session id, start time and context limit
- `mainplane workers <id> <name>...` (`PUT /sessions/{id}/workers`) changes a session's workers: it appends a config record with the new list and `via`, and nothing else in the config changes. The next step lists the workers to the model as a change, so an agent that adds a worker uses it in the same session
- `mainplane-server install` writes `AGENTS.md` in `admin`'s scratch when none is there: that an agent with `admin` acts as a Mainplane admin, that the CLI there is logged in with a full key, how to change a session's workers, and where the harness config and logs are
- `mainplane chat` with no id follows the session updated last
- The Gemini provider is `google`, as in `google/gemini-...` model strings (models.dev, OpenRouter), in the config and in step records; its key still comes from `GEMINI_API_KEY` at install. A config that names `gemini` must name `google` instead, or the harness does not start
- Shorter output: the harness install no longer prints its URL, a quick tunnel warning or the config path, `mainplane status` no quick tunnel warning, `mainplane login` says `logged in`, and the uninstalls say only that they uninstalled
- `mainplane uninstall` logs the worker out of its harness as the worker stops, so the machine installed again joins under its own name, not `<name>-2`
- The harness checks cloudflared against its pinned sha256 at every start, not only at download, and downloads it again when it differs
- The worker install no longer warns that a worker on the harness's machine can read the harness secrets
- A session's `run` on `harness` says it is not a worker, and that the worker on the harness's machine is `admin`
- Drives: `"drives": {"proj": {"server": "linuxbox", "workers": ["admin", "laptop"]}, "sessions": {"workers": ["judge-1"]}}` in the harness config, applied within seconds of a save. A drive's server is a Linux worker, Debian or Ubuntu; `"*"` is every persistent worker, and an ephemeral one is named. `sessions` is the harness's `sessions/`, served by `admin` on a Linux harness, read-only, named workers only. A drive that cannot be served is an error in the harness log
- A drive's server serves it over NFSv4 from `/srv/mainplane/<name>`, each client by its mesh address, and every client acts as the server's operator, so what any worker writes is the operator's. NFSv4 only, with a lease and a grace of 20 s, so a dead client's locks go, and a restarted server takes new locks, after 20 s, not 90. The first drive installs `nfs-kernel-server`. It refuses a machine that already exports something over NFS or has a program on port 445, in `mainplane status` and the harness log
- A Linux worker mounts each of its drives at `/drives/<name>`, NFSv4 hard, its server's own from its disk. A server out of reach is waited for. Drives stay mounted across restarts and updates, and are unmounted when the worker leaves the drive or the mesh, or is uninstalled
- A Windows worker maps each of its drives over SMB3 in the operator's logon session, so it shows in Explorer under This PC as `<name> (W:)`: a letter of its own from `W:` down, kept across restarts, at `\\<server>--home.mainplane.net\<name>`. It signs in as `mp-<worker>`, one user per server, with a password the harness derives from its key and sends to both ends; `cmdkey` keeps it in the operator's credential manager. With the operator logged out, the drives wait, and so does a new drive until its server has the user. A drive with open files stays mapped and says so; leaving the mesh or uninstalling closes them
- A macOS worker mounts each of its drives at `/Volumes/<name>`, where Finder lists it as `<name>` on the server `<server>--home.mainplane.net`, NFSv4.0 hard, with no credential: what it writes is the server operator's, shown by uid, and the Mac's operator can write. Mounted as on Linux: waits for a server out of reach, stays across restarts, goes when the worker leaves the drive or the mesh, or is uninstalled. Finder and `xattr` leave `._` files on the drive, since the server keeps no extended attributes
- A drive's server also runs an smbd of its own, for Windows workers, `mainplane-smbd`, with its config, passwords and state in `/var/lib/mainplane/smb` and a nologin system user per Windows client. It listens on port 445 and the kernel lets in only the mesh; Samba's own `smbd` and `nmbd`, which the first drive installs with `samba`, stay off. Byte-range locks are fcntl locks and oplocks kernel leases, so Windows and Linux clients see each other's locks and writes; a Windows deny-write open does not stop a Linux writer. A Windows worker removed from a drive loses its connection to the share at once, open files with it. Serving no drive, leaving the mesh and uninstalling remove it all but the package
- A drive's server sees each worker that mounts it; two workers on one drive do not see each other for it
- `mainplane status`, `mainplane workers` and a session's worker list show each drive's path and state; the session's list marks a drive its worker serves. A session's config no longer lists drives
- Every interpreter has `GIT_CONFIG_*` set so git trusts repositories on a drive, whose files are the server operator's
- The system prompt says how to use drives: the path on each OS, appends under a lock or one file per message, fcntl locks, never flock, SQLite without WAL, names Windows can open, build output in scratch, listings that lag, waits while a server is away, and that the sessions drive is read-only. "Admin Drive" is gone from it
- Known: on a drive's server, `flock(1)` on the drive does not see other workers' locks (knfsd holds them as POSIX locks); fcntl locks do. On Windows a file made on another worker can read as missing for about 5 s
- Mesh: a worker lowers the MSS of every TCP SYN to and from its peers to 1140, and cuts a longer IPv6 packet into fragments of at most 1200 bytes for a peer that a full-size probe does not reach, so the mesh works on a path of only 1280 bytes (a VPN, WSL2 behind a Tailscale adapter), where full packets vanished and drives hung: Windows uploads (Windows ignores the MSS), UDP and ICMP too. The harness reassembles IPv6 fragments (fork `v1.102.4-mainplane.8`)
- Mesh: netcheck no longer logs `named node "harness" has no v4 address` and `no v6 address` every round, in the harness log and each worker's (fork `v1.102.4-mainplane.7`)
- Every worker has a `js` interpreter: a pinned Bun 1.4.2 in `<scratch>/js`, one process per session like the shells, with `cdp.js`, a Chrome DevTools Protocol client that logs every message, and `cdp.md`
- Providers: no headers or no body bytes for 300 s is an error, and so is a stream that ends before its last event; both are retried while no block is out. The error a stop appends tells the model to continue, where it said `stopped via <via>`
- Sessions: a post to `/sessions/{id}/records` may carry an `Idempotency-Key` header. A key the session already holds appends nothing and returns the `n` of that post

## v0.4.0

Workers no longer see each other by default: each sees only the harness. To let two reach each other, name them in the harness config: `"links": [["alexanders-mac-mini", "linuxbox"]]`.

- Links and provider keys in the harness config apply within seconds of a save; the rest of the config at the next start
- The harness installs with no provider key set; it says where to add one
- A worker installed on the harness's machine by an admin warns that it can read and modify the harness secrets
- A new worker asks the pointer again after 5s, then 10s, up to a minute, where it waited a minute: a worker installed right after its harness joins in seconds
- The CLI on a worker calls its harness over the mesh, off the tunnel, when the worker follows the harness it is logged in to. The harness serves the API on its mesh node at port 8080
- `mainplane status` on a worker whose harness does not answer says so, with its URL, and what to do if the harness was uninstalled or installed again
- The harness install prints a join token named `default`, good for any number of machines, and the lines that install a worker with it on Linux, macOS and Windows. Each install makes a new one; the one before joins no more machines. The name in `mainplane-server join new <name>` is the secret's, for revoke; a worker is named by its hostname
- Installs print less: no checksum lines, a spinner while the harness and its tunnel start, then a wordmark, the version, and what to do next
- Sessions: `context` in a create body and in the config record is `context_limit`, and `prompt` in session info is `context_used`. A session made before reads a limit of 0 and fails at its next step: start a new one
- Sessions: `params` in a create body sets vendor fields on every request, as a JSON merge patch in the vendor's own names: `{"output_config":{"effort":"high"}}` for Anthropic, `{"reasoning":{"effort":"high"}}` for OpenAI, `{"provider":{"order":["deepinfra"]}}` for OpenRouter. The vendor judges them. A field the harness builds from the session, such as `messages` or `tools`, fails the create. A copy keeps the params
- Providers send only the fields the harness builds from the session; every model setting comes from `params`. Anthropic and Bedrock no longer get a default `max_tokens` (`maxTokens`) or thinking, OpenAI no reasoning effort, Gemini no thinking config. Anthropic requires `max_tokens`, so a session without it fails at its first step with Anthropic's error. Example for Opus: `{"max_tokens":16384,"thinking":{"type":"adaptive"}}`; for Haiku 4.5: `{"max_tokens":16384}`
- Step records carry `sent`, when the request went out. The `cache` header keeps `marks` and has `ttl` only for Anthropic and Bedrock, whose lifetime the request fixes, counted from `sent`
- `mainplane status` starts with the harness the CLI is logged in to: its version and URL. The worker's own row says `harness unresponsive` where it said `map poll down`
- `mainplane status` on a machine with no worker says `this machine is not a worker`, and exits 0
- `mainplane login` says `logged in to mainplane-server at <url>`
- `mainplane workers` shows a worker's version only when it is not the harness's
- Windows: the UAC prompt names Mainplane Worker

## v0.3.0

Workers join a WireGuard mesh that the harness coordinates, and reach the harness over it. A v0.2.0 worker dials `/worker`, which is gone, so it cannot reach a v0.3.0 harness and cannot update itself: on each worker, `mainplane uninstall`, then install again with its join token. Tokens and the harness config carry over. See `docs/self-hosting.md`, "The mesh".

- Every worker gets an interface of its own (`mainplane0`, `Mainplane` on Windows, `utunN` on macOS), an address in `fd7c:9a2e:4b10::/48`, UDP port 41642, and a hosts block with `<name>` and `<name>--home.mainplane.net` for each peer. It runs beside Tailscale. The harness runs the coordinator and the relay behind its tunnel, and joins the mesh itself, in userspace, as `harness`
- The worker's control connection goes to `harness` port 7000 inside the mesh. The `/worker` WebSocket is gone. Workers need root (they did already as a service)
- Workers talk direct when their NATs allow, else through the relay in the harness, over the tunnel. `mainplane status` on a worker shows its name and address, its harness, and each peer's address and path: direct or relay
- Worker names are mesh names now: the hostname's first label in lower case, made unique (`alexanders-mac-mini`, `box-2`). Session configs must use them
- Your own workers see each other and the harness. `mainplane-server join new <name> ephemeral` makes a join secret whose workers see only the harness and leave the mesh 3 minutes after they go quiet
- `mainplane worker remove <name>` takes a worker off the mesh in seconds; it takes down its interface and hosts block. `join revoke` still only refuses new joins
- On Windows, `mainplane install` downloads `wintun.dll` 0.14.1 from wintun.net, checked against its sha256
- The `mainplane` binary grows from about 7 MB to about 18 MB, and `mainplane-server` from about 8 MB to about 23 MB: both carry Tailscale's network engine, from the fork `github.com/mainplane-ai/tailscale`

## v0.2.0

The harness needs no network setup: a Cloudflare tunnel is its only way in. Tokens, configs and workers from v0.1.x do not carry over. Uninstall the v0.1.x harness with its own `mainplane-server uninstall`, which on Windows also removes its port 7811 firewall rule, then install the harness and every worker again.

- `mainplane-server install` opens a Cloudflare quick tunnel: a temporary `https://*.trycloudflare.com` URL, no account, domain or inbound port. The harness listens on loopback only, and runs cloudflared, pinned and checked against its sha256, as a child. `host` and `--host` are gone
- Workers dial a WebSocket at `/worker` on the harness's one port; port 7811 and its Windows firewall rule are gone
- Tokens carry the harness key, not an address. Workers and the CLI find the harness through `pointer.mainplane.ai`, and the harness proves its key before a secret goes to it. A harness that moves keeps its tokens: workers and the CLI follow
- `mainplane-server tunnel <url> <cloudflared token>` moves the harness to a tunnel you made in Cloudflare, on your own domain; `mainplane-server tunnel quick` goes back. See `docs/self-hosting.md`, which also says what Cloudflare can read
- 30 refused api keys or join secrets a minute get a 429 that says when to try again

## v0.1.1

- One line makes a machine the harness: `curl -fsSL https://mainplane.ai/install | sh -s -- server [host]`, or on Windows `& ([scriptblock]::Create((irm https://mainplane.ai/install.ps1))) server [host]`. Run it without sudo; it asks for root or admin itself. It installs the CLI and `mainplane-server`, starts the harness with the provider keys set in the shell (`ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `GEMINI_API_KEY`, or `AWS_BEARER_TOKEN_BEDROCK` with `AWS_REGION`), logs the CLI in to it, and prints how to add a worker. Workers dial `host`, the machine's name by default
- `mainplane-server install` with no config writes the default one: workers on port 7811, connectors on 8080, sessions under the harness's own folder, and every provider whose key is set. `--host <name>` sets the name tokens carry. It issues an api key named after the machine and logs that machine's CLI in; installing again replaces that key. With no provider key set it stops and names the variables it looked for
- Install waits until the harness answers on its HTTP port, and fails with a pointer to its log when it does not
- `mainplane-server key` and `join` act on the installed harness and ask for root or admin themselves: `mainplane-server join new mac`. They no longer take a config path
- `mainplane workers` prints one line per worker: name, OS and architecture, interpreters, version, and connected or why it was refused
- `mainplane uninstall` removes the worker service, the CLI and the join token; `mainplane-server uninstall` removes the harness service, its binary and, on Windows, its firewall rule. Both ask for root or admin themselves. The harness's config, sessions and auth table stay, and so does each operator's `~/.mainplane`. On Windows a running binary moves to the temp folder and is deleted at the next reboot, and a folder left empty comes off PATH

## v0.1.0

The first release: a harness, workers that dial it, and a CLI.

- `mainplane-server up` runs the harness: sessions as append-only state files, fork and revert by copy, stop and retry, context limits, and five provider envelopes (Anthropic, OpenAI Responses, OpenAI Chat compatible, Gemini, Bedrock)
- `mainplane-server install <config.json>` runs the harness at every boot as root: systemd, a LaunchDaemon, or on Windows the service Mainplane Server as LocalSystem, restarted when it fails, with a firewall rule. `Get-Service mainplane-server` and services.msc show and control it; its log is `%ProgramData%\mainplane-server\mainplane-server.log`. It runs from a root-only copy of the config with provider values expanded, since a service has no user environment
- `mainplane-server update [version]` makes the installed harness another release, the latest stable by default, from the same signed `SHA256SUMS` workers use. It prints the changelog between the two versions and restarts the harness; workers follow at their next hello, so one command updates the fleet
- `mainplane-server key` and `join` issue api keys for connectors and join tokens for workers; the table holds only hashes. `join new` also prints the install command for each OS
- `curl -fsSL https://dl.mainplane.ai/<version>/install.sh | sudo sh -s -- <join token>` makes a Linux or macOS machine a worker: a root service at every boot (systemd, LaunchDaemon) that runs code and touches files only as the user who installed it. On Windows, `& ([scriptblock]::Create((irm https://dl.mainplane.ai/<version>/install.ps1))) <join token>` does the same after a UAC prompt: the service Mainplane Worker as LocalSystem, restarted when it ends, which runs code in the installing user's logon session (windows it opens show on their desktop) and fails with "operator X is not logged in on Y" while they are not. `Get-Service mainplaned` shows it; its log is `%ProgramData%\mainplane\mainplaned.log`. Without a token, both install only the CLI. `https://dl.mainplane.ai/install.sh` and `install.ps1` are the scripts of the latest stable release
- On Windows, `install.ps1` without a token puts `mainplane` on the user PATH; `mainplane install` and `mainplane-server install` put `C:\Program Files\mainplane` on the machine PATH
- `mainplane update [version]` makes the CLI the release of the harness it is logged into, or the latest stable when logged into none; any verb against a harness from another release says to run it
- Commands that need root or admin ask for it: `mainplane-server install` and `update`, and `mainplane install`, run themselves again under sudo, or behind the UAC prompt on Windows. Install expands provider variables in the shell that runs it, before elevating
- `mainplane login <api key>` and one CLI verb per harness route: `new`, `message`, `tail`, `chat`, `retry`, `stop`, `info`, `sessions`, `workers`, `providers`
- Every binary carries its release version (`mainplane version`, `mainplane-server version`). A worker from another release updates itself to the harness's, up or down, from a `SHA256SUMS` signed by the release key; `mainplane workers` lists a worker whose update failed, with the reason
- Windows binaries are Authenticode signed, publisher Alexander Yue, and carry their name and version (VERSIONINFO)
- Install says when the operator can use sudo: code on the worker runs as the operator, so it can then act as root
