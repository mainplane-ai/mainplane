# Providers

A provider is the model API that the server calls. Mainplane needs at least
one. This document lists the providers and the easiest way to connect each.

| Kind | Providers | Connect with |
|---|---|---|
| Subscriptions | Claude, ChatGPT, X Subscription (Grok), OpenCode Go | `mainplane signin` or a key |
| API keys | Anthropic, OpenAI, Google, Amazon Bedrock, OpenRouter, and more | a key |
| Your own model server | Ollama, vLLM, LM Studio, llama.cpp | a URL |
| LLM gateway | A company's LiteLLM or a similar proxy | a URL and a key |

A subscription is usually the best value. An API key is the fastest start.

Connect from any logged-in machine with the CLI, or in the web UI under
Settings > Providers.

Code: `pkg/provider/`, `pkg/catalog/build/source.json`.

## API keys

### Keys in the shell during install

The server install saves the keys set in its shell. Using these keys is the
intended path.

| Variable | Provider |
|---|---|
| `ANTHROPIC_API_KEY` | `anthropic` |
| `OPENAI_API_KEY` | `openai` |
| `GEMINI_API_KEY` | `google` |
| `AWS_BEARER_TOKEN_BEDROCK` and `AWS_REGION` | `bedrock` |
| `OPENROUTER_API_KEY` | `openrouter` |

Code: `envProviders` in `pkg/server/install.go`.

### Add a key later

```shell
mainplane key anthropic sk-ant-...
```

The server saves the key and uses it at once. Other catalog providers take a
key the same way: `meta`, `xai`, `deepseek`, `moonshot`, `zai`, `minimax`,
`xiaomi`, `mistral`.

## Subscriptions

### Claude subscription

1. Run `mainplane signin claude-code`.
2. Open the printed URL in a browser and sign in with the claude.ai account.
   This step sometimes needs the user, because the sign-in sometimes has a
   captcha.
3. The page then shows a code. Paste it into `mainplane signin`.

It is recommended to turn off extra usage on the Claude account, so a step the
plan does not cover fails instead of billing.

The server runs a pinned Claude Code release with your login. Use it only on a
server you host for yourself.

Code: `pkg/provider/claudecode.go`.

### ChatGPT subscription

1. Run `mainplane signin chatgpt`.
2. Open the printed URL in a browser, sign in to ChatGPT and allow the access.
3. The browser lands on a 127.0.0.1 page that does not load. Paste its address
   back into `mainplane signin`.

This uses OpenAI's Sign in with ChatGPT for open-source apps. The server keeps
the tokens and refreshes them.
Free ChatGPT plans are not supported.

Code: `pkg/provider/chatgpt.go`.

### X Subscription (Grok)

1. Run `mainplane signin xai-oauth`.
2. Open the printed link, sign in with the X or Grok account that has the plan,
   and confirm the code. `mainplane signin` ends by itself.

Requests use the plan's weekly usage pool, which Grok chat and Grok Build
share. SpaceXSI (xAI) sets which plans and tiers include API use. A plan that
does not include it fails with xAI's error. This uses the same sign-in that xAI offers
to open-source agents. Mainplane is not an xAI partner, and xAI can change or
end this access. Use it only with your own account on a server you host for
yourself. Your use is subject to the X Subscription terms and the SpaceXSI
Acceptable Use Policy.

Code: `pkg/provider/xaioauth.go`.
### OpenCode Go

```shell
mainplane key opencode-go <key>
```

One key serves all OpenCode Go models.

## Your own model server

Any server that speaks OpenAI Chat Completions works. It takes no key.

```shell
mainplane provider ollama openai-chat http://gpu-box:11434/v1
```

See [Local LLMs](local-llms.md).

## Custom providers

A provider in the config has a free name and a `shape`, the API it speaks:

| Shape | API |
|---|---|
| `anthropic` | Anthropic Messages |
| `openai` | OpenAI Responses |
| `openai-chat` | OpenAI Chat Completions |
| `google` | Gemini |
| `bedrock` | Amazon Bedrock |

`url` is the base URL the vendor's SDK takes. No `url` means the vendor's own.

```
"providers": {
  "openrouter": {"shape": "openai-chat", "url": "https://openrouter.ai/api/v1", "key": "sk-or-..."}
}
```

`mainplane provider <name> <shape> <url> [key]` adds one from the CLI.

## LLM gateways

A gateway is a server between Mainplane and the model vendors. It holds the
vendor keys and gives its users a URL and a key of its own. To Mainplane it is
a custom provider. Mainplane contains no gateway code and installs none.

One gateway can be several providers, one for each shape it speaks. Tested with
LiteLLM 1.114.2, with Claude, GPT and Gemini models behind it:

| Shape | URL | Behavior |
|---|---|---|
| `anthropic` | `https://gateway.example.com` | Claude, GPT and Gemini work. The API requires `max_tokens` in a session's `params`. Claude reasoning is kept between steps |
| `openai` | `https://gateway.example.com/v1` | GPT works and keeps its reasoning. Gemini works. Claude works, but nothing is cached |
| `openai-chat` | `https://gateway.example.com/v1` | Claude and Gemini work. Claude reasoning is not kept. GPT-6.2 Sol works only in a session whose `params` set `reasoning_effort`, and its reasoning is not kept |

- LiteLLM 1.114.2 refuses the `prompt_cache_key` field, which `openai` and
  `openai-chat` send, for Claude and Gemini, unless its config has
  `drop_params: true`. The `anthropic` shape does not send the field.
- Claude caches only what a request marks. Mainplane sends the marks when the
  model name contains `claude`. Under another name, such as `team-smart`, each
  step pays the full input price.
- The web UI and the terminal app list the models of an `openai-chat` provider.
  A session on one of them has no `params`, no image input, and the provider's
  `context_limit`, or 30,000 tokens. The CLI sets all three:

  ```shell
  echo '{"model":"gateway/claude-haiku-5-5","context_limit":200000,"input":["image/png","image/jpeg"],"params":{"max_tokens":32000},"workers":[{"name":"admin"}]}' | mainplane new
  ```

- The catalog has no price for a gateway's models, so their cost is not counted.

Code: the `Provider` type in `pkg/server/server.go`.
