package server

import (
	"net/http"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/capacity"
	"taskto.ai/taskto/internal/hostreport"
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
	var host capacity.HostSource
	if opts.CapacityReportDir != "" {
		host = hostreport.New(opts.CapacityReportDir, opts.CapacityOwner)
	}
	var drill capacity.DrillSource
	if opts.RestoreDrillDir != "" {
		drill = hostreport.NewDrillReader(opts.RestoreDrillDir, opts.CapacityOwner)
	}
	capacity.New(disk, library, host, opts.CapacityClock).WithRestoreDrill(drill).Routes(mux, accounts)
}
