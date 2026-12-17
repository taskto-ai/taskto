package nodes

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"time"
)

type gatePreparer func(ctx context.Context, gateUID, gateGID, nodeUID, nodeGID uint32, home string, socket *os.File, nodePID int) (*exec.Cmd, error)

func productionSessionSupervisor(uid uint32) (*sessionSupervisor, error) {
	paths := productionDaemonPaths()
	binder, err := newNodeBinder(paths.program, paths.sessionPlist, systemBinderProbe)
	if err != nil {
		return nil, err
	}
	return &sessionSupervisor{
		job: nodeJob{
			launchctl: runLaunchctl,
			within:    launchctlWithin,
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
		child:   prepareGateChild,
		ready:   paths.saveReadiness,
		unready: paths.removeReadiness,
		self:    func() (nodeIdentity, error) { return identifyProcess(os.Getpid()) },
	}, nil
}

func nodePairLifecycle(ctx context.Context, nodeUID, nodeGID, gateUID, gateGID uint32, home string, relay *pairRelay) error {
	supervisor, err := productionSessionSupervisor(nodeUID)
	if err != nil {
		return err
	}
	supervisor.verify = func() error {
		return checkLaunch(verifyInstalledAccounts, gateUID, gateGID, nodeUID, nodeGID, home)
	}
	supervisor.prepareLink = func() error { return prepareGateLinkDir(gateLinkDir, gateUID, gateGID) }
	return supervisor.run(ctx, nodeUID, nodeGID, gateUID, gateGID, home, relay)
}

func (s *sessionSupervisor) run(ctx context.Context, nodeUID, nodeGID, gateUID, gateGID uint32, home string, relay *pairRelay) error {
	return s.runWith(ctx, nodeUID, nodeGID, gateUID, gateGID, home, relay, s.prepareGate)
}

func (s *sessionSupervisor) runWith(ctx context.Context, nodeUID, nodeGID, gateUID, gateGID uint32, home string, relay *pairRelay, prepare gatePreparer) error {
	if err := s.waitForSession(ctx); err != nil {
		return err
	}
	pairCtx, end := context.WithCancel(ctx)
	defer end()
	ended := false
	stopWatching := s.watchSession(pairCtx, func() { ended = true; end() })
	err := runNodePairWith(pairCtx, nodeUID, nodeGID, gateUID, gateGID, home, s.startNode, prepare, relay)
	end()
	stopWatching()
	err = errors.Join(err, s.unready())
	if ended && ctx.Err() == nil {
		return errors.Join(errSessionEnded, err)
	}
	return err
}
