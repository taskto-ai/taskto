package server

import (
	"net/http"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/capacity"
)

func capacityRoutes(mux *http.ServeMux, accounts *auth.Service, opts Options) {
	var disk capacity.Disk
	if opts.HostMetrics != nil {
		disk = opts.HostMetrics
	}
	var library capacity.Workspace
	if opts.Quota != nil {
		library = opts.Quota
	}
	capacity.New(disk, library, opts.CapacityClock).Routes(mux, accounts)
}
