# Security

## Security model in one paragraph

The ESP proxy is **never** exposed: only this Go service talks to it, over the LAN. The Go service is
exposed through nginx under a sub-path (for example `/aquarea/`). The app itself enforces a single
owner login (bcrypt password hash), a signed session cookie (`HttpOnly`, `Secure`, `SameSite=Strict`,
12 h), a failed-login limit (5 per minute per client IP, 20 per minute overall), JSON-only
state-changing requests (CSRF guard), a 4 KiB request body limit, and security headers (CSP,
`X-Content-Type-Options`, `Referrer-Policy`). nginx adds what the app cannot do itself: TLS, HSTS, an
outer rate limit on the login endpoint, the real client IP, and keeping the app port off the
network.

## Secure nginx configuration (step by step)

The examples assume:

| Thing | Example value |
|---|---|
| Public host name | `your.domain` |
| Sub-path | `/aquarea` |
| App port inside the host | `127.0.0.1:8080` |
| nginx config file | `/etc/nginx/conf.d/default.conf` (the existing server block) |

Replace them with your values.

### 1. Generate the secrets

Generate `OWNER_PASSWORD_HASH` and `SESSION_SECRET` as described in
[Secrets: owner password hash and session secret](secrets.md).
Never commit either value. Rotating `SESSION_SECRET` logs out every session.

### 2. Configure the application

Put the values in the deployment's `.env` (gitignored, `chmod 600`). Use **single quotes** for the
hash: a bcrypt hash contains `$`, which Docker Compose would otherwise try to interpolate.

```dotenv
BASE_PATH=/aquarea
LISTEN_ADDR=:8080
OWNER_PASSWORD_HASH='$2y$12$replace.with.the.output.of.step.1..................'
SESSION_SECRET=replace-with-the-64-hex-characters-from-step-1
ESP_URL=http://<esp-address-on-the-lan>
ESP_USER=aquarea
ESP_PASSWORD=<the ESP DEVICE_PASSWORD>
DATABASE_URL=postgres://<user>:<password>@<db-host>:5432/<db>?sslmode=disable
```

`BASE_PATH` must match the nginx location exactly (step 5): the app serves everything, including the
API and the static UI, only under that prefix.

### 3. Publish the app only on loopback

The app must only be reachable through nginx. Publish its port on `127.0.0.1`, never on `0.0.0.0`:

```yaml
# compose.yaml (app service; the port is APP_PORT)
    ports:
      - "127.0.0.1:${APP_PORT:-8080}:8080"
```

Why it matters: the app trusts the `X-Real-IP` header only when the request comes from a loopback or
private address (that is, from nginx on the same host or the Docker bridge). If the port were open to
the network, any LAN client could send its own `X-Real-IP` and pick its own rate-limit identity.

Check it from the host:

```bash
ss -ltnp | grep 8080      # must show 127.0.0.1:8080, not 0.0.0.0:8080 or [::]:8080
```

### 4. Add the login rate limit zone

`limit_req_zone` must be in the `http` context. Files in `/etc/nginx/conf.d/` are included inside
`http`, so you can put it at the top of `default.conf` (outside any `server` block) or in its own file,
for example `/etc/nginx/conf.d/aquarea-limits.conf`:

```nginx
# 5 login attempts per minute per client IP; 10 MB holds ~160k addresses.
limit_req_zone $binary_remote_addr zone=aquarea_login:10m rate=5r/m;
# A general limit for the API, generous for the UI's polling.
limit_req_zone $binary_remote_addr zone=aquarea_api:10m rate=10r/s;
```

### 5. Add the location block

Inside the existing HTTPS `server { ... }` block for `your.domain`:

```nginx
    # --- aquarea-control ---------------------------------------------------
    # Redirect the bare prefix to the app's root.
    location = /aquarea {
        return 301 /aquarea/;
    }

    # Login: strict outer rate limit (the app also limits, this stops floods early).
    location = /aquarea/api/login {
        limit_req zone=aquarea_login burst=5 nodelay;
        limit_req_status 429;
        include /etc/nginx/snippets/aquarea-proxy.conf;
    }

    # API: general rate limit.
    location /aquarea/api/ {
        limit_req zone=aquarea_api burst=40 nodelay;
        limit_req_status 429;
        include /etc/nginx/snippets/aquarea-proxy.conf;
    }

    # UI (static files served by the app).
    location /aquarea/ {
        include /etc/nginx/snippets/aquarea-proxy.conf;
    }
    # -----------------------------------------------------------------------
```

And the shared proxy settings, `/etc/nginx/snippets/aquarea-proxy.conf`:

```nginx
# 8080 is the default APP_PORT; use your APP_PORT value.
# No URI part after the port: nginx passes /aquarea/... unchanged, which is what BASE_PATH expects.
proxy_pass http://127.0.0.1:8080;
proxy_http_version 1.1;

# OVERWRITE the client IP headers. Never pass on what the client sent:
# the app uses X-Real-IP for its per-IP login limit.
proxy_set_header Host              $host;
proxy_set_header X-Real-IP         $remote_addr;
proxy_set_header X-Forwarded-For   $remote_addr;
proxy_set_header X-Forwarded-Proto $scheme;

# The app's JSON bodies are tiny (it rejects anything over 4 KiB).
client_max_body_size 16k;

# Fail fast if the app is down; never hang the client.
proxy_connect_timeout 5s;
proxy_send_timeout    30s;
proxy_read_timeout    30s;

# Do not let nginx cache API answers; the app already sends Cache-Control: no-store.
proxy_no_cache 1;
proxy_cache_bypass 1;
```

