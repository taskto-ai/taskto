package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"taskto.ai/taskto/internal/mcpserver"
)

const recordsUsage = `usage: taskto records [-url url] [-token-file file] <command> [flags]

Saves and reads the record collections of a space as the person whose access token it is
(env TASKTO_TOKEN, or -token-file), through the server's MCP endpoint (-url or env TASKTO_URL).
A JSON flag takes - to read its value from standard input.

commands:
  collections -space id [-app id]
  declare     -space id [-app id] -name name -declaration json [-version n]
  list        -space id [-app id] -collection name [-filters json] [-sort field] [-desc] [-limit n] [-cursor c]
  get         -space id [-app id] -collection name -id id [-history]
  create      -space id [-app id] -collection name -key client-key -fields json
  update      -space id [-app id] -collection name -id id -version n -fields json
  delete      -space id [-app id] -collection name -id id -version n`

type recordsCommand struct {
	tool     string
	required []string
	optional []string
}

var recordsCommands = map[string]recordsCommand{
	"collections": {"list_record_collections", []string{"space"}, nil},
	"declare":     {"declare_record_collection", []string{"space", "name", "declaration"}, []string{"version"}},
	"list":        {"list_records", []string{"space", "collection"}, []string{"filters", "sort", "desc", "limit", "cursor"}},
	"get":         {"get_record", []string{"space", "collection", "id"}, []string{"history"}},
	"create":      {"create_record", []string{"space", "collection", "key", "fields"}, nil},
	"update":      {"update_record", []string{"space", "collection", "id", "version", "fields"}, nil},
	"delete":      {"delete_record", []string{"space", "collection", "id", "version"}, nil},
}

var recordsArgNames = map[string]string{"space": "space_id", "app": "app_id", "key": "client_key"}

var recordsJSONFlags = []string{"declaration", "fields", "filters"}

func runRecords(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) error {
	top := flag.NewFlagSet("taskto records", flag.ContinueOnError)
	top.SetOutput(stderr)
	top.Usage = func() { fmt.Fprintln(stderr, recordsUsage) }
	server := top.String("url", getenv("TASKTO_URL"), "the server's address, as https://taskto.example.com (env TASKTO_URL)")
	tokenFile := top.String("token-file", "", "a file holding the access token (default: env TASKTO_TOKEN)")
	if err := top.Parse(args); err != nil {
		return err
	}
	cmd, ok := recordsCommands[top.Arg(0)]
	if !ok {
		top.Usage()
		return errors.New("want one of collections, declare, list, get, create, update or delete")
	}
	toolArgs, err := recordsToolArgs(top.Arg(0), cmd, top.Args()[1:], stdin, stderr)
	if err != nil {
		return err
	}
	token, err := recordsToken(*tokenFile, getenv)
	if err != nil {
		return err
	}
	endpoint, err := recordsEndpoint(*server)
	if err != nil {
		return err
	}
	out, err := callRecordsTool(ctx, endpoint, token, cmd.tool, toolArgs)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, out)
	return err
}

func recordsToolArgs(name string, cmd recordsCommand, args []string, stdin io.Reader, stderr io.Writer) (map[string]any, error) {
	fs := flag.NewFlagSet("taskto records "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	values := map[string]any{}
	for _, f := range append(append([]string{"app"}, cmd.required...), cmd.optional...) {
		switch {
		case f == "desc" || f == "history":
			values[f] = fs.Bool(f, false, f)
		case slices.Contains([]string{"space", "app", "id", "version", "limit"}, f):
			values[f] = fs.Int64(f, 0, f)
		default:
			values[f] = fs.String(f, "", f)
		}
	}
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("unexpected %q", fs.Arg(0))
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	for _, f := range cmd.required {
		if !set[f] {
			return nil, fmt.Errorf("%s needs -%s", name, f)
		}
	}
	out := map[string]any{}
	for f := range set {
		key := f
		if n, ok := recordsArgNames[f]; ok {
			key = n
		}
		switch v := values[f].(type) {
		case *bool:
			out[key] = *v
		case *int64:
			out[key] = *v
		case *string:
			if !slices.Contains(recordsJSONFlags, f) {
				out[key] = *v
				continue
			}
			raw, err := recordsJSON(*v, stdin)
			if err != nil {
				return nil, fmt.Errorf("-%s: %w", f, err)
			}
			out[key] = raw
		}
	}
	return out, nil
}

func recordsJSON(v string, stdin io.Reader) (json.RawMessage, error) {
	raw := []byte(v)
	if v == "-" {
		var err error
		if raw, err = io.ReadAll(io.LimitReader(stdin, 1<<20)); err != nil {
			return nil, err
		}
	}
	if !json.Valid(raw) {
		return nil, errors.New("not valid JSON")
	}
	return raw, nil
}

func recordsToken(file string, getenv func(string) string) (string, error) {
	token := getenv("TASKTO_TOKEN")
	if file != "" {
		raw, err := os.ReadFile(filepath.Clean(file))
		if err != nil {
			return "", err
		}
		token = string(raw)
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return "", errors.New("no access token: set TASKTO_TOKEN or pass -token-file")
	}
	return token, nil
}

func recordsEndpoint(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSuffix(raw, "/"))
	if raw == "" || err != nil || u.Hostname() == "" || u.User != nil {
		return nil, errors.New("pass the server's address with -url or TASKTO_URL, as https://taskto.example.com")
	}
	ip := net.ParseIP(u.Hostname())
	loopback := u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
	if u.Scheme != "https" && (u.Scheme != "http" || !loopback) {
		return nil, errors.New("the access token is sent over https only, or over http to this computer")
	}
	return u.JoinPath(mcpserver.Path), nil
}

type recordsTransport struct {
	token    string
	endpoint *url.URL
	base     http.RoundTripper
}

func (t recordsTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != t.endpoint.Scheme || r.URL.Host != t.endpoint.Host {
		return nil, fmt.Errorf("refusing to send the access token to %s://%s", r.URL.Scheme, r.URL.Host)
	}
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+t.token)
	r.Header.Set(mcpserver.ViaHeader, mcpserver.ViaCLI)
	return t.base.RoundTrip(r)
}

func callRecordsTool(ctx context.Context, endpoint *url.URL, token, tool string, args map[string]any) (string, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "taskto-records", Version: version}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             endpoint.String(),
		HTTPClient:           &http.Client{Transport: recordsTransport{token: token, endpoint: endpoint, base: http.DefaultTransport}},
		MaxRetries:           -1,
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		return "", fmt.Errorf("connecting to %s: %w", endpoint, err)
	}
	defer func() { _ = session.Close() }()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return "", err
	}
	var text []string
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			text = append(text, t.Text)
		}
	}
	if res.IsError {
		return "", errors.New(strings.TrimPrefix(strings.Join(text, "\n"), "error: "))
	}
	return strings.Join(text, "\n"), nil
}
