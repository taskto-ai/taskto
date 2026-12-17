package nodes

import "context"

func nodePairLifecycle(ctx context.Context, nodeUID, nodeGID, gateUID, gateGID uint32, home string, relay *pairRelay) error {
	return runNodePairWith(ctx, nodeUID, nodeGID, gateUID, gateGID, home, startNodeLifecycle, prepareGateChild, relay)
}

func startHousekeeping(context.Context) (func(), error) { return func() {}, nil }
