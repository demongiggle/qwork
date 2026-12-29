package llm

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
)

// openAIUsageWire is the private Chat Completions usage shape. Pointer
// fields preserve presence: nil means unreported, a pointer to zero is an
// explicitly reported zero. Ported from qcode/internal/llm/openai.go.
// Only the documented detail paths are mapped:
// prompt_tokens_details.cached_tokens and
// completion_tokens_details.reasoning_tokens. No write field is mapped on
// this route: no exact Chat Completions write wire path is documented, and
// writes are never inferred from cache misses.
type openAIUsageWire struct {
	PromptTokens        *int `json:"prompt_tokens"`
	CompletionTokens    *int `json:"completion_tokens"`
	PromptTokensDetails *struct {
		CachedTokens *int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionTokensDetails *struct {
		ReasoningTokens *int `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

// mergeInto folds one usage snapshot into the accumulator by presence: only
// explicitly present fields replace earlier values. Missing or null fields
// leave earlier values intact, while an explicit zero replaces a previous
// value. UncachedInputTokens is never derived here; no exact subtraction is
// permitted without documented component semantics.
func (w *openAIUsageWire) mergeInto(acc *Usage) {
	if w == nil || acc == nil {
		return
	}
	if w.PromptTokens != nil {
		acc.InputTokens = w.PromptTokens
	}
	if w.CompletionTokens != nil {
		acc.OutputTokens = w.CompletionTokens
	}
	if w.PromptTokensDetails != nil && w.PromptTokensDetails.CachedTokens != nil {
		acc.CacheReadTokens = w.PromptTokensDetails.CachedTokens
	}
	if w.CompletionTokensDetails != nil && w.CompletionTokensDetails.ReasoningTokens != nil {
		acc.ReasoningTokens = w.CompletionTokensDetails.ReasoningTokens
	}
}

func readOpenAIStream(r io.Reader, onText StreamCallback, onArgs ToolArgumentsCallback) (Response, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), 4<<20)
	var content strings.Builder
	var data []string
	accumulated := &Usage{}
	calls := make(map[int]*openAIToolCallWire)
	var indices []int
	var seenChoice, finished bool
	for {
		if scanner.Scan() {
			line := scanner.Text()
			if field, ok := strings.CutPrefix(line, "data:"); ok {
				data = append(data, strings.TrimPrefix(field, " "))
			}
			if line != "" || len(data) == 0 {
				continue
			}
		} else if scanner.Err() != nil || len(data) == 0 {
			break
		}
		payload := strings.Join(data, "\n")
		data = data[:0]
		if payload == "[DONE]" {
			finished = true
			break
		}
		var chunk struct {
			Choices []struct {
				Index        int    `json:"index"`
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Index int `json:"index"`
						openAIToolCallWire
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
			Usage json.RawMessage `json:"usage"`
		}
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			return Response{}, fmt.Errorf("decode chat stream: %w", err)
		}
		if chunk.Error != nil {
			return Response{}, fmt.Errorf("chat stream: %s", chunk.Error.Message)
		}
		if len(chunk.Usage) != 0 {
			var wire openAIUsageWire
			if err := json.Unmarshal(chunk.Usage, &wire); err == nil {
				wire.mergeInto(accumulated)
			}
		}
		for _, choice := range chunk.Choices {
			if choice.Index != 0 {
				continue
			}
			seenChoice = true
			if choice.FinishReason != "" {
				finished = true
			}
			if text := choice.Delta.Content; text != "" {
				content.WriteString(text)
				if onText != nil {
					onText(text)
				}
			}
			for _, fragment := range choice.Delta.ToolCalls {
				call := calls[fragment.Index]
				if call == nil {
					call = &openAIToolCallWire{}
					calls[fragment.Index] = call
					indices = append(indices, fragment.Index)
				}
				call.ID += fragment.ID
				call.Function.Name += fragment.Function.Name
				call.Function.Arguments += fragment.Function.Arguments
				if onArgs != nil && call.Function.Arguments != "" {
					onArgs(call.ID, call.Function.Name, call.Function.Arguments)
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return Response{}, fmt.Errorf("read chat stream: %w", err)
	}
	if !finished || !seenChoice {
		return Response{}, fmt.Errorf("incomplete chat stream: %w", io.ErrUnexpectedEOF)
	}
	msg := Message{Role: "assistant", Content: content.String()}
	slices.Sort(indices)
	for _, index := range indices {
		msg.ToolCalls = append(msg.ToolCalls, calls[index].toolCall())
	}
	return Response{Message: msg, Usage: NormalizeUsage(accumulated)}, nil
}
