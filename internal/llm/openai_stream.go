package llm

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
)

func readOpenAIStream(r io.Reader, onText StreamCallback) (Response, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), 4<<20)
	var content strings.Builder
	var data []string
	var usage *Usage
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
			Usage *struct {
				PromptTokens     int `json:"prompt_tokens"`
				CompletionTokens int `json:"completion_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			return Response{}, fmt.Errorf("decode chat stream: %w", err)
		}
		if chunk.Error != nil {
			return Response{}, fmt.Errorf("chat stream: %s", chunk.Error.Message)
		}
		if chunk.Usage != nil {
			usage = &Usage{InputTokens: chunk.Usage.PromptTokens, OutputTokens: chunk.Usage.CompletionTokens}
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
	return Response{Message: msg, Usage: usage}, nil
}
