package llm

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

type responsesPartialCall struct {
	index            int
	itemID, id, name string
	streamed, final  string
	replayed         bool
}

// Some gateways omit output_index on deltas or renumber the final output.
// Prefer stable identities and only fall back to a compatible slot.
type responsesCalls []*responsesPartialCall

func (calls *responsesCalls) resolve(index int, itemID, callID string) *responsesPartialCall {
	var match *responsesPartialCall
	for _, part := range *calls {
		if (itemID != "" && part.itemID == itemID) || (callID != "" && part.id == callID) {
			match = part
			break
		}
		// A gateway can omit both identifiers on a delta for a lone call.
		sameSlot := part.index == index || (len(*calls) == 1 && (index < 0 || part.index < 0))
		if sameSlot && (itemID == "" || part.itemID == "") && (callID == "" || part.id == "") {
			match = part
		}
	}
	if match == nil {
		match = &responsesPartialCall{index: index}
		*calls = append(*calls, match)
	}
	if match.index < 0 && index >= 0 {
		match.index = index
	}
	if itemID != "" {
		match.itemID = itemID
	}
	if callID != "" {
		match.id = callID
	}
	return match
}

func emptyResponsesArgs(args string) bool {
	args = strings.TrimSpace(args)
	return len(args) >= 2 && args[0] == '{' && args[len(args)-1] == '}' && strings.TrimSpace(args[1:len(args)-1]) == ""
}

// A valid completed snapshot supersedes deltas. Gateways sometimes send an
// empty object as a placeholder, including on the last event.
func (p *responsesPartialCall) snapshot(args string) {
	if strings.TrimSpace(args) == "" {
		return
	}
	// Keep an invalid snapshot only when it is the sole evidence, so
	// finalization reports the malformed call instead of executing {}.
	if (!json.Valid([]byte(args)) || emptyResponsesArgs(args)) && (p.final != "" || p.streamed != "") {
		return
	}
	p.final = args
}

func (p *responsesPartialCall) arguments() string {
	if p.final != "" {
		return p.final
	}
	if strings.TrimSpace(p.streamed) == "" {
		return "{}"
	}
	return p.streamed
}

type responsesContentIndex struct{ output, content int }

func responsesInput(messages []Message) []any {
	items := make([]any, 0, len(messages))
	for _, message := range messages {
		switch message.Role {
		case "tool":
			items = append(items, map[string]any{"type": "function_call_output", "call_id": message.ToolCallID, "output": message.Content})
		case "assistant":
			// A completed Responses turn can contain encrypted reasoning and
			// function-call items needed by a later tool continuation. Replaying
			// the original output items is more reliable than reconstructing them.
			if saved := message.ResponseItems; len(saved) > 0 {
				for _, item := range saved {
					items = append(items, item)
				}
				continue
			}
			// Skip empty assistant text when tool calls follow: the
			// function_call items already carry the turn. Emitting an empty
			// output_text alongside them is redundant.
			if strings.TrimSpace(message.Content) != "" || len(message.ToolCalls) == 0 {
				items = append(items, responsesMessage("assistant", message.Content, nil))
			}
			for _, call := range message.ToolCalls {
				items = append(items, map[string]any{"type": "function_call", "call_id": call.ID, "name": call.Name, "arguments": string(call.Arguments)})
			}
		default:
			items = append(items, responsesMessage(message.Role, message.Content, message.Images))
		}
	}
	return items
}

func responsesMessage(role, text string, images []Image) map[string]any {
	contentType := "input_text"
	if role == "assistant" {
		// The Responses API validates assistant message content strictly:
		// only output_text (and refusal) are accepted. Sending input_text
		// here fails the second turn (after tool calls) with
		// "Invalid value: 'input_text' ... param: input[1].content[0]".
		contentType = "output_text"
	}
	content := make([]map[string]any, 0, len(images)+1)
	if text != "" || len(images) == 0 {
		content = append(content, map[string]any{"type": contentType, "text": text})
	}
	for _, image := range images {
		content = append(content, map[string]any{"type": "input_image", "image_url": "data:" + image.MediaType + ";base64," + base64.StdEncoding.EncodeToString(image.Data)})
	}
	return map[string]any{"role": role, "content": content}
}

