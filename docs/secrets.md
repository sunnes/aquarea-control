# Secrets: owner password hash and session secret

The app has one owner login. It never stores the password itself, only a **bcrypt hash** of it in
`OWNER_PASSWORD_HASH`. Sessions are signed with `SESSION_SECRET`. Both are required; the server refuses
to start without them (and with a `SESSION_SECRET` shorter than 32 characters).

## Generate `OWNER_PASSWORD_HASH`

Pick a long password (a passphrase of several words is fine). Then generate its hash with cost 12.

**Option A: `htpasswd` installed** (built in on macOS; `apache2-utils` on Debian/Ubuntu,
`httpd-tools` on RHEL/Fedora):

```bash
printf 'Owner password: '; read -rs PW; echo
printf '%s\n' "$PW" | htpasswd -niBC 12 "" | tr -d ':\n'; echo
unset PW
```

**Option B: only Docker available** (same tool from the official Apache image):

```bash
printf 'Owner password: '; read -rs PW; echo
printf '%s\n' "$PW" | docker run --rm -i httpd:2.4.66-alpine htpasswd -niBC 12 "" | tr -d ':\n\r'; echo
unset PW
```

The output is one line of 60 characters starting with `$2y$12$`, for example
`$2y$12$Vh3...` (yours will differ every time, even for the same password; that is normal).

Why this form:

- `read -rs` asks without echoing (the prompt is printed separately because `read -p` means
  something else in zsh, the macOS default shell), and `printf` is a shell built-in, so the password never appears on a
  command line (`ps`) or in shell history. Do **not** use `htpasswd -b ... "password"`: that puts the
  password in the process list and history.
- `-i` reads the password from standard input, `-n` prints the result instead of writing a file,
  `-B` selects bcrypt and `-C 12` its cost. The empty user name `""` and `tr -d ':\n'` leave only the hash.
- The server accepts `$2y$`, `$2a$` and `$2b$` bcrypt hashes.

## Generate `SESSION_SECRET`

`SESSION_SECRET` is the key the server uses to sign the login cookie (HMAC-SHA256). Anyone who knows it
can forge a valid session, so treat it like a password. It is not something you type anywhere; it only
has to be long, random and kept secret.

Requirements: at least **32 characters** (the server refuses to start otherwise), random, and different
for every installation (local, production). Never reuse the owner password or any other secret.

Generate 32 random bytes as 64 hex characters, with any one of:

```bash
openssl rand -hex 32                                   # macOS, most Linux hosts
head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n'; echo   # without openssl
docker run --rm alpine:3.20 sh -c 'head -c 32 /dev/urandom | od -An -tx1 | tr -d " \n"'; echo   # only Docker
```

The output is one line like `4f9c...e21a` (64 characters of `0-9a-f`). Hex needs no quoting in `.env`.

Keep it **stable**: the server reads it once at start, and every session cookie is checked against it.
Changing it logs everyone out; that is the intended way to end all sessions at once (for example after a
lost phone or a password change). Restarting or redeploying with the same value keeps existing logins.

## Where to put them

- **Local `.env`** (gitignored, `chmod 600 .env`): put the hash in **single quotes**, because it contains
  `$` and Docker Compose would otherwise try to expand it:

  ```dotenv
  OWNER_PASSWORD_HASH='$2y$12$...the 60-character hash...'
  SESSION_SECRET=...64 hex characters...
  ```

- **CI / secret store**: store `OWNER_PASSWORD_HASH` and `SESSION_SECRET` as secrets with the raw values,
  **without** quotes, and pass them to the container as environment variables.

## Check it

Start the app and log in with the password (not the hash); the script asks for it without echoing:

```bash
scripts/smoke.sh http://127.0.0.1:8080/aquarea
```

`smoke ok` at the end means the hash matches and the session secret works. `FAIL: login` usually means
the hash was pasted without single quotes in `.env` (Compose mangled the `$` parts), was cut short, or
belongs to a different password. If the app does not start at all, check its log
(`docker compose logs app`): a missing `SESSION_SECRET` or `OWNER_PASSWORD_HASH` is reported by its
variable name, a too short secret as `session secret must be at least 32 bytes`.

## Change the password later

1. Generate a new hash as above and replace `OWNER_PASSWORD_HASH` (in `.env`, or your secret store).
2. Restart the app: `docker compose up -d app` locally, or redeploy the production installation (see [deploy.md](deploy.md)).
3. Sessions that are already logged in stay valid until they expire (12 h). To log everyone out at once,
   also set a new `SESSION_SECRET`.

Never commit these values, paste them into issues or chats, or bake them into the image; they are only
read from the environment at run time.

[← README](../README.md)
