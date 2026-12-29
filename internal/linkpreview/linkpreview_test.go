package linkpreview

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/egress"
)

type route func(*http.Request) (*http.Response, error)

func (f route) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func reply(status int, contentType string, body []byte, header ...string) *http.Response {
	h := http.Header{}
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	for i := 0; i+1 < len(header); i += 2 {
		h.Set(header[i], header[i+1])
	}
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(bytes.NewReader(body))}
}

func serviceOver(fake route) *Service {
	s := New(Options{Policy: egress.MustParse("public")})
	s.client = &http.Client{
		Transport:     fake,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return s
}

func samplePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 3))
	img.Set(1, 1, color.RGBA{R: 200, A: 255})
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

const page = `<!doctype html><html><head><meta charset="utf-8">
<title>Fallback title</title>
<meta property="og:title" content="  Canada   goose
 plate ">
<meta property="og:description" content="A 1922 colour plate.">
<meta property="og:site_name" content="Wikimedia Commons">
<meta property="og:image" content="/img/goose.png">
<meta name="twitter:title" content="ignored">
</head><body><meta property="og:title" content="late"></body></html>`

func TestACardIsReadFromOpenGraphTags(t *testing.T) {
	s := serviceOver(func(r *http.Request) (*http.Response, error) {
		if got := r.Header.Get("User-Agent"); got != userAgent {
			t.Errorf("user agent = %q", got)
		}
		if r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "" || r.Header.Get("Authorization") != "" {
			t.Errorf("the request carried identity: %v", r.Header)
		}
		return reply(200, "text/html; charset=utf-8", []byte(page)), nil
	})
	card, err := s.Card(context.Background(), "https://www.example.org/wiki/goose#part")
	if err != nil {
		t.Fatal(err)
	}
	want := Card{
		URL:         "https://www.example.org/wiki/goose",
		Host:        "example.org",
		Title:       "Canada goose plate",
		Description: "A 1922 colour plate.",
		Site:        "Wikimedia Commons",
		Image:       "https://www.example.org/img/goose.png",
	}
	if card != want {
		t.Fatalf("card = %+v, want %+v", card, want)
	}
}

func TestACardFallsBackToTheTitleAndDropsAnImageOnAnotherPort(t *testing.T) {
	s := serviceOver(func(*http.Request) (*http.Response, error) {
		return reply(200, "text/html", []byte(`<title>Only a title</title><meta property="og:image" content="http://internal.example:8080/x.png">`)), nil
	})
	card, err := s.Card(context.Background(), "https://example.org/")
	if err != nil {
		t.Fatal(err)
	}
	if card.Title != "Only a title" || card.Image != "" {
		t.Fatalf("card = %+v", card)
	}
}

