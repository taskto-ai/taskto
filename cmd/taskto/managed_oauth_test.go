package main

import (
	"io"
	"testing"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/oauthbrokerclient"
)

func TestManagedSignInIsWiredOnlyWhenTheOperatorNamedABroker(t *testing.T) {
	opts, err := integrationOptions(config.Default())
	if err != nil {
		t.Fatal(err)
	}
	if opts.ManagedBroker != nil || opts.ManagedRefresher != nil {
		t.Fatal("a server with no broker address has a broker or a refresher")
	}

	cfg, err := config.Load([]string{"-managed-oauth-url", "https://broker.example.org"}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	opts, err = integrationOptions(cfg)
	if err != nil {
		t.Fatal(err)
	}
	broker, ok := opts.ManagedBroker.(*oauthbrokerclient.Client)
	if !ok || broker == nil {
		t.Fatal("the handoff broker is not the client made from the setting")
	}
	refresher, ok := opts.ManagedRefresher.(*oauthbrokerclient.Client)
	if !ok || refresher != broker {
		t.Fatal("the refresher is not the same client as the handoff broker")
	}
}

func TestAnUnusableBrokerAddressStopsTheServerFromStarting(t *testing.T) {
	cfg := config.Default()
	cfg.ManagedOAuthURL = "http://broker.example.org"
	if _, err := integrationOptions(cfg); err == nil {
		t.Fatal("an http broker address was accepted")
	}
}
