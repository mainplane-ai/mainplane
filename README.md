<picture>
  <source media="(max-width: 700px), (hover: none) and (pointer: coarse)" srcset="https://raw.githubusercontent.com/mainplane-ai/github-media/main/hero-mobile-v2.svg">
  <img src="https://raw.githubusercontent.com/mainplane-ai/github-media/main/hero-desktop-320-v2.svg" alt="Mainplane, with the biplane flying over the clouds" width="960">
</picture>

<h3 align="center">Bots that run on your own machines</h3>

<p align="center">Mainplane is an open source agent harness and multi-machine workspace. Bring your own Claude, Codex, or OpenCode Go subscriptions, your own machines, and create bots that work for you. Message them from your terminal, browser, or phone; everything syncs.</p>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/mainplane-ai/github-media/main/readme-hero-v2-dark.svg">
  <img src="https://raw.githubusercontent.com/mainplane-ai/github-media/main/readme-hero-v2-light.svg" alt="Hero image: Web UI screenshot with a phone overlapping on the right." width="960">
</picture>

# Get started

```shell
# Linux, macOS
curl -fsSL https://mainplane.ai/install | sh -s -- server

# Windows
& ([scriptblock]::Create((irm https://mainplane.ai/install.ps1))) server
```

The install prints a link and a QR code to the web interface. Prefer the terminal? Run `mainplane`.

Read more in [Self-hosting](docs/self-hosting.md) and [Privacy and security](docs/privacy-and-security.md).

<details>
<summary>How can I install Mainplane if I am an AI agent?</summary>

```
Here are the steps for setting up Mainplane:
1. Identify the correct roles for the machines you control. One Mainplane server: this runs the mesh network, holds agent state and secrets. The server is lightweight; it is the control plane. Best if on an always-on machine, can host shared file drives if Linux. Commonly: Hetzner VPS, Mac mini, $200 refurbished OptiPlex Micro with Ubuntu Server.  Many Mainplane workers: agents run terminal commands on them. Any machine where a coding agent already runs, or that an agent can ssh to, is already trusted with agents, so it makes sense as a worker. The server is also a worker by default (unless --no-admin is used in install), so a Mainplane agent with the admin worker can manage the server machine. This step is complete when you know which machine should be the server and which should be the workers.

2. Run the install command on the server machine. Understand whether you have sudo to know if this step requires user assistance. It asks for sudo on Linux/macOS, UAC on Windows. Run as normal user, not with sudo. As root (common on a fresh VPS), it needs no sudo. Keep the default tunnel unless the user asks for local-only. On success it prints a web UI link (with the key) and worker install commands for each OS. This step is complete when you see these.

3. Run the printed worker install command on each worker machine. The worker install also asks for sudo or UAC. On success it prints the installed version. The machine will join in under one minute, and will appear when `mainplane workers` is run on the server machine.

4. Connect a provider. Mainplane is not set up without a provider connected. Fastest method: API keys in the server's environment during install are used automatically like other harnesses. Best value: a coding subscription, see mainplane.ai/docs/providers.

5. Optional: If user wishes to use Mainplane directly: Display web UI via the link from step 2 in the user's browser, or the TUI via running `mainplane` in a terminal. Or return the full link (with key) to the user to open in their own browser or phone. Either way, put the full link in your final answer. The user needs it to use Mainplane.

6. Optional: drive Mainplane agents yourself from the CLI and delegate whole projects to them; see `mainplane --help`.
```
</details>

# Features

### Project view

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/mainplane-ai/github-media/main/readme-project-v2-dark.svg">
  <img src="https://raw.githubusercontent.com/mainplane-ai/github-media/main/readme-project-v2-light.svg" alt="Project view: Sidebar + project dashboard, zoomed in." width="960">
</picture>

- Organize your work into projects. One main bot maintains a dashboard to keep you in the loop and only notify you when needed.

### Orchestrate agents

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/mainplane-ai/github-media/main/readme-orchestrate-dark.svg">
  <img src="https://raw.githubusercontent.com/mainplane-ai/github-media/main/readme-orchestrate-light.svg" alt="Diagram: orchestrate: One orchestrator bot wired to a fleet of subagents." width="960">
