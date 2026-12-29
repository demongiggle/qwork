package llm

import (
	"crypto/rand"
	"encoding/json"
	"strings"
)

// Native Ollama tool calls arrive with complete argument objects. Use a
// dedicated text fence for this one tool so the XML can stream token by token.
// Ordinary SVG examples and non-streaming calls retain their usual behavior.
const ollamaSVGMarker = "```qwork-svg"
const ollamaSVGInstruction = "\n\nFor generate_svg only, use this streaming tool syntax. To create or revise an SVG, start your response with exactly the following fence, replacing drawing.svg with a plain .svg filename and the contents with complete XML up to 1 MiB. No introduction, other tools or trailing prose in this response. Use internal references only, no scripts or event handlers. The app validates and saves it as generate_svg and returns the tool result. For code examples use a normal svg fence.\n" +
	ollamaSVGMarker + " drawing.svg\n<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 100 100\">...</svg>\n```"

type ollamaSVGStream struct {
	text         StreamCallback
	observe      ToolArgumentsCallback
	pending      strings.Builder
	args         strings.Builder
	id, filename string
	ordinary     bool
}

func (s *ollamaSVGStream) write(delta string) {
	if s.ordinary {
		s.text(delta)
		return
	}
	if s.id == "" {
		s.pending.WriteString(delta)
		prefix := strings.TrimLeft(s.pending.String(), " \t\r\n")
		if strings.HasPrefix(ollamaSVGMarker, prefix) {
			return
		}
		line, body, complete := strings.Cut(prefix, "\n")
		fields := strings.Fields(line)
		if strings.HasPrefix(line, ollamaSVGMarker) && !complete && len(line) < 512 {
			return
		}
		if !complete || len(fields) != 2 || fields[0] != ollamaSVGMarker || !strings.HasSuffix(strings.ToLower(fields[1]), ".svg") {
			s.ordinary = true
			s.text(s.pending.String())
			s.pending.Reset()
			return
		}
		s.id = "svg_" + rand.Text()
		s.filename = fields[1]
		s.args.WriteString(`{"svg":"`)
		delta = body
		s.pending.Reset()
	}
	// Append just the new escaped fragment. The observer receives a snapshot
	// sharing the builder's storage, even for large drawings.
	encoded, _ := json.Marshal(delta)
	s.args.Write(encoded[1 : len(encoded)-1])
	s.observe(s.id, "generate_svg", s.args.String())
}

func (s *ollamaSVGStream) finish(msg *Message) {
	if s.ordinary {
		return
	}
	if s.id == "" {
		if s.pending.Len() > 0 {
			s.text(s.pending.String())
		}
		return
	}
	_, body, _ := strings.Cut(strings.TrimSpace(msg.Content), "\n")
	source, closed := strings.CutSuffix(strings.TrimSpace(body), "\n```")
	if !closed || len(msg.ToolCalls) > 0 {
		// A truncated example or a mixed response must not write a file.
		s.text(msg.Content)
		return
	}
	args, _ := json.Marshal(map[string]string{"filename": s.filename, "svg": strings.TrimSpace(source)})
	msg.Content = ""
	msg.ToolCalls = []ToolCall{{ID: s.id, Name: "generate_svg", Arguments: args}}
}
