// Package agent — Toolset boundary, ported from qcode/internal/agent/toolset.go.
//
// Production and demo implementations expose the same schemas with
// different execution.
package agent

import (
	"context"

	"github.com/DemonGiggle/qwork/internal/llm"
)

// Toolset is the tool boundary used by the agent loop.
type Toolset interface {
	Schemas() []llm.Tool
	EnabledSchemas() []llm.Tool
	ExecuteDetailed(context.Context, llm.ToolCall) (llm.ToolResult, error)
}

// ToggleableToolset optionally exposes tool selection.
type ToggleableToolset interface {
	Toolset
	ToolNames() []string
	ToggleTool(name string, enabled bool)
	ToolEnabled(name string) bool
}

// WorkspaceInfo is optionally implemented by toolsets backed by local
// workspace/ and tmp/ directories so the agent can inform the model of exact
// runtime paths without persisting absolute paths in transcripts.
type WorkspaceInfo interface {
	WorkspaceDir() string
	TmpDir() string
	StatWorkspaceFile(rel string) (size int64, ok bool)
}

// SavedToolsInfo is optionally implemented by toolsets that manage a
// reusable tools/ directory alongside workspace/ and tmp/.
type SavedToolsInfo interface {
	ToolsDir() string
	SavedToolsSummary() string
}

func toolNames(t Toolset) []string {
	if c, ok := t.(ToggleableToolset); ok {
		return c.ToolNames()
	}
	schemas := t.Schemas()
	names := make([]string, len(schemas))
	for i, s := range schemas {
		names[i] = s.Name
	}
	return names
}
