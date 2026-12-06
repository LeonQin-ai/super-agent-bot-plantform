# Forward task outcomes to Agent Evolver

`evolver-bridge` is an optional process for one Platform tenant. It reads completed, failed, and cancelled tasks from the existing control-plane SQLite database and sends outcomes to `/v1/traces` on a dedicated Agent Evolver instance. Run one bridge and one Evolver instance per authorized tenant. Evolver's trace ingestion does not isolate tenants within an instance.

Before starting, set `EVOLVER_BRIDGE_ID_KEY` to a dedicated, stable secret of at least 32 random bytes. Keep the same secret and source name when restarting or recovering the checkpoint. Set `EVOLVER_BRIDGE_TOKEN` only if the receiving HTTPS proxy requires a Bearer token. This credential must differ from the trace ID key.

```sh
go run ./control/cmd/evolver-bridge \
  -platform-db /var/lib/light-agent/light-agent.db \
  -checkpoint /var/lib/evolver-bridge/tenant-a.db \
  -tenant tenant-a -source platform-01 \
  -evolver http://127.0.0.1:8085
```

The command accepts a loopback HTTP origin with an explicit port or an HTTPS origin and does not follow redirects. The platform database is attached read-only. The bridge starts with existing terminal tasks belonging to the selected tenant and continues polling new outcomes every 30 seconds by default. Use `-once` for a single batch of up to 100 tasks.

The request sends an opaque task identifier, the normalized outcome category and a success flag. Raw identifiers, tenant names, prompts, results, and platform credentials stay on the platform. The bridge uses ordinary traces, so task outcomes alone cannot authorize a trusted replay or activate a capability. The optional proxy credential is used only in the Authorization header.

Each matching Evolver acknowledgement is committed in the bridge's separate SQLite checkpoint. After an interrupted request or restart, the bridge sends the same identifier so Evolver can deduplicate it. A rejected or invalid receipt leaves the task pending and slows delivery until the next retry. A distinct checkpoint is required for a different tenant, destination, or source. Keep the checkpoint on persistent storage accessible only to the bridge account.