</picture>

- Hand off a whole project to a bot. It splits up the work and orchestrates subagents to get it done.

### Phone handoff

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/mainplane-ai/github-media/main/readme-phone-v2-dark.svg">
  <img src="https://raw.githubusercontent.com/mainplane-ai/github-media/main/readme-phone-v2-light.svg" alt="4 phone screenshots: Chats, agents, dashboards." width="960">
</picture>

- Access your projects, agents, and dashboards from your phone with full functionality.

### Remote control

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/mainplane-ai/github-media/main/readme-remote-dark.svg">
  <img src="https://raw.githubusercontent.com/mainplane-ai/github-media/main/readme-remote-light.svg" alt="Diagram: remote control: Phone -&gt; server -&gt; laptop, desktop, rack." width="960">
</picture>

- Connect any Mac, Windows, or Linux machine as a worker. Your agents can use it and keep working when your laptop closes. Each one feels local, no Tailscale required.

### Shared memory & files

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/mainplane-ai/github-media/main/readme-drive-dark.svg">
  <img src="https://raw.githubusercontent.com/mainplane-ai/github-media/main/readme-drive-light.svg" alt="Diagram: shared drive: Finder and File Explorer on one shared drive." width="960">
</picture>

- All agents share unified memory and files across machines. Host the remote file system on a connected Linux server and mount it on Mac, Linux, or Windows.

### Terminal UI

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/mainplane-ai/github-media/main/readme-tui-dark.svg">
  <img src="https://raw.githubusercontent.com/mainplane-ai/github-media/main/readme-tui-light.svg" alt="The Mainplane TUI: a sidebar of sessions on different models, and an agent at work" width="960">
</picture>

- Use Mainplane in the terminal for fine-grained control over agent sessions, like in Claude Code, Codex, or OpenCode.

# FAQ

<details>
<summary>Which subscriptions work?</summary>

A Claude plan (through Claude Code), a ChatGPT plan (the one Codex uses), and OpenCode Go work through regular usage limits. API keys work too.
</details>

<details>
<summary>Does my data leave my machines?</summary>

Your sessions, files, and keys stay on your machines. External LLM providers will see your requests. By default the web link sends data through a Cloudflare quick tunnel; you can use your own URL to avoid this. Sharing data to improve Mainplane is optional, and off by default.
</details>

<details>
<summary>Do I need Tailscale?</summary>

No. Mainplane has its own private network built in. It links your machines with WireGuard, directly when it can.
</details>

<details>
<summary>How is it different from Hermes, Claude Code, or Codex?</summary>

Claude Code and Codex are coding agents in one terminal on one machine. Mainplane is a harness for many agents across all your machines, with projects, dashboards, and phone access. It can use your Claude or ChatGPT plan to run them.
</details>

<details>
<summary>How is it different from T3 Code or Orca?</summary>

T3 Code and Orca are apps that run other coding agents, such as Claude Code and Codex, side by side. Mainplane comes with its own agent harness. In T3 Code and Orca each agent works only on the machine it runs on; a Mainplane agent can work across all your connected machines and with shared files. All three let you bring your own subscriptions.
</details>

<details>
<summary>How is it different from Grok Bot or Dots?</summary>

Grok Bot and Dots are hosted services: each bot works on its own cloud computer with that company's models. Mainplane is open source, runs on machines you own, and lets you choose the model from a Claude, ChatGPT, or OpenCode Go plan, an API key, or a local model. Mainplane agents can use any machine you connect.
</details>

<details>
<summary>Is it free?</summary>

Yes. Mainplane is open source under the MIT license, and you host it yourself. You pay only for your model subscription or API use.
</details>

<details>
<summary>Do I need more than one machine?</summary>

No. Everything can run on one computer. Add more machines as you want them.
</details>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/mainplane-ai/github-media/main/footer-still-dark.svg">
  <img src="https://raw.githubusercontent.com/mainplane-ai/github-media/main/footer-still-light.svg" alt="A billboard turns through what Mainplane agents do, while the biplane tows a banner: Now you're flying!" width="960">
</picture>
