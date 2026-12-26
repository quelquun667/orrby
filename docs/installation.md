# Installation

Last checked: 2026-11-29, on amd64, with the image built from the repository's `Dockerfile` at `main` (9ce2cfe, tagged locally; with a release, use its version number instead): Docker Compose (the image and the Compose file, with a `docker-compose.override.yml` that sets `ORRBY_BASE_URL` and mounts one folder read-only), the setup code in the logs, the setup itself through the API, the Tools container, and the error messages of a wrong setting. The binary and systemd route was run as a system service in a Debian 13 container with systemd ([Binary and systemd](#binary-and-systemd)), and the Caddy and nginx examples were run in front of the image ([Behind a reverse proxy](#behind-a-reverse-proxy)).

Last checked: 2026-12-11 for the address saved in Administration > Security, in the paragraph after "Set options" and in "Nginx Proxy Manager": the image built from the pull request #106 (02706e83), in Docker, with nginx rewriting `Host` (details in [Orrby's address](configuration.md#orrbys-address)). The rest of the page was not run again.

Orrby is one program that serves the web interface and the API, and keeps everything in one data folder. Two ways to run it:

- [Docker Compose](#docker-compose): the recommended way.
- [The binary with systemd](#binary-and-systemd), without Docker.

Then, in both cases, [open Orrby and enter the setup code](#the-setup-code), [add the other people](#after-the-wizard), and if you reach Orrby through a domain name, [put it behind a reverse proxy](#behind-a-reverse-proxy).

You need a Linux server (amd64 or arm64) and about 25 MB of disk for the program, plus room for your files: with the files on the server's disk, the setup checkup asks for a data disk of at least 32 GB (see [The checkup](#the-checkup)). Orrby uses little memory at rest.

## Docker Compose

You need Docker with the Compose plugin (`docker compose version` answers).

1. Fetch the Compose file into a folder of its own:

   ```sh
   mkdir orrby && cd orrby
   curl -fsSL https://raw.githubusercontent.com/quelquun667/orrby/main/deploy/docker-compose.yml -o docker-compose.yml
   ```

   The file starts one container named `orrby` from `ghcr.io/quelquun667/orrby`, publishes port 8080, and keeps everything in a Docker volume named `orrby_data`, mounted on `/data`.

2. Start it:

   ```sh
   docker compose up -d
   ```

   Without `ORRBY_IMAGE_TAG`, this runs the `latest` image. To pin a version (recommended, so that you know what to go back to, see [Upgrade and roll back](upgrade.md)), write it in a `.env` file next to the Compose file, or export it first:

   ```sh
   export ORRBY_IMAGE_TAG=1.3.0
   docker compose up -d
   ```

   `docker compose ps` shows `healthy` after a few seconds (the image checks `/healthz` itself).

3. Read the setup code in the logs and open Orrby: see [The setup code](#the-setup-code).

### Set options

Settings are environment variables (the list is in [Configuration](configuration.md)). Do not edit `docker-compose.yml`: put them in a `docker-compose.override.yml` next to it, which Compose reads on its own and which an update of `docker-compose.yml` leaves alone.

Set `ORRBY_BASE_URL` before the first start, even on a home network: it is the one address people open Orrby by, and without it a web page elsewhere can pass for Orrby ([why](configuration.md#orrby_base_url)). At home it is the address of the server, with its port:

```yaml
services:
  orrby:
    environment:
      ORRBY_BASE_URL: http://192.0.2.10:8080
```

Behind a reverse proxy it is the public address, and Orrby also needs to know the proxy ([Behind a reverse proxy](#behind-a-reverse-proxy)):

```yaml
services:
  orrby:
    environment:
      ORRBY_BASE_URL: https://files.example.com
      ORRBY_TRUSTED_PROXIES: 172.16.0.0/12
```

Once it is set, open Orrby through that address only: by another name or address, the login and every change are refused (`Cross-origin request refused.`).

Once Orrby is set up, you can also save the address in **Administration** > **Security**, in the box **Orrby's address**, instead of the variable; the variable wins when both are there ([Orrby's address](configuration.md#orrbys-address)). Before the first administrator exists, only the variable can set it, and only the variable puts the `setup_url` link in the setup log line. If a saved address turns out wrong, `docker exec orrby orrby admin reset-address` clears it ([the command](configuration.md#if-the-address-is-wrong)); with a container named otherwise, `docker exec <container> orrby admin reset-address`.

After any change to `docker-compose.override.yml` or `.env`, run `docker compose up -d` again: Compose recreates the container with the new values. The data stays in the volume. A value Orrby does not accept stops it at startup with the reason in the log (`docker logs orrby`), for example `ORRBY_PORT must be a port number between 1 and 65535, got "abc"`.

### Existing folders on the server

Orrby can show folders that already exist (movies, music, a NAS share) without copying them. They are offered by the setup wizard and by Administration, Storage, when they sit directly under `ORRBY_MOUNTS_DIR` (`/mnt` by default). With Docker, put each one there with a bind mount, in the same override file, before you start Orrby (or run `docker compose up -d` again after adding it):

```yaml
services:
  orrby:
    volumes:
      - /srv/movies:/mnt/movies:ro
      - /srv/photos:/mnt/photos:ro
```

The `:ro` is Docker's read-only mount: Orrby cannot change, move or delete anything in the folder, and shows it as read-only. Leave it out only if you want Orrby to write there.

Orrby runs as user id 1000 in the container: the folder must be readable by it. Check it once Orrby runs:

```sh
docker exec orrby ls /mnt/movies
```

It lists your files. `ls: can't open '/mnt/movies': Permission denied` means user id 1000 cannot read the folder: make it readable by every user of the machine, then check again:

```sh
sudo chmod -R o+rX /srv/movies
```

In the wizard, choose a storage that uses existing folders: it lists the folders it found (`Folders detected under /mnt`), and you tick the ones to show. Each one becomes a space named after its folder under `/mnt` (`movies`, `photos`): rename it later in Administration, Storage (see [After the wizard](#after-the-wizard)). At first, only administrators see these spaces.

Orrby never shows a symbolic link of these folders, nor reads or writes through one, wherever it leads: rights in Orrby go by folder, so a link would give everyone who may open its folder a file of another folder, perhaps closed to them. Folders below a link are not shown either; to show them, mount the folder the link names as a space of its own.

### The Tools container (video previews)

Last checked: 2026-11-29, `deploy/docker-compose.yml` with the Orrby and Tools images built from `main` (9ce2cfe), started with `docker compose --profile outils up -d` (both `healthy`, the Tools image 149 MB on disk; after a restart of Orrby the log says `tools: the Tools service is ready (the sample video was read through a job token)`; 404 on the published port for `/internal/`). Before the Tools container is started, Orrby logs `tools: the Tools service does not answer: video previews wait for it (docker compose --profile outils up -d)`. The limits listed below were checked on 2026-11-17 and not run again. The [Video previews](addons.md#video-previews) component uses the container; Orrby also checks at startup that it can read a file Orrby hands it.

Video previews need ffmpeg. ffmpeg reads files that anyone with access to a space may have crafted, so it does not run inside Orrby: it runs in a second container, `orrby-tools`, from the image `ghcr.io/quelquun667/orrby-tools`. That container:

- has no `/data`, no database and no secret: it can see nothing of yours except the one video Orrby hands it for a moment;
- is on an internal network (`orrby_tools`) with Orrby and nothing else: no route to the Internet or to your network. On that network Orrby answers on its internal listener only: the main listener (the application and its API) closes every connection made to Orrby's address there, so a compromised Tools container cannot reach it;
- has no shell and no busybox (only ffmpeg, its libraries and the server), a read-only root, a `/tmp` of 64 MB, 1 GB of memory (without swap), 128 processes, 2 CPUs, no Linux capability, and runs as user 10001; each ffmpeg or ffprobe it runs may write no file and no core dump (its output goes back through a pipe);
- reads a file only by an address of Orrby's internal listener (`ORRBY_TOOLS_LISTEN`, on the internal network, never published) holding a token for that one file, valid during the job and two minutes at most ([details](configuration.md#orrby_tools_listen-and-orrby_tools_url));
- reads only the address Orrby gives it (`ORRBY_TOOLS_ALLOW`), only over plain `http`, through a proxy of its own that checks every request against that address, redirects included (a redirect to another host is refused), only for video and audio container formats (not playlists or scripts), and stops a job after 30 seconds, or if its answer is larger than expected, or if a frame would need more than 8192 x 8192 pixels. A crafted file makes one job fail with an error; the container keeps serving.
- answers only Orrby: every job carries a secret that Orrby writes at each start into a volume both containers mount (`tools-secret`, read-only in the Tools container); without it the answer is 401 and nothing runs ([details](configuration.md#orrby_tools_listen-and-orrby_tools_url)). An installation that updates from an earlier version takes the new Compose file ([Upgrade](upgrade.md#tools-container-shared-secret-02));
- runs one job at a time, and before and after each one stops every process a job left running: every program of the container runs as user 10001, so such a process could otherwise read the next job's file. Only a crafted file leaves one (log line `tools: processes outlived their job and were stopped`). If one cannot be stopped, the container refuses jobs (`unavailable`, video previews wait) until it is restarted. Its process 1 is a small init (`init: true` in `deploy/docker-compose.yml`) that collects the processes that end.

It is off by default: a plain `docker compose up -d` does not start it, and does not download its image (about 57 MB compressed, 147 MB on disk on amd64, 123 MB on arm64). To start it:

```sh
docker compose --profile outils up -d
docker compose --profile outils ps
```

`orrby-tools` shows `healthy` after a few seconds. To stop it, `docker compose --profile outils stop orrby-tools`: it starts again with the next `docker compose --profile outils up -d`. The image has the same tag as Orrby's (`ORRBY_IMAGE_TAG`): keep the two at the same version.

The image holds ffmpeg and the Alpine libraries it needs, installed unchanged. Alpine's ffmpeg is built with GPL parts, so the image is distributed under the GPL: its notice and the list of its packages are in the image (`/usr/share/orrby-tools/`), and for each release the corresponding source (build recipes and upstream archives) is attached to the [GitHub release](https://github.com/quelquun667/orrby/releases) as `orrby-tools-<tag>-sources.tar`.

#### Stop the Tools container

Last checked: 2026-12-03, a copy of `deploy/docker-compose.yml` with `ORRBY_IMAGE_TAG=1.0.0` in its `.env` and the images pulled from `ghcr.io`, on amd64.

When Video previews and Convert are both removed (or were never added), nothing uses the Tools container, which keeps running and holds memory. Administration > Components then says, at the top of the catalogue, "The Tools container is no longer needed" and shows these two commands (Orrby never stops a container itself). Run them in the folder of the Compose file. They are written for the Compose file Orrby ships: a Tools container started another way is stopped the way it was started.

```sh
docker compose --profile outils rm -sf orrby-tools
docker image rm $(docker compose --profile outils config --images | grep orrby-tools)
```

The first stops the container and removes it, and nothing else: the Orrby container, its volumes and its networks stay (checked: the Orrby container kept running, never restarted, and `/healthz` answered 200 after it; the output is `Container <project>-orrby-tools-1  Stopped`, then `Removed`). The second deletes the image, which takes about 150 MB on the disk (checked: `Untagged: ghcr.io/quelquun667/orrby-tools:1.0.0`, then `Deleted:` lines, exit 0). `docker compose config --images` gives the image name with the tag Compose uses, including an `ORRBY_IMAGE_TAG` set in `.env`. If you add Video previews or Convert again, start the container again with `docker compose --profile outils up -d`: Docker downloads the image again.

## Binary and systemd

Last checked: 2026-11-29, in a Debian 13 container with systemd (`jrei/systemd-debian:13`, started without `--privileged`), with the binary of the image built from `main` (9ce2cfe), packed as `orrby_0.7.0_linux_amd64.tar.gz` with `checksums.txt` as the release does. Run as written: `sha256sum --ignore-missing -c checksums.txt` (`OK`), `tar -xzf`, `install -m 0755`, `useradd --system`, the unit file with the `ORRBY_BASE_URL` line added, `systemctl daemon-reload`, `systemctl enable --now orrby`. The service ran as user `orrby`, `/var/lib/orrby` was `750 orrby`, `/healthz` answered `200`, `journalctl -u orrby | grep setup_code` showed one code and, after `systemctl restart orrby`, a new one. Not run: the two `curl` downloads (the repository is private; the archive name comes from `.goreleaser.yaml`), and `ProtectSystem=strict` on a real host (the container was not a full machine).

Orrby is one static binary (no library, no CGO). Download the archive for your processor (`amd64` for most servers, `arm64` for a Raspberry Pi 4 or 5 or an ARM server) from the [releases page](https://github.com/quelquun667/orrby/releases), with `checksums.txt`:

```sh
VERSION=1.3.0
ARCH=amd64   # or arm64
curl -fsSLO "https://github.com/quelquun667/orrby/releases/download/v${VERSION}/orrby_${VERSION}_linux_${ARCH}.tar.gz"
curl -fsSLO "https://github.com/quelquun667/orrby/releases/download/v${VERSION}/checksums.txt"
sha256sum --ignore-missing -c checksums.txt
tar -xzf "orrby_${VERSION}_linux_${ARCH}.tar.gz" orrby
sudo install -m 0755 orrby /usr/local/bin/orrby
```

`sha256sum` must print `OK` for your archive. The archive also holds `LICENSE`, `README.md` and `CHANGELOG.md`.

Create a user with no login for the service:

```sh
sudo useradd --system --home-dir /var/lib/orrby --shell /usr/sbin/nologin orrby
```

Write `/etc/systemd/system/orrby.service`:

```ini
[Unit]
Description=Orrby, a lightweight self-hosted cloud
After=network-online.target
Wants=network-online.target

[Service]
User=orrby
Group=orrby
# systemd creates /var/lib/orrby for the user above, with this mode.
StateDirectory=orrby
StateDirectoryMode=0750
Environment=ORRBY_DATA_DIR=/var/lib/orrby
ExecStart=/usr/local/bin/orrby
Restart=on-failure
# Orrby lets running requests finish for up to 15 seconds when it stops.
TimeoutStopSec=30

# The server writes only to its data folder. To let it write to a mounted
# folder, add: ReadWritePaths=/srv/movies
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true

[Install]
WantedBy=multi-user.target
```

Settings go in the same file, as more `Environment=` lines (see [Configuration](configuration.md)). Add `Environment=ORRBY_BASE_URL=http://192.0.2.10:8080` (the address people open Orrby by, [why](configuration.md#orrby_base_url)), and for another port, for example `Environment=ORRBY_PORT=9000`. For video previews without Docker, install your distribution's ffmpeg and add `Environment=ORRBY_FFMPEG=/usr/bin/ffmpeg` ([details](configuration.md#orrby_ffmpeg-and-orrby_ffprobe-without-docker)). Then:

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now orrby
systemctl status orrby
```

The logs are in the journal: `journalctl -u orrby`. Without `ORRBY_DATA_DIR` the binary uses `/data`, which does not exist on most machines: that is why the unit sets it.

## The setup code

On a fresh instance, Orrby prints a one-time setup code in its logs, and the setup wizard asks for it before anything else. This way, only someone who can read the server's logs can create the first administrator, even if the port is open to the network. Find it:

```sh
docker logs orrby 2>&1 | grep setup_code | tail -n 1     # Docker Compose
sudo journalctl -u orrby | grep setup_code | tail -n 1   # systemd
```

The `grep` is needed: every request is logged too. `tail -n 1` keeps the newest code, the only one that works. The line looks like this (checked 2026-11-29):

```
{"time":"2026-11-29T00:27:00.613382698Z","level":"WARN","msg":"Orrby is not set up yet: open it in a browser and enter the setup code","setup_code":"YB5T-BSXG-QUJT"}
```

Open `http://<server-ip>:8080`, type the code (`YB5T-BSXG-QUJT` here), and follow the wizard. The code changes every time Orrby restarts, until setup is done: read the latest one. If you restart Orrby in the middle of the wizard, it takes you back to the code screen.

The code is good for one hour after its last use (the first hour counts from the line Orrby printed; each request that sends the right code starts the hour again, and it does not expire while a restore is downloading from a bucket), so a log shared to ask for help does not open setup later. Without a request for an hour, the next setup request gets `The setup code has expired. Orrby printed a new one in its logs.`, and the log gets a new line like the first, with a new code (and a new `setup_url`). The wizard takes you back to the code screen and keeps your answers: run the same command again. Nothing is printed while nobody opens the wizard.

With `ORRBY_BASE_URL` set, the same line also has a `setup_url`, a link that fills the code in. The code is in the part of the link after `#`, which the browser never sends to a server or a proxy:

```
"setup_code":"YB5T-BSXG-QUJT","setup_url":"http://192.0.2.10:8080/setup#code=YB5T-BSXG-QUJT"
```

## After the wizard

The wizard creates the first administrator and signs you in. The other accounts, and who sees the existing folders, are set in **Administration** (in the menu on the left; on a phone, open that menu first with the three-line button at the top left), and nothing there is applied until you press **Save** in the bar at the bottom of the page (`Unsaved changes`). Leaving the page before that asks whether to save.

Add a person:

1. Administration, **Users**, **Add a user**.
2. Type the username and a password (the rules are written under each field), leave **Administrator** off, and press **Add the user**. The row shows `To create`: the account does not exist yet.
3. Press **Save** in the bar at the bottom. Give the password to the person: they can change it afterwards.

Let them see an existing folder, and give it a better name:

1. Administration, **Storage**, **Existing folders**, **Edit** on the folder's row.
2. In **Name of the space**, type the name to show (`Movies` instead of `movies`). Under **Who has access**, give the person **Read** (a folder mounted with `:ro` cannot offer **Read and write**).
3. Press **Apply**, then **Save** in the bar at the bottom.

By default an account has no quota. Its Home page then shows, in the **Space** block, what the account stores and how much is free on the disk that holds Orrby's data: `3 MB`, then `used, 10 GB still free on the disk`. `used` is what this account stores in its own space, trash included; `free` is what remains on the whole disk, shared by every account and by everything else stored on that disk. The disk's size and how full it is overall are on the tag of that block (`31 GB disk, 68% used`). When an administrator gives an account a quota (alone, by group, or as the server's default), the block shows `used of 10 GB, 30% of your quota` instead: see [Quotas](teams.md#quotas).

### The checkup

The wizard runs a checkup before it creates anything, and Administration, Storage shows it again. Two findings are expected on a server at home, reached over plain http:

- **Disk size**, `Plan for at least 32 GB, or enlarge the disk`: with the files on the server's disk, a data disk under 32 GB is too small for a file cloud, whatever is free today (it is not checked with S3, where the files live elsewhere). Orrby works anyway. A disk of 32 GB or more shows `The disk is big enough.`
- **HTTPS certificate**, status `Not checked`: with an `http` address in `ORRBY_BASE_URL` it says `Orrby's address is plain HTTP: passwords travel unencrypted.`; without `ORRBY_BASE_URL`, `Orrby does not know its public address: it did not check the certificate.` Orrby looks at the certificate of `ORRBY_BASE_URL` only, so with a plain http address there is nothing to check.

## What Orrby sends out

Orrby reports nothing about you or your files to anyone. The only request it makes to the Internet on its own is the check for a new version: once a day, `GET https://api.github.com/repos/quelquun667/orrby/releases/latest`, with the headers `Accept: application/vnd.github+json` and `User-Agent: Orrby`, plus `Accept-Encoding: gzip`, which Go's HTTP client adds by itself: no version number, no identifier. GitHub sees the address of your server, as for any request. Orrby keeps only the version number of the answer. It is on by default; untick **Check every day for a new version** in Administration, About, then **Save**, and Orrby makes no request at all. The other connections Orrby makes go only to what you set up yourself: an S3 storage, a directory (LDAP), a single sign-on provider, the Tools container (which Orrby contacts on its own to know whether it is running), and the address of `ORRBY_BASE_URL` for the certificate check.

## Install as an app

Orrby can be put on the home screen of a phone, or in the apps of a computer, and then opens in its own window, without the address bar. It is only a window on your server: nothing is stored on the device for use offline, so with no connection to the server it shows nothing.

A browser offers to install a site only when it is reached over **https**, or at `localhost`. An address such as `http://192.168.1.20:8080` is plain http: Chrome and Edge do not offer **Install**, and a phone's **Add to Home screen** is, as far as the browsers' documentation says (not tried here), only a shortcut that opens in the browser, address bar included. So first [put Orrby behind a reverse proxy with https](#behind-a-reverse-proxy). What is checked, and what is not:

- Checked (2026-12-03, on a binary of this version, in headless Chromium on `http://127.0.0.1`, which counts as secure): the browser reads the manifest (`/manifest.webmanifest`, served without a login) and its icons, and reports no reason why the app cannot be installed. It was not checked in a browser with a screen, on a phone, or on iOS.
- From the browsers' own documentation, not tried here: on Android, in Chrome, open the menu (three dots) and choose **Install app** (or **Add to Home screen**); on a computer, in Chrome or Edge, use the install icon at the right of the address bar, or the menu, **Install Orrby**; on an iPhone or iPad (iOS 16.4 or later), in Safari, tap **Share**, then **Add to Home Screen**. The iOS icon is `apple-touch-icon.png`.

## Behind a reverse proxy

To reach Orrby with a domain name and https, put a reverse proxy (Caddy, nginx, Traefik) in front of it, and tell Orrby about it with two settings:

| Setting                                    | Why                                                                                                                                                                                                                                                                                                                        |
| ------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ORRBY_BASE_URL=https://files.example.com` | The public address, with no path. With `https`, session cookies are marked `Secure`, so Orrby must then be opened over https (a plain http address would not keep you logged in). It is also the only address Orrby accepts as the origin of a write, and the one the setup checkup tries to reach to look at the certificate. Set it even for an instance reachable from your network only: without it, a page elsewhere can pass for Orrby through DNS rebinding ([why](configuration.md#orrby_base_url)). |
| `ORRBY_TRUSTED_PROXIES=172.16.0.0/12`      | The address, or the range (CIDR), of the proxy as Orrby sees it. Orrby believes `X-Forwarded-For` only from these. Without it, every visitor appears to come from the proxy's address: the login limits, which count per address, are then shared by all of your users.                                                    |

Which address is the proxy's? The one Orrby sees as the sender of the requests, not the one you typed in the proxy's file. Open Orrby through the proxy, then read the warning Orrby logs about it (`docker logs orrby | grep trusted`, checked 2026-11-29: `X-Forwarded-For from a peer that is not a trusted proxy is ignored; ...`): it names the `peer`. With Docker, a proxy on the same machine that talks to the published port is seen as the gateway of the Compose network (an address like `172.18.0.1`), and a proxy that runs as a container on the same network is seen with its own address. Docker takes the addresses of its networks from `172.17.0.0/16` to `172.31.0.0/16` first, then from `192.168.0.0/16`: `172.16.0.0/12` covers the first ones only. On a machine that already has many networks, the peer can be an address like `192.168.64.3` (checked 2026-11-29), and the warning stays with `172.16.0.0/12`: write the range that contains the `peer` of the warning. A proxy on another machine is seen with its own address. Several values are separated by commas: `ORRBY_TRUSTED_PROXIES=10.0.0.5,192.168.1.0/24`. If you use the Tools container, do not put the subnet of its network (`orrby_tools`) in the list: a wide range such as `172.16.0.0/12` can cover it. Orrby closes the connections made to it from the Tools container anyway, but when your proxy runs on this machine, the exact address of the proxy is a safer value than a whole range.

After setup, Administration, Storage shows the same advice in its checkup (`proxy.trusted`: "undeclared" when proxy headers came from an address you did not declare).

Publish Orrby's port to the proxy only, so that nobody reaches it around the proxy. In `docker-compose.override.yml`:

```yaml
services:
  orrby:
    ports: !override
      - "127.0.0.1:8080:8080"
```

(`!override` replaces the list of the base file instead of adding to it; it needs Compose 2.24 or later.)

Two examples of the proxy side. Last checked: 2026-11-29, with Caddy 2 (`caddy:2-alpine`, `tls internal`: a test certificate) and nginx 1.28 (a self-signed certificate), each in a container on the same Docker network as the image built from `main` (9ce2cfe), `ORRBY_BASE_URL=https://files.example.com:<port>`, and `reverse_proxy orrby:8080` / `proxy_pass http://orrby:8080` instead of `127.0.0.1:8080` (the proxy is not on the host). Through each: the setup with the code, then a login (`200`, cookies `__Host-orrby_session` and `__Host-orrby_device_<id>`), a write with another origin refused (`403`). Without `ORRBY_TRUSTED_PROXIES` the log had one `not a trusted proxy` line; with the range that held the proxy it had none, and with `172.16.0.0/12` alone it still had one (see above). Not run: a WebSocket or a WebDAV request through the proxies. What Orrby needs from any proxy: pass `Host` and `X-Forwarded-For`, do not limit the size of a request nor hold a whole upload before passing it on (files are uploaded in pieces, but the pieces can be large), and pass WebSocket connections on (the Devices component keeps one open on each page, at `/api/v1/addons/devices/ws`).

Caddy (`/etc/caddy/Caddyfile`), which gets and renews the certificate on its own and sets `X-Forwarded-For`:

```
files.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

nginx, in the `server` block of an https site:

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    client_max_body_size 0;
    proxy_request_buffering off;
    # WebSocket (Devices): Caddy passes it on its own, nginx needs these three.
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
}
```

nginx passes every method to Orrby, WebDAV's (`PROPFIND`, `MKCOL`, `MOVE`, `COPY`, `LOCK`) included, which [the drive](webdav.md) needs, and CalDAV's (`PROPFIND`, `PROPPATCH`, `REPORT`, `MKCALENDAR`) which [Calendar sync](caldav.md) needs; keep `proxy_set_header Host $host`, as WebDAV checks the host of a move's destination.

**For Calendar sync (CalDAV)**, from 1.6.0: `/.well-known/caldav` must reach Orrby too. Both examples above send every path to it, so it does; if your site answers `/.well-known/` another way (an application such as Nextcloud on the same name, or a challenge folder), keep `/.well-known/caldav` for Orrby with the same directives. Let the methods `PROPFIND`, `PROPPATCH`, `REPORT`, `MKCALENDAR`, `OPTIONS`, `PUT` and `DELETE` and the headers `Authorization`, `Depth`, `If-Match` and `If-None-Match` through as they are, do not change the path (the addresses Orrby gives are absolute), and accept a body of 1 MiB at least: the nginx default `client_max_body_size 1m` is just enough, and the example above lifts it (`0`); Caddy sets no limit. Apple devices ask for an `https` address on port 443. Last checked: 2026-12-07, through both examples above in plain http (`nginx:alpine` and `caddy:2-alpine`, only the host and the port changed): `/.well-known/caldav`, `PROPFIND`, `REPORT`, a `PUT` of 1 MiB and vdirsyncer all went through ([details](caldav.md#behind-a-reverse-proxy)).

### Nginx Proxy Manager

Nginx Proxy Manager does not always pass the `Host` header the browser sent: Orrby then receives the proxy's upstream (its "Forward Hostname / IP" and port) instead of the name you open. Without `ORRBY_BASE_URL`, Orrby accepts a write only from a page on the host it receives, so the login is refused. From 1.7.1:

- the login page says: `Orrby refused the sign-in: the address of this page (http://orrby.home.arpa) is not the one the server receives, often because of a proxy. Set ORRBY_BASE_URL to this address (in the Compose file, in a docker-compose.override.yml or in the systemd unit), then restart Orrby. More: https://github.com/quelquun667/orrby/blob/main/docs/installation.md#nginx-proxy-manager` (the setup wizard says the same, about "the request");
- the server answers `403` `{"error":{"code":"forbidden","message":"Cross-origin request refused.","reason":"cross_origin"}}` (the `reason` is how the page tells this refusal from another `forbidden`; before 1.7.1 there was none);
- the log has a warning, at most once a minute for the whole server (`docker logs orrby | grep cross-origin`, `journalctl -u orrby | grep cross-origin`; this one is from the check below). `suppressed` counts the refusals that were not logged since the previous line:

  ```
  "level":"WARN","msg":"cross-origin request refused: the address of the page (origin) is not the one Orrby received (host); if this is Orrby's own page behind a reverse proxy, set ORRBY_BASE_URL to the address in the browser's address bar (not the origin below: the client chooses it), or make the proxy pass the Host header unchanged","origin":"http://orrby.home.arpa:18172","host":"host.docker.internal:18171","base_url_set":false,"suppressed":0,"path":"/api/v1/auth/login"
  ```

From 1.8.0, once you can sign in by another address (the published port of the container, say), you can save the first value in **Administration** > **Security** instead of the variable: the window warns that the page is not open at that address, which is the case here. Tried with nginx rewriting `Host`: the address of the proxy saved from the direct port, a folder created through the proxy, and the direct port then showing the band `Orrby is set to <address>: from this page, your changes will be refused.` If the proxy is the only way in, the variable is the only way.

Set two values, whatever the proxy:

- `ORRBY_BASE_URL`: the exact address in the address bar of your browser when you open Orrby, with its scheme and port if it has one (`http://orrby.home.arpa`); the page of the refusal shows it. Do not copy the `origin` of the warning: the sender of a refused request chooses it, and the log keeps one line a minute. Orrby then checks the page's address against `ORRBY_BASE_URL` and ignores the `Host` it receives.
- `ORRBY_TRUSTED_PROXIES`: the address of the proxy as Orrby sees it. Do not copy one from an example: it depends on how the proxy reaches Orrby. Open Orrby through the proxy once `ORRBY_BASE_URL` is set, then read the `peer` of this warning (`docker logs orrby | grep trusted`), which Orrby logs once the login goes through, and write that `peer` as the value. With the Compose file of this page and a proxy on the same machine, it is the gateway of the Compose network (the check below saw `172.28.0.1`), not the address of the proxy's container ([which address](#behind-a-reverse-proxy) above). Without the setting, every visitor shares the proxy's login limits.

  ```
  "level":"WARN","msg":"X-Forwarded-For from a peer that is not a trusted proxy is ignored; if Orrby runs behind a reverse proxy, set ORRBY_TRUSTED_PROXIES to its address, otherwise all clients share the proxy's address and its rate limits","peer":"172.28.0.1"
  ```

With Docker or Podman, in `docker-compose.override.yml` next to `docker-compose.yml`, then `docker compose up -d` (this restarts Orrby):

```yaml
services:
  orrby:
    environment:
      ORRBY_BASE_URL: http://orrby.home.arpa
      ORRBY_TRUSTED_PROXIES: 172.28.0.1 # the peer of your own log line, not this one
```

With the binary, the same two lines go in the `Environment=` lines of the systemd unit ([Binary and systemd](#binary-and-systemd)), then `sudo systemctl restart orrby`. The setup code changes at each restart: read the new one in the log ([The setup code](#the-setup-code)).

Last checked: 2026-12-11, with the binary built from this branch on port 18171 behind `nginx:1.28-alpine` in a container (`proxy_pass http://host.docker.internal:18171;` and `proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;`, no `proxy_set_header Host`, as when a proxy does not pass it), the page's name sent by curl:

```sh
curl -s -X POST http://127.0.0.1:18172/api/v1/auth/login \
  -H 'Host: orrby.home.arpa:18172' -H 'Origin: http://orrby.home.arpa:18172' \
  -H 'Content-Type: application/json' -d '{"username":"alex","password":"wrong-password"}'
```

Without `ORRBY_BASE_URL`: `403 forbidden` twice, and the one warning shown above. With `ORRBY_BASE_URL=http://orrby.home.arpa:18172`: `401 invalid_credentials` (the login went through to the password check), and one `not a trusted proxy` warning with `"peer":"172.17.0.2"` (the nginx container, which was on the default Docker network for the binary). With `ORRBY_TRUSTED_PROXIES=172.17.0.2` as well: `401 invalid_credentials` and no warning. With the Compose file of this page (image 1.7.0, project `revorig171`, nginx on the same host), the `peer` was the gateway of the network, `172.28.0.1`, and the warning stayed after the address of the proxy's container was set: the `peer` of your own log is the one to use. Nginx Proxy Manager itself was not run; the request it makes when it does not pass `Host` is the one above.
