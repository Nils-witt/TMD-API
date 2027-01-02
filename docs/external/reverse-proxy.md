# Reverse proxy

The API speaks plain HTTP. In production it runs behind a reverse proxy or
load balancer that terminates TLS. This document lists what that proxy must
do. [`deploy/nginx.conf`](https://github.com/Nils-witt/TMD-API/blob/main/deploy/nginx.conf) is a working example for two
instances.

## Must

- **Terminate TLS** and redirect HTTP to HTTPS. Every request carries a bearer
  token, and the SPA only works from a secure context.
- **Set `X-Forwarded-For`** to the client address (overwrite it at the edge,
  append behind another trusted proxy) and **`X-Forwarded-Proto`**. List the
  proxy's addresses in `TRUSTED_PROXIES`; the API ignores `X-Forwarded-For`
  from anyone else. The client address is what the rate limits and the logs
  use.
- **Never pass `PROXY_AUTH_HEADER` from a client.** Every proxy in front of
  the API must set that header itself (the mTLS proxy) or clear it
  (`proxy_set_header X-SSL-Client-CN "";`), even though the API only accepts
  it from `TRUSTED_PROXIES`. Overwrite it, don't append: a request with the
  header twice names nobody.
- **Route all of `/api/` to the API**, not only `/api/v1/`: the token routes
  `/api/tokens`, `/api/mcp-tokens` and `/api/service-accounts/…` (tmd-kit's,
  the same in every TMD service) sit outside `/api/v1`, like `/api/status`
  and `/api/instance`.
- **With `INSTANCE_ROLE`, pass `/api/replica/` through** with its
  `Authorization`, `Range` and `Accept-Encoding` headers and without a login
  of the proxy's own: the [caches](../operations/caches.md) sign their
  requests. An answer may wait 30 s for the next change, so keep the read
  timeout above that.
- **Pass WebSocket upgrades on `/api/v1/events`** (`Upgrade` and `Connection`
  headers, HTTP/1.1 to the upstream) with a long idle timeout (e.g. 1 h). A
  client whose instance stops reconnects to another one.
- **Allow request bodies of `MAX_UPLOAD_BYTES`** (50 MiB by default) plus the
  multipart overhead, e.g. `client_max_body_size 60m`. Log entries with files
  and signed reports are uploaded in one request.
- **Keep the read timeout above `HTTP_EXPORT_TIMEOUT`** (2 min): PDF exports
  through Gotenberg can take that long. 150 s works. Downloads and uploads
  (`HTTP_TRANSFER_TIMEOUT`, 10 min) stream, so they only need the timeout
  between two reads to be long enough.
- **Pass `OPTIONS` and the `Origin` header through**, and add no
  `Access-Control-*` headers: the API answers CORS itself
  (`CORS_ALLOWED_ORIGINS`, with credentials).
- **Rate limit** the routes the API does not cover (below).

## Should

- Send `Strict-Transport-Security`; the API does not.
- Pass a client's `X-Request-ID` or set one (`$request_id` in nginx). The API
  logs it on every line of the request and returns it.
- Use `GET /ready` as the active health check of a load balancer: it
  answers 503 for `SHUTDOWN_DRAIN_DELAY` after SIGTERM, while the instance
  still serves, so it can be taken out of rotation before it stops.
  `GET /health` is liveness only. Both are public, like `GET /api/status`
  (build and instance).
- Retry idempotent requests on another instance on connection errors, 502
  and 503 (`proxy_next_upstream error timeout http_502 http_503`). No sticky
  sessions are needed.
- Not cache responses. Entity responses carry an `ETag` for `If-Match`, not
  for caching.
- Never expose `METRICS_ADDR` (Prometheus and pprof) or the worker's
  `WORKER_HTTP_ADDR` through the proxy.

## Rate limiting

The API limits per caller and per instance:

| Setting | Default | Covers |
| --- | --- | --- |
| `RATE_LIMIT_WRITES_PER_MINUTE` | 300 | Requests that change state |
| `RATE_LIMIT_EXPENSIVE_PER_MINUTE` | 30 | Uploads, PDF exports, downloads, the mission search, MCP |
| `MAX_EVENT_STREAMS_PER_USER` | 10 | Open `/api/v1/events` streams |

The proxy adds what those don't cover: reads, the unauthenticated routes, and
a cluster-wide limit (the API's limits apply per instance, so N instances
allow N times as much). Limit by client IP:

| Routes | Limit |
| --- | --- |
| `/auth/backchannel-logout`, `/auth/config`, `/auth/screen-key`, `/api/v1/screens/register` (no token needed; the API limits the last to 10 per minute and address itself) | Strict, e.g. 30 per minute, burst 10 |
| `/api/v1/mcp` | Moderate, e.g. 10 per second |
| Everything else | Generous, e.g. 50 per second, burst 200 (the SPA loads many lists at once) |

The API itself answers 429 to an address that sends more than `RATE_LIMIT_AUTH_FAILURES_PER_MINUTE` different rejected credentials. It sees the addresses only with the proxy in `TRUSTED_PROXIES`; without that, it does not limit requests that carry a forwarded address. Failed sign-ins happen at Authentik; configure lockout there.

## Example (nginx)

```nginx
limit_req_zone $binary_remote_addr zone=api_auth:10m rate=30r/m;
limit_req_zone $binary_remote_addr zone=api_mcp:10m  rate=10r/s;
limit_req_zone $binary_remote_addr zone=api_all:10m  rate=50r/s;
limit_req_status 429;

map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

upstream api {
    server api1:8080 max_fails=2 fail_timeout=10s;
    server api2:8080 max_fails=2 fail_timeout=10s;
    keepalive 32;
}

server {
    listen 443 ssl;
    http2 on;
    server_name api.example.com;
    # ssl_certificate, ssl_certificate_key ...

    add_header Strict-Transport-Security "max-age=31536000; includeSubDomains" always;
    client_max_body_size 60m;

    proxy_http_version 1.1;
    proxy_set_header Host              $host;
    proxy_set_header X-Forwarded-For   $remote_addr;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header X-Request-ID      $request_id;
    proxy_set_header Upgrade           $http_upgrade;
    proxy_set_header Connection        $connection_upgrade;
    proxy_set_header X-SSL-Client-CN   "";
    proxy_next_upstream error timeout http_502 http_503;
    proxy_read_timeout 150s;
    proxy_send_timeout 150s;

    location /auth/ {
        limit_req zone=api_auth burst=10 nodelay;
        proxy_pass http://api;
    }

    location = /api/v1/mcp {
        limit_req zone=api_mcp burst=50 nodelay;
        proxy_pass http://api;
    }

    location = /api/v1/events {
        proxy_pass http://api;
        proxy_read_timeout 1h;
        proxy_send_timeout 1h;
    }

    location / {
        limit_req zone=api_all burst=200 nodelay;
        proxy_pass http://api;
    }
}
```

With Traefik (as in the TMD compose stack), Traefik sets the forwarded
headers and passes WebSockets itself; add a `rateLimit` middleware, a
`headers` middleware that clears `X-SSL-Client-CN` and sends HSTS, and raise
the entrypoint's `respondingTimeouts.readTimeout` above the upload time.

## Client certificates (mTLS)

A proxy that verifies client certificates names the client to the API in
`PROXY_AUTH_HEADER`:

```nginx
# The CN alone. $ssl_client_s_dn starts with the most specific attribute; a
# subject that doesn't start with a plain CN names nobody.
map $ssl_client_s_dn $ssl_client_cn {
    default "";
    "~^CN=(?<cn>[^,+\x5c]+)(?:[,+]|$)" $cn;
}

server {
    listen 443 ssl;
    server_name mtls.api.example.com;
    ssl_verify_client on;
    ssl_client_certificate /etc/nginx/client-ca.pem;

    location / {
        proxy_set_header X-SSL-Client-CN $ssl_client_cn;  # always overwritten
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_pass http://api:8080;
    }
}
```

The header carries the bare common name (`alice`), not the subject DN
(`CN=alice,O=Example`), which is not parsed. nginx has no variable for
the CN, hence the `map` (in the `http` block). Don't match `CN=` anywhere in
the subject: another attribute's value may contain it.

Set `PROXY_AUTH_HEADER=X-SSL-Client-CN` and include this proxy's address in
`TRUSTED_PROXIES`. The common name must be an LDAP username, or with
`PROXY_AUTH_MATCH=email` a user's email address. The SPA
reaches this host as `mtlsApiBaseUrl`; add the SPA's origin to
`CORS_ALLOWED_ORIGINS`, since the browser sends the certificate with
credentialed CORS requests. A bearer token in the request wins over the
certificate. See [Client certificates via a reverse
proxy](../configuration/authentication.md#client-certificates-via-a-reverse-proxy).
