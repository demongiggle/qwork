# qwork

Minimal agent core, extracted from [qcode](https://github.com/DemonGiggle/qcode) @ `a0ec122`.

v0.1 goal: **core loop + basic tools compile and run**. Everything else
(compaction, steering, planning, learning, trust gates, TUI, providers)
stays in qcode and gets ported step by step.

## What was ported

```text
qcode/internal/llm/types.go (Provider/Request/Response/Message/Tool)
  -> qwork/internal/llm/types.go (minimal subset + ToolResult)

qcode/internal/agent/agent.go + run.go + run_tools.go (runTurns loop)
  -> qwork/internal/agent/agent.go (system/user/tool loop, maxSteps,
     identical-call guard x3, call_<step>_<idx> backfill)

qcode/internal/agent/toolset.go (Toolset interface)
  -> qwork/internal/agent/toolset.go (same shape)

qcode/internal/tools (read/write/shell subset, secure-path idea)
  -> qwork/internal/tools/tools.go (read/write/shell only)
```

Dropped for now: prompt caching, compaction, steering replans, planning
questions, learning store, prompt-injection gates, streaming UI,
persistence, sub-agents, sandbox/bwrap, MCP, web tools.

## Layout

```text
cmd/qwork/main.go        CLI: prompt -> agent.Run -> final answer
internal/agent/          core loop (New / Run / SetMaxSteps / Reset)
internal/llm/            Provider iface + echo stub (no network)
internal/tools/          read / write / shell under workspace root
```

## Build & run (no API key needed, echo provider)

```sh
go vet ./...
go build -o /tmp/qwork ./cmd/qwork
/tmp/qwork "hello qwork"
/tmp/qwork -maxsteps 10 -root /tmp/ws "read go.mod"
echo "hi" | /tmp/qwork
```

Next steps: swap `llm.EchoProvider` for a real provider ported from
`qcode/internal/llm` (OpenAI Responses first), then add `edit` + approvals.