// responsesUsageWire is the private Responses usage shape shared by the
// ChatGPT and OpenCode Go Responses routes. Pointer fields preserve
// presence: nil means unreported, a pointer to zero is an explicitly
// reported zero. Only documented detail paths are mapped:
// input_tokens_details.cached_tokens,
// input_tokens_details.cache_write_tokens (falling back to summing documented
// cache_write_tokens_details TTL buckets when cache_write_tokens is omitted),
// and output_tokens_details.reasoning_tokens. No other write path is mapped;
// writes are never inferred from cache misses.
type responsesUsageWire struct {
	InputTokens        *int `json:"input_tokens"`
	OutputTokens       *int `json:"output_tokens"`
	InputTokensDetails *struct {
		CachedTokens            *int `json:"cached_tokens"`
		CacheWriteTokens        *int `json:"cache_write_tokens"`
		CacheWriteTokensDetails *struct {
			TTL30mTokens *int `json:"ttl_30m_tokens"`
			TTL12hTokens *int `json:"ttl_12h_tokens"`
		} `json:"cache_write_tokens_details"`
	} `json:"input_tokens_details"`
	OutputTokensDetails *struct {
		ReasoningTokens *int `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

// mergeInto folds one usage snapshot into the accumulator by presence: only
// explicitly present fields replace earlier values. Missing or null fields
// leave earlier values intact, while an explicit zero replaces a previous
// value. UncachedInputTokens is never derived here; no exact subtraction is
// permitted without documented component semantics.
func (w *responsesUsageWire) mergeInto(acc *Usage) {
	if w == nil || acc == nil {
		return
	}
	if w.InputTokens != nil {
		acc.InputTokens = w.InputTokens
	}
	if w.OutputTokens != nil {
		acc.OutputTokens = w.OutputTokens
	}
	if w.InputTokensDetails != nil {
		if w.InputTokensDetails.CachedTokens != nil {
			acc.CacheReadTokens = w.InputTokensDetails.CachedTokens
		}
		if w.InputTokensDetails.CacheWriteTokens != nil {
			acc.CacheWriteTokens = w.InputTokensDetails.CacheWriteTokens
		} else if details := w.InputTokensDetails.CacheWriteTokensDetails; details != nil {
			sum := 0
			present := false
			valid := true
			for _, bucket := range []*int{details.TTL30mTokens, details.TTL12hTokens} {
				if bucket == nil {
					continue
				}
				if *bucket < 0 {
					valid = false
					break
				}
				sum += *bucket
				present = true
			}
			if present && valid {
				acc.CacheWriteTokens = IntPtr(sum)
			}
		}
	}
	if w.OutputTokensDetails != nil && w.OutputTokensDetails.ReasoningTokens != nil {
		acc.ReasoningTokens = w.OutputTokensDetails.ReasoningTokens
	}
}

// ResponsesIncompleteError reports a terminal incomplete response while
// preserving the partial completion for accounting. Reason is the server's
// incomplete_details.reason (for example max_output_tokens, content_filter).
type ResponsesIncompleteError struct {
	Reason   string
	Response Response
}

func (e *ResponsesIncompleteError) Error() string {
	if e == nil || e.Reason == "" {
		return "Responses: response incomplete"
	}
	return "Responses: response incomplete (" + e.Reason + ")"
}

// ResponsesFailedError reports a terminal failed response while preserving
// the partial completion for accounting.
type ResponsesFailedError struct {
	Message  string
	Response Response
}

func (e *ResponsesFailedError) Error() string {
	if e == nil || e.Message == "" {
		return "Responses: response failed"
	}
	return "Responses: " + e.Message
}

type responsesEventParser struct {
	onArgs          ToolArgumentsCallback
	onText          StreamCallback
	result          Message
	accumulated     *Usage
	completedOutput []json.RawMessage
	doneItems       []json.RawMessage
	responseID      string
	createdID       string
	completed       bool
	partials        responsesCalls
	argumentsErr    error
	refusalBytes    map[responsesContentIndex]int
}

func newResponsesEventParser(onText StreamCallback, onArgs ToolArgumentsCallback) *responsesEventParser {
	return &responsesEventParser{
		onArgs:       onArgs,
		onText:       onText,
		result:       Message{Role: "assistant"},
		accumulated:  &Usage{},
		refusalBytes: map[responsesContentIndex]int{},
	}
}

func (p *responsesEventParser) effectiveOutput() []json.RawMessage {
	if len(p.completedOutput) > 0 {
		return p.completedOutput
	}
	return p.doneItems
}

func (p *responsesEventParser) finalize() Response {
	output := p.effectiveOutput()
	if len(output) > 0 {
		streamed := len(p.result.Content)
		responsesCompletedOutput(&p.result, output, &p.partials, p.refusalBytes)
		if p.onText != nil && len(p.result.Content) > streamed {
			p.onText(p.result.Content[streamed:])
		}
	}
	sort.SliceStable(p.partials, func(i, j int) bool { return p.partials[i].index < p.partials[j].index })
	for _, part := range p.partials {
		if part.name == "" {
			continue
		}
		arguments := json.RawMessage(part.arguments())
		if !json.Valid(arguments) {
			p.argumentsErr = fmt.Errorf("Responses: invalid arguments for tool %q", part.name)
			continue
		}
		p.result.ToolCalls = append(p.result.ToolCalls, ToolCall{ID: part.id, Name: part.name, Arguments: arguments})
		if len(output) > 0 && !part.replayed {
			// A sparse completed snapshot can omit a streamed call. Keep it
			// paired with its tool result when replaying the raw output.
			item := map[string]string{"type": "function_call", "call_id": part.id, "name": part.name, "arguments": string(arguments)}
			if part.itemID != "" {
				item["id"] = part.itemID
			}
			raw, _ := json.Marshal(item)
			output = append(output, raw)
		}
	}
	if len(output) > 0 {
		p.result.ResponseItems = output
	}
	return Response{Message: p.result, Usage: NormalizeUsage(p.accumulated), ResponseID: p.responseID}
}

// feed processes one Responses JSON event payload (from SSE data: or a
// WebSocket text frame). It returns terminal=true once a terminal event or
// error ends the response.
func (p *responsesEventParser) feed(data []byte) (terminal bool, err error) {
	var event struct {
		Type         string          `json:"type"`
		Delta        string          `json:"delta"`
		Text         string          `json:"text"`
		Refusal      string          `json:"refusal"`
		Arguments    string          `json:"arguments"`
		ItemID       string          `json:"item_id"`
		CallID       string          `json:"call_id"`
		OutputIndex  *int            `json:"output_index"`
		ContentIndex int             `json:"content_index"`
		RawItem      json.RawMessage `json:"item"`
		Response     struct {
			ID     string            `json:"id"`
			Output []json.RawMessage `json:"output"`
			// Captured raw so malformed usage metadata cannot break
			// text generation; it is decoded leniently per snapshot.
			// responsesUsageWire stays private: wire JSON is never
			// decoded directly into the normalized Usage contract.
			Usage             json.RawMessage `json:"usage"`
			Status            string          `json:"status"`
			IncompleteDetails *struct {
				Reason string `json:"reason"`
			} `json:"incomplete_details"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"response"`
		IncompleteDetails *struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Message string `json:"message"`
		Error   *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &event); err != nil {
		return true, fmt.Errorf("decode Responses stream: %w", err)
	}
	if event.Error != nil {
		return true, fmt.Errorf("Responses: %s", event.Error.Message)
	}
	if event.Type == "error" {
		if event.Message == "" {
			return true, fmt.Errorf("Responses: stream error")
		}
		return true, fmt.Errorf("Responses: %s", event.Message)
	}
	if event.Type == "response.failed" || event.Type == "response.incomplete" || event.Type == "response.cancelled" {
		// Bare terminal events carry id/output/usage/diagnostics on the
		// event itself (unlike response.completed). Merge them before
		// finalizing so the partial preserves billed usage and any
		// output the server attached to the terminal event.
		if event.Response.ID != "" {
			p.responseID = event.Response.ID
		}
		if len(event.Response.Usage) != 0 {
			var wire responsesUsageWire
			if err := json.Unmarshal(event.Response.Usage, &wire); err == nil {
				wire.mergeInto(p.accumulated)
			}
		}
		if len(event.Response.Output) > 0 {
			p.completedOutput = event.Response.Output
		}
	}
	if event.Type == "response.failed" {
		msg := ""
		if event.Response.Error != nil {
			msg = event.Response.Error.Message
		}
		partial := p.finalize()
		return true, &ResponsesFailedError{Message: msg, Response: partial}
	}
	if event.Type == "response.cancelled" {
		partial := p.finalize()
		return true, &ResponsesFailedError{Message: "response cancelled", Response: partial}
	}
	if event.Type == "response.incomplete" {
		reason := ""
		if event.Response.IncompleteDetails != nil {
			reason = event.Response.IncompleteDetails.Reason
		}
		if reason == "" && event.IncompleteDetails != nil {
			reason = event.IncompleteDetails.Reason
		}
		partial := p.finalize()
		return true, &ResponsesIncompleteError{Reason: reason, Response: partial}
	}
	// An absent output index does not identify slot zero.
	outputIndex := -1
	if event.OutputIndex != nil {
		outputIndex = *event.OutputIndex
	}
	switch event.Type {
	case "response.created":
		// Some streams identify the response only when it opens. The
		// completed event must arrive before it can become a baseline.
		p.createdID = event.Response.ID
	case "response.output_text.delta":
		p.result.Content += event.Delta
		if p.onText != nil {
			p.onText(event.Delta)
		}
	case "response.output_text.done":
		if event.Text != "" && !strings.Contains(p.result.Content, event.Text) {
			// Done carries the full text; delta already streamed it, so
			// only fill when delta path produced nothing (defensive).
			if p.result.Content == "" {
				p.result.Content = event.Text
			}
		}
	case "response.refusal.delta", "response.refusal.done":
		index := responsesContentIndex{max(outputIndex, 0), event.ContentIndex}
		text := event.Delta
		if event.Type == "response.refusal.done" && len(event.Refusal) > p.refusalBytes[index] {
			text = event.Refusal[p.refusalBytes[index]:]
		}
		if text != "" {
			p.refusalBytes[index] += len(text)
			p.result.Content += text
			if p.onText != nil {
				p.onText(text)
			}
		}
	case "response.output_item.added", "response.output_item.done":
		if len(event.RawItem) > 0 && string(event.RawItem) != "null" {
			var item struct {
				ID        string `json:"id"`
				Type      string `json:"type"`
				CallID    string `json:"call_id"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}
			if json.Unmarshal(event.RawItem, &item) == nil {
				if event.Type == "response.output_item.done" {
					p.doneItems = append(p.doneItems, append(json.RawMessage(nil), event.RawItem...))
				}
				if item.Type == "function_call" {
					part := p.partials.resolve(outputIndex, item.ID, item.CallID)
					if item.Name != "" {
						part.name = item.Name
					}
					if event.Type == "response.output_item.done" {
						part.snapshot(item.Arguments)
					} else if part.streamed == "" && !emptyResponsesArgs(item.Arguments) {
						part.streamed = item.Arguments
					}
				}
			}
		}
	case "response.function_call_arguments.delta":
		part := p.partials.resolve(outputIndex, event.ItemID, event.CallID)
		part.streamed += event.Delta
		if p.onArgs != nil {
			p.onArgs(part.id, part.name, part.streamed)
		}
	case "response.function_call_arguments.done":
		args := event.Arguments
		if args == "" {
			args = event.Text
		}
		p.partials.resolve(outputIndex, event.ItemID, event.CallID).snapshot(args)
	case "response.completed":
		p.completed = true
		p.completedOutput = event.Response.Output
		if event.Response.ID != "" {
			p.responseID = event.Response.ID
		} else if p.responseID == "" {
			p.responseID = p.createdID
		}
		if len(event.Response.Usage) != 0 {
			var wire responsesUsageWire
			if err := json.Unmarshal(event.Response.Usage, &wire); err == nil {
				wire.mergeInto(p.accumulated)
			}
		}
		if event.Response.Status == "incomplete" {
			reason := ""
			if event.Response.IncompleteDetails != nil {
				reason = event.Response.IncompleteDetails.Reason
			}
			partial := p.finalize()
			return true, &ResponsesIncompleteError{Reason: reason, Response: partial}
		}
		if event.Response.Status == "failed" {
			msg := ""
			if event.Response.Error != nil {
				msg = event.Response.Error.Message
			}
			partial := p.finalize()
			return true, &ResponsesFailedError{Message: msg, Response: partial}
		}
		return true, nil
	}
	return false, nil
}

