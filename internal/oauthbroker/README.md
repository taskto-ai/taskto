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

The Google adapter pins Google’s authorization and token endpoints, requests Drive read-only
and identity scopes, and sends the fixed `/callback` URI in both requests. Its exchange
uses the configured egress policy, refuses redirects and bounds the response. It returns
only token fields, including an absolute UTC `expires_at` based on the start of the token
exchange, and a fixed error on failure; it must never be given a caller-supplied
origin or credentials.

The Google adapter also exchanges a refresh token at the pinned token endpoint. It preserves
the existing token if Google omits a replacement. Only HTTP 400 with `invalid_grant` is
classified as a refused grant. The refresh exchange has no HTTP route.

Production routing, abuse controls, deployment, and operational policy are still pending.
