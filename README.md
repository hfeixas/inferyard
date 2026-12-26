# Inferyard

One address for every model your machines are running.

[Try the interactive demo](https://inferyard.dev/demo.html) · [Watch the walkthrough](https://inferyard.dev/media/inferyard-tour.mp4) · [Quick start](https://inferyard.dev/docs.html)

You start a model on one machine, stop it on another, and then every client that used it has to be told. Inferyard ends
that. A small agent on each machine finds the model servers already running there. Your clients connect to one gateway, ask
for a name like `coding`, and get whichever model you have pointed that name at.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/models-dark.png">
  <img src="docs/models-light.png" alt="The Models page: names such as coding and fast on the left, the models running on each machine on the right, and a line from each name to the model that answers it, with a dotted one to its fallback">
</picture>

*A demo with pretend machines and figures: `go run ./dev/demo`.*

## What it does

- **Finds what is running.** It knows [35 engines](#engines) by name, vLLM, llama.cpp, Ollama, LM Studio, MLX and SGLang
  among them, and anything else that serves an OpenAI-style model list is found too. There is nothing to register.
- **Checks before it offers.** A model is offered once it has answered a small real request, or is plainly busy answering
  others. A proxy that goes by one model's name while another answers is shown for what it is.
- **Takes clouds too.** Paste a key for OpenAI, Anthropic, OpenRouter, Google Gemini or [another cloud](#clouds), and its models
  stand beside your own: as a fallback behind a name, or asked for directly. Every client can use every one of them, whatever
  format each speaks.
- **Knows which cloud models are yours.** A cloud lists everything it sells. Azure lists hundreds of models, and answers
  only for the ones you have set up. Inferyard finds out which those are, without paying for an answer, and offers only
  them. A cloud is used only when you or a client ask for one of its models.
- **Shows where each request went.** Live opens on the traffic between clients, routes and servers. Pick a client or server,
  replay a busy spell or open two requests side by side. On Models you can still see and change where each name goes next.
- **Keeps your names steady.** Click the model behind `coding`, click another, and every client uses it from the next request.
  Or drag the end of its line to another model, or press Cmd K (Ctrl K) and type `coding qwen`. Its fallbacks stay as they
  were, and one click takes it back. When two machines run the same model under different names, it offers to put both
  behind yours.
- **Lets you try before you switch.** Ask up to four models the same thing on the Try page. Their answers come side by side,
  with how soon each began, how fast it wrote and what it cost, and one click puts the better one behind a name. Models on
  the same machine take turns, so the figures are fair. What you ask is kept nowhere.
- **Tests a new model on real work.** Give it a share of the conversations that ask for `coding`, say 1 in 10, and see how
  both do: failures, first word, speed, tokens and cost. No conversation changes model halfway, and if the new one fails,
  the usual one answers. One click keeps it or ends the trial.
- **Says what is wrong.** Each name shows whether its model is ready, full, down, or replaced by a fallback, and why. A
  model that has just started is offered at the top. Every failed request can be found, with its reason.
- **Picks a model for you, if you like.** Ask for `auto`, and code goes to a model for code, small jobs to the quickest,
  pictures to one that can see, and a long prompt only to a model it fits. Fixed rules decide, in under a millisecond.
  You can choose an ordered list of machines, models, or cloud models for each kind of work, and each choice says why it
  was made. A cloud is never picked for you unless it is in that list.
- **Speaks each client's format.** OpenAI's chat, Claude's Messages, Codex's Responses and Ollama's API all work with any chat
  model, whether its server has OpenAI's chat, only Claude's format, or only Responses, as OpenAI's codex and pro models
  do. Streaming, tool calls and pictures are included. A model that seals its thoughts gets them back at the next turn.
- **Reaches servers that only listen locally.** Agents dial out to the gateway, so a server on `127.0.0.1` stays there and
  no port is opened on its machine. A server's own API key stays on its machine as well.
- **Made for coding agents.** A conversation goes back to the server that has it cached, even after the client has shortened it
  if the client names it (`X-Session-Affinity`, as opencode sends, or `prompt_cache_key`, as Codex does). A request can sit in a queue or
  read a long prompt for as long as it needs, because the gateway keeps the connection alive. Claude Code
  begins its prompt with a line for Anthropic's billing that differs between conversations, which makes other models read
  the whole prompt again. Inferyard leaves that line out for them: on a Mac Studio a new conversation began after 1.8
  seconds instead of 6.
- **Has limits wherever you want one.** Tokens a day, tokens at clouds, requests at once and requests a minute, for
  everything together, each client, each machine and each model. Set them beside what is really used.
- **Knows what clouds cost.** See what each client, model and conversation spent, and set a limit in dollars for a day or a
  month. It is kept before the money is spent, not reported after.
- **Counts, and doesn't listen.** Tokens, cache use and speed are kept for each request. What was said is not.
- **Notices when a model stops answering.** One that fails, or takes a request and then says nothing for far longer than
  its prompt should need, is left alone, and requests go to the next choice. It is tested, never while it is busy, and
  used again by itself once it answers. A long prompt is never cut off: another server is asked beside it, and the first
  to answer is used.
- **Restarts without anyone noticing.** A request that comes while the gateway is being updated waits for the machine it needs
  instead of failing or going to a cloud. An answer that is being written is finished by the old version, beside the new
  one, for as long as half an hour. On Linux the installed service keeps the port open meanwhile.
- **Tells you when something is down.** Give it a webhook from Slack, Discord, Google Chat or Mattermost, or an ntfy.sh topic
  for your phone. [Prometheus](#watching-it) can read it too, and usage downloads as a file.

By default, it leaves existing servers alone. To install engines and serve models from the dashboard, [opt a machine into Market](#market).

## Start

There is nothing else to install: no database, no runtime. On each machine, Linux or Mac:

```sh
curl -fsSL https://inferyard.dev/install.sh | sh
```

It installs `inferyard` to `~/.local/bin` (or `/usr/local/bin` when run with `sudo`), verifies the release checksum,
and prints the line to add that directory to your `PATH` if needed. Or, with Go:
`go install github.com/hfeixas/inferyard@latest`.

On the machine your clients will connect to:

```sh
inferyard install gateway --listen 0.0.0.0:4141
```

It prints an admin key, for the web page, and a join key, for machines. On each machine that runs models, including the
gateway's own if it does, save the join key in a file and start the agent:

```sh
inferyard install agent --gateway http://GATEWAY:4141 --token-file ~/.inferyard-join
```

Then open the gateway's page. On its own machine, `inferyard open` does that and signs you in. **Connect** makes a key for each client and shows the settings for Claude Code, opencode,
Codex, Python and curl. It tells you when the client's first request gets through, or what is wrong if it doesn't.
A client can also be added without a key on **Clients → Connect a client → No API key**: requests with no key, or with
`no-key` as a placeholder, count as that client. Only one keyless client can exist, and anyone who can reach the gateway can use it.

`install` runs the program in the background, with launchd on a Mac and systemd on Linux. Leave the word out to run it in
the terminal, or `install --print` to see the service file first. `inferyard scan` shows what is running on a machine and
changes nothing.
One that is stopped or removed while it passes on an answer stays until that is written, then ends by itself.

**What the agent costs:** under half a percent of one core and about 25 MB. It sees a new model server within a few seconds, and
a stopped one too. Programs that aren't model servers are asked once or twice, and then left alone.

**A server with an API key** is shown as needing it. Save the key in a file on that machine and add
`--server-key PORT=FILE` to the agent.

## Server controls

On **Machines** or **Market**, use **Start**, **Stop** or **Restart** next to a registered server.
Stopping the server ends active requests. **Stop using** instead changes routing without stopping anything.
An offline server stays listed while its agent is connected. Expand **Startup log** for the latest startup
output. Only administrators can see these controls and logs.

For servers started in Market, Yard saves the last deployment on the device: engine, model, draft, port,
context and tuning. Starting it again rechecks the installed files and rebuilds the command locally.
For existing services the OS keeps the original command, working directory, environment and optimizations.
Yard never replays a discovered command or takes ownership of an unregistered process.

To allow control of a specific service **without** permitting marketplace installs, create a private JSON
file on that machine, for example `~/.inferyard/services.json`:

```json
[
  {
    "unit": "org.example.models.chat",
    "name": "Local chat",
    "port": 8080,
    "memoryGiB": 16,
    "log": "/absolute/path/to/server.log"
  }
]
```

Use the actual service's port and peak additional RAM requirement. `log` is optional: only name a dedicated,
non-sensitive regular file. Yard reads new output during startup, not historical logs. It keeps a bounded excerpt
and omits common credential lines, but engines can print sensitive data. Keep the registration file writable
only by the agent owner. Changes take effect when the agent starts.

```sh
chmod 600 "$HOME/.inferyard/services.json"
inferyard install agent --gateway http://GATEWAY:4141 --token-file ~/.inferyard-join \
  --services "$HOME/.inferyard/services.json"
```

Keep the agent's existing connection, identity and other flags. `--services` and `--manage` are independent;
neither works with `--plain`. Register a loaded **LaunchAgent** in the same Mac user's GUI session with
`KeepAlive` off, or the full name of a Linux **systemd user service** (for example `deepseek.service`).
Use one restart policy, not both systemd's automatic restarts and Yard's. Stopping the agent does not
stop these external services.

**Restart after a crash** is off by default. While the agent is running, an unexpected exit schedules one
restart after 30 seconds. A second crash within ten minutes needs attention. A deliberate Yard stop or an agent
restart does not start the server again. Before launch, Yard checks available host RAM with room for the OS;
for Market models it estimates weights, context and workspace. This is not a hard limit or a GPU VRAM check.
If the check fails, free memory or reduce the workload before retrying.

## Market

On **Models** or **Machines**, choose **Run commands** to see how a local engine started and, for a shared chat model,
how to call it through the gateway. Only administrators can read these. The agent shows recognized arguments up to the
first private or unknown one. A container, wrapper or another user's process may have no readable command.

To allow deployments, start the agent as an unprivileged user with its usual options plus `--manage`:

```sh
inferyard install agent --gateway http://GATEWAY:4141 --token-file ~/.inferyard-join --manage
```

This trusts gateway administrators to run the catalog's binaries and load third-party weights as the agent user.
Use a dedicated account, check model publishers and licenses, and use HTTPS for remote administration. `--plain` cannot
be combined with `--manage`.

1. In **Market**, choose a target device. Under **Engines**, each engine has one row. If it has several builds,
   choose one from the dropdown. Open the info icon to check hardware requirements and source.
   Click the download arrow beside the file size to cache the build on the gateway, then **Push** to send it
   through the agent tunnel. Both sides verify its SHA-256.
2. Under **Models**, search Hugging Face. Choose **GGUF** for a single file, **MLX** for an MLX conversion, or **Safetensors**
   for a standard Transformers checkpoint. The latter two include weights, tokenizer and configuration at one revision.
   Search by name or `owner/repository`. **Files** shows sizes and revisions. **Download to device** streams
   weights through the gateway. The agent verifies the files before adding the model. Allow extra RAM for the context and engine.
3. Pick an engine, compatible weights and context. **Serve model** starts a loopback server and waits for discovery.
   **Try it** sends a request; **Use for…** connects an existing client name. **Switch model** replaces only the one
   server started by this agent. It interrupts active requests and tries to restart the previous command if loading fails.
   Switching does not rewrite client names. Other servers keep running.

On Apple Silicon, **llama.cpp**, **KoboldCpp**, **Ollama** and **mistral.rs** serve GGUF. **mlx-serve** accepts
GGUF and MLX. **TensorFold** and **oMLX** use MLX directories; oMLX chooses the context. Intel Macs can use Ollama on CPU.
Yard keeps its Ollama store separate from the one you use outside Yard.

- [**vLLM Metal**](https://github.com/vllm-project/vllm-metal) and [**SGLang Metal**](https://docs.sglang.io/docs/hardware-platforms/apple_metal)
  need macOS 15+, `uv` and `python3.12`. Install both tools with `brew install uv python@3.12` if needed.
  The gateway caches the plugin wheel or source archive. During **Push** the Mac needs access to GitHub and PyPI
  to install dependencies in a private environment. Keep Python 3.12 installed. Try `mlx-community/Qwen3-0.6B-4bit`
  under **MLX** or an MLX-LM compatible **Safetensors** model.
- **inferd** requires macOS 27 and the [upstream Python 3.12 environment](https://github.com/Incept5-AI/inferd/releases/tag/v0.8.2)
  at `~/.venvs/inferd` or `INFERD_VENV`. Use a supported single-file Qwen GGUF.
- **Splash** requires an M3 or newer with macOS 26.4 or later. Download a supported GGUF or MLX model, then use
  **Find a draft on Hugging Face** to get its matching DFlash2 draft. Select both before serving. Yard runs Splash in text-only mode.

Use the filter icon to narrow the list by engine or model format. Yard matches OS and CPU architecture, not the installed GPU or
driver. **All platforms** shows the other targets too. Check the build's requirements on the agent machine.

- [**vLLM**](https://docs.vllm.ai/en/stable/deployment/docker/) and [**SGLang**](https://docs.sglang.io/docs/get-started/install)
  use official Docker images. Choose CUDA or CPU on x64 and ARM64, or ROCm or Intel XPU on x64.
  The gateway downloads every compressed layer from Docker Hub. The agent verifies the image before loading it
  into local Docker Engine 28+ (`/usr/bin/docker`, default socket and port proxy). Docker access is root-equivalent:
  use only a trusted machine and administrator. NVIDIA also needs the NVIDIA Container Toolkit. Allow space for
  both the download and the unpacked image. If an image is pruned, open **Requirements and source** to push it again.
  Yard mounts only the selected weights, read-only, and publishes the API on loopback. Choose **Safetensors** and
  try `Qwen/Qwen3-0.6B`. Models requiring remote code or gated access are not supported.
- [**TensorFold**](https://github.com/ashhart/TensorFold/releases/tag/v1.4.10) supports NVIDIA CUDA on x86-64 and
  ARM64 (including GB10). Use driver R580 or newer and glibc 2.28+. Start with **MLX** and
  `mlx-community/Qwen3.5-2B-MLX-4bit`, a [checkpoint tested upstream](https://github.com/ashhart/TensorFold/blob/v1.4.10/docs/supported-models.md)
  on RTX A4500 and GB10. The Linux binary reads these weights directly. TensorFold on AMD requires a source build.
- [**mlx-serve**](https://github.com/ddalcu/mlx-serve/releases/tag/v26.12.6) on both architectures needs the CUDA 13
  toolkit and cuDNN 9. [**inferd** on DGX Spark](https://github.com/Incept5-AI/inferd/blob/v0.8.2/docs/SPARK.md)
  uses a separate Python environment. Yard supports its preview Qwen3.8-27B GGUF path for text.
- **llama.cpp** adds CUDA on both architectures and ROCm, SYCL and OpenVINO GPU on x86-64. Install the matching
  runtime libraries on the target first. **KoboldCpp** offers CUDA, CUDA 11 for older PCs, Vulkan and CPU on x86-64.
- [**mistral.rs**](https://github.com/EricLBuehler/mistral.rs/releases/tag/v0.9.5) offers CPU and CUDA 13 builds.
  Match the SM number to `nvidia-smi --query-gpu=compute_cap --format=csv` (8.6 means SM 86).
  [**Ollama**](https://github.com/ollama/ollama/releases/tag/v0.40.26) chooses CUDA or CPU automatically.
  Linux agents need `/usr/bin/zstd` to install it. Separate ROCm and JetPack add-ons are not included.

**Inference settings** shows only options for the selected build and weights. Leave values automatic unless you know
the hardware and checkpoint support them. Tensor parallelism divides the model across GPUs on one machine; choose
a count that fits the visible GPUs and attention heads. SGLang's static memory fraction includes the weights and KV cache.
A lower-precision KV cache can save memory but affect accuracy. Changing a setting restarts the server.

**Stop** or shutting down the agent ends the Yard-managed process. Docker keeps loaded images in its own store.
Other installed files stay under `market/` in the agent
data directory; select them to serve again. **Remove weights** frees space for a model not in use. Downloads continue
when the browser closes, but not across gateway restarts. The gateway keeps engine archives under `engines/` in its data
directory. The gateway and agent need matching catalog versions.

## Clouds

**Add a cloud** on the Machines page takes a key for OpenAI, Anthropic, OpenRouter, Azure AI Foundry, Google Gemini, Mistral,
DeepSeek, xAI, Moonshot, Groq, Cerebras, Together or Fireworks, or the address of any other that speaks OpenAI's format or
Claude's. The gateway asks it directly, so no proxy has to run anywhere.

- The key is checked before it is saved, with questions that cost nothing. A wrong one is refused with the reason.
- Nothing else is sent there until a client asks for one of its models, or a name leads to one.
- The list of models is read again every half hour. When a cloud stops accepting its key, or the account has no money left,
  the page says so and requests go to the next choice.
- `openai/MODEL` asks for a model at that cloud and nowhere else, also when OpenRouter has one that is called the same.
- Two accounts at the same cloud can stand beside each other, each under a name of its own.

A cloud that is reached through a proxy on one of your machines, such as LiteLLM, is found there like any other server.

## Engines

What the agent reads from each, besides its list of models. "Busy" is how many requests are running and waiting, and
"slots" how many it takes at once. Every row has a test built from the answers the engine's own documentation or source
shows. Beyond reading, the agent sends short test requests to see that a model answers. Discovery never changes a server.

<details>
<summary>All 35 engines, and what is read from each</summary>

| Engine | Read from it |
| --- | --- |
| TensorFold | version, busy, slots, context, images, Messages format |
| inferd | known by its process or its list of models |
| llama-swap | version, which models are loaded, context, images |
| llama.cpp | version, busy (from its slots when its metrics are off), slots, context, images, which models are loaded in router mode; llamafile and RamaLama's default too |
| KoboldCpp | version, busy, context, images |
| vllm-mlx | busy, embedding models |
| Aphrodite | version, busy, context |
| vLLM | version, busy, context, Responses format |
| SGLang | version, busy, context |
| MLX | which model it was started with; the others in its list load when asked for |
| mlx-vlm | which models are loaded |
| mlx-serve | known by its process |
| mistral.rs | known by its process |
| oMLX | version, busy, which models are loaded, context, images, embedding and ranking models |
| Splash | known by its process |
| Ollama | version, which models are loaded and with what context |
| LM Studio | which models are loaded, context, images, embedding models |
| Jan | known by its process, on a Mac |
| LMDeploy | busy |
| TabbyAPI | busy, slots, which model is loaded, context, images |
| TensorRT-LLM | version. Its metrics are left alone: reading them takes them from whoever collects them |
| TGI | version, busy, context |
| TEI | version, how many are waiting, context, whether it embeds or ranks |
| Infinity | busy, whether it embeds or ranks |
| LocalAI | version |
| Docker Model Runner | which models are loaded, busy |
| Lemonade | version, busy, slots, which models are loaded, context, what each is for |
| exo | which models are on its disks, and which are placed |
| Xinference | context, what each model is for |
| GPT4All | known by its list of models |
| MAX | version, context |
| Triton | known by its list of models |
| Speaches | which models write down speech and which speak |
| Kokoro | known by its list of models |
| Azure AI Foundry | what each model can do, and which are set up for you |

</details>

## Who can do what

| Key | What it allows |
|---|---|
| Admin | Everything on the web page: names, keys, machines, and which servers are offered |
| A client's key | Asking for any offered model, and reading what is running and everyone's usage counts. With limits, only what they leave, and reading its own use |
| Join | Adding a machine, and nothing else. Requests can then be sent to that machine, prompts included, so treat it like a password |
| A machine's | Made by the machine itself when it joins. It speaks for that machine only |

**Between a machine and the gateway everything is encrypted**, with nothing to set up. The join key holds the gateway's
fingerprint, so an agent knows its gateway from the first contact, and says nothing to anything else that answers at that
address. If a proxy with a certificate stands in front of the gateway, give the agent the proxy's https address.

**Your clients and browsers** can use http or https, on the same port. With http, their keys and prompts can be read on the
network between, so keep to one you trust, or give the gateway a certificate:

```sh
inferyard install gateway --listen 0.0.0.0:4141 --cert yard.crt --cert-key yard.key
```

Other machines must then use https. The files are read again when they change, so a renewed certificate needs no restart.

**To cut a machine off**, remove it on the Machines page. That ends its key and the join key, and every other machine stays.
**If a client's key gets out**, remove it on the Clients page. **If the admin key does**, or a browser you signed in is lost,
the menu at the top right signs out every other browser and makes a new admin key.

The gateway stores only a hash of each of these keys. A cloud's key it has to send, so that is kept as it is, in
`accounts.json` in the gateway's folder, which only the user it runs as can read. It goes to that cloud alone, never along when
a cloud sends a request elsewhere, and is in no page, log or answer. Leave that file out of backups that others can read. After ten different wrong keys from one address, it looks at fewer and fewer of them, down to one a minute.
Keys that already work from there go on working. An agent forwards model requests only to servers it found itself.
[Market](#market) uses a separate set of actions, not a remote shell. The agent accepts built-in engine releases and
[locally registered services](#server-controls), not executable paths, arbitrary flags or download URLs from the gateway.

## Sign in with Microsoft Entra ID

A gateway can let people sign in to the page with their Microsoft account instead of sharing the admin key. Add the
gateway's public address, the Entra issuer, the app's client ID and a file holding its client secret:

```sh
inferyard gateway --listen 127.0.0.1:4141 \
  --public-url https://inferyard.example.com \
  --oidc-issuer https://login.microsoftonline.com/TENANT_ID/v2.0 \
  --oidc-client-id APP_CLIENT_ID \
  --oidc-client-secret-file /etc/inferyard/entra-client-secret
```

The same settings can come from `INFERYARD_PUBLIC_URL`, `INFERYARD_OIDC_ISSUER`, `INFERYARD_OIDC_CLIENT_ID`,
`INFERYARD_OIDC_CLIENT_SECRET_FILE`, `INFERYARD_OIDC_ROLE` and `INFERYARD_OIDC_SESSION_HOURS`. `INFERYARD_OIDC_ROLE`
defaults to `Inferyard.Admin`; a Microsoft account needs that app role for the app to be allowed in. Sessions last
eight hours by default. The admin key still works as a break-glass sign-in, and `inferyard open` still signs in a local
browser.

The Entra app registration must be single-tenant, have the redirect URI `<public-url>/api/auth/entra/callback`, and
define the `Inferyard.Admin` app role. Require assignment on the enterprise app and assign the role to the people or
groups who may use the page. The public URL must use https (plain http is accepted only for localhost). Behind a
TLS-terminating reverse proxy, have it keep the original `Host` header and set `X-Forwarded-Proto: https`.

## Limits

The Limits page shows what everything uses today: all of it together, each client, each machine and each model. Click any
figure to limit it. A limit holds from the next request, and none is set until you set one.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/limits-dark.png">
  <img src="docs/limits-light.png" alt="The Limits page: what everything together, each client and each machine has used today, beside its limit">
</picture>

| Limit | For | Counts |
|---|---|---|
| Tokens a day | Anything | Read and written, until midnight in the gateway's time zone. Those read from a cache are free |
| Tokens a day at clouds | Everything, clients | The same, but cached ones count too, because clouds charge for them. `0` means never a cloud |
| Dollars a day, dollars a month | Everything, clients, cloud models | What clouds ask, by [the prices you set](#what-clouds-cost). A month is a calendar month |
| Requests at once | Anything | Those running now |
| Requests a minute | Anything | Those begun in the last 60 seconds |
| Models it may ask for | Clients | `claude-*` allows every name that starts so |
| Last day | Clients | The key stops working after it |

**Every client** sets a limit for each client that has none of its own. A client can have a higher one, a lower one, or none.

What happens when one is reached depends on whose it is:

- **A client's, or everything's:** the request waits up to a second for a place, then gets `429`, or `403` for a model or a
  cloud it may never use. The answer says which limit it was and when to ask again, with `Retry-After`.
- **A machine's or a model's:** the request goes to the next choice for its name. When there is none, it waits its turn for
  a place, first come first served, with the connection kept alive. If the day's tokens or its dollars are used up it gets `429`.

A running request holds as many tokens as it could come to, so many at the same moment can't slip through together. The
last one let in may still finish, so a day can end up to one request over. At clouds nothing is let in that could go
over, judged by the length of the prompt and the longest answer it asks for. Counts survive a restart.

### What clouds cost

Press **Set prices** on the Limits page and fill in what your cloud asks for a million tokens: read, read from a cache, put
into a cache, and written. **Look up public prices** fills them in and says where each came from: for models at Azure, from
Azure's own price list, open models included; for the rest, from the list of makers' prices that openrouter.ai publishes. The
gateway fetches these lists only when you press the button, and sends nothing about you. Azure's prices are those for global
use, unless there are only some for a data zone. Yours may differ, so check the ones you use.

- A cloud that lists its own prices, as OpenRouter does, needs none from you. One that says what an answer cost is believed.
- Some models cost more once a prompt passes a certain length. Those rates are looked up and counted too.
- Each request is counted at the price that held when it was made. A new price changes nothing about the past.
- With a limit in dollars, a model without a price isn't used, because nobody could say what it spends. **Set prices** shows which have none.
- A cloud model can have a limit in dollars of its own, for example $20 a month for the dearest one. Once it is spent, names
  go on to their next choice, and the same model on a machine of yours can still be used. **Another cloud model** on the
  Limits page sets one before a model's first use.
- Before a request goes to a cloud, the most it could cost is held back. It is sent only if that fits in what is left.
- Models on your own machines cost nothing here.

Usage, conversations and single requests all show the cost, and so do the file and Prometheus. The figures are sums of your
prices, not your cloud's bill.

## What can be asked

| Address | What it does |
|---|---|
| `POST /v1/chat/completions`, `/v1/completions` | OpenAI's chat, and plain completion |
| `POST /v1/messages`, `/v1/messages/count_tokens` | Claude's. Tokens are counted by the server itself when it can, or else judged by what the model made of earlier requests |
| `POST /v1/responses` | OpenAI's Responses, which Codex uses |
| `POST /v1beta/models/MODEL:generateContent`, `:streamGenerateContent` | Gemini text generation and streaming, including images and function calls. `/v1` works too. Send the client key in `x-goog-api-key` |
| `POST /v1/embeddings` | Embeddings |
| `POST /v1/rerank`, `/v2/rerank` | Reranking, as Jina's and Cohere's clients ask for it. It is put into TEI's own format where TEI answers |
| `POST /v1/audio/speech`, `/v1/audio/transcriptions`, `/v1/audio/translations` | Text to speech, and speech to text. Sound is passed on as it is made |
| `POST /v1/images/generations`, `/v1/images/edits` | Pictures |
| `GET /v1/models`, `/v1/models/MODEL` | Names and models available to this client, with known limits, input types, tools and reasoning levels |
| `POST /api/chat`, `/api/generate`, `/api/embed`, `GET /api/tags` and the rest | Ollama's own API, for clients that speak nothing else. Any model can answer, on any engine |

Names, fallbacks, limits and the request log work the same for all of them. A name such as `whisper-1` can point at your own
model, so a client with that name built in needs no change.

A client made for Ollama often has no field for a key. Give it `http://GATEWAY/key/KEY` as Ollama's address: the key goes in
front of the path, and opens only the addresses above. Pulling and deleting models is refused.

## Asking for a model

| Ask for | You get |
|---|---|
| `coding` | The name you made, and the first model in its list that can answer |
| `claude-*`, made as a name | Any model that starts that way, so a client with fixed model names works too |
| `DeepSeek-V4.1-Flash` | That model, on the least busy machine that has it |
| `spark-01/DeepSeek-V4.1-Flash` | That model on that machine |
| `openai/gpt-6.1-sol` | That model at that cloud |

Send `X-Inferyard-Not: MODEL, MODEL` to have any model but those, for a second opinion that isn't the first one again. The
same model under another name or quantisation counts as the same, as far as its name tells. When nothing else can answer,
the request is refused and says so.

If a server fails before it has begun to answer, the next one is tried. Once an answer has begun it is never restarted.

`auto` chooses a kind for each request (code, reasoning, vision, quick or chat) and tries the ordered list you set for that
kind first: a machine name, a model ID, or a cloud model. Requests it can take go down that list in order; after the list,
auto still picks a suitable local model. A cloud is only tried when you put it in the list.

### Model capabilities and thinking

On **Models**, choose **Capabilities** beside a model, or on a cloud and then choose its model. Set the context window,
maximum output, vision, tools and reasoning levels for that model everywhere, or only on that server. The server setting
wins. Leave a field blank to inherit, or **Reset this scope** and save to remove the overrides. These settings tell clients
and the router what the server accepts; they don't change the memory allocated on the server.

Inferyard uses the server's own limits first, then published values for recognized model IDs. Unknown limits are omitted,
not set to 128K. Refresh your client's model list after a change. Clients that don't read model limits can still apply
their own defaults. Update the agent too for richer detection on local engines.

Chat's `reasoning_effort`, Responses' `reasoning.effort`, Claude's `output_config.effort` and `thinking`, Ollama's
`think` and Gemini's `thinkingConfig` all guide the same choice. Auto skips known mismatches, including requests for
tools, images or more tokens than a model can handle. If you ask for a specific model instead, an unavailable effort
is mapped to the next lower supported level, or the lowest positive level if necessary. Token budgets are translated
to levels when the server doesn't take budgets. An explicit off is never retried with thinking enabled.

Open a request on **Requests** to see what you asked for, what Inferyard sent, and why a setting changed or was
removed. The response headers `X-Inferyard-Effort-Requested`, `X-Inferyard-Effort-Sent` and `X-Inferyard-Effort-Note`
carry the same details when available. They describe the request to the server, not how many tokens it actually thought.

A client sends the same settings whatever model is behind a name, and some models refuse one: a temperature, or `top_k`. Such a
setting is left out for that model and the request asked again, so that switching a model breaks no client. The gateway remembers
it for a day, and says so in `X-Inferyard-Without` and beside the request on the page. `max_tokens` and `max_completion_tokens` are
exchanged where a model knows only one of them. Messages, tools, stop words and the form of the answer are never touched: if
a model refuses those, the client is told.

### Trying models side by side

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/try-dark.png">
  <img src="docs/try-light.png" alt="The Try page: one question at the top, and two models' answers beside each other, each with how soon it began, how fast it wrote and how long it took">
</picture>

The Try page asks for whoever is signed in, so it needs no key. The request log has its requests under "Try page", without
what was said, and the limits for everything together and for each client hold for it too. Before a cloud is asked, the page says
the most that it can cost.

### Giving a new model some of the work

One question says little about a model. A trial lets it work: choose **Trial** on a name, then the model. It gets 1 in 10 of
the conversations that ask for that name, or the share you set. On the Try page, **Trial for** under an answer does the same.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/trial-dark.png">
  <img src="docs/trial-light.png" width="540" alt="The trial for a name: the usual model and the one on trial beside each other, with their conversations, failures, first word, speed and tokens">
</picture>

- A conversation stays with the model it began with, and so do a coding agent's helpers in the same session.
- Nobody waits for a trial. When the new model is full, resting, too small for the request or can't read its images, the
  usual one answers. When it fails before its first word, the usual one answers instead, and the panel counts it.
- The figures come from different conversations, so the page waits for ten on each side before it calls one of them faster.
  How good the answers are, it can't tell.
- Putting another model behind the name ends the trial. A model at a cloud can be tried too, within your limits.

It is there for scripts as well: `PUT /api/trial?name=coding` with `{"model": "...", "share": 10}` starts one, `GET` compares
the two sides, and `DELETE` ends it. These take the admin key.

## Watching it

**Live** shows requests in flight and traffic from the last five minutes. Thicker lines mean more traffic. Pick a node
to follow its requests, drag it or move it with the arrow keys, and use Reset layout to put everything back. The plot on
a server shows its recent generation speeds, when it reported enough tokens and timing to measure them.

Pause, drag the timeline or step between decisions to replay up to 30 minutes of the retained request log. Replay uses the
servers and slot counts recorded at each decision, not today's configuration. Older entries without attempt timings only
show their destination once they finish. Go live catches up. The live feed and history are for signed-in administrators.

**Edit routing** on Live or Models changes the order of a name's fallbacks or Auto's preferences. A model slot limit is
shared across all machines running that model. A machine slot limit applies across its models. Both count gateway requests
on every route. For example, set one slot for your Mac and simulate one extra request there to see where the next one
would go. Auto moves on at a limit you set, but waits for a preferred server that's merely reporting all slots busy.
For a name, turn on spill to move on instead of waiting. The preview tries a fresh chat without calling a model,
applying a client's limits, following an existing conversation or assigning a trial. Only Save policy changes settings.

**Traces.** Open a request to expand each attempt, including retries and parallel attempts. Pin two completed requests to
compare their timings, cache use, context and speed. Reasoning tokens and tool calls depend on what the server reports.
MCP calls are counted within tool calls when identified as MCP or named with the `mcp__` prefix. This does not show what
a tool did in the client. No prompts, replies, reasoning text or tool arguments are collected for these measurements.

**OpenTelemetry** is off by default. To export new requests to a local OTLP/HTTP JSON collector, start the gateway with:

```sh
OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4318 inferyard gateway
```

This appends `/v1/traces`. Use `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` instead for an exact URL. Use HTTPS except on loopback.
For authentication set `OTEL_EXPORTER_OTLP_TRACES_HEADERS` (or `OTEL_EXPORTER_OTLP_HEADERS`) to comma-separated `name=value`
pairs with percent-encoded values. `OTEL_SERVICE_NAME` defaults to `inferyard`. The trace ID on the request matches the
collector. It receives timings, counts and status flags for the request and its attempts, not client, model or machine
names, tool names, error text or message contents. Export is best effort: a stalled collector can lose traces, not delay inference.

**Alerts.** The bell at the top right takes one address. It hears when a name can't be answered or is on its fallback, and
when it is back; if you like, the same of every model. It also hears when four fifths of a day's or a month's limit are used,
when a limit is reached, and three days before a key ends. And it hears a month and a week before a cloud stops a model that
one of your names goes to, where the cloud's list gives the day, as Azure's and OpenRouter's do. The page says so three months
before. Each change is told once, and only after it has lasted 30 seconds, so a restart makes no noise. A message that doesn't
arrive is tried three more times over two and a half minutes.

Slack, Discord, Google Chat, Mattermost and ntfy.sh show it as a message. Any other address gets a `POST` like this:

```json
{"text": "coding is on its fallback, Qwen4-35B on studio. DeepSeek-V4.1-Flash isn't running.",
 "changes": [{"kind": "name", "name": "coding", "state": "fallback", "text": "…", "since": "2026-12-21T21:40:07Z"}]}
```

`kind` is `name` or `model`, a model also has its `machine`, and `state` is `ready`, `fallback` or `down`. For a `limit` or a
`key` it is `near` or `full`, and so it is for an `ending`, a model that its cloud will stop within a month or a week.

**Prometheus** reads `/metrics` with any client's key that has no limits. The panel behind the bell makes one and gives you the
lines for `prometheus.yml`.

| Metric | What it says |
|---|---|
| `inferyard_name_up`, `inferyard_name_on_fallback`, `inferyard_name_running` | How each name is doing, and how many of its requests are running |
| `inferyard_model_up`, `inferyard_machine_up` | Whether each model that is offered can answer, and each machine is connected. A model that has stopped leaves the list, so watch the names your clients use. Models at clouds are left out |
| `inferyard_server_slots`, `inferyard_server_running`, `inferyard_server_waiting` | How busy each server says it is |
| `inferyard_requests_total` | Requests by tool, model, machine and how they ended: `answered`, `failed`, `limited`, or `left` by the tool |
| `inferyard_tokens_total` | Tokens `read`, `cached` and `written`, by tool, model and machine |
| `inferyard_read_again_tokens_total` | Tokens read once more though a server had them in its cache, by tool, model, machine and why: `changed`, `moved` or `gone` |
| `inferyard_cost_dollars_total` | What clouds ask for the requests, by tool, model and machine, where the price is known |
| `inferyard_limit`, `inferyard_limit_used` | Each limit for a day or a month, and what is used of it, in tokens or dollars |
| `inferyard_first_token_seconds`, `inferyard_request_seconds` | How long answers took to begin and to end, as histograms by model and machine |

The totals begin again when the gateway restarts, which Prometheus expects.

**Conversations.** One task of a coding client is dozens of requests. The Requests page can show them as one row, which
opens to every turn, with how long each waited and wrote. Clients that name their session are taken at their word: Claude
Code, opencode and Codex do. Others are told apart by how the conversation opens, of which only a hash is kept.

**Where a cache was lost.** A server keeps the prompt it has read, so the next turn reads only what is new. When that fails,
a coding agent is suddenly slow, and at a cloud it costs money. **Read again** on the Requests page finds those turns, and
each says how much was read again and why:

- **The client changed something it had sent before**, such as its instructions, its list of tools or an old message. A clock
  at the start of the instructions does it on every turn.
- **Another model or machine answered**, after a switch or because the first one was full or failing.
- **The server no longer had it.** A larger prompt cache there would help, or fewer conversations at once.

Turns that read fewer than about 2,000 tokens again aren't marked, nor are servers that don't report what comes from their
cache. The comparison uses hashes that are only in memory, so the first turn after a restart of the gateway has none.

**A file.** Download on the Usage page, or `GET /api/usage.csv?hours=24`, gives one line for each request, without a word of what
was said. Its sums are the page's.

## For other programs

Any client's key can read these, so another program can plan its work around what is running:

| Address | What it gives |
|---|---|
| `GET /api/fleet` | Each name, the model it goes to now and how it is doing. Machines, servers, models, free slots, requests waiting, measured speeds, and whether a model has been seen using tools |
| `GET /api/events` | A stream that says when any of that changes, and when each request ends |
| `GET /api/usage?hours=24` | Tokens, cache use, cost, failures and speed, by model, client, run, task and agent, over time, and what is left of the key's own limits |
| `GET /api/usage.csv?hours=24` | The same requests one by one, for a spreadsheet |
| `GET /api/requests?failed=1` | Single requests, the latest first. Narrow them with `name=`, `tool=`, `model=` and `hours=`, or put the slowest first with `sort=slow`. `again=1` gives those that lost their cache, with the reason in `again`. `conversation=ID` gives those of one conversation |
| `GET /api/conversations?hours=24` | The same, with one entry for each conversation: its requests, tokens, cache use, time, names and models. It can be narrowed in the same way |

Send `X-Inferyard-Run`, `X-Inferyard-Task` or `X-Inferyard-Agent` with a request to have it counted under them, and add
`run=` or `task=` to the usage address to see only those. Each answer names its model and machine in `X-Inferyard-Model`
and `X-Inferyard-Machine`, and `X-Inferyard-At` is the time by which the request log has it.
An answer to `auto` also has `X-Inferyard-Why`, such as `code: it brings a coding tool, Bash`. To say the kind of work yourself,
ask for `auto:code`, `auto:reasoning`, `auto:vision`, `auto:quick` or `auto:chat`.

With the admin key, `GET /api/limits` gives everything that can have limits and what it uses, and `PUT /api/limits` sets
them: `{"id": "machine spark-01", "tokens": 25000000, "atOnce": 4}`. The id is `all`, `each`, `machine NAME` or
`model NAME`, as the first address gives it. What you leave out has no limit. Clients have theirs at `PUT /api/keys/ID`.

## Not yet

- A server that has only Claude's format can't do plain completion (`/v1/completions`) or give several answers to one
  request (`n`). For a Claude model, `temperature`, `top_p` and `top_k` are left out, since the newer ones refuse them.
  The same goes for a model that answers only in Responses.
- Tools that run at OpenAI or Anthropic, such as their web search, are left out of requests to your own models.
- Windows.

## Licence

Apache 2.0.
