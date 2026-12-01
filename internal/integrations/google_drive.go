package integrations

import (
	"context"
	"encoding/json"
	"errors"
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
const driveContentLimit = 10 << 20

var driveID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,200}$`)
var errDriveNotFound = errors.New("drive item not found")
var errDriveTooLarge = errors.New("drive content too large")
var errDriveRefused = errors.New("drive request refused")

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
	u := d.client.BaseURL(driveHost) + path
	if len(values) != 0 {
		u += "?" + values.Encode()
	}
	req, err := d.client.NewRequest(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, errDriveRefused
	}
	req.Header.Set("Authorization", "Bearer "+d.token)
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, errDriveRefused
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errDriveNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errDriveRefused
	}
	if resp.ContentLength > limit {
		return nil, errDriveTooLarge
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, errDriveRefused
	}
	if int64(len(b)) > limit {
		return nil, errDriveTooLarge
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
		return driveList{}, errDriveRefused
	}
	return list, nil
}

func (d driveReader) folder(ctx context.Context, id, page string) (driveList, error) {
	if !driveID.MatchString(id) {
		return driveList{}, errDriveNotFound
	}
	return d.list(ctx, "'"+id+"' in parents and trashed=false", page)
}

func (d driveReader) search(ctx context.Context, query, page string) (driveList, error) {
	if !utf8.ValidString(query) || utf8.RuneCountInString(query) < 1 || utf8.RuneCountInString(query) > 200 {
		return driveList{}, errDriveRefused
	}
	escaped := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(query)
	return d.list(ctx, "fullText contains '"+escaped+"' and trashed=false", page)
}

func (d driveReader) metadata(ctx context.Context, id string) (driveFile, error) {
	if !driveID.MatchString(id) {
		return driveFile{}, errDriveNotFound
	}
	b, err := d.get(ctx, "/drive/v3/files/"+id, url.Values{"fields": {"id,name,mimeType,size,modifiedTime,webViewLink"}, "supportsAllDrives": {"true"}}, 64<<10)
	if err != nil {
		return driveFile{}, err
	}
	var f driveFile
	if json.Unmarshal(b, &f) != nil || !driveID.MatchString(f.ID) {
		return driveFile{}, errDriveRefused
	}
	if id == "root" {
		if f.MimeType != "application/vnd.google-apps.folder" {
			return driveFile{}, errDriveRefused
		}
	} else if f.ID != id {
		return driveFile{}, errDriveRefused
	}
	return f, nil
}

func (d driveReader) content(ctx context.Context, id string, limit int64) (driveFile, []byte, string, error) {
	if limit < 1 || limit > driveContentLimit {
		return driveFile{}, nil, "", errDriveTooLarge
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
			return driveFile{}, nil, "", errDriveRefused
		}
		if f.Size != "" {
			n, e := strconv.ParseInt(f.Size, 10, 64)
			if e != nil || n < 0 {
				return driveFile{}, nil, "", errDriveRefused
			}
			if n > limit {
				return driveFile{}, nil, "", errDriveTooLarge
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
