package main

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"time"

	"taskto.ai/taskto/internal/egress"
)

const (
	offersWait       = 8 * time.Second
	offersReplyLimit = 4096
	thisComputer     = "127.0.0.0/8,::1/128"
)

func pairingIsOff(server string) bool {
	u, err := url.Parse(server)
	if err != nil {
		return false
	}
	policy := "public," + thisComputer
	if u.Scheme == "http" {
		policy = thisComputer
	}
	client := egress.MustParse(policy).Client(offersWait)
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), offersWait)
	defer cancel()
	page, _ := fetch(ctx, client, server+"/node/tunnel")
	if page != "text/html" {
		return false
	}
	kind, body := fetch(ctx, client, server+"/healthz")
	return kind == "application/json" && isTasktoHealth(body)
}

func fetch(ctx context.Context, client *http.Client, address string) (string, []byte) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return "", nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", nil
	}
	kind, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil {
		return "", nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, offersReplyLimit))
	if err != nil {
		return "", nil
	}
	return kind, body
}

func isTasktoHealth(body []byte) bool {
	var health struct {
		Status   string `json:"status"`
		Version  string `json:"version"`
		Database string `json:"database"`
		Agent    string `json:"agent"`
	}
	return json.Unmarshal(body, &health) == nil && health.Status != "" && health.Version != "" && health.Database != "" && health.Agent != ""
}
