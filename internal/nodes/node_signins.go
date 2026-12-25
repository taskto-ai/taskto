//go:build linux || darwin || windows

package nodes

import (
	"context"
	"sync"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodereport"
)

const signInsWait = 20 * time.Second

func signInsOf(ctx context.Context, installed func(cliworker.CLI) bool, signedIn func(context.Context, cliworker.CLI, int) (bool, error)) nodereport.SignIns {
	ctx, cancel := context.WithTimeout(ctx, signInsWait)
	defer cancel()
	report := nodereport.SignIns{CLIs: make([]nodereport.SignIn, len(cliworker.CLIs))}
	var asking sync.WaitGroup
	for i, cli := range cliworker.CLIs {
		found := installed(cli)
		report.CLIs[i] = nodereport.SignIn{CLI: string(cli), Installed: found, State: nodereport.Unknown}
		if found {
			asking.Go(func() { report.CLIs[i].State = signInState(ctx, cli, signedIn) })
		}
	}
	asking.Wait()
	return report
}

func signInState(ctx context.Context, cli cliworker.CLI, signedIn func(context.Context, cliworker.CLI, int) (bool, error)) string {
	state := nodereport.SignedOut
	for number := 1; number <= cliworker.MaxSignInAccount; number++ {
		found, err := signedIn(ctx, cli, number)
		if err != nil {
			state = nodereport.Unknown
		} else if found {
			return nodereport.SignedIn
		}
	}
	return state
}
