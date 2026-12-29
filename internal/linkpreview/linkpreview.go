package linkpreview

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/picture"
)

const (
	MaxURLLength     = 2048
	MaxImageBytes    = 10 << 20
	MaxPageBytes     = 512 << 10
	fetchTimeout     = 10 * time.Second
	maxRedirects     = 3
	imageTTL         = 15 * time.Minute
	cardTTL          = time.Hour
	failureTTL       = 2 * time.Minute
	cacheBudget      = 48 << 20
	entryOverhead    = 512
	concurrentFetchs = 8
	userAgent        = "taskto-link-preview/1"
	pictureTypes     = "image/png,image/jpeg,image/gif,image/webp"
)

var (
	ErrBadURL      = errors.New("not a link that can be previewed")
	ErrRefused     = errors.New("the egress policy refuses the address")
	ErrUnavailable = errors.New("the page or picture can't be read")
	ErrTooLarge    = errors.New("the page or picture is too large")
	ErrNotPicture  = errors.New("not a picture")
	ErrBusy        = errors.New("too many previews at once")
)

type Card struct {
	URL         string `json:"url"`
	Host        string `json:"host"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Site        string `json:"site"`
	Image       string `json:"image"`
}

type Image struct {
	ContentType string
	Data        []byte
}

type Options struct {
	Policy    egress.Policy
	Now       func() time.Time
	Transport http.RoundTripper
}

type Service struct {
	client *http.Client
	now    func() time.Time
	within time.Duration
	slots  chan struct{}

	mu      sync.Mutex
	entries map[string]*entry
	order   []string
	size    int
}

type entry struct {
	image   Image
	card    Card
	failure error
	expires time.Time
	bytes   int
}

func New(o Options) *Service {
	now := o.Now
	if now == nil {
		now = time.Now
	}
	client := o.Policy.Client(fetchTimeout)
	if o.Transport != nil {
		client.Transport = o.Transport
	}
	return &Service{
		client:  client,
		now:     now,
		within:  fetchTimeout,
		slots:   make(chan struct{}, concurrentFetchs),
		entries: map[string]*entry{},
	}
}

func Parse(raw string) (*url.URL, error) {
	if raw == "" || len(raw) > MaxURLLength {
		return nil, ErrBadURL
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, ErrBadURL
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, ErrBadURL
	}
	if u.User != nil || u.Hostname() == "" {
		return nil, ErrBadURL
	}
	switch u.Port() {
	case "", "80", "443":
	default:
		return nil, ErrBadURL
	}
	for _, r := range raw {
		if r < 0x21 || r == 0x7f {
			return nil, ErrBadURL
		}
	}
	u.Fragment = ""
	return u, nil
}

func (s *Service) Image(ctx context.Context, raw string) (Image, error) {
	u, err := Parse(raw)
	if err != nil {
		return Image{}, err
	}
	key := "image\x00" + u.String()
	if e, ok := s.lookup(key); ok {
		return e.image, e.failure
	}
	image, err := s.loadImage(ctx, u)
	if cacheable(err) {
		s.remember(key, &entry{image: image, failure: err}, imageTTL)
	}
	return image, err
}

func (s *Service) Card(ctx context.Context, raw string) (Card, error) {
	u, err := Parse(raw)
	if err != nil {
		return Card{}, err
	}
	key := "card\x00" + u.String()
	if e, ok := s.lookup(key); ok {
		return e.card, e.failure
	}
	card, err := s.loadCard(ctx, u)
	if cacheable(err) {
		s.remember(key, &entry{card: card, failure: err}, cardTTL)
	}
	return card, err
}

func cacheable(err error) bool {
	return !errors.Is(err, ErrBusy) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

func (e *entry) size(key string) int {
	c := e.card
	return entryOverhead + 2*len(key) + len(e.image.Data) +
		len(c.URL) + len(c.Host) + len(c.Title) + len(c.Description) + len(c.Site) + len(c.Image)
}

func (s *Service) lookup(key string) (*entry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entries[key]
	if e == nil {
		return nil, false
	}
	if !s.now().Before(e.expires) {
		s.drop(key)
		return nil, false
	}
	return e, true
}

func (s *Service) remember(key string, e *entry, ttl time.Duration) {
	if e.failure != nil {
		ttl = failureTTL
	}
	bytes := e.size(key)
	if bytes > cacheBudget/4 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, seen := s.entries[key]; seen {
		s.drop(key)
	}
	e.expires = s.now().Add(ttl)
	e.bytes = bytes
	s.entries[key] = e
	s.order = append(s.order, key)
	s.size += bytes
	for s.size > cacheBudget && len(s.order) > 0 {
		s.drop(s.order[0])
	}
}

func (s *Service) drop(key string) {
	if e := s.entries[key]; e != nil {
		s.size -= e.bytes
		delete(s.entries, key)
	}
	for i, k := range s.order {
		if k == key {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
}

type fetched struct {
	url         *url.URL
	contentType string
	body        []byte
}

func (s *Service) fetch(ctx context.Context, u *url.URL, accept string, limit int, cut bool) (fetched, error) {
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		return fetched{}, ErrBusy
	}
	whole, cancel := context.WithTimeout(ctx, s.within)
	defer cancel()
	for hops := 0; ; hops++ {
		req, err := http.NewRequestWithContext(whole, http.MethodGet, u.String(), nil)
		if err != nil {
			return fetched{}, ErrBadURL
		}
		req.Header.Set("User-Agent", userAgent)
		req.Header.Set("Accept", accept)
		req.Header.Set("Accept-Encoding", "identity")
		resp, err := s.client.Do(req)
		if err != nil {
			if egress.Refusal(err) != nil {
				return fetched{}, ErrRefused
			}
			return fetched{}, unread(ctx)
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			next, err := redirect(u, resp)
			_ = resp.Body.Close()
			if err != nil || hops >= maxRedirects {
				return fetched{}, ErrUnavailable
			}
			u = next
			continue
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return fetched{}, ErrUnavailable
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
		if err != nil {
			return fetched{}, unread(ctx)
		}
		if len(body) > limit {
			if !cut {
				return fetched{}, ErrTooLarge
			}
			body = body[:limit]
		}
		return fetched{url: u, contentType: resp.Header.Get("Content-Type"), body: body}, nil
	}
}

func unread(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return ErrUnavailable
}

func redirect(from *url.URL, resp *http.Response) (*url.URL, error) {
	location, err := resp.Location()
	if err != nil {
		return nil, ErrUnavailable
	}
	return Parse(from.ResolveReference(location).String())
}

func (s *Service) loadImage(ctx context.Context, u *url.URL) (Image, error) {
	got, err := s.fetch(ctx, u, pictureTypes, MaxImageBytes, false)
	if err != nil {
		return Image{}, err
	}
	info, err := picture.Inspect(got.body)
	if err != nil {
		return Image{}, ErrNotPicture
	}
	clean, err := picture.Strip(got.body, info.Format)
	if err != nil {
		return Image{}, ErrNotPicture
	}
	return Image{ContentType: info.ContentType, Data: clean}, nil
}

func (s *Service) loadCard(ctx context.Context, u *url.URL) (Card, error) {
	got, err := s.fetch(ctx, u, "text/html,application/xhtml+xml,"+pictureTypes, MaxPageBytes, true)
	if err != nil {
		return Card{}, err
	}
	mediaType := strings.ToLower(strings.TrimSpace(strings.SplitN(got.contentType, ";", 2)[0]))
	if slices.Contains(strings.Split(pictureTypes, ","), mediaType) {
		return Card{URL: got.url.String(), Host: hostOf(got.url), Image: got.url.String()}, nil
	}
	if mediaType != "text/html" && mediaType != "application/xhtml+xml" {
		return Card{}, ErrUnavailable
	}
	card := readPage(got.body, got.contentType, got.url)
	if card.Title == "" && card.Description == "" {
		return Card{}, ErrUnavailable
	}
	card.URL = got.url.String()
	card.Host = hostOf(got.url)
	return card, nil
}

func hostOf(u *url.URL) string {
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}
