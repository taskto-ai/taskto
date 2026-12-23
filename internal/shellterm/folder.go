package shellterm

import "os"

type Folder struct {
	dir *os.File
}

func OpenFolder(path string, admit func(*os.Root) error) (*Folder, error) {
	if admit == nil || !cleanPath(path) {
		return nil, ErrFolderGone
	}
	return openFolder(path, admit)
}

func OpenHome(a Account) (*Folder, error) {
	if !a.valid() {
		return nil, ErrAccount
	}
	return openFolder(a.Home, func(root *os.Root) error {
		info, err := root.Stat(".")
		if err != nil {
			return err
		}
		if !ownedBySelf(root, info) {
			return ErrFolderGone
		}
		return nil
	})
}

func openFolder(path string, admit func(*os.Root) error) (*Folder, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, ErrFolderGone
	}
	defer func() { _ = root.Close() }()
	if admit(root) != nil {
		return nil, ErrFolderGone
	}
	dir, err := root.Open(".")
	if err != nil {
		return nil, ErrFolderGone
	}
	return &Folder{dir: dir}, nil
}

func (f *Folder) Close() error { return f.dir.Close() }
