<p align="center">
  <img src="docs/assets/logo.png" alt="seedstrem" width="120">
</p>

# seedstrem

A self-hosted **Stremio addon** that searches your **Prowlarr** indexers and
streams the chosen torrent through your download client — **qBittorrent**
(default) or **Deluge** — playing files over HTTP **while they're still
downloading**.

```
Stremio ──stream request──► seedstrem ──search──► Prowlarr (your indexers)
   ▲                            │
   │                            ├──add magnet──► qBittorrent / Deluge (downloads & seeds)
   └── plays /dl stream URL ◄───┘  reads partial files from the shared volume
```

Nothing is added to the download client just by browsing — a torrent is only
fetched when you press play. Seeding stays entirely in the client.

## Features

- Stremio addon for movies, TV, and anime (each toggleable)
- Searches your Prowlarr indexers, with de-dup and seeder/size/quality filters
- Optional [manifest profiles](#manifest-profiles) for separate sets of indexers
- Stream-while-downloading with full Range/seek support
- qBittorrent (WebUI API) or Deluge 2 (daemon RPC) as the download client
- Fast in-stream seeking on Deluge via the bundled
  [Seedstream plugin](contrib/deluge-seedstream/) (libtorrent piece
  deadlines — something qBittorrent's API cannot do)
- Adopts torrents you added by hand: label one with seedstrem's
  category/label in your client (`downloader.adopt_labelled: true`) and it
  becomes streamable through seedstrem. Adopted torrents obey the same
  cleanup rules as any other, so the label also arms their seed-time
  deletion; removing the label un-adopts them and leaves the torrent
  alone. Deluge needs the Label plugin.
- Web UI for setup and monitoring

## Quick start

```bash
curl -LO https://raw.githubusercontent.com/kipsilabs/seedstrem/main/docker-compose.yml
docker compose up -d
docker compose logs seedstrem | grep password   # admin_password
```

Open `http://<host>:8081` and log in, then in **Settings**:

1. Pick your download client and point seedstrem at it, plus Prowlarr
   (test each connection). qBittorrent: the WebUI API must be enabled and
   reachable with the configured username/password. Deluge: seedstrem
   talks to the Deluge 2 daemon RPC port (58846) — enable "Allow Remote
   Connections" and use an account from Deluge's auth file; for fast
   seeking install the [Seedstream plugin](contrib/deluge-seedstream/).
2. Enable the content types you want (movies / TV / anime).
3. Copy the manifest URL from the **Dashboard** and install it in Stremio.

The download client and seedstrem must see the same downloads directory —
the bundled `docker-compose.yml` mounts it at `/downloads` and `/data`
respectively; adjust **Settings → Path mappings** if you change that.

## Configuration

See [config.example.yaml](config.example.yaml) for settings and
`SEEDSTREM_*` environment overrides. Changes in the web UI apply live
except for settings marked as requiring a restart.

### Manifest profiles

In **Settings → Manifest profiles**, load your Prowlarr indexers, add a
profile for each installation, select its indexers and save. Use **Copy**
or **Install in Stremio** on the **Dashboard** for each add-on you want.
All installations share the same Prowlarr connection, download client,
database and storage.

You can also configure profiles in YAML. For example, if your Spanish
trackers have IDs 1 and 2 and your French trackers have IDs 3 and 4,
use the following configuration.

```yaml
addon:
  profiles:
    - id: es
      name: Seedstrem ES
      indexer_ids: [1, 2]
    - id: fr
      name: Seedstrem FR
      indexer_ids: [3, 4]
```

This adds `/stremio/es/manifest.json` and `/stremio/fr/manifest.json`.
Stremio requests streams at `/stremio/{id}/stream/{type}/{content}.json`.
Each ID determines both the URL and the Stremio add-on ID. Use 1–64
lowercase letters, digits, hyphens or underscores, starting with a letter
or digit. IDs must be unique. `stream`, `play` and `manifest` are reserved.
Keep the ID unchanged when renaming an add-on or editing its indexers.
Selections saved in Settings apply on the next request without restarting
or reinstalling. Deleting a profile stops serving its URLs.

Each profile needs a nonempty list of unique positive indexer IDs. Profiles
can overlap. The original `/stremio/manifest.json` and RSS still use
`prowlarr.indexer_ids` (empty means all enabled indexers).

For a movie or episode already downloaded from indexer 1, ES offers
instant playback while FR still searches 3 and 4. A tracker rename keeps
the numeric match. Older downloads without a recorded indexer ID remain
available in the original add-on. Named profiles still search for them.
If both trackers return the same infohash, playback reuses the download
and preserves its original tracker for seeding.

## Development

```bash
make test        # go test -race ./...
make build        # web UI + binary (bin/seedstrem)
cd web && npm run dev   # UI dev server proxying to :8080
```

Go backend (chi, SQLite, qBittorrent WebUI client, vendored Deluge RPC
client) + React/daisyUI frontend, embedded into a single binary.
