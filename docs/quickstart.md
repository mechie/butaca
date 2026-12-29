# Quickstart

Quick guide for getting Butaca up and running.
For full details and all options this skips,
see [Self-hosting](self-hosting.md).

## Requirements

- the machine that will serve Butaca, with Docker and Docker Compose
- a Tailscale account (free, [tailscale.com](https://login.tailscale.com/start))

Additionally, you should register a TMDB account (free, [themoviedb.org](https://www.themoviedb.org/signup)).
While not required, it's one of the most useful optional providers
and the one used below as an example on how to configure them.

## Configure the tailnet

In the [Tailscale admin console](https://login.tailscale.com/admin):

1. **DNS**: turn on MagicDNS and HTTPS Certificates,
   and grab your tailnet name (`example.ts.net` below).

1. **Access controls**: add a tag for Butaca to `tagOwners`:

   ```json
   "tagOwners": { "tag:butaca": [ "autogroup:admin" ] }
   ```

1. **Settings > Keys**: generate a one-use auth key with the tag `tag:butaca`.

## Get Butaca's config files

In an empty folder on the server:

```sh
mkdir -p butaca/serve backups
chmod 755 butaca/serve
curl --fail --silent --show-error --location --output compose.yml \
  https://raw.githubusercontent.com/mechie/butaca/main/compose.example.yml
curl --fail --silent --show-error --location --output butaca/serve/serve.json \
  https://raw.githubusercontent.com/mechie/butaca/main/deploy/tailscale/serve.json
chmod 644 butaca/serve/serve.json
```


On Linux, Butaca's container user (65532, standard distroless nonroot user) needs to own the backups folder:

```sh
sudo chown 65532:65532 backups
```

## Add your keys

Write the Tailscale auth key from earlier, so Butaca can join your tailnet:

```sh
echo 'TS_AUTHKEY=tskey-auth-...' > butaca/tailscale.env
chmod 600 butaca/tailscale.env
```

Create the Butaca env file, where any optional provider keys will go:

```sh
touch butaca/.env
chmod 600 butaca/.env
```

For example, on TMDB go to `Settings > API`, request a developer key, and grab the **API Read Access Token** (the long one):

```sh
echo 'TMDB_READ_ACCESS_TOKEN=eyJ...' >> butaca/.env
```

Books, anime, and manga work without any keys.
Other providers can be added later (see [Configuration](self-hosting.md#configuration)).

## Set up compose.yml

Replace the three placeholders in the `butaca` service:

- `TZ`: your time zone, such as `America/New_York`.
- `BUTACA_ALLOWED_LOGINS`: your Tailscale username (usually your email address,
  or `name@github` if you signed in with GitHub).
- `<backups dir>`: `./backups`.

## Start Butaca

```sh
docker compose up --detach
```

Shortly, you should see a new machine on your tailnet called `butaca`.
Open `https://butaca.example.ts.net` on any other device
(e.g. smartphone, laptop) while on the tailnet.
The first load will be slow due to certs being issued.

Once Butaca is up and running, you can empty out `butaca/tailscale.env`.

### 403 errors

If you get a 403 then the username didn't match, check the logs:

```sh
docker compose logs butaca | grep 'refused login'
```

Copy the username into `BUTACA_ALLOWED_LOGINS`
and run `docker compose up --detach` again.

### Install it on your phone

- Android (Chrome): menu > **Add to home screen** > **Install**.
- iOS (Safari): Share > **Add to Home Screen**.
