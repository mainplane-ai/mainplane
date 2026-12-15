# Agents and apps

A session is one bounded context. An agent is a lasting identity over a chain
of sessions. An app is something an agent can call: a skill, and sometimes a
service behind it.

```
 agent   agents/<id>.json      sessions S1 -> S2 -> S3, the last one is live
 app     apps/<name>/          skill.md, optionally app.json
 secret  .secrets              names an app's app.json lists
```

These files are in the server directory, beside the config.

## Agents

An agent is an id, a config, a list of apps and a chain of sessions. A session
ends at its context limit. An agent does not.

A message to an agent lands on its live session. The server starts a new
session first when the live one should not go on:

- its config changed,
- it is at `context_limit`,
- its prompt cache is cold and it is past `cold_limit`.

The new session is told where the old session's log is.

```shell
echo '{"name":"triage","config":{"model":"anthropic/claude-fable-5-2","workers":[{"name":"linuxbox"}],
  "context_limit":250000,"cold_limit":100000},"apps":["schedule","message"]}' | mainplane agent new
mainplane agent message <id> "watch the deploy and tell me when it is done"
mainplane agents
```

`mainplane --help` lists the other agent verbs: `info`, `retry`, `stop`,
`delete`, `name`, `config`, `apps`, `instructions`.

### Instructions

An agent's instructions are text that every session of the agent starts with:
its role, and what it must know. At most 4 KiB.

```shell
mainplane agent instructions <id> < instructions.txt
```

The agent can change its own instructions with the `orchestrate` app.

Code: `pkg/harness/agent.go`, `pkg/harness/agents.go`.

## Apps

Each session of an agent has `MAINPLANE_URL` and `MAINPLANE_KEY` on its
workers. The key reaches only the apps in the agent's list. It stops working
when the agent moves to its next session.

On a worker:

- `mainplane skill` lists the agent's apps.
- `mainplane skill <app>` prints how to use one.
- `mainplane app <app> <method> <path> [body]` calls it.

Code: `pkg/apps/apps.go`.

### Built-in apps

| App | What it does |
|---|---|
| `schedule` | timers, once or on a cron, that message the agent later |
| `message` | one agent messages another by its id |
| `orchestrate` | an agent creates, reads and stops agents of its own |
| `continue` | an agent hands off to its next session when it chooses |
| `project` | the agent's project: status, dashboard files, and the user's conversation |

An agent made with `orchestrate` gets no worker or app that its maker
lacks.

Code: `pkg/apps/<name>/`.

### Custom apps

An app is a folder in `apps/` beside the config. `skill.md` is what the agent
reads. Its first line is `# <name>: <what it does>`.
`app.json` is optional, here with notes:

```
{
  "url": "https://api.example.com",          proxy /apps/<name>/... to it, or
  "run": ["bun", "server.js"],               run this and proxy to 127.0.0.1:$PORT
  "secrets": ["EXAMPLE_KEY"],                names in .secrets the app gets
  "headers": {"x-api-key": "$EXAMPLE_KEY"},  added to a url app's requests
  "entitlements": ["post", "list"],          what a run app may ask the server
  "webhooks": true                           POST /webhooks/<name>/... reaches it with no key
}
```

- With neither `url` nor `run`, the app is only its `skill.md`.
- The server sets `X-Mainplane-Agent` and `X-Mainplane-Session` on each call
  from agents. The app can trust them.
- A `run` app starts with the server and restarts when it exits. It keeps its
  state in `$DATA_DIR`. It gets no provider key and no other app's secret.
- With `post`, an app can message the agents that have it. With `list`, it can
  list them.
- No route installs an app. Add the folder on the server machine. A `run` app
  added while the server is up starts with `mainplane app start <name>`.

### Secrets

App secrets are in `.secrets` on the server. They never go to a worker.

- `mainplane secret set <name>` reads the value from stdin.
- `mainplane secrets` lists the names. No command reads a value.
- `mainplane apps` shows each app's status and any secrets it waits for.

Code: `pkg/apps/apps.go`, `pkg/apps/daemon.go`.
