package nodemodels

import (
	"encoding/json"
	"unicode/utf8"
)

type chunk struct {
	Choices []chunkChoice `json:"choices"`
	Usage   *chunkUsage   `json:"usage,omitempty"`
	Error   any           `json:"error,omitempty"`
}

type chunkChoice struct {
	Index        int64       `json:"index"`
	Delta        *chunkDelta `json:"delta"`
	FinishReason *string     `json:"finish_reason"`
}

type chunkDelta struct {
	Role             string          `json:"role,omitempty"`
	Content          *string         `json:"content,omitempty"`
	Reasoning        *string         `json:"reasoning,omitempty"`
	ReasoningContent *string         `json:"reasoning_content,omitempty"`
	ToolCalls        []chunkToolCall `json:"tool_calls,omitempty"`
}

type chunkToolCall struct {
	Index    *int64         `json:"index,omitempty"`
	ID       string         `json:"id,omitempty"`
	Type     string         `json:"type,omitempty"`
	Function *chunkFunction `json:"function,omitempty"`
}

type chunkFunction struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

type chunkUsage struct {
	Prompt     *int64 `json:"prompt_tokens"`
	Completion *int64 `json:"completion_tokens"`
}

var finishReasons = map[string]bool{"stop": true, "length": true, "tool_calls": true, "function_call": true, "content_filter": true}

func rebuiltChunk(data []byte) (rebuilt []byte, last bool, err error) {
	var c chunk
	if !utf8.Valid(data) || json.Unmarshal(data, &c) != nil || c.Error != nil || !c.valid() {
		return nil, false, errReply
	}
	if c.Choices == nil {
		c.Choices = []chunkChoice{}
	}
	if !c.Usage.known() {
		c.Usage = nil
	}
	rebuilt, err = plainJSON(c)
	return rebuilt, len(c.Choices) == 1 && c.Choices[0].finishes(), err
}

func (c chunk) valid() bool {
	if len(c.Choices) > 1 {
		return false
	}
	for _, choice := range c.Choices {
		if choice.Index != 0 || choice.finishes() && !finishReasons[*choice.FinishReason] || !choice.Delta.valid() {
			return false
		}
	}
	return true
}

func (c chunkChoice) finishes() bool { return c.FinishReason != nil && *c.FinishReason != "" }

func (d *chunkDelta) valid() bool {
	if d == nil {
		return true
	}
	if d.Role != "" && d.Role != "assistant" {
		return false
	}
	for _, call := range d.ToolCalls {
		if call.Type != "" && call.Type != "function" || call.Index != nil && *call.Index < 0 {
			return false
		}
	}
	return true
}

func (u *chunkUsage) known() bool {
	return u != nil && counted(u.Prompt) && counted(u.Completion)
}

func counted(n *int64) bool { return n != nil && *n >= 0 && *n <= 1<<40 }
