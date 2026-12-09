# Quickstart

The shortest path from nothing to Butaca on your phone, with Docker
Compose and Tailscale. [Self-hosting](self-hosting.md) explains each
piece and the options this skips.

You need a machine that stays on, with Docker and Docker Compose, and a
Tailscale account with the Tailscale app signed in on your phone.

## 1. Prepare the tailnet

In the [Tailscale admin console](https://login.tailscale.com/admin):

1. **DNS**: turn on MagicDNS and HTTPS Certificates, and note your
   tailnet name (`example.ts.net` below).
2. **Access controls**: add a tag for the server to `tagOwners`:

   ```json
   "tagOwners": {"tag:butaca": ["autogroup:admin"]}
   ```

   A tagged node doesn't expire when your own sign-in does.
3. **Settings → Keys**: generate an auth key with the tag `tag:butaca`.
   Leave the page open; you'll paste the key in step 3.

## 2. Get the files

In an empty folder on the server:

```bash
mkdir -p butaca/serve backups
curl -fsSLo compose.yml https://raw.githubusercontent.com/mechie/butaca/main/compose.example.yml
curl -fsSLo butaca/serve/serve.json https://raw.githubusercontent.com/mechie/butaca/main/deploy/tailscale/serve.json
```

On Linux, Butaca's container user (uid 65532) needs to own the backups
folder:

```bash
sudo chown 65532:65532 backups
```

## 3. Add your keys

The Tailscale auth key, for the sidecar that puts Butaca on your tailnet:

```bash
echo 'TS_AUTHKEY=tskey-auth-...' > butaca/tailscale.env
```

A TMDB key, for movies and shows. Create a free account on
[themoviedb.org](https://www.themoviedb.org/signup), then go to Settings
→ API, request a developer key, and copy the **API Read Access Token**
(the long one):

```bash
echo 'TMDB_READ_ACCESS_TOKEN=eyJ...' > butaca/.env
chmod 600 butaca/.env butaca/tailscale.env
```

Books, anime and manga work without any key. Other providers can be
added later ([Configuration](self-hosting.md#configuration)).

## 4. Fill in compose.yml

Replace the three placeholders in the `butaca` service:

- `TZ`: your time zone, such as `Europe/Madrid`.
- `BUTACA_ALLOWED_LOGINS`: your Tailscale login, as the admin console
  shows it at the top right (usually your email address, or
  `name@github` if you signed in with GitHub).
- `<backups dir>`: `./backups`.

## 5. Start it

```bash
docker compose up -d
```

The sidecar joins your tailnet as a machine called `butaca`. Open
`https://butaca.example.ts.net` on your phone, with your own tailnet
name; the first load can take a few seconds while the certificate is
issued.

If you get a 403, the login didn't match. Butaca logs the one it saw:

```bash
docker compose logs butaca | grep 'refused login'
```

Copy it into `BUTACA_ALLOWED_LOGINS` and run `docker compose up -d`
again.

## 6. Install it on your phone

- **Android** (Chrome): menu → **Add to home screen** → **Install**.
- **iPhone** (Safari): Share → **Add to Home Screen**.

## 7. Tidy up

The sidecar keeps its identity in a Docker volume, so it won't need the
auth key again. Revoke the key in the admin console and empty
`butaca/tailscale.env`.

## Next

- Let someone else in: [Letting other people in](self-hosting.md#letting-other-people-in).
- Check where snapshots go and how to restore one: [Backups](self-hosting.md#backups).
- Ask an AI assistant about your library: [AI assistants](assistants.md).
