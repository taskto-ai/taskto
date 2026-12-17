package nodes

import (
	"context"
	"time"
)

func productionSessionSupervisor(uid uint32) (*sessionSupervisor, error) {
	paths := productionDaemonPaths()
	binder, err := newNodeBinder(paths.program, paths.sessionPlist, systemBinderProbe)
	if err != nil {
		return nil, err
	}
	return &sessionSupervisor{
		job: sessionJob{
			launchctl: runLaunchctl,
			domain:    sessionDomain(uid),
			target:    sessionDomain(uid) + "/" + paths.sessionLabel(),
			plist:     paths.sessionPlist,
			wait:      daemonWait{attempts: waitAttempts, interval: waitInterval, sleep: time.Sleep},
		},
		binder:  binder,
		record:  paths.loadRecord,
		watch:   watchProcessExit,
		poll:    realSuperviseClock().sleep,
		start:   processStartTime,
		linkDir: gateLinkDir,
	}, nil
}

func nodePairLifecycle(ctx context.Context, nodeUID, nodeGID, gateUID, gateGID uint32, home string, relay *pairRelay) error {
	supervisor, err := productionSessionSupervisor(nodeUID)
	if err != nil {
		return err
	}
	return supervisor.run(ctx, nodeUID, nodeGID, gateUID, gateGID, home, relay)
}

func (s *sessionSupervisor) run(ctx context.Context, nodeUID, nodeGID, gateUID, gateGID uint32, home string, relay *pairRelay) error {
	if err := s.waitForSession(ctx); err != nil {
		return err
	}
	return runNodePairWith(ctx, nodeUID, nodeGID, gateUID, gateGID, home, s.startNode, s.prepareGate, relay)
}
