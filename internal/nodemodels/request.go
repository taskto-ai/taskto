package nodemodels

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"

	"taskto.ai/taskto/internal/cliworker"
)

const (
	maxStops     = 16
	maxModelName = 256
)

var imageStart = regexp.MustCompile(`^data:image/(png|jpeg|gif|webp);base64,`)

type chatRequest struct {
	Model          string          `json:"model"`
	Messages       []message       `json:"messages"`
	Tools          []tool          `json:"tools,omitempty"`
	Stream         *bool           `json:"stream"`
	StreamOptions  *streamOptions  `json:"stream_options,omitempty"`
	MaxTokens      *int64          `json:"max_tokens,omitempty"`
	Temperature    *float64        `json:"temperature,omitempty"`
	TopP           *float64        `json:"top_p,omitempty"`
	Stop           *stops          `json:"stop,omitempty"`
	Seed           *int64          `json:"seed,omitempty"`
	ResponseFormat *responseFormat `json:"response_format,omitempty"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type message struct {
	Role             string     `json:"role"`
	Content          content    `json:"content"`
	Name             string     `json:"name,omitempty"`
	ToolCalls        []toolCall `json:"tool_calls,omitempty"`
	ToolCallID       string     `json:"tool_call_id,omitempty"`
	Reasoning        string     `json:"reasoning,omitempty"`
	ReasoningContent string     `json:"reasoning_content,omitempty"`
}

type toolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function calledObject `json:"function"`
}

type calledObject struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type tool struct {
	Type     string     `json:"type"`
	Function toolObject `json:"function"`
}

type toolObject struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Parameters  schema `json:"parameters,omitempty"`
	Strict      *bool  `json:"strict,omitempty"`
}

type responseFormat struct {
	Type       string      `json:"type"`
	JSONSchema *jsonSchema `json:"json_schema,omitempty"`
}

type jsonSchema struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Schema      schema `json:"schema,omitempty"`
	Strict      *bool  `json:"strict,omitempty"`
}

type part struct {
	Type     string    `json:"type"`
	Text     *string   `json:"text,omitempty"`
	ImageURL *imageURL `json:"image_url,omitempty"`
}

type imageURL struct {
	URL string `json:"url"`
}

type content struct {
	text  *string
	parts []part
}

func (c *content) UnmarshalJSON(data []byte) error {
	switch data[0] {
	case 'n':
		return nil
	case '"':
		return json.Unmarshal(data, &c.text)
	}
	return cliworker.DecodeStrict(bytes.NewReader(data), int64(len(data)), &c.parts)
}

func (c content) MarshalJSON() ([]byte, error) {
	if c.parts != nil {
		return plainJSON(c.parts)
	}
	return plainJSON(c.text)
}

type stops []string

func (s *stops) UnmarshalJSON(data []byte) error {
	if data[0] == '"' {
		*s = make(stops, 1)
		return json.Unmarshal(data, &(*s)[0])
	}
	return json.Unmarshal(data, (*[]string)(s))
}

type schema json.RawMessage

func (s *schema) UnmarshalJSON(data []byte) error {
	*s = bytes.Clone(data)
	return nil
}

func (s schema) MarshalJSON() ([]byte, error) { return s, nil }

func (s schema) valid() bool {
	if s == nil {
		return true
	}
	var root map[string]any
	return json.Unmarshal(s, &root) == nil && root != nil && staysInside(root)
}

func staysInside(value any) bool {
	switch v := value.(type) {
	case map[string]any:
		for key, inner := range v {
			if target, isText := inner.(string); isText && key == "$ref" && !strings.HasPrefix(target, "#") {
				return false
			}
			if !staysInside(inner) {
				return false
			}
		}
	case []any:
		return !slices.ContainsFunc(v, func(inner any) bool { return !staysInside(inner) })
	}
	return true
}

func plainJSON(v any) ([]byte, error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

func parseChat(body io.Reader, limit int64) (chatRequest, error) {
	var req chatRequest
	switch err := cliworker.DecodeStrict(body, limit, &req); {
	case errors.Is(err, cliworker.ErrReplyTooLarge):
		return chatRequest{}, errTooLarge
	case err != nil || !req.valid():
		return chatRequest{}, errInvalid
	}
	always := true
	req.Stream = &always
	return req, nil
}

func (r chatRequest) valid() bool {
	return validModelName(r.Model) && len(r.Messages) > 0 &&
		(r.Stream == nil || *r.Stream) &&
		(r.MaxTokens == nil || *r.MaxTokens > 0) &&
		(r.Temperature == nil || *r.Temperature >= 0 && *r.Temperature <= 2) &&
		(r.TopP == nil || *r.TopP >= 0 && *r.TopP <= 1) &&
		(r.Stop == nil || len(*r.Stop) <= maxStops) &&
		(r.ResponseFormat == nil || r.ResponseFormat.valid()) &&
		!slices.ContainsFunc(r.Messages, func(m message) bool { return !m.valid() }) &&
		!slices.ContainsFunc(r.Tools, func(t tool) bool { return !t.valid() })
}

func (m message) valid() bool {
	if slices.ContainsFunc(m.Content.parts, func(p part) bool { return !p.valid() }) {
		return false
	}
	assistant := m.Role == "assistant"
	if !assistant && (len(m.ToolCalls) > 0 || m.Reasoning != "" || m.ReasoningContent != "") || (m.Role == "tool") != (m.ToolCallID != "") {
		return false
	}
	return slices.Contains([]string{"system", "user", "assistant", "tool"}, m.Role) &&
		!slices.ContainsFunc(m.ToolCalls, func(c toolCall) bool { return c.Type != "function" || c.Function.Name == "" })
}

func (t tool) valid() bool {
	return t.Type == "function" && t.Function.Name != "" && t.Function.Parameters.valid()
}

func (f responseFormat) valid() bool {
	switch f.Type {
	case "text", "json_object":
		return f.JSONSchema == nil
	case "json_schema":
		return f.JSONSchema != nil && f.JSONSchema.Schema.valid()
	}
	return false
}

func (p part) valid() bool {
	switch p.Type {
	case "text":
		return p.Text != nil && p.ImageURL == nil
	case "image_url":
		return p.Text == nil && p.ImageURL != nil && p.ImageURL.valid()
	}
	return false
}

func (u imageURL) valid() bool {
	start := imageStart.FindString(u.URL)
	if start == "" || len(start) == len(u.URL) || strings.ContainsAny(u.URL, "\r\n") {
		return false
	}
	_, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding, strings.NewReader(u.URL[len(start):])))
	return err == nil
}

func validModelName(name string) bool {
	return name != "" && len(name) <= maxModelName && !strings.ContainsFunc(name, func(r rune) bool { return r <= ' ' || r > '~' })
}
