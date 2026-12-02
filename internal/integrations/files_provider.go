package integrations

import (
	"context"
	"errors"
)

const (
	fileContentLimit        = 10 << 20
	maxFilesPageBytes       = 2048
	maxScopedFilesPageBytes = maxFilesPageBytes + 44
)

var errFileNotFound = errors.New("file not found")
var errFileTooLarge = errors.New("file content too large")
var errFileRefused = errors.New("file request refused")

type FilesProvider interface {
	OAuthProvider
	List(context.Context, *Client, string, string, string) (FileList, error)
	Search(context.Context, *Client, string, string, string) (FileList, error)
	Item(context.Context, *Client, string, string) (FileItem, error)
	Content(context.Context, *Client, string, string, int64) (FileContent, error)
}

type ScopedFilesProvider interface {
	SearchScope(context.Context, *Client, string, string, string, string) (FileList, error)
}

func filesSearchPageLimit(scope string) int {
	if scope == "" {
		return maxFilesPageBytes
	}
	return maxScopedFilesPageBytes
}

func searchFiles(ctx context.Context, reader FilesProvider, c *Client, token, query, scope, page string) (FileList, error) {
	limit := filesSearchPageLimit(scope)
	if len(page) > limit {
		return FileList{}, errFileRefused
	}
	var list FileList
	var err error
	if scope == "" {
		list, err = reader.Search(ctx, c, token, query, page)
	} else {
		scoped, ok := reader.(ScopedFilesProvider)
		if !ok {
			return FileList{}, errFileRefused
		}
		list, err = scoped.SearchScope(ctx, c, token, query, scope, page)
	}
	if err != nil {
		return FileList{}, err
	}
	if len(list.Items) > 100 || len(list.Next) > limit {
		return FileList{}, errFileRefused
	}
	return list, nil
}

type FileContent struct {
	Item     FileItem
	Data     []byte
	MimeType string
}

func filesProvider(name string) FilesProvider {
	provider, _ := Lookup(name).(FilesProvider)
	return provider
}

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

func (googleDrive) List(ctx context.Context, c *Client, token, folder, page string) (FileList, error) {
	if folder == "" {
		folder = "root"
	}
	return driveItems((driveReader{c, token}).folder(ctx, folder, page))
}
func (googleDrive) Search(ctx context.Context, c *Client, token, query, page string) (FileList, error) {
	return driveItems((driveReader{c, token}).search(ctx, query, page))
}
func (googleDrive) Item(ctx context.Context, c *Client, token, id string) (FileItem, error) {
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
func (googleDrive) Content(ctx context.Context, c *Client, token, id string, max int64) (FileContent, error) {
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
