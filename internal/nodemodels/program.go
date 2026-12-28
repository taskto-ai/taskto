package nodemodels

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/ownport"
)

const (
	chatPath         = "/v1/chat/completions"
	openAIModelsPath = "/v1/models"
	ollamaTagsPath   = "/api/tags"
	ollamaLoadedPath = "/api/ps"
	ollamaShowPath   = "/api/show"
	studioModelsPath = "/api/v1/models"

	programAgent   = "taskto-node"
	eventStream    = "text/event-stream"
	dialWait       = 5 * time.Second
	metadataWait   = 10 * time.Second
	metadataLimit  = 1 << 20
	maxModels      = 100
	maxDisplayName = 200
	loggedWords    = 1 << 10
)

var errNoSuchPath = errors.New("the program has no such path")

func (d Declared) ask(ctx context.Context, method, path, accept string, body []byte) (*http.Response, error) {
	if !d.valid() {
		return nil, errOff
	}
	if ownport.Held(d.Address.Port()) {
		return nil, errOwnPort
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: dialWait}).DialContext(ctx, "tcp", d.Address.String())
		},
		DisableCompression:     true,
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: 64 << 10,
	}
	var sent io.Reader
	if body != nil {
		sent = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+d.Address.String()+path, sent)
	if err != nil {
		return nil, errInvalid
	}
	req.Header.Set("User-Agent", programAgent)
	req.Header.Set("Accept", accept)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if d.Key.Set() {
		req.Header.Set("Authorization", "Bearer "+d.Key.Reveal())
	}
	res, err := transport.RoundTrip(req)
	if err != nil {
		return nil, failed(ctx, errSilent)
	}
	if err := d.refused(res); err != nil {
		_ = res.Body.Close()
		return nil, err
	}
	return res, nil
}

func (d Declared) refused(res *http.Response) error {
	switch status := res.StatusCode; {
	case status == http.StatusOK:
		return nil
	case status >= 300 && status < 400:
		return errRedirect
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return errKey
	case status == http.StatusNotFound:
		return errNoSuchPath
	default:
		words, _ := io.ReadAll(io.LimitReader(res.Body, loggedWords+maxKey))
		d.log(status, string(words))
		return errProgram
	}
}

func (d Declared) log(status int, words string) {
	if d.Key.in(words) {
		words = d.Key.String()
	}
	slog.Warn("nodemodels: the program refused or failed", "program", string(d.Program), "status", status, "said", strings.ToValidUTF8(words[:min(len(words), loggedWords)], "?"))
}

func failed(ctx context.Context, otherwise error) error {
	if ctx.Err() == nil {
		return otherwise
	}
	cause := context.Cause(ctx)
	if errors.Is(cause, context.DeadlineExceeded) {
		return errSlow
	}
	return cause
}

func (d Declared) read(ctx context.Context, method, path string, body []byte, into any) error {
	ctx, cancel := context.WithTimeout(ctx, metadataWait)
	defer cancel()
	reply, err := d.ask(ctx, method, path, "application/json", body)
	if err != nil {
		return err
	}
	defer func() { _ = reply.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(reply.Body, metadataLimit+1))
	switch {
	case err != nil:
		return failed(ctx, errReply)
	case len(data) > metadataLimit:
		return errLong
	case !utf8.Valid(data) || json.Unmarshal(data, into) != nil:
		return errReply
	}
	return nil
}

func (d Declared) offered(ctx context.Context) ([]Model, error) {
	list := d.ollamaModels
	switch d.Program {
	case LMStudio:
		list = d.studioModels
	case Other:
		list = d.otherModels
	}
	models, err := list(ctx)
	if errors.Is(err, errNoSuchPath) {
		return nil, errReply
	}
	if err != nil {
		return nil, err
	}
	kept := make([]Model, 0, min(len(models), maxModels))
	seen := map[string]bool{}
	for _, m := range models {
		if len(kept) == maxModels {
			break
		}
		if seen[m.ID] || !validModelName(m.ID) || d.Key.in(m.ID) {
			continue
		}
		if !validDisplayName(m.Name) || d.Key.in(m.Name) {
			m.Name = m.ID
		}
		seen[m.ID] = true
		kept = append(kept, m)
	}
	return kept, nil
}

func (d Declared) offers(ctx context.Context, model string) error {
	models, err := d.offered(ctx)
	if err != nil {
		return err
	}
	at := slices.IndexFunc(models, func(m Model) bool { return m.ID == model })
	if at < 0 {
		return errMissing
	}
	if d.Program != Ollama {
		return nil
	}
	switch answers, err := d.ollamaShow(ctx, &models[at]); {
	case errors.Is(err, errNoSuchPath):
		return errMissing
	case err != nil:
		return err
	case !answers:
		return errMissing
	}
	return nil
}

func (d Declared) describe(ctx context.Context) ([]Model, error) {
	models, err := d.offered(ctx)
	if err != nil || d.Program != Ollama {
		return models, err
	}
	return d.ollamaFacts(ctx, models)
}

