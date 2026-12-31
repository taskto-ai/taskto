package integrations

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const driveHost = "www.googleapis.com"

var driveID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,200}$`)

type driveFile struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	MimeType     string `json:"mimeType"`
	Size         string `json:"size"`
	ModifiedTime string `json:"modifiedTime"`
	WebViewLink  string `json:"webViewLink"`
}

type driveList struct {
	Files []driveFile `json:"files"`
	Next  string      `json:"nextPageToken"`
}

type driveReader struct {
	client *Client
	token  string
}

func (d driveReader) get(ctx context.Context, path string, values url.Values, limit int64) ([]byte, error) {
	return d.getFrom(ctx, driveHost, path, values, limit)
}

func (d driveReader) getFrom(ctx context.Context, host, path string, values url.Values, limit int64) ([]byte, error) {
	u := d.client.BaseURL(host) + path
	if len(values) != 0 {
		u += "?" + values.Encode()
	}
	req, err := d.client.NewRequest(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, errFileRefused
	}
	req.Header.Set("Authorization", "Bearer "+d.token)
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, errFileRefused
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errFileNotFound
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, errFileTokenRefused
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

func (d driveReader) list(ctx context.Context, query, page string) (driveList, error) {
	v := url.Values{"q": {query}, "fields": {"nextPageToken,files(id,name,mimeType,size,modifiedTime,webViewLink)"}, "pageSize": {"100"}, "supportsAllDrives": {"true"}, "includeItemsFromAllDrives": {"true"}}
	if page != "" {
		v.Set("pageToken", page)
	}
	b, err := d.get(ctx, "/drive/v3/files", v, 1<<20)
	if err != nil {
		return driveList{}, err
	}
	var list driveList
	if json.Unmarshal(b, &list) != nil {
		return driveList{}, errFileRefused
	}
	return list, nil
}

func (d driveReader) folder(ctx context.Context, id, page string) (driveList, error) {
	if !driveID.MatchString(id) {
		return driveList{}, errFileNotFound
	}
	return d.list(ctx, "'"+id+"' in parents and trashed=false", page)
}

func (d driveReader) search(ctx context.Context, query, page string) (driveList, error) {
	if !utf8.ValidString(query) || utf8.RuneCountInString(query) < 1 || utf8.RuneCountInString(query) > 200 {
		return driveList{}, errFileRefused
	}
	escaped := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(query)
	return d.list(ctx, "fullText contains '"+escaped+"' and trashed=false", page)
}

func (d driveReader) metadata(ctx context.Context, id string) (driveFile, error) {
	if !driveID.MatchString(id) {
		return driveFile{}, errFileNotFound
	}
	b, err := d.get(ctx, "/drive/v3/files/"+id, url.Values{"fields": {"id,name,mimeType,size,modifiedTime,webViewLink"}, "supportsAllDrives": {"true"}}, 64<<10)
	if err != nil {
		return driveFile{}, err
	}
	var f driveFile
	if json.Unmarshal(b, &f) != nil || !driveID.MatchString(f.ID) {
		return driveFile{}, errFileRefused
	}
	if id == "root" {
		if f.MimeType != "application/vnd.google-apps.folder" {
			return driveFile{}, errFileRefused
		}
	} else if f.ID != id {
		return driveFile{}, errFileRefused
	}
	return f, nil
}

func (d driveReader) content(ctx context.Context, id string, limit int64) (driveFile, []byte, string, error) {
	if limit < 1 || limit > fileContentLimit {
		return driveFile{}, nil, "", errFileTooLarge
	}
	f, err := d.metadata(ctx, id)
	if err != nil {
		return driveFile{}, nil, "", err
	}
	mime := f.MimeType
	switch mime {
	case "application/vnd.google-apps.document":
		mime = "text/plain"
	case "application/vnd.google-apps.spreadsheet":
		mime = "text/csv"
	case "application/vnd.google-apps.presentation":
		mime = "application/pdf"
	default:
		if strings.HasPrefix(mime, "application/vnd.google-apps.") {
			return driveFile{}, nil, "", errFileRefused
		}
		if f.Size != "" {
			n, e := strconv.ParseInt(f.Size, 10, 64)
			if e != nil || n < 0 {
				return driveFile{}, nil, "", errFileRefused
			}
			if n > limit {
				return driveFile{}, nil, "", errFileTooLarge
			}
		}
	}
	path := fmt.Sprintf("/drive/v3/files/%s", id)
	v := url.Values{"alt": {"media"}, "supportsAllDrives": {"true"}}
	if mime != f.MimeType {
		path += "/export"
		v = url.Values{"mimeType": {mime}}
	}
	b, err := d.get(ctx, path, v, limit)
	return f, b, mime, err
}

func fileItem(f driveFile) (FileItem, bool) {
	if !driveID.MatchString(f.ID) || !utf8.ValidString(f.Name) {
		return FileItem{}, false
	}
	item := FileItem{ID: f.ID, Name: f.Name, MimeType: f.MimeType, Kind: "other", ModifiedAt: f.ModifiedTime}
	switch f.MimeType {
	case "application/vnd.google-apps.folder":
		item.Kind = "folder"
	case "application/vnd.google-apps.document":
		item.Kind = "doc"
	case "application/vnd.google-apps.spreadsheet":
		item.Kind = "sheet"
	case "application/vnd.google-apps.presentation":
		item.Kind = "slides"
	case "application/pdf":
		item.Kind = "pdf"
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		item.Kind = "image"
	}
	if f.Size != "" {
		n, e := strconv.ParseInt(f.Size, 10, 64)
		if e != nil || n < 0 {
			return FileItem{}, false
		}
		item.Size = &n
	}
	if u, e := url.Parse(f.WebViewLink); e == nil && u.Scheme == "https" && u.User == nil && (u.Hostname() == "drive.google.com" || u.Hostname() == "docs.google.com") && (u.Port() == "" || u.Port() == "443") {
		item.WebURL = u.String()
	}
	return item, true
}
