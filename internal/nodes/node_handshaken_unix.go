//go:build linux || darwin

package nodes

import (
	"context"
	"fmt"
	"net"
)

func serveHandshaken(ctx context.Context, opts NodeOptions, link net.Conn) error {
	if opts.Sweep != nil {
		if err := opts.Sweep(); err != nil {
			_ = link.Close()
			return fmt.Errorf("stop what an earlier run left: %w", err)
		}
	}
	account, err := readPinFrame(link, pinCompleteWithin)
	if err != nil {
		_ = link.Close()
		return fmt.Errorf("read the paired account: %w", err)
	}
	opts.Account = account
	return opts.serve(ctx, link)
}
