# Mount Orrby as a drive

Last checked: 2026-11-29, on `main` at 2503570 (binary built by `make`, version v0.7.0-26-g2503570, component **Network drive (WebDAV)** added with `orrby install webdav`), with `curl` 8 and `cadaver` from Debian 13. Tried: `curl` (listing, sending, reading, copying, creating a folder, deleting, locking, a read-only token, a full quota, a refused file type), `cadaver` (listing, sending, reading, creating a folder, deleting, locking). Not tried: Windows, macOS, GNOME Files, Dolphin and davfs2: those parts are written from the code and the clients' documentation, and said so below.

With the **Network drive (WebDAV)** component, your spaces open as a drive in Windows Explorer, the macOS Finder or a Linux file manager. An administrator adds it once in **Administration** > **Components**; each person then finds the address in **My account**, in the block **Mount Orrby as a drive**, next to their API tokens.

- **Address**: `https://<your Orrby>/api/v1/addons/webdav/`
- **Username**: your Orrby username.
- **Password**: a personal API token (**My account** > **API tokens**), never your account's password: the account's password is refused (`401`). [API tokens](teams.md#api-tokens) says what a token can and cannot do. A token with the access "Read only" mounts the drive read-only (a write answers `403 token_read_only`, "This API token can only read."); "Read and write" lets you add, rename and delete. Revoking the token, or changing your password, unmounts the drive at its next request (`401`).

The drive follows the same rules as the web app: you see the spaces and folders you may see (hidden folders do not appear), quotas and file type rules refuse what they refuse in the browser (a full quota answers `507 Insufficient Storage`, a refused file type `415 Unsupported Media Type`), and deleting a file puts it in the trash. At the root, each space is a folder with the name of the space (a `/` in the name shows as `-`; two spaces with the same name get their number in parentheses). Spaces themselves cannot be created, renamed or deleted from the drive. A file does not move from one space to another: Orrby answers "Moving between spaces is not possible: copy, then delete." (copy it, then delete it); copying works within a space and between spaces.

## From a terminal

`curl` and `cadaver` (`sudo apt-get install cadaver`) need no setup on Orrby's side. With a token in `$TOKEN` (the address is the one above):

```sh
B=https://<your Orrby>/api/v1/addons/webdav
curl -u alex:$TOKEN -X PROPFIND -H 'Depth: 1' $B/            # list the spaces
curl -u alex:$TOKEN -T report.pdf $B/hr/report.pdf           # send a file
curl -u alex:$TOKEN -o report.pdf $B/hr/report.pdf           # read it back
curl -u alex:$TOKEN -X MKCOL $B/hr/reports                   # create a folder
curl -u alex:$TOKEN -X DELETE $B/hr/report.pdf               # delete (to the trash)
```

With `cadaver`, put the token in `~/.netrc` (`machine <your Orrby> login alex password <token>`, mode 600), then:

```sh
cadaver https://<your Orrby>/api/v1/addons/webdav/
```

Then, at its prompt: `ls`, `cd hr`, `put report.pdf`, `get report.pdf`, `mkcol reports`, `delete report.pdf`, `quit`.

## Windows

Not tried here.

1. Open Explorer, right-click **This PC**, then **Map network drive**.
2. Paste the address, tick **Connect using different credentials**, then **Finish**.
3. Type your username and the token.

Windows only sends a password to an `https` address: put Orrby behind a reverse proxy with a certificate first ([Installation](installation.md#behind-a-reverse-proxy)).

## macOS

Not tried here.

1. In the Finder: **Go** > **Connect to Server** (⌘K).
2. Paste the address, then **Connect**.
3. Choose **Registered User**, type your username and the token.

## Linux

Not tried here (only `curl` and `cadaver` above were).

In GNOME Files or Dolphin: **Other Locations**, type the address with `davs://` instead of `https://` (`dav://` for `http://`).

With davfs2, from a terminal:

```sh
sudo apt-get install davfs2
sudo mkdir -p /mnt/orrby
sudo mount -t davfs https://<your Orrby>/api/v1/addons/webdav/ /mnt/orrby
```

It asks for the username and the token. To mount it at start-up, see `man davfs2.conf` (the `secrets` file).

## Limits

- A folder is listed one level at a time: a request for a whole tree at once (`Depth: infinity`) is refused (`403`). A large folder is read in pages of 1,000 entries.
- A file sent without its size (macOS Finder and davfs2 send in chunks) waits in Orrby's upload folder, on the disk of the data, until its end, and its room is reserved as it comes: past the space's quota or the free disk, the sending stops with `507 Insufficient Storage` and nothing is kept. While it waits it takes its size twice on that disk (the waiting copy, then the upload). A person sends at most 4 files at once, and the server 32; beyond, the drive answers `503` ("Too many files are being sent at once: try again shortly.", with `Retry-After: 10`).
- Replacing a file, by saving it again or by a copy or a move over it, keeps the old one until the new one has arrived whole: a cut connection or a refusal leaves it in place. Then it goes to the trash, or becomes an old version when the space keeps a history.
- The "Drop only" level (send only) lets you send and shows nothing: a file sent into a folder where you only have "Drop only" arrives (`201`), but the folder lists empty and the file cannot be read back (`404`). Tried with `curl`.
- The drive shows the spaces Orrby lists for the person: those where they have access at the space's root. A mounted space appears for the people it is opened to in **Administration** > **Storage** (read or write). A token never acts as an administrator: an administrator who has no such entry does not see a team space or a mounted space on the drive, though the web app shows it to them (tried with an administrator's token and a team space). A folder opened inside a space whose root the person cannot reach does not appear either.
- Locks (which Windows and macOS take before writing) are kept in memory: up to 1,000 per person and 10,000 for the server, one hour at most without a refresh, and forgotten when Orrby restarts. A locked file refuses a write or a delete that does not send the lock's token (`423 Locked`; tried with `curl`). They are advisory: the web app does not see them.
- A behind-a-proxy setup passes WebDAV's methods (`PROPFIND`, `MKCOL`, `MOVE`, `COPY`, `LOCK`…) as they are: the nginx and Caddy examples of the installation do.
