# Internal OAuth broker handoff

This package is not mounted by the TaskTo server. The broker process, `taskto oauth-broker`,
configures one trusted provider and mounts the handler on its own fixed HTTPS origin. The provider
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
refresh, and a bare 502 for anything else, never with provider text.

Every route is limited per client address and in all (`/start` 30 and 300 a minute,
`/callback` 60 and 600, `/result` 240 and 6000, `/refresh` 60 and 1200; an IPv6 /64 counts as
one address), `429` with `Retry-After` past that, the total taken first and given back when
the address is refused. Calls to the provider (an exchange and a refresh) share 16 places, 4 per
address, `503` past that; a callback takes its place before it uses up its state. The client
address is the socket's peer, or, for a peer in `Options.TrustedProxies`, the first address
from the right of `X-Forwarded-For` that is not itself trusted; a malformed or all-trusted
chain is the peer, and a header from an untrusted peer is ignored. `MinCapacity` is the
number of handoffs a store needs so the start allowance cannot fill it over one lifetime.
It must never log a request or a reply.

The process is `taskto oauth-broker` (`cmd/taskto/oauth_broker.go`); how to run and deploy it
is in [docs/oauth-broker.md](../../docs/oauth-broker.md).
