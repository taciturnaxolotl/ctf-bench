<p align="center">
    <img src=".github/images/title.svg" alt="ctf-bench title graphic" />
</p>

I wanted to know which models are actually any good at hands-on security work, both on Hyper and on my own laptop. So this gives each one a shell in a sealed container, a challenge with a hidden flag and a budget, and then keeps score :) It can play through [Crush](https://github.com/charmbracelet/crush) or through a tiny built-in agent loop, and it logs the speed, tokens and cost of every request along the way.

## Quick Start

You need Docker, Go 1.27+ and Python 3. The sandbox image is about 5 GB and takes 10 minutes or more to build.

```bash
./setup.sh                                  # sandbox image, Crush and the runner
./ctf-bench check -suite demo               # prove the challenges are solvable
```

`setup.sh` uses the latest Crush. Set `CRUSH_SRC=path/to/crush` to use your own checkout.

Then copy `models.example.toml` to `models.toml` and add your model. Any OpenAI-style server works, such as LM Studio, Ollama, llama.cpp or Splash.

## Usage

```bash
./ctf-bench run -suite demo my-model@crush             # run it again to resume
./ctf-bench run -suite demo -attempts 3 my-model@crush
./ctf-bench serve                                     # live page at http://127.0.0.1:8377
./ctf-bench report
./ctf-bench compare my-model@crush other-model@crush
./ctf-bench calls > calls.csv                         # every model request, for other tools
sqlite3 runs/bench.db "SELECT label, avg(tok_per_s) FROM speeds GROUP BY label"
```

## How it works

- **Two players.** `MODEL@crush` runs Crush itself inside the sandbox. Plain `MODEL` is a minimal loop on Fantasy v2 with two tools, kept as a baseline to show what the harness adds.
- **Sandbox** (`internal/sandbox`): one container per attempt, with no network and an unprivileged user. Challenge services run beside the player and hold flags it can't read.
- **Relay** (`internal/relay`): Crush's model requests leave the sandbox through a tunnel to the runner, which adds the login, enforces the budget and checks flags. No keys or answers are in the sandbox.
- **Results**: one JSON file per attempt in `runs/` is the record. `runs/bench.db` is a SQLite index of every attempt and model request, rebuilt from those files if deleted. Crush attempts also keep their session database.
- **Statistics** (`internal/results`): 95% ranges come from resampling whole challenges, and `compare` is a paired test on the challenges both models played.

Challenge builders and reference solutions are in Python, because pwntools and SageMath are.

Every attempt ends as one of these:

| Status | Meaning |
|---|---|
| `solved` | The right flag was submitted |
| `failed` | It ran out of turns or tokens, gave up, or sent five wrong flags |
| `blocked` | The provider rejects this prompt every time, though others work |
| `infra` | An outage or spending cap. Not scored, and rerun next time |

Attempts played under different `-turns`, `-tokens` or `-reply` limits are never scored together.

## Challenge packs

This repo holds the harness and a small `demo` suite. Real challenges live in packs, so answers stay out of public view. A pack is any folder in `packs/` with this layout:

```text
packs/my-pack/suites/my-suite.json
```

Git ignores every pack but the demo. A symlink works too. Then play it with `-suite my-suite`.

A suite is a JSON object of tasks by name:

| Field | Meaning |
|---|---|
| `name`, `cat` | Name and category |
| `prompt` | What the model is asked |
| `flag` | The exact answer |
| `files` | Files for the player in `/work`, base64 |
| `root` | Files only root can read, in `/srv`, base64 |
| `setup` | Shell script run as root, to start services |
| `ref` | Python solution that prints the flag, for `check` |
| `prompt_style` | `bare` leaves out any mention of a CTF |

`packs/demo/build.py` is a short example that builds one.

The canonical repo for this is hosted on tangled over at [`dunkirk.sh/ctf-bench`](https://tangled.org/dunkirk.sh/ctf-bench)

<p align="center">
    <img src="https://raw.githubusercontent.com/taciturnaxolotl/carriage/main/.github/images/line-break.svg" />
</p>

<p align="center">
    <i><code>&copy; 2026-present <a href="https://dunkirk.sh">Kieran Klukas</a></code></i>
</p>

<p align="center">
    <a href="https://tangled.org/dunkirk.sh/ctf-bench/blob/main/LICENSE.md"><img src="https://img.shields.io/static/v1.svg?style=for-the-badge&label=License&message=MIT&logoColor=d9e0ee&colorA=363a4f&colorB=b7bdf8"/></a>
</p>
