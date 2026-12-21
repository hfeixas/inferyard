# Inferyard

One address for every model your machines are running.

You start a model on one machine, stop it on another, and then every tool that used it has to be told. Inferyard ends
that. A small agent on each machine finds the model servers already running there. Your tools connect to one gateway, ask
for a name like `coding`, and get whichever model you have pointed that name at.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/models-dark.png">
  <img src="docs/models-light.png" alt="The Models page: names such as coding and fast on the left, with a line from each to the model that answers for it on one of three machines">
</picture>

*A demo with pretend machines and figures: `go run ./dev/demo`.*

## What it does

- **Finds what is running.** TensorFold, vLLM, llama.cpp, Ollama, LM Studio, MLX, SGLang, inferd and others are known by
  name; anything else that serves an OpenAI-style model list is found too. There is nothing to register.
- **Checks before it offers.** A model is offered once it has answered a small real request, or is plainly busy answering
  others. A proxy that goes by one model's name while another answers is shown for what it is.
- **Keeps your names steady.** Point `coding` at a model, and at others to fall back on. Change it in one place. When two
  machines run the same model under different names, it offers to put both behind yours.
- **Picks a model for you, if you like.** Ask for `auto`, and code goes to a model for code, small jobs to the quickest,
  pictures to one that can see, and a long prompt only to a model it fits. Fixed rules decide, in under a millisecond.
  You can choose the model for each kind of work, and each choice says why it was made. A cloud is never picked for you.
- **Speaks each tool's format.** Claude Code's (Messages) and Codex's (Responses) work with any server that has OpenAI's chat
  format, streaming and tool calls included.
- **Reaches servers that only listen locally.** Agents dial out to the gateway, so a server on `127.0.0.1` stays there and
  no port is opened on its machine. A server's own API key stays on its machine as well.
- **Made for coding agents.** A conversation goes back to the server that has it cached. A request can sit in a queue or
  read a long prompt for as long as it needs, because the gateway keeps the connection alive.
- **Counts, and doesn't listen.** Tokens, cache use and speed are kept for each request. What was said is not.
- **Notices when a model stops answering.** One that fails, or takes a request and then says nothing for far longer than
  its prompt should need, is left alone, and requests go to the next choice. It is tested, never while it is busy, and
  used again by itself once it answers. A long prompt is never cut off: another server is asked beside it, and the first
  to answer is used.

It never starts, stops or changes a model server.

## Start

There is nothing else to install: no database, no runtime. On each machine, Linux or Mac:

```sh
mkdir -p ~/.local/bin && curl -fsSL https://github.com/hfeixas/inferyard/releases/latest/download/inferyard-$(uname -sm | tr " " -).tar.gz | tar -xz -C ~/.local/bin inferyard
```

Or, with Go: `go install github.com/hfeixas/inferyard@latest`.

On the machine your tools will connect to:

```sh
~/.local/bin/inferyard install gateway --listen 0.0.0.0:4141
```

It prints an admin key, for the web page, and a join key, for machines. On each machine that runs models, including the
gateway's own if it does, save the join key in a file and start the agent:

```sh
~/.local/bin/inferyard install agent --gateway http://GATEWAY:4141 --token-file ~/.inferyard-join
```

Then open the gateway's page. On its own machine, `inferyard open` does that and signs you in. **Connect** makes a key for each tool and shows the settings for Claude Code, opencode,
Codex, Python and curl. It tells you when the tool's first request gets through, or what is wrong if it doesn't.

`install` runs the program in the background, with launchd on a Mac and systemd on Linux. Leave the word out to run it in
the terminal, or `install --print` to see the service file first. `inferyard scan` shows what is running on a machine and
changes nothing.

**What the agent costs:** under half a percent of one core and about 25 MB. It sees a new model server within a few seconds, and
a stopped one too. Programs that aren't model servers are asked once or twice, and then left alone.

**A server with an API key** is shown as needing it. Save the key in a file on that machine and add
`--server-key PORT=FILE` to the agent.

## Who can do what

**Keep it on a network you trust.** The gateway speaks plain HTTP. Put it on a private network or VPN, or behind a proxy
that adds HTTPS.

| Key | What it allows |
|---|---|
| Admin | Everything on the web page: names, keys, and which servers are offered |
| A tool's key | Asking for any offered model, and reading what is running and everyone's usage counts |
| Join | Adding a machine. Requests can then be sent to that machine, prompts included, so treat it like a password |

The gateway stores only a hash of each key. If one gets out, remove it on the Connect page, or make a new join key on the
Machines page. An agent passes on only requests to a model, and only to servers it found itself; the gateway can't use it to
reach anything else on the machine.

## Asking for a model

| Ask for | You get |
|---|---|
| `coding` | The name you made, and the first model in its list that can answer |
| `claude-*`, made as a name | Any model that starts that way, so a tool with fixed model names works too |
| `DeepSeek-V4.1-Flash` | That model, on the least busy machine that has it |
| `spark-01/DeepSeek-V4.1-Flash` | That model on that machine |

Send `X-Inferyard-Not: MODEL, MODEL` to have any model but those, for a second opinion that isn't the first one again. The
same model under another name or quantisation counts as the same, as far as its name tells. When nothing else can answer,
the request is refused and says so.

If a server fails before it has begun to answer, the next one is tried. Once an answer has begun it is never restarted.

## For other programs

Any key made on the Connect page can read these, so another program can plan its work around what is running:

| Address | What it gives |
|---|---|
| `GET /api/fleet` | Machines, servers, models, free slots, requests waiting, measured speeds, and whether a model has been seen using tools |
| `GET /api/events` | A stream that says when any of that changes, and when each request ends |
| `GET /api/usage?hours=24` | Tokens, cache use, failures and speed, by model, client, run, task and agent |

Send `X-Inferyard-Run`, `X-Inferyard-Task` or `X-Inferyard-Agent` with a request to have it counted under them, and add
`run=` or `task=` to the usage address to see only those. Each answer names its model and machine in `X-Inferyard-Model`
and `X-Inferyard-Machine`.
An answer to `auto` also has `X-Inferyard-Why`, such as `code: it brings a coding tool, Bash`. To say the kind of work yourself,
ask for `auto:code`, `auto:reasoning`, `auto:vision`, `auto:quick` or `auto:chat`.

## Not yet

- A tool that speaks OpenAI's chat format can't use a server that only has Claude's.
- Tools that run at OpenAI or Anthropic, such as their web search, are left out of requests to your own models.
- Windows.

## Licence

Apache 2.0. The typeface is [Overpass](https://github.com/RedHatOfficial/Overpass), under the SIL Open Font License.