Notes:

- Use `proxy_set_header X-Forwarded-For $remote_addr;`, not `$proxy_add_x_forwarded_for`: the latter
  appends to whatever the client sent.
- Do not add `add_header Content-Security-Policy` here: the app sends its own CSP, and two CSP headers
  are combined by browsers (the stricter wins), which can break the UI.

### 6. TLS and HSTS

The session cookie is `Secure`, so the app only works over HTTPS. In the same `server` block (or the
`http` context), with your existing certificates (for example from Let's Encrypt):

```nginx
    listen 443 ssl;
    http2 on;
    server_name your.domain;

    ssl_certificate     /etc/letsencrypt/live/your.domain/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/your.domain/privkey.pem;
    ssl_protocols TLSv1.2 TLSv1.3;
    ssl_prefer_server_ciphers off;
    ssl_session_timeout 1d;
    ssl_session_cache shared:SSL:10m;
    ssl_session_tickets off;

    # HSTS: start with a short max-age, raise to 31536000 once everything works over HTTPS.
    add_header Strict-Transport-Security "max-age=86400" always;

    # Do not reveal the nginx version.
    server_tokens off;
```

And redirect plain HTTP:

```nginx
server {
    listen 80;
    server_name your.domain;
    return 301 https://$host$request_uri;
}
```

`add_header` directives are not inherited by a `location` that defines its own `add_header`. The
location blocks above define none, so the HSTS header from the `server` block applies to them.

### 7. Test and reload

```bash
sudo nginx -t && sudo systemctl reload nginx
```

### 8. Verify from outside

From a machine outside the host:

```bash
# 1. HTTP redirects to HTTPS, and HSTS is present.
curl -sI http://your.domain/aquarea/ | grep -i '^location'
curl -sI https://your.domain/aquarea/ | grep -i 'strict-transport-security'

# 2. The app answers only under the prefix, and the API needs a login.
curl -s -o /dev/null -w '%{http_code}\n' https://your.domain/aquarea/api/state   # 401

# 3. The app's own security headers arrive.
curl -sI https://your.domain/aquarea/ | grep -iE 'content-security-policy|x-content-type-options|referrer-policy'

# 4. The login rate limit works: after the burst, nginx answers 429.
for i in $(seq 1 12); do
  curl -s -o /dev/null -w '%{http_code} ' -X POST -H 'Content-Type: application/json' \
       -d '{"password":"wrong"}' https://your.domain/aquarea/api/login
done; echo

# 5. A spoofed X-Real-IP does not get you a fresh limit: run this right after step 4.
#    It still returns 429, because nginx limits by the TCP address and overwrites the header
#    before the app sees it.
curl -s -o /dev/null -w '%{http_code}\n' -X POST -H 'Content-Type: application/json' \
     -H 'X-Real-IP: 203.0.113.9' -d '{"password":"wrong"}' https://your.domain/aquarea/api/login
#    To check the overwrite itself, look at the app log or temporarily log $http_x_real_ip in nginx.

# 6. The app port is not reachable from the network.
curl -s -m 3 http://your.domain:8080/ || echo 'port 8080 closed: good'
```

Then log in through the browser at `https://your.domain/aquarea/` and check, in the browser's
developer tools, that the `aquarea_session` cookie is marked
`Secure`, `HttpOnly` and `SameSite=Strict` with path `/aquarea`.

### 9. Later: restrict to the VPN subnet

To expose some functions only to the VPN-secured subnet, add `allow`/`deny` to the relevant
locations. Example for the whole app; replace `<trusted-vpn-subnet>` with the subnet you trust
(only a subnet you control and trust, never a shared or untrusted VPN range):

```nginx
    location /aquarea/ {
        allow <trusted-vpn-subnet>;
        deny  all;
        include /etc/nginx/snippets/aquarea-proxy.conf;
    }
```

`allow`/`deny` act on the real client address seen by nginx, so they cannot be bypassed with a
header.

## Checklist

- [ ] `OWNER_PASSWORD_HASH` is a bcrypt hash (cost 12) in single quotes; `SESSION_SECRET` has 32+ characters; `.env` is `chmod 600` and not committed.
- [ ] `BASE_PATH` equals the nginx location prefix.
- [ ] The app port is published on `127.0.0.1` only (`ss -ltnp` shows `127.0.0.1:8080`).
- [ ] nginx overwrites `X-Real-IP` and `X-Forwarded-For` with `$remote_addr`.
- [ ] `limit_req` is active on `/aquarea/api/login` (step 8.4 shows 429s).
- [ ] HTTPS only, HTTP redirects, HSTS present, `server_tokens off`.
- [ ] No second CSP header from nginx.
- [ ] The ESP proxy is not reachable from the internet.

[← README](../README.md)