func TestAPageWithNothingToShowIsUnavailable(t *testing.T) {
	s := serviceOver(func(*http.Request) (*http.Response, error) {
		return reply(200, "text/html", []byte(`<html><body>hi</body></html>`)), nil
	})
	if _, err := s.Card(context.Background(), "https://example.org/"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestACardIsOnlyReadFromHTML(t *testing.T) {
	s := serviceOver(func(*http.Request) (*http.Response, error) {
		return reply(200, "application/json", []byte(`{"title":"x"}`)), nil
	})
	if _, err := s.Card(context.Background(), "https://example.org/a.json"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestAPictureIsCheckedAndStrippedAndKept(t *testing.T) {
	var calls atomic.Int32
	s := serviceOver(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return reply(200, "application/octet-stream", samplePNG(t)), nil
	})
	for range 2 {
		got, err := s.Image(context.Background(), "https://example.org/goose.png")
		if err != nil {
			t.Fatal(err)
		}
		if got.ContentType != "image/png" || len(got.Data) == 0 {
			t.Fatalf("image = %s, %d bytes", got.ContentType, len(got.Data))
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("the picture was fetched %d times", calls.Load())
	}
}

func TestWhatIsNotAPictureIsRefusedWhateverItClaims(t *testing.T) {
	for name, body := range map[string][]byte{
		"svg":  []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
		"html": []byte(`<html><script>alert(1)</script></html>`),
		"text": []byte("hello"),
	} {
		t.Run(name, func(t *testing.T) {
			s := serviceOver(func(*http.Request) (*http.Response, error) {
				return reply(200, "image/png", body), nil
			})
			if _, err := s.Image(context.Background(), "https://example.org/x.png"); !errors.Is(err, ErrNotPicture) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestATooLargeBodyIsRefused(t *testing.T) {
	s := serviceOver(func(*http.Request) (*http.Response, error) {
		return reply(200, "image/png", make([]byte, MaxImageBytes+1)), nil
	})
	if _, err := s.Image(context.Background(), "https://example.org/x.png"); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v", err)
	}
}

func TestRedirectsAreFollowedAFewTimesAndEachTargetIsChecked(t *testing.T) {
	s := serviceOver(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/a":
			return reply(302, "", nil, "Location", "/b"), nil
		case "/b":
			return reply(200, "image/png", samplePNG(t)), nil
		case "/loop":
			return reply(302, "", nil, "Location", "/loop"), nil
		case "/inside":
			return reply(302, "", nil, "Location", "ftp://example.org/x"), nil
		case "/port":
			return reply(302, "", nil, "Location", "http://example.org:6379/x"), nil
		}
		return reply(404, "", nil), nil
	})
	if _, err := s.Image(context.Background(), "https://example.org/a"); err != nil {
		t.Fatalf("a redirect: %v", err)
	}
	for _, path := range []string{"/loop", "/inside", "/port", "/missing"} {
		if _, err := s.Image(context.Background(), "https://example.org"+path); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: err = %v", path, err)
		}
	}
}

func TestOnlyPlainWebAddressesAreAccepted(t *testing.T) {
	good := []string{"https://example.org/a?b=c", "http://example.org/", "https://example.org:443/x", "http://example.org:80"}
	bad := []string{
		"", "ftp://example.org/x", "file:///etc/hosts", "javascript:alert(1)", "data:image/png;base64,AAAA",
		"https://user@example.org/", "https://example.org:8443/", "http://example.org:22/", "https:///x",
		"https://example.org/a b", "/relative/path", "//example.org/x", "https://example.org/\x00",
		"https://example.org/" + strings.Repeat("a", MaxURLLength),
	}
	for _, raw := range good {
		if _, err := Parse(raw); err != nil {
			t.Errorf("%q refused: %v", raw, err)
		}
	}
	for _, raw := range bad {
		if _, err := Parse(raw); !errors.Is(err, ErrBadURL) {
			t.Errorf("%q: err = %v", raw, err)
		}
	}
}

func TestThePublicPolicyRefusesPrivateAddresses(t *testing.T) {
	s := New(Options{Policy: egress.MustParse("public")})
	for _, raw := range []string{"http://127.0.0.1/x", "http://[::1]/x", "http://10.0.0.5/x", "http://169.254.169.254/latest", "http://192.168.1.1/"} {
		if _, err := s.Card(context.Background(), raw); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: err = %v", raw, err)
		}
		if _, err := s.Image(context.Background(), raw); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: image err = %v", raw, err)
		}
	}
}

func TestAFailureIsRememberedBrieflyAndASuccessAfterItsTime(t *testing.T) {
	clock := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	var calls atomic.Int32
	fail := true
	s := serviceOver(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		if fail {
			return reply(500, "", nil), nil
		}
		return reply(200, "image/png", samplePNG(t)), nil
	})
	s.now = func() time.Time { return clock }
	if _, err := s.Image(context.Background(), "https://example.org/x.png"); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	if _, err := s.Image(context.Background(), "https://example.org/x.png"); !errors.Is(err, ErrUnavailable) || calls.Load() != 1 {
		t.Fatalf("err = %v after %d calls", err, calls.Load())
	}
	fail = false
	clock = clock.Add(failureTTL + time.Second)
	if _, err := s.Image(context.Background(), "https://example.org/x.png"); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(imageTTL + time.Second)
	if _, err := s.Image(context.Background(), "https://example.org/x.png"); err != nil || calls.Load() != 3 {
		t.Fatalf("err = %v after %d calls", err, calls.Load())
	}
}

func TestOnlyAFewFetchesRunAtOnce(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, concurrentFetchs)
	s := serviceOver(func(*http.Request) (*http.Response, error) {
		started <- struct{}{}
		<-release
		return reply(200, "image/png", samplePNG(t)), nil
	})
	done := make(chan error, concurrentFetchs)
	for i := range concurrentFetchs {
		go func() {
			_, err := s.Image(context.Background(), "https://example.org/"+strconv.Itoa(i))
			done <- err
		}()
	}
	for range concurrentFetchs {
		<-started
	}
	if _, err := s.Image(context.Background(), "https://example.org/extra"); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v", err)
	}
	close(release)
	for range concurrentFetchs {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Image(context.Background(), "https://example.org/extra"); err != nil {
		t.Fatalf("after the others ended: %v", err)
	}
}

