package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/oauthbroker"
	"taskto.ai/taskto/internal/oauthhandoff"
)

const oauthBrokerUsage = "usage: taskto oauth-broker -origin https://broker.example.com -google-client-id-file file -google-client-secret-file file -instance-tokens-file file [-listen addr] [-metrics-listen addr] [-trusted-proxies list] [-capacity n] [-lifetime duration] | -health"

const (
	defaultBrokerListen   = "127.0.0.1:8090"
	defaultBrokerCapacity = 4000
	defaultBrokerLifetime = 10 * time.Minute
	maxBrokerCapacity     = 20000
	brokerDrain           = 20 * time.Second
	brokerSweepEvery      = time.Minute
	brokerSecretLimit     = 4 << 10
	brokerInstancesLimit  = 256 << 10
)

var (
	brokerHealthTimeout = 3 * time.Second
	newBrokerStore      = oauthhandoff.New
	serveBroker         = serveOAuthBroker
	mappedIPv4Base      = netip.MustParseAddr("::ffff:0.0.0.0")
)

type oauthBrokerSettings struct {
	listen, metricsListen, origin, idFile, secretFile, instancesFile string
	trusted                                                          []netip.Prefix
	capacity                                                         int
	lifetime                                                         time.Duration
	health                                                           bool
}

func runOAuthBroker(ctx context.Context, args []string, getenv func(string) string, stderr io.Writer, listening func(net.Addr)) error {
	settings, err := parseOAuthBroker(args, getenv, stderr)
	if err != nil {
		return err
	}
	if settings.health {
		return checkBrokerHealth(ctx, settings.listen)
	}
	clientID, err := readBrokerSecretFile(settings.idFile, "the Google client ID file")
	if err != nil {
		return err
	}
	clientSecret, err := readBrokerSecretFile(settings.secretFile, "the Google client secret file")
	if err != nil {
		return err
	}
	google, err := oauthbroker.NewGoogle(settings.origin, clientID, clientSecret, brokerEgress())
	if err != nil {
		return errors.New("-origin must be the broker's https origin, with no path, query or credentials")
	}
	store, err := newBrokerStore(settings.capacity, settings.lifetime)
	if err != nil {
		return errors.New("-capacity or -lifetime is out of range")
	}
	instances, err := readBrokerInstances(settings.instancesFile)
	if err != nil {
		return err
	}
	handler := oauthbroker.NewWithOptions(store, google, oauthbroker.Options{TrustedProxies: settings.trusted, Instances: instances})
	ln, err := listenBroker(ctx, settings.listen)
	if err != nil {
		return errors.New("can't listen on the -listen address")
	}
	var metricsLn net.Listener
	if settings.metricsListen != "" {
		if metricsLn, err = listenBroker(ctx, settings.metricsListen); err != nil {
			_ = ln.Close()
			return errors.New("can't listen on the -metrics-listen address")
		}
	}
	if listening != nil {
		listening(ln.Addr())
	}
	log := slog.New(slog.NewTextHandler(stderr, nil))
	log.Info("oauth broker started", "listen", ln.Addr().String(), "trusted_proxies", len(settings.trusted), "instances", instances.Len(), "capacity", settings.capacity, "lifetime", settings.lifetime.String())
	if metricsLn != nil {
		stopMetrics := serveBrokerMetrics(metricsLn, handler.Metrics(), log)
		defer stopMetrics()
	}
	return serveBroker(ctx, ln, brokerMux(handler), store.Cleanup, brokerSweepEvery, brokerDrain, log)
}

