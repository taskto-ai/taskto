package integrations

import (
	"context"
	"errors"
)

const fileContentLimit = 10 << 20

var errFileNotFound = errors.New("file not found")
var errFileTooLarge = errors.New("file content too large")
var errFileRefused = errors.New("file request refused")

// FilesProvider is the provider-specific portion of the read-only Files API.
// Access to the integration and connection is checked by the caller before and
// after each provider operation.
type FilesProvider interface {
	List(context.Context, *Client, string, string, string) (FileList, error)
	Search(context.Context, *Client, string, string, string) (FileList, error)
	Item(context.Context, *Client, string, string) (FileItem, error)
	Content(context.Context, *Client, string, string, int64) (FileContent, error)
}

type FileContent struct {
	Item     FileItem
	Data     []byte
	MimeType string
}

func filesProvider(name string) FilesProvider {
	switch name {
	case "google_drive":
		return googleFilesProvider{}
	default:
		return nil
	}
}

type googleFilesProvider struct{}

func driveItems(list driveList, err error) (FileList, error) {
	if err != nil {
		return FileList{}, err
	}
	if len(list.Files) > 100 || len(list.Next) > 2048 {
		return FileList{}, errFileRefused
	}
	out := FileList{Items: make([]FileItem, 0, len(list.Files)), Next: list.Next}
	for _, f := range list.Files {
		item, ok := fileItem(f)
		if !ok {
			return FileList{}, errFileRefused
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}

func (googleFilesProvider) List(ctx context.Context, c *Client, token, folder, page string) (FileList, error) {
	if folder == "" {
		folder = "root"
	}
	return driveItems((driveReader{c, token}).folder(ctx, folder, page))
}
func (googleFilesProvider) Search(ctx context.Context, c *Client, token, query, page string) (FileList, error) {
	return driveItems((driveReader{c, token}).search(ctx, query, page))
}
func (googleFilesProvider) Item(ctx context.Context, c *Client, token, id string) (FileItem, error) {
	f, err := (driveReader{c, token}).metadata(ctx, id)
	if err != nil {
		return FileItem{}, err
	}
	item, ok := fileItem(f)
	if !ok {
		return FileItem{}, errFileRefused
	}
	return item, nil
}
func (googleFilesProvider) Content(ctx context.Context, c *Client, token, id string, max int64) (FileContent, error) {
	f, data, mime, err := (driveReader{c, token}).content(ctx, id, max)
	if err != nil {
		return FileContent{}, err
	}
	item, ok := fileItem(f)
	if !ok {
		return FileContent{}, errFileRefused
	}
	return FileContent{Item: item, Data: data, MimeType: mime}, nil
}
