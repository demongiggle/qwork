package server

import (
	"strings"
	"time"

	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/tools"
)

// Keep draft images local to this stream. Never forward raw argument chunks.
func svgPreviews(reg *tools.Registry, send func(map[string]string)) llm.ToolArgumentsCallback {
	type preview struct {
		next    time.Time
		last    string
		checked int
	}
	calls := map[string]preview{}
	return func(id, name, args string) {
		if name != "generate_svg" || !reg.ToolEnabled(name) {
			return
		}
		prev := calls[id]
		now := time.Now()
		if now.Before(prev.next) {
			return
		}
		// Look for new tag boundaries, including split JSON escapes.
		tail := args[max(0, min(prev.checked, len(args))-5):]
		if !strings.Contains(tail, ">") && !strings.Contains(tail, `\u003e`) && !strings.Contains(tail, `\u003E`) {
			return
		}
		prev.checked = len(args)
		frame := tools.SVGPreview(args)
		if frame != "" && frame != prev.last {
			send(map[string]string{"id": id, "svg": frame})
			prev.last = frame
		}
		if frame != "" {
			prev.next = now.Add(150 * time.Millisecond)
		}
		calls[id] = prev
	}
}