func parseOAuthBroker(args []string, getenv func(string) string, stderr io.Writer) (oauthBrokerSettings, error) {
	s := oauthBrokerSettings{
		listen:   defaultBrokerListen,
		capacity: defaultBrokerCapacity,
		lifetime: defaultBrokerLifetime,
	}
	var proxies string
	fs := flag.NewFlagSet("taskto oauth-broker", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {
		fs.SetOutput(stderr)
		fmt.Fprintln(stderr, oauthBrokerUsage)
		fs.PrintDefaults()
		fs.SetOutput(io.Discard)
	}
	fs.StringVar(&s.listen, "listen", s.listen, "the address to listen on, plain HTTP behind the reverse proxy (env TASKTO_OAUTH_BROKER_LISTEN)")
	fs.StringVar(&s.metricsListen, "metrics-listen", "", "an address to serve GET /metrics on, a listener of its own that is not behind the reverse proxy; off by default (env TASKTO_OAUTH_BROKER_METRICS_LISTEN)")
	fs.StringVar(&s.origin, "origin", "", "the broker's own https origin, which the Google callback is built on (env TASKTO_OAUTH_BROKER_ORIGIN)")
	fs.StringVar(&s.idFile, "google-client-id-file", "", "a file holding the Google OAuth client ID (env TASKTO_OAUTH_BROKER_GOOGLE_CLIENT_ID_FILE)")
	fs.StringVar(&s.secretFile, "google-client-secret-file", "", "a file holding the Google OAuth client secret, readable by its owner only (env TASKTO_OAUTH_BROKER_GOOGLE_CLIENT_SECRET_FILE)")
	fs.StringVar(&s.instancesFile, "instance-tokens-file", "", "a file listing, one per line, an instance id and the SHA-256 of its secret in lowercase hex, readable by its owner only (env TASKTO_OAUTH_BROKER_INSTANCE_TOKENS_FILE)")
	fs.StringVar(&proxies, "trusted-proxies", "", "the reverse proxy's address or addresses whose X-Forwarded-For is believed; none by default (env TASKTO_OAUTH_BROKER_TRUSTED_PROXIES)")
	fs.IntVar(&s.capacity, "capacity", s.capacity, "how many handoffs the broker holds in memory (env TASKTO_OAUTH_BROKER_CAPACITY)")
	fs.DurationVar(&s.lifetime, "lifetime", s.lifetime, "how long a handoff lives (env TASKTO_OAUTH_BROKER_LIFETIME)")
	fs.BoolVar(&s.health, "health", false, "ask the running broker on its listen address whether it is up, and exit")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return s, err
		}
		return s, errors.New("an argument isn't valid (usage is above)")
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return s, errors.New("no arguments besides the flags")
	}
	flagged := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { flagged[f.Name] = true })
	fromEnv := func(flagName, variable string, into *string) {
		if v := getenv(variable); v != "" && !flagged[flagName] {
			*into = v
		}
	}
	fromEnv("listen", "TASKTO_OAUTH_BROKER_LISTEN", &s.listen)
	if _, _, err := net.SplitHostPort(s.listen); err != nil {
		return s, errors.New("-listen isn't a host:port address")
	}
	if s.health {
		return s, nil
	}
	fromEnv("metrics-listen", "TASKTO_OAUTH_BROKER_METRICS_LISTEN", &s.metricsListen)
	if s.metricsListen != "" {
		if _, _, err := net.SplitHostPort(s.metricsListen); err != nil {
			return s, errors.New("-metrics-listen isn't a host:port address")
		}
		if s.metricsListen == s.listen {
			return s, errors.New("-metrics-listen must not be the -listen address: the counters are not for the reverse proxy")
		}
	}
	fromEnv("origin", "TASKTO_OAUTH_BROKER_ORIGIN", &s.origin)
	fromEnv("google-client-id-file", "TASKTO_OAUTH_BROKER_GOOGLE_CLIENT_ID_FILE", &s.idFile)
	fromEnv("google-client-secret-file", "TASKTO_OAUTH_BROKER_GOOGLE_CLIENT_SECRET_FILE", &s.secretFile)
	fromEnv("instance-tokens-file", "TASKTO_OAUTH_BROKER_INSTANCE_TOKENS_FILE", &s.instancesFile)
	fromEnv("trusted-proxies", "TASKTO_OAUTH_BROKER_TRUSTED_PROXIES", &proxies)
	if s.origin == "" || s.idFile == "" || s.secretFile == "" || s.instancesFile == "" {
		return s, errors.New("-origin, -google-client-id-file, -google-client-secret-file and -instance-tokens-file are required")
	}
	if v := getenv("TASKTO_OAUTH_BROKER_CAPACITY"); v != "" && !flagged["capacity"] {
		n, err := strconv.Atoi(v)
		if err != nil {
			return s, errors.New("TASKTO_OAUTH_BROKER_CAPACITY isn't a number")
		}
		s.capacity = n
	}
	if v := getenv("TASKTO_OAUTH_BROKER_LIFETIME"); v != "" && !flagged["lifetime"] {
		d, err := time.ParseDuration(v)
		if err != nil {
			return s, errors.New("TASKTO_OAUTH_BROKER_LIFETIME isn't a duration such as 10m")
		}
		s.lifetime = d
	}
	prefixes, err := config.ParseTrustedProxies(proxies)
	if err != nil {
		return s, errors.New("-trusted-proxies isn't a list of addresses or CIDR prefixes")
	}
	for i, p := range prefixes {
		if p.Addr().Is6() && p.Bits() < 96 && p.Contains(mappedIPv4Base) {
			return s, errors.New("-trusted-proxies is too broad: list the reverse proxy's address only")
		}
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
			prefixes[i] = p
		}
		if (p.Addr().Is4() && p.Bits() < 24) || (!p.Addr().Is4() && p.Bits() < 64) {
			return s, errors.New("-trusted-proxies is too broad: list the reverse proxy's address only")
		}
	}
	s.trusted = prefixes
	if s.lifetime <= 0 || s.lifetime > 15*time.Minute || s.capacity > maxBrokerCapacity || s.capacity < oauthbroker.MinCapacity(s.lifetime) {
		return s, fmt.Errorf("-lifetime must be up to 15m, and -capacity from %d (the start allowance over one lifetime) to %d", oauthbroker.MinCapacity(s.lifetime), maxBrokerCapacity)
	}
	return s, nil
}

