package loadtest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"
)

type Client struct {
	Base string
	http *http.Client
}

type Reply struct {
	Status  int
	Code    string
	Elapsed time.Duration
}

func (r Reply) OK() bool { return r.Status >= 200 && r.Status < 300 }

func (r Reply) Err(what string) error {
	return fmt.Errorf("%s: status %d code %s", what, r.Status, r.Code)
}

func NewClient(base string, allowExternal bool) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, errors.New("the server address must be an http or https URL")
	}
	if !allowExternal && !isLoopback(u.Hostname()) {
		return nil, errors.New("the server address is not on loopback")
	}
	transport := &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 256, IdleConnTimeout: 30 * time.Second}
	c := &Client{Base: strings.TrimRight(base, "/"), http: &http.Client{Transport: transport, Timeout: time.Minute}}
	return c.Fork(), nil
}

func (c *Client) Fork() *Client {
	jar, _ := cookiejar.New(nil)
	return &Client{Base: c.Base, http: &http.Client{Transport: c.http.Transport, Timeout: c.http.Timeout, Jar: jar}}
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (c *Client) request(ctx context.Context, method, path string, in any) (*http.Request, error) {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, body)
	if err != nil {
		return nil, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

func (c *Client) Do(ctx context.Context, method, path string, in, out any) Reply {
	req, err := c.request(ctx, method, path, in)
	if err != nil {
		return Reply{Code: "request"}
	}
	start := time.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		return Reply{Code: networkCode(err), Elapsed: time.Since(start)}
	}
	defer resp.Body.Close()
	reply := Reply{Status: resp.StatusCode}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	reply.Elapsed = time.Since(start)
	if err != nil {
		reply.Status, reply.Code = 0, networkCode(err)
		return reply
	}
	switch {
	case resp.StatusCode >= 400:
		reply.Code = errorCode(resp.StatusCode, raw)
	case out != nil && json.Unmarshal(raw, out) != nil:
		reply.Code = "decode"
	}
	return reply
}

func errorCode(status int, raw []byte) string {
	var apiErr struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(raw, &apiErr)
	if apiErr.Code == "" {
		return fmt.Sprintf("http_%d", status)
	}
	return CleanCode(apiErr.Code)
}

func (c *Client) Open(ctx context.Context, path string) Reply {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := c.request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return Reply{Code: "request"}
	}
	start := time.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		return Reply{Code: networkCode(err), Elapsed: time.Since(start)}
	}
	defer resp.Body.Close()
	reply := Reply{Status: resp.StatusCode, Elapsed: time.Since(start)}
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		reply.Code = errorCode(resp.StatusCode, raw)
	}
	return reply
}

func networkCode(err error) string {
	var netErr net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "timeout"
	}
	return "network"
}