func validDisplayName(name string) bool {
	return strings.TrimSpace(name) != "" && len(name) <= maxDisplayName && utf8.ValidString(name) && !strings.ContainsFunc(name, func(r rune) bool { return r < ' ' || r == 0x7f || r == utf8.RuneError })
}

func tokens(n int64) *int64 {
	if n <= 0 || n > 1<<40 {
		return nil
	}
	return &n
}

type ollamaTags struct {
	Models []struct {
		Name       string `json:"name"`
		RemoteHost string `json:"remote_host"`
		RemoteName string `json:"remote_model"`
	} `json:"models"`
}

func runsInACloud(name string) bool {
	name = strings.ToLower(name)
	return strings.HasSuffix(name, ":cloud") || strings.HasSuffix(name, "-cloud")
}

func (d Declared) ollamaModels(ctx context.Context) ([]Model, error) {
	var tags ollamaTags
	if err := d.read(ctx, http.MethodGet, ollamaTagsPath, nil, &tags); err != nil {
		return nil, err
	}
	var models []Model
	for _, m := range tags.Models {
		if m.RemoteHost == "" && m.RemoteName == "" && !runsInACloud(m.Name) {
			models = append(models, Model{ID: m.Name, Name: m.Name})
		}
	}
	return models, nil
}

func (d Declared) ollamaFacts(ctx context.Context, models []Model) ([]Model, error) {
	var loaded struct {
		Models []struct {
			Name    string `json:"name"`
			Context int64  `json:"context_length"`
		} `json:"models"`
	}
	if err := d.read(ctx, http.MethodGet, ollamaLoadedPath, nil, &loaded); err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		loaded.Models = nil
	}
	kept := make([]Model, 0, len(models))
	for _, m := range models {
		for _, running := range loaded.Models {
			if running.Name == m.ID {
				m.Context = tokens(running.Context)
			}
		}
		answers, err := d.ollamaShow(ctx, &m)
		if err != nil && ctx.Err() != nil {
			return nil, err
		}
		if answers {
			kept = append(kept, m)
		}
	}
	return kept, nil
}

func (d Declared) ollamaShow(ctx context.Context, m *Model) (answers bool, err error) {
	body, err := plainJSON(map[string]string{"model": m.ID})
	if err != nil {
		return true, err
	}
	var shown struct {
		Capabilities []string                   `json:"capabilities"`
		Info         map[string]json.RawMessage `json:"model_info"`
		RemoteHost   string                     `json:"remote_host"`
		RemoteName   string                     `json:"remote_model"`
	}
	if err := d.read(ctx, http.MethodPost, ollamaShowPath, body, &shown); err != nil {
		return true, err
	}
	var family string
	var most int64
	if json.Unmarshal(shown.Info["general.architecture"], &family) == nil && json.Unmarshal(shown.Info[family+".context_length"], &most) == nil {
		m.ContextMax = tokens(most)
	}
	if shown.Capabilities != nil {
		tools, images := slices.Contains(shown.Capabilities, "tools"), slices.Contains(shown.Capabilities, "vision")
		m.Tools, m.Images = &tools, &images
	}
	local := shown.RemoteHost == "" && shown.RemoteName == ""
	return local && (shown.Capabilities == nil || slices.Contains(shown.Capabilities, "completion")), nil
}

func (d Declared) studioModels(ctx context.Context) ([]Model, error) {
	var listed struct {
		Models []struct {
			Type   string `json:"type"`
			Key    string `json:"key"`
			Name   string `json:"display_name"`
			Most   int64  `json:"max_context_length"`
			Loaded []struct {
				Config struct {
					Context int64 `json:"context_length"`
				} `json:"config"`
			} `json:"loaded_instances"`
			Can *struct {
				Vision *bool `json:"vision"`
				Tools  *bool `json:"trained_for_tool_use"`
			} `json:"capabilities"`
		} `json:"models"`
	}
	err := d.read(ctx, http.MethodGet, studioModelsPath, nil, &listed)
	if errors.Is(err, errNoSuchPath) {
		return d.olderStudioModels(ctx)
	}
	if err != nil {
		return nil, err
	}
	var models []Model
	for _, m := range listed.Models {
		if m.Type != "llm" {
			continue
		}
		model := Model{ID: m.Key, Name: m.Name, ContextMax: tokens(m.Most)}
		for _, instance := range m.Loaded {
			if used := tokens(instance.Config.Context); used != nil && (model.Context == nil || *used < *model.Context) {
				model.Context = used
			}
		}
		if m.Can != nil {
			model.Tools, model.Images = m.Can.Tools, m.Can.Vision
		}
		models = append(models, model)
	}
	return models, nil
}

func (d Declared) olderStudioModels(ctx context.Context) ([]Model, error) {
	var listed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := d.read(ctx, http.MethodGet, openAIModelsPath, nil, &listed); err != nil {
		return nil, err
	}
	var models []Model
	for _, m := range listed.Data {
		if !strings.HasPrefix(m.ID, "text-embedding-") {
			models = append(models, Model{ID: m.ID, Name: m.ID})
		}
	}
	return models, nil
}