var listenBroker = func(ctx context.Context, address string) (net.Listener, error) {
	return (&net.ListenConfig{}).Listen(ctx, "tcp", address)
}

func brokerEgress() egress.Policy { return egress.MustParse("public") }

func readBrokerFile(path, what string, limit int) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("%s can't be opened", what)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s isn't a regular file", what)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s is readable by its group or others: make it owner-only (mode 0400)", what)
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil || len(raw) > limit {
		return nil, fmt.Errorf("%s can't be read or is over %d bytes", what, limit)
	}
	return raw, nil
}

func readBrokerSecretFile(path, what string) (string, error) {
	raw, err := readBrokerFile(path, what, brokerSecretLimit)
	if err != nil {
		return "", err
	}
	value := strings.TrimSuffix(string(raw), "\n")
	if value == "" {
		return "", fmt.Errorf("%s is empty", what)
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x21 || value[i] > 0x7e {
			return "", fmt.Errorf("%s holds a character that isn't printable ASCII", what)
		}
	}
	return value, nil
}

func readBrokerInstances(path string) (*oauthbroker.Instances, error) {
	const what = "the instance tokens file"
	raw, err := readBrokerFile(path, what, brokerInstancesLimit)
	if err != nil {
		return nil, err
	}
	for _, c := range raw {
		if c != '\n' && (c < 0x20 || c > 0x7e) {
			return nil, fmt.Errorf("%s holds a character that isn't printable ASCII", what)
		}
	}
	return oauthbroker.ParseInstances(raw)
}

func brokerMux(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" && r.Method == http.MethodGet {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = io.WriteString(w, "ok")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func brokerMetricsMux(metrics http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path != "/metrics":
			http.NotFound(w, r)
		case r.Method != http.MethodGet:
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		default:
			metrics.ServeHTTP(w, r)
		}
	})
}

func serveBrokerMetrics(ln net.Listener, metrics http.Handler, logger *slog.Logger) (stop func()) {
	srv := &http.Server{
		Handler:                      brokerMetricsMux(metrics),
		DisableGeneralOptionsHandler: true,
		ReadHeaderTimeout:            5 * time.Second,
		ReadTimeout:                  10 * time.Second,
		WriteTimeout:                 10 * time.Second,
		IdleTimeout:                  30 * time.Second,
		MaxHeaderBytes:               4 << 10,
		ErrorLog:                     log.New(fixedErrorLog{logger}, "", 0),
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			logger.Warn("the metrics server stopped")
		}
	}()
	return func() {
		_ = srv.Close()
		<-done
	}
}

type fixedErrorLog struct{ log *slog.Logger }

func (l fixedErrorLog) Write(p []byte) (int, error) {
	l.log.Warn("the http server reported an error")
	return len(p), nil
}

func serveOAuthBroker(ctx context.Context, ln net.Listener, handler http.Handler, sweep func(), sweepEvery, drain time.Duration, logger *slog.Logger) error {
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          log.New(fixedErrorLog{logger}, "", 0),
	}
	stopSweep := make(chan struct{})
	swept := make(chan struct{})
	go func() {
		defer close(swept)
		t := time.NewTicker(sweepEvery)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				sweep()
			case <-stopSweep:
				return
			}
		}
	}()
	defer func() {
		close(stopSweep)
		<-swept
	}()
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	select {
	case err := <-served:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return errors.New("the http server stopped")
	case <-ctx.Done():
	}
	drainCtx, cancel := context.WithTimeout(context.Background(), drain)
	defer cancel()
	if err := srv.Shutdown(drainCtx); err != nil {
		_ = srv.Close()
		if err := <-served; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return errors.New("the http server stopped")
		}
		return errors.New("requests were still running when the drain period ended and were closed")
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return errors.New("the http server stopped")
	}
	return nil
}

func brokerHealthClient() *http.Client {
	return &http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func checkBrokerHealth(ctx context.Context, listen string) error {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return errors.New("-listen isn't a host:port address")
	}
	if ip, err := netip.ParseAddr(host); host == "" || (err == nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	ctx, cancel := context.WithTimeout(ctx, brokerHealthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(strings.ReplaceAll(host, "%", "%25"), port)+"/healthz", nil)
	if err != nil {
		return errors.New("-listen isn't a host:port address")
	}
	resp, err := brokerHealthClient().Do(req)
	if err != nil {
		return errors.New("the broker doesn't answer")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 17))
	if err != nil || resp.StatusCode != http.StatusOK || string(body) != "ok" {
		return errors.New("the broker doesn't answer ok")
	}
	return nil
}
