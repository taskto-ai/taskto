package main

import (
	"context"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/oauthbrokerclient"
)

func TestManagedSignInIsWiredOnlyWhenTheOperatorNamedABroker(t *testing.T) {
	opts, store, err := integrationOptions(config.Default(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if opts.ManagedBroker != nil || opts.ManagedRefresher != nil || store != nil {
		t.Fatal("a server with no broker address has a broker, a refresher or a credential store")
	}

	cfg, err := config.Load([]string{"-managed-oauth-url", "https://broker.example.org"}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	opts, store, err = integrationOptions(cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	broker, ok := opts.ManagedBroker.(*oauthbrokerclient.Client)
	if !ok || broker == nil {
		t.Fatal("the handoff broker is not the client made from the setting")
	}
	if store == nil {
		t.Fatal("a server with a broker address has no credential store")
	}
	refresher, ok := opts.ManagedRefresher.(*oauthbrokerclient.Client)
	if !ok || refresher != broker {
		t.Fatal("the refresher is not the same client as the handoff broker")
	}
}

func TestAnUnusableBrokerAddressStopsTheServerFromStarting(t *testing.T) {
	cfg := config.Default()
	cfg.ManagedOAuthURL = "http://broker.example.org"
	if _, _, err := integrationOptions(cfg, nil, nil); err == nil {
		t.Fatal("an http broker address was accepted")
	}
}

func TestTheServerRefusesToStartWithAnUnusableBrokerAddress(t *testing.T) {
	cfg := config.Default()
	cfg.Addr = "127.0.0.1:0"
	cfg.DataDir = filepath.Join(t.TempDir(), "data")
	cfg.ManagedOAuthURL = "http://broker.example.org"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	listening := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, func(a net.Addr) { listening <- a }) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "managed sign-in broker") {
			t.Fatalf("run = %v, want the broker address error", err)
		}
	case <-listening:
		t.Fatal("the server started with an unusable broker address")
	case <-time.After(20 * time.Second):
		t.Fatal("run neither failed nor started")
	}
}
