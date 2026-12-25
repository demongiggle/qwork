//go:build !windows

package tools

// Linux bind-mounts the runtime, so no private copy needs to outlive a call.
type shellTurn struct{}

func (*shellTurn) close() {}
