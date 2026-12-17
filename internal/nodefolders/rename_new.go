package nodefolders

import "errors"

var errNoAtomicRename = errors.New("this filesystem has no rename that refuses to replace")

var renameNew = renameNoReplace
