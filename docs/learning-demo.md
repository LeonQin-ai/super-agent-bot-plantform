# Native memory learning demo

This demo tests learning through persistent native light-agent memory. It does
not modify model weights, source code, tool permissions or deployment settings.
Every phase starts a real disposable Docker C11 worker and calls the configured
model. No mock model and no SQLite conversation history are used.

The program generates a random convention code internally. A fresh control Agent
must not know it. A second Agent learns it, exits, and starts a fresh Worker.
The recall prompt does not contain the code. The program checks that the Agent's
workspace is empty and that its first recall model request already contains the
code from native memory, then verifies that the answer contains it too. Missing
evidence produces a failing exit code and `passed: false`.

## Run on Linux

Build from the repository root on a Docker host with the pinned Cognitive image
already installed. Use a private environment file containing the same model and
image settings as the control service. Keep shell tracing disabled.

```sh
go build -o /tmp/light-agent-learning-demo ./control/cmd/learning-demo
set +x
set -a
. /path/to/private/control.env
set +a
/tmp/light-agent-learning-demo --output-dir /path/to/new-demo-directory
```

Required environment variables are `LIGHT_AGENT_MODEL_BASE_URL`,
`LIGHT_AGENT_MODEL`, `LIGHT_AGENT_MODEL_API_KEY` and
`LIGHT_AGENT_COGNITIVE_IMAGE` (an immutable local `sha256:` image ID).
The output directory must not exist. Demo workspaces and native memories are
isolated inside that directory; production Agent data is not used.

The command makes three real tasks, each limited by the existing Worker/model
request budgets. It can incur model API charges. The entire run has a ten-minute
deadline. On success, the directory contains:

- `recording.cast`: an asciicast v2 recording with actual phase timestamps.
- `report.json`: pass/fail status and per-phase model/recall evidence.
- `workspaces/`: isolated empty workspaces and persistent native memories.

Play the terminal recording with `asciinema play recording.cast`. The recording
logs phase evidence, without credentials or raw model request bodies. Inspect
`report.json` before presenting a run as successful. No successful live recording
is bundled with this document.
