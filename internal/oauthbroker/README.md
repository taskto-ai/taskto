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
classified as a refused grant.

`POST /refresh` is served only when the provider can refresh. It takes `{"refresh_token":"…"}`
as `application/json` (at most 40 KiB, no query, no unknown field), and the token is the only
credential: the broker keeps no instance key and stores nothing of the request. It answers 200
with the provider's token JSON (the one reply that carries tokens, to the instance that sent
the refresh token), 400 `{"error":"invalid_grant"}` for a refused grant, a plain 400
`invalid request` for a malformed body, content type or query, 404 when the provider cannot
refresh, and a bare 502 for anything else, never with provider text. It allows 60 requests a minute per client
address (an IPv6 /64 counts as one) and 1200 in all, 429 with `Retry-After` past that, and 16
exchanges at a time, 503 past that. Behind a reverse proxy it sees the proxy's address, so every
proxied client shares that address's 60 a minute (tighter than the 1200 in all), and clients
have separate buckets only when the broker sees their individual addresses. It must never log a request
or a reply.

Production routing, abuse controls, deployment, and operational policy are still pending.