func (p *responsesEventParser) finish() (Response, error) {
	if !p.completed {
		return p.finalize(), fmt.Errorf("Responses stream ended before completion: %w", io.ErrUnexpectedEOF)
	}
	resp := p.finalize()
	return resp, p.argumentsErr
}

func parseResponsesStream(reader io.Reader, onText StreamCallback, onArgs ToolArgumentsCallback) (Response, error) {
	parser := newResponsesEventParser(onText, onArgs)
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}
		if _, err := parser.feed([]byte(data)); err != nil {
			var failed *ResponsesFailedError
			var incomplete *ResponsesIncompleteError
			if errors.As(err, &failed) {
				return failed.Response, err
			}
			if errors.As(err, &incomplete) {
				return incomplete.Response, err
			}
			return parser.finalize(), err
		}
	}
	if err := scanner.Err(); err != nil {
		return parser.finalize(), err
	}
	return parser.finish()
}

func responsesCompletedOutput(result *Message, output []json.RawMessage, partials *responsesCalls, refusalBytes map[responsesContentIndex]int) {
	fillText := result.Content == ""
	for index, raw := range output {
		var item struct {
			ID        string `json:"id"`
			Type      string `json:"type"`
			CallID    string `json:"call_id"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
			Content   []struct {
				Type    string `json:"type"`
				Text    string `json:"text"`
				Refusal string `json:"refusal"`
			} `json:"content"`
		}
		if json.Unmarshal(raw, &item) != nil {
			continue
		}
		if item.Type == "function_call" {
			part := partials.resolve(index, item.ID, item.CallID)
			if item.Name != "" {
				part.name = item.Name
			}
			part.snapshot(item.Arguments)
			part.replayed = true
			if args := part.arguments(); args != item.Arguments || item.CallID != part.id || item.Name != part.name {
				// Preserve provider-specific fields (including the item id) while
				// ensuring the replay describes the call actually executed.
				var fields map[string]json.RawMessage
				if json.Unmarshal(raw, &fields) == nil {
					fields["arguments"], _ = json.Marshal(args)
					fields["call_id"], _ = json.Marshal(part.id)
					fields["name"], _ = json.Marshal(part.name)
					output[index], _ = json.Marshal(fields)
				}
			}
			continue
		}
		if item.Type != "message" {
			continue
		}
		for contentIndex, block := range item.Content {
			switch block.Type {
			case "output_text":
				if fillText {
					result.Content += block.Text
				}
			case "refusal":
				streamed := refusalBytes[responsesContentIndex{index, contentIndex}]
				if len(block.Refusal) > streamed {
					result.Content += block.Refusal[streamed:]
				}
			}
		}
	}
}
