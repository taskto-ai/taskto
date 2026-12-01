# Internal OAuth broker handoff

This package is not mounted by the TaskTo server. A future broker process must configure
one trusted provider and mount the handler on its own fixed HTTPS origin. The provider
must use its fixed callback at `/callback`, bound its upstream response, and avoid logging
codes, verifiers and tokens. It is responsible for returning a bounded JSON result.

`POST /start` takes no parameters and returns an authorization URL and a secret `poll`.
The caller opens the URL and keeps the poll secret private. The callback claims the state
before exchange, shows a fixed return page, and never redirects to an instance. The caller
posts `{"poll":"…"}` to `/result`: 202 means pending, 200 gives the provider result once,
and 400 means invalid, expired or already consumed. A failed exchange yields the fixed
`authorization_failed` error. Handoffs expire and are bounded by the configured store.

This is only a protocol slice. It does not provide a Google adapter, production routing,
instance-side session binding, refresh, abuse controls, deployment or operational policy.
