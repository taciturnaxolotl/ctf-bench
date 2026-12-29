# ctf-bench

How well does a language model do hands-on security work? Each model gets a shell in a sealed container, a challenge with a hidden flag, and a budget.

## Set up

You need Docker, Go 1.27+ and Python 3. The sandbox image is about 5 GB and takes 10 minutes or more to build.

```sh
./setup.sh                                  # sandbox image, Crush and the runner
./ctf-bench check -suite demo               # prove the challenges are solvable
```

`setup.sh` uses the latest Crush. Set `CRUSH_SRC=path/to/crush` to use your own checkout.

Then copy `models.example.toml` to `models.toml` and add your model. Any OpenAI-style server works, such as LM Studio, Ollama, llama.cpp or Splash.

## Use

```sh
./ctf-bench run -suite demo my-model@crush   # run it again to resume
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

```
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
