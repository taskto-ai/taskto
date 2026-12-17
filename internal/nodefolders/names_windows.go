package nodefolders

import "taskto.ai/taskto/internal/winsec"

func checkName(name string) error { return winsec.CheckComponent(name) }

func checkRootShape(path string) error { return winsec.CheckPlainRoot(path) }
