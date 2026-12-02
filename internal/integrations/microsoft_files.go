package integrations

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const graphHost = "graph.microsoft.com"

var graphDownloadHost = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*$`)
var graphPart = regexp.MustCompile(`^[A-Za-z0-9!_.-]{1,200}$`)

func validGraphID(id string, allowed *regexp.Regexp) bool {
	return id != "." && id != ".." && allowed.MatchString(id)
}

func graphItemID(drive, item string) string {
	return "item:" + base64.RawURLEncoding.EncodeToString([]byte(drive)) + ":" + base64.RawURLEncoding.EncodeToString([]byte(item))
}
func graphParseItemID(id string) (string, string, bool) {
	p := strings.Split(id, ":")
	if len(p) != 3 || p[0] != "item" {
		return "", "", false
	}
	d, e1 := base64.RawURLEncoding.DecodeString(p[1])
	i, e2 := base64.RawURLEncoding.DecodeString(p[2])
	if e1 != nil || e2 != nil || !validGraphID(string(d), graphPart) || !validGraphID(string(i), graphPart) || graphItemID(string(d), string(i)) != id {
		return "", "", false
	}
	return string(d), string(i), true
}

type graphItem struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Size     *int64 `json:"size"`
	Modified string `json:"lastModifiedDateTime"`
	Parent   struct {
		DriveID string `json:"driveId"`
	} `json:"parentReference"`
	Folder *json.RawMessage `json:"folder"`
	File   *struct {
		Mime string `json:"mimeType"`
	} `json:"file"`
}
type graphList struct {
	Value []graphItem `json:"value"`
	Next  string      `json:"@odata.nextLink"`
}
type graphReader struct {
	client *Client
	token  string
}

func graphFile(f graphItem, drive string) (FileItem, bool) {
	if drive == "" {
		drive = f.Parent.DriveID
	}
	if !validGraphID(drive, graphPart) || !validGraphID(f.ID, graphPart) || !utf8.ValidString(f.Name) || (f.Size != nil && *f.Size < 0) {
		return FileItem{}, false
	}
	out := FileItem{ID: graphItemID(drive, f.ID), Name: f.Name, Kind: "other", Size: f.Size, ModifiedAt: f.Modified}
	if f.Folder != nil {
		out.Kind = "folder"
	} else if f.File != nil {
		out.MimeType = f.File.Mime
		switch f.File.Mime {
		case "application/pdf":
			out.Kind = "pdf"
		case "image/png", "image/jpeg", "image/gif", "image/webp":
			out.Kind = "image"
		}
	}
	return out, true
}

func graphPage(next string) (string, bool) {
	if next == "" {
		return "", true
	}
	if len(next) > 8192 {
		return "", false
	}
	u, err := url.Parse(next)
	if err != nil {
		return "", false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q["$skiptoken"]) != 1 {
		return "", false
	}
	token := q.Get("$skiptoken")
	return token, len(token) > 0 && len(token) <= 2048 && utf8.ValidString(token)
}
func (g graphReader) get(ctx context.Context, path string, values url.Values, limit int64) ([]byte, error) {
	u := g.client.BaseURL(graphHost) + path
	if len(values) != 0 {
		u += "?" + values.Encode()
	}
	req, err := g.client.NewRequest(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, errFileRefused
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, errFileRefused
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errFileNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errFileRefused
	}
	if resp.ContentLength > limit {
		return nil, errFileTooLarge
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, errFileRefused
	}
	if int64(len(b)) > limit {
		return nil, errFileTooLarge
	}
	return b, nil
}
func graphContainerID(kind, id string) string {
	return kind + ":" + base64.RawURLEncoding.EncodeToString([]byte(id))
}
func graphContainerValue(value, kind string) (string, bool) {
	p := strings.Split(value, ":")
	if len(p) != 2 || p[0] != kind {
		return "", false
	}
	b, err := base64.RawURLEncoding.DecodeString(p[1])
	id := string(b)
	return id, err == nil && graphContainerID(kind, id) == value
}
func (g graphReader) list(ctx context.Context, folder, page string) (FileList, error) {
	if len(page) > 2048 || !utf8.ValidString(page) {
		return FileList{}, errFileRefused
	}
	if folder == "" {
		if page != "" {
			return FileList{}, errFileRefused
		}
		return FileList{Items: []FileItem{{ID: "my-files", Name: "My files", Kind: "folder"}, {ID: "sites", Name: "Sites", Kind: "folder"}}}, nil
	}
	if folder == "sites" {
		if page != "" || !g.client.librariesValid {
			return FileList{}, errFileRefused
		}
		out := FileList{Items: make([]FileItem, 0, len(g.client.libraries))}
		for _, drive := range g.client.libraries {
			out.Items = append(out.Items, FileItem{ID: graphContainerID("drive", drive), Name: drive, Kind: "folder"})
		}
		return out, nil
	}
	var path, drive string
	if folder == "my-files" {
		path = "/v1.0/me/drive/root/children"
	} else if d, ok := graphContainerValue(folder, "drive"); ok {
		if !slices.Contains(g.client.libraries, d) {
			return FileList{}, errFileNotFound
		}
		drive = d
		path = "/v1.0/drives/" + d + "/root/children"
	} else {
		var item string
		var ok bool
		drive, item, ok = graphParseItemID(folder)
		if !ok {
			return FileList{}, errFileNotFound
		}
		path = "/v1.0/drives/" + drive + "/items/" + item + "/children"
	}
	v := url.Values{"$top": {"100"}}
	if page != "" {
		v.Set("$skiptoken", page)
	}
	b, err := g.get(ctx, path, v, 1<<20)
	if err != nil {
		return FileList{}, err
	}
	var list graphList
	if json.Unmarshal(b, &list) != nil || len(list.Value) > 100 {
		return FileList{}, errFileRefused
	}
	next, ok := graphPage(list.Next)
	if !ok {
		return FileList{}, errFileRefused
	}
	out := FileList{Items: make([]FileItem, 0, len(list.Value)), Next: next}
	for _, f := range list.Value {
		item, valid := graphFile(f, drive)
		if !valid {
			return FileList{}, errFileRefused
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}
func (g graphReader) item(ctx context.Context, id string) (FileItem, error) {
	drive, item, ok := graphParseItemID(id)
	if !ok {
		return FileItem{}, errFileNotFound
	}
	b, err := g.get(ctx, "/v1.0/drives/"+drive+"/items/"+item, nil, 64<<10)
	if err != nil {
		return FileItem{}, err
	}
	var f graphItem
	if json.Unmarshal(b, &f) != nil || f.ID != item || (f.Parent.DriveID != "" && f.Parent.DriveID != drive) {
		return FileItem{}, errFileRefused
	}
	out, valid := graphFile(f, drive)
	if !valid {
		return FileItem{}, errFileRefused
	}
	return out, nil
}

func (g graphReader) search(ctx context.Context, query, page string) (FileList, error) {
	return g.searchDrive(ctx, "", query, page)
}

func (g graphReader) searchDrive(ctx context.Context, drive, query, page string) (FileList, error) {
	if drive != "" && !validGraphID(drive, graphPart) {
		return FileList{}, errFileRefused
	}
	if !utf8.ValidString(query) || utf8.RuneCountInString(query) < 1 || utf8.RuneCountInString(query) > 200 || len(page) > 2048 || !utf8.ValidString(page) {
		return FileList{}, errFileRefused
	}
	term := strings.ReplaceAll(query, "'", "''")
	path := "/v1.0/me/drive/root/search(q='" + url.PathEscape(term) + "')"
	if drive != "" {
		path = "/v1.0/drives/" + drive + "/root/search(q='" + url.PathEscape(term) + "')"
	}
	values := url.Values{"$top": {"100"}}
	if page != "" {
		values.Set("$skiptoken", page)
	}
	b, err := g.get(ctx, path, values, 1<<20)
	if err != nil {
		return FileList{}, err
	}
	var list graphList
	if json.Unmarshal(b, &list) != nil || len(list.Value) > 100 {
		return FileList{}, errFileRefused
	}
	next, ok := graphPage(list.Next)
	if !ok {
		return FileList{}, errFileRefused
	}
	out := FileList{Items: make([]FileItem, 0, len(list.Value)), Next: next}
	seen := make(map[string]bool, len(list.Value))
	for _, f := range list.Value {
		if drive != "" && f.Parent.DriveID != "" && f.Parent.DriveID != drive {
			return FileList{}, errFileRefused
		}
		item, valid := graphFile(f, drive)
		if !valid {
			return FileList{}, errFileRefused
		}
		if !seen[item.ID] {
			seen[item.ID] = true
			out.Items = append(out.Items, item)
		}
	}
	return out, nil
}

func (g graphReader) content(ctx context.Context, id string, limit int64, downloadHosts []string) (FileContent, error) {
	if limit < 1 || limit > fileContentLimit {
		return FileContent{}, errFileTooLarge
	}
	drive, item, ok := graphParseItemID(id)
	if !ok {
		return FileContent{}, errFileNotFound
	}
	download := &Client{http: g.client.http}
	for _, host := range downloadHosts {
		h, valid := asciiLower(host)
		if !valid || len(h) > 253 || !graphDownloadHost.MatchString(h) {
			return FileContent{}, errFileRefused
		}
		download.hosts = append(download.hosts, h)
	}
	if len(download.hosts) == 0 {
		return FileContent{}, errFileRefused
	}
	metadata, err := g.item(ctx, id)
	if err != nil {
		return FileContent{}, err
	}
	if metadata.Kind == "folder" {
		return FileContent{}, errFileRefused
	}
	if metadata.Size != nil && *metadata.Size > limit {
		return FileContent{}, errFileTooLarge
	}
	req, err := g.client.NewRequest(ctx, http.MethodGet, g.client.BaseURL(graphHost)+"/v1.0/drives/"+drive+"/items/"+item+"/content", nil)
	if err != nil {
		return FileContent{}, errFileRefused
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	resp, err := g.client.Do(req)
	if err != nil {
		return FileContent{}, errFileRefused
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return FileContent{}, errFileNotFound
	}
	if resp.StatusCode != http.StatusFound || len(resp.Header.Values("Location")) != 1 {
		return FileContent{}, errFileRefused
	}
	req, err = download.NewRequest(ctx, http.MethodGet, resp.Header.Get("Location"), nil)
	if err != nil {
		return FileContent{}, errFileRefused
	}
	resp, err = download.Do(req)
	if err != nil {
		return FileContent{}, errFileRefused
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return FileContent{}, errFileRefused
	}
	if resp.ContentLength > limit {
		return FileContent{}, errFileTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return FileContent{}, errFileRefused
	}
	if int64(len(data)) > limit {
		return FileContent{}, errFileTooLarge
	}
	return FileContent{Item: metadata, Data: data, MimeType: metadata.MimeType}, nil
}

func microsoftDownloadHosts(value string) ([]string, bool) {
	if len(value) == 0 || len(value) > 2048 {
		return nil, false
	}
	hosts := strings.Split(value, ",")
	if len(hosts) > 20 {
		return nil, false
	}
	for i, host := range hosts {
		h, ok := asciiLower(host)
		if !ok || len(h) > 253 || !graphDownloadHost.MatchString(h) || net.ParseIP(h) != nil {
			return nil, false
		}
		for _, label := range strings.Split(h, ".") {
			if len(label) > 63 {
				return nil, false
			}
		}
		hosts[i] = h
	}
	return hosts, true
}

func microsoftLibraries(value string) ([]string, bool) {
	if value == "" {
		return nil, true
	}
	if len(value) > 2048 {
		return nil, false
	}
	ids := strings.Split(value, ",")
	if len(ids) > 20 {
		return nil, false
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !validGraphID(id, graphPart) || seen[id] {
			return nil, false
		}
		seen[id] = true
	}
	return ids, true
}
func validMicrosoftLibraries(value string) bool {
	_, ok := microsoftLibraries(value)
	return ok
}

func validMicrosoftDownloadHosts(value string) bool {
	_, ok := microsoftDownloadHosts(value)
	return ok
}

var _ FilesProvider = microsoftOAuth{}

func (microsoftOAuth) List(ctx context.Context, c *Client, token, folder, page string) (FileList, error) {
	return (graphReader{c, token}).list(ctx, folder, page)
}
func (microsoftOAuth) Search(ctx context.Context, c *Client, token, query, page string) (FileList, error) {
	return (graphReader{c, token}).search(ctx, query, page)
}
func (microsoftOAuth) SearchScope(ctx context.Context, c *Client, token, query, scope, page string) (FileList, error) {
	drive, ok := graphContainerValue(scope, "drive")
	if !ok || !c.librariesValid || !slices.Contains(c.libraries, drive) {
		return FileList{}, errFileNotFound
	}
	// Bind continuation tokens to their query and library. This is a consistency
	// check, not an authorization token; access is checked on every request.
	digest := sha256.Sum256([]byte(scope + "\x00" + query))
	prefix := base64.RawURLEncoding.EncodeToString(digest[:]) + "."
	if page != "" {
		if len(page) > 2048 || !strings.HasPrefix(page, prefix) {
			return FileList{}, errFileRefused
		}
		decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(page, prefix))
		if err != nil || len(decoded) == 0 {
			return FileList{}, errFileRefused
		}
		page = string(decoded)
	}
	list, err := (graphReader{c, token}).searchDrive(ctx, drive, query, page)
	if err != nil {
		return FileList{}, err
	}
	if list.Next != "" {
		list.Next = prefix + base64.RawURLEncoding.EncodeToString([]byte(list.Next))
		if len(list.Next) > 2048 {
			return FileList{}, errFileRefused
		}
	}
	return list, nil
}
func (microsoftOAuth) Item(ctx context.Context, c *Client, token, id string) (FileItem, error) {
	return (graphReader{c, token}).item(ctx, id)
}
func (microsoftOAuth) Content(ctx context.Context, c *Client, token, id string, max int64) (FileContent, error) {
	return (graphReader{c, token}).content(ctx, id, max, c.downloadHosts)
}