func TestABusyCardIsNotRemembered(t *testing.T) {
	s := serviceOver(func(*http.Request) (*http.Response, error) {
		return reply(200, "text/html", []byte(page)), nil
	})
	for range concurrentFetchs {
		s.slots <- struct{}{}
	}
	if _, err := s.Card(context.Background(), "https://example.org/goose"); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v", err)
	}
	<-s.slots
	card, err := s.Card(context.Background(), "https://example.org/goose")
	if err != nil || card.Title != "Canada goose plate" {
		t.Fatalf("card = %+v, err = %v", card, err)
	}
}

func TestAnotherPersonsCancelledRequestIsNotRemembered(t *testing.T) {
	s := serviceOver(func(r *http.Request) (*http.Response, error) {
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		return reply(200, "image/png", samplePNG(t)), nil
	})
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Image(gone, "https://example.org/x.png"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if _, err := s.Image(context.Background(), "https://example.org/x.png"); err != nil {
		t.Fatalf("the next person: %v", err)
	}
}

func TestFailuresCountTowardsTheCacheBudget(t *testing.T) {
	s := serviceOver(nil)
	long := strings.Repeat("a", MaxURLLength)
	few := cacheBudget / (2 * MaxURLLength)
	for i := range few + 100 {
		s.remember(strconv.Itoa(i)+long, &entry{failure: ErrUnavailable}, imageTTL)
	}
	if s.size > cacheBudget || len(s.entries) >= few || len(s.order) != len(s.entries) {
		t.Fatalf("%d entries of %d bytes, %d in order", len(s.entries), s.size, len(s.order))
	}
}

func TestALongPageIsReadUpToTheLimit(t *testing.T) {
	s := serviceOver(func(*http.Request) (*http.Response, error) {
		return reply(200, "text/html", append([]byte(page), make([]byte, MaxPageBytes)...)), nil
	})
	card, err := s.Card(context.Background(), "https://example.org/long")
	if err != nil || card.Title != "Canada goose plate" {
		t.Fatalf("card = %+v, err = %v", card, err)
	}
}

func TestARedirectOrANameThatLeadsToAPrivateAddressIsRefused(t *testing.T) {
	policy := egress.MustParse("public")
	real := policy.Transport(func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host != "inside.example" {
			return nil, errors.New("unexpected name " + host)
		}
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	})
	targets := map[string]string{
		"/loopback": "http://127.0.0.1/x",
		"/mapped":   "http://[::ffff:127.0.0.1]/x",
		"/metadata": "http://169.254.169.254/latest",
		"/name":     "http://inside.example/x",
	}
	s := New(Options{Policy: policy, Transport: route(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "example.org" {
			return reply(302, "", nil, "Location", targets[r.URL.Path]), nil
		}
		return real.RoundTrip(r)
	})})
	for path := range targets {
		if _, err := s.Image(context.Background(), "https://example.org"+path); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: err = %v", path, err)
		}
	}
	if _, err := s.Card(context.Background(), "http://inside.example/x"); !errors.Is(err, ErrRefused) {
		t.Errorf("a name: err = %v", err)
	}
}

func TestTheTimeLimitCoversTheRedirectsTogether(t *testing.T) {
	s := serviceOver(func(r *http.Request) (*http.Response, error) {
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-time.After(200 * time.Millisecond):
		}
		if r.URL.Path == "/c" {
			return reply(200, "image/png", samplePNG(t)), nil
		}
		return reply(302, "", nil, "Location", map[string]string{"/a": "/b", "/b": "/c"}[r.URL.Path]), nil
	})
	s.within = 400 * time.Millisecond
	if _, err := s.Image(context.Background(), "https://example.org/a"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if _, err := s.Image(context.Background(), "https://example.org/c"); err != nil {
		t.Fatalf("one request inside the limit: %v", err)
	}
}

func TestALinkToAPictureIsACardOfThePictureAlone(t *testing.T) {
	s := serviceOver(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/goose":
			return reply(302, "", nil, "Location", "/files/goose"), nil
		case "/files/goose":
			return reply(200, "image/png; charset=binary", samplePNG(t)), nil
		}
		return reply(200, "image/svg+xml", []byte("<svg/>")), nil
	})
	card, err := s.Card(context.Background(), "https://www.example.org/goose")
	want := Card{URL: "https://www.example.org/files/goose", Host: "example.org", Image: "https://www.example.org/files/goose"}
	if err != nil || card != want {
		t.Fatalf("card = %+v, err = %v", card, err)
	}
	if _, err := s.Card(context.Background(), "https://www.example.org/x.svg"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("an SVG: err = %v", err)
	}
}
