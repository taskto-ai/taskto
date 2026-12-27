package main

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"time"
)

const (
	signInCheckEvery = 15 * time.Second
	signInReplyLimit = 1 << 20
)

func offersBrowserSignIn(ctx context.Context, server string) (offered, answered bool) {
	ctx, cancel := context.WithTimeout(ctx, offersWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server+"/api/login/methods", nil)
	if err != nil {
		return false, false
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return false, false
	}
	defer func() { _ = resp.Body.Close() }()
	kind, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" || resp.StatusCode != http.StatusOK {
		return false, false
	}
	var methods struct {
		Password *bool `json:"password"`
		Desktop  bool  `json:"desktop_sign_in"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, signInReplyLimit)).Decode(&methods) != nil || methods.Password == nil {
		return false, false
	}
	return methods.Desktop, true
}

func offerWhenAnswered(ctx context.Context, every time.Duration, ask func(context.Context) (offered, answered bool), offer func()) {
	for {
		offered, answered := ask(ctx)
		if offered {
			offer()
		}
		if answered {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}
