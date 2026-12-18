<div align="center">

# DYLARIS

**Self-hostable, multi-node Minecraft server hosting platform & control panel.**

Provision, run, route, and scale Minecraft (vanilla, modded, and modpack) servers across one host or a whole fleet — from a single web panel.

[**dylaris.com**](https://dylaris.com)

</div>

> ### Beta, and under active development
>
> DYLARIS is self-hostable and usable today, but it has not reached a stable release. Expect breaking changes between images, schema migrations that run on deploy, and features that are still moving. If you need a fixed target, pin `:sha-<commit>` instead of `latest`: CI publishes every build from `main` as both `latest` and `sha-<first 7 characters of the commit>`.
>
> **[dylaris.com](https://dylaris.com) is the project home and the documentation site**, and it is where the long-form guides are going as they are written. This README deliberately stays at what you need to get running and understand the shape of the system: the [quick start](#quick-start-single-host), both [deployment topologies](#deployment), and an [environment variable reference](#configuration-reference) covering the variables an operator sets. Deploying from this file alone works today.
>
> Bug reports and questions are welcome. If anything here is wrong, unclear or incomplete, that counts as a bug worth reporting.

---

## Table of Contents

- [Screenshots](#screenshots)
- [What is DYLARIS?](#what-is-dylaris)
- [Features](#features)
- [Architecture](#architecture)
- [How it works](#how-it-works)
- [Quick start (single host)](#quick-start-single-host)
- [Deployment](#deployment)
  - [Single-host (`docker-compose.yml`)](#single-host-docker-composeyml)
  - [Docker Swarm (`docker-stack.yml`)](#docker-swarm-docker-stackyml)
  - [The compose files explained](#the-compose-files-explained)
- [Configuration reference](#configuration-reference)
- [Ports](#ports)
- [Scalability](#scalability)
- [Operations](#operations)
- [HTTP API](#http-api)
- [Templates](#templates)
- [Beam desktop client](#beam-desktop-client)
- [Custom tabs setup](CUSTOM-TABS.md)
- [Development](#development)
- [Tech stack](#tech-stack)
- [No telemetry](#no-telemetry)
- [Release notes and updates](#release-notes-and-updates)
- [Contributing](#contributing)
- [Security](#security)
- [License](#license)

---

## Screenshots

Taken on a fresh self-hosted install. The address shown, `203.0.113.10`, is a documentation example, not a real host.

**Server overview with live CPU and memory (JVM heap vs container)**

![Server overview with live CPU and memory (JVM heap vs container)](screenshots/overview.png)

**Modrinth plugins installed into a server, with update controls**

![Modrinth plugins installed into a server, with update controls](screenshots/mods-installed.png)

**Installing a Modrinth modpack as a server**

![Installing a Modrinth modpack as a server](screenshots/modpack-install.png)

**Live console**

![Live console](screenshots/console.png)

**File editor**

![File editor](screenshots/file-editor.png)

**Inviting a friend to one server with individual permissions**

![Inviting a friend to one server with individual permissions](screenshots/permissions.png)

**A map plugin (squaremap) as a panel tab**

![A map plugin (squaremap) as a panel tab](screenshots/custom-tab-map.png)

**Adding a server domain with the built-in DDNS updater**

![Adding a server domain with the built-in DDNS updater](screenshots/domain-ddns.png)

---

## What is DYLARIS?

**A control panel built for Minecraft specifically, not a general game panel with Minecraft as one entry in a list.** Deploy a modpack as a runnable server, build and publish your own modpacks to Modrinth from the same UI, keep several installs side by side on one server slot and switch between them, and profile a lagging world without leaving the browser.

It runs one server on a PC under a desk or a fleet across several data centres, and it sends nothing anywhere.

### How it compares

Said plainly, because it is the first question anyone asks:

- **vs Pterodactyl / Pelican** - those are general game panels with a large ecosystem of eggs, themes and addons, and that ecosystem is far bigger than this project's. They treat Minecraft as one game among many. DYLARIS goes the other way: fewer games, much deeper Minecraft support (modpack pipeline, sub-servers, Spark), and an optional ingress layer no panel bundles.
- **vs Crafty Controller** - Crafty is easier to stand up and manages one machine. DYLARIS needs Docker and is built for several nodes, tenants and regions from the start.
- **On billing** - there is none, and that is deliberate. A self-hosted install has no billing plane at all; every limit is yours to set and nothing is metered. If you sell hosting, pair it with a billing system the way you would with any other panel.

### Architecture in one paragraph

A web **Panel** (Next.js) drives a Go **Core** API, which orchestrates one or more Go **Node** agents. Each Node talks to its local Docker daemon to create, start, stop, and manage Minecraft server containers — so a "server" in DYLARIS is just a managed Docker container with persistent data, networking, and lifecycle handled for you. State lives in **PostgreSQL/TimescaleDB**; **Redis/Valkey** is the coordination bus (queues, pub/sub, discovery, settings).

It runs anywhere from a **single VPS** (everything on one host) up to a **Docker Swarm fleet** spanning multiple data-centre hosts, whose nodes must reach each other directly. Public domain-without-`ip:port` ingress is provided by the optional **managed Gateway**, a hosted Dylaris service ([dylaris.com/docs/managed-edge](https://dylaris.com/docs/managed-edge)); its code is not public. Without it, DYLARIS runs standalone in `ip_port` routing mode.

Everything is self-hosted: your servers, your data, your infrastructure.

## Features

The first four are where DYLARIS differs most from a general game panel; the rest is
what any serious panel needs.

- **Modpack-as-a-server** — deploy a `.mrpack` modpack directly as a runnable server.
- **Modpack authoring with Modrinth teams** - a persistent pack/build workspace,
  guided Minecraft/loader builds and safe draft copies, installed project icons,
  expandable Modrinth details, client/server controls, guided client/server downloads,
  config/KubeJS file editing. Who may work on a pack is its Modrinth team.
  Existing Modrinth modpacks import with every version as a read-only build.
  Each published pack has a Modrinth page in the panel: texts, tags, links, license,
  icon and environment, Modrinth's publishing checklist and Submit for review.
  New build previews Minecraft/loader migrations; user-owned favorites and daily
  alerts follow the Recommended build or latest release. Fork a build into a new
  or empty pack with independent uploaded files. Build editors expose content categories,
  compatible quick installs, Installed/Remove actions and paginated Modrinth search.
  See [the authoring guide](MODPACKS.md).
- **Personal favorites and guided help** - save content across servers and packs,
  manage daily availability alerts and explore safe examples for creation, BYON,
  route-only and authoring without making real changes. See [panel help](PANEL-HELP.md).
- **Modrinth integration** — in-panel mod browser, install mods into a server, plus a modpack **builder + publisher** (publish your own modpacks to Modrinth).
- **Server domains (direct mode)** - give a server its own domain, either manual (you create the DNS record, DYLARIS checks it) or managed (DYLARIS writes the A and, for ports other than 25565, SRV record at your DNS provider). Off by default under Settings, Features. Needs no new environment variables. See the networking docs.
- **Templates** - save a server or proxy as a reusable starting point and install it in setup; personal, shared by username, or platform-wide. See [Templates](#templates).
- **Sub-servers** — several installs on one server slot, switched from the panel. Keep a vanilla world, a modded world and next season's pack side by side without a second slot.
- **Spark profiler** — start/stop profiling and capture results from the panel, so a lagging world is diagnosed where it runs.
- **Server lifecycle** — create, start/stop/kill, restart, delete. Setup asks each user once to accept the Minecraft EULA; API clients send `"acceptMinecraftEula": true`, otherwise an install is refused with 409 `minecraft_eula_required`.
- **RCON & player management** — gRPC-backed RCON console, player list, ban/kick/op, plus an external API-key surface for automation.
- **File access** — in-panel file browser, plus pluggable file transport: **Beam** (overlay gRPC, no exposed IP) or **SFTP**.
- **Scheduled tasks** — cron-style restarts and console commands per server.
- **Backups** - per-server and platform backup jobs, run by hand or on a schedule: every n hours or days, every n hours at fixed times, daily, weekly, or a cron expression, in the job's own time zone. See [Backup schedules](#backup-schedules).
- **Custom tabs** — attach iframe/popout tools to a server's UI.
- **Live events** — Server-Sent Events over Redis Pub/Sub for real-time status (no polling).
- **Multi-tenant user management** — UUID users, roles and per-server grants, username history + cooldowns, admin controls, API keys.
- **First-run setup wizard** — browser-driven first-admin creation, plus lost-admin recovery.
- **Moving servers between nodes** - an admin moves a server to another node from its Resources dialog, and optional auto-move rebalances opted-in idle servers off an overloaded node. With the Gateway the player address stays the same. On IP:Port the server takes the new node's address and keeps its port when that node's port range has it free; a managed server domain (A and SRV) follows on the next DNS pass. Proxies and the servers behind them are not moved on IP:Port yet.
- **Warp** - pull external/home nodes behind NAT into the overlay network over an encrypted WireGuard tunnel (the machine joins the overlay, not the Swarm), and run servers on them as if they were in your DC. The panel generates the deploy kit for such a machine; see `NODE_EXTERNAL` / `NODE_TAGS` in [Configuration reference](#configuration-reference). **Needs the Gateway** (the Warp leader and the edge live there), which DYLARIS currently runs only as a managed service, so a self-hosted install without it cannot use Warp.
- **Optional managed Gateway** - public ingress/proxy (edge), hub and link services for routing player traffic without exposing node IPs. Run by Dylaris as a hosted service; there is no public self-hosted Gateway download.

## Architecture

DYLARIS is a small set of independently deployable services that coordinate through **Redis/Valkey** (queues, pub/sub, discovery, settings) and a **gRPC mesh** (Core ↔ Node). State lives in **TimescaleDB** (PostgreSQL 16 + time-series for stats).

```
   Browser
      |
      |  pages AND REST, one origin
      v
   +----------------------------------------+
   |                  CORE                   |
   |  :25500  panel bundle + /api  :25501 gRPC |
   +----------------------------------------+
                             |          |          |
                    SQL      |          |          |   queues, pub/sub,
                             v          |          v   discovery, settings
                  +---------------+     |    +----------------+
                  |  TimescaleDB  |     |    | Redis / Valkey |
                  |  Postgres 16  |     |    +----------------+
                  +---------------+     |          ^
                                        |          |  the node shares the
            Redis queue for work,       |          |  same Redis for its
            gRPC mesh for control       v          |  own work queue
                           +--------------------------+
                           |           NODE           |
                           |  one Go agent per host   |
                           +--------------------------+
                                        |
                                        v   /var/run/docker.sock
                           +-------------+  +-------------+
                           | mc-server A |  | mc-server B |
                           +-------------+  +-------------+
                           one container per server, log-shipper as PID 1
```

Optional and in a separate repo: the **Gateway** (edge ingress, hub, link, warp leader). It talks to this repo through shared Redis keys, Core's warp HTTP API (`/api/warp/*`), the Hub's internal HTTP API (`/internal/*`, which Core calls for DNS) and frozen wire contracts such as the Beam stream header - never through Go imports.

### Services

| Service | Folder | Role |
|---|---|---|
| **Core** | `core/` | REST API (`:25500`) + gRPC mesh endpoint (`:25501`). Auth/JWT, scheduler, RCON, SSE, Beam-ticket signing, DB migrations, Redis-based leader election. |
| **Node** | `node/` | Per-host agent. Mounts `/var/run/docker.sock` to create/manage MC server containers; reads commands from its Redis queue and dials Core over gRPC; persists data to the `dylaris_data` volume. Hosts SFTP (`:25520`) and the Beam gRPC server (`:25521`). |
| **Panel** | `panel/` | Next.js (App Router) web UI. Built as a static export and compiled INTO Core, so it has no image and no port of its own, and it is versioned with Core: the bundle inside a Core image carries that image's release version. |
| **Log Shipper** | `log-shipper/` | Tiny wrapper binary that runs as **PID 1 inside each MC container**, wrapping the Java process and shipping stdout/stderr to a Redis stream. Built into the MC container image, not deployed as a standalone service. |
| **Agent** | `agent/` | A Go **library** (not a service) imported by Node for host CPU/RAM/network stats collection. No `main.go`. |
| TimescaleDB | (image) | `timescale/timescaledb:latest-pg16` — PostgreSQL 16 + TimescaleDB for relational data and time-series stats. The **source of truth**: users, servers, settings, audit. This is the thing to back up. |
| Redis/Valkey | (image) | `valkey/valkey:8-alpine` — in-memory coordination bus (queues, pub/sub, discovery, settings, stats streams). In-memory **by design** (`--save "" --appendonly no`): losing it loses transient queue and discovery state, not your servers. |

### How the services talk

- **Core ↔ Node — Redis queues + gRPC mesh.** Core pushes commands onto `dylaris:node:{token}:cmds` — a Redis **Stream** read through a consumer group (`dylaris-pkg/queue`), so a node that crashes mid-command gets the work redelivered instead of losing it. `{token}` is the node's `node.Token`: the unguessable id Core assigns when the node first pairs. The node caches it in `.node_id` in its first storage path and runs on it from then on. A node's display name is its enroll token's label, or for a cluster node its hostname (`NODE_HOSTNAME`, templated to the Swarm hostname in `docker-stack.yml`). (`dylaris:node:{token}:queue` is the **retired** RPUSH/BLPOP list — nothing reads it any more, so do not go looking there with `redis-cli` when a node looks stuck.) The Node dials *out* to Core over gRPC (`NodeService.NodeConnect`, a bidi stream) for auth and file operations — it never needs inbound reachability, which is what makes NAT'd / home nodes (Warp) possible.
- **Node ↔ Docker.** The Node mounts the host Docker socket and manages real containers (RAM limits, port allocation, persistent volumes).
- **File access.** `beam` uses an overlay gRPC transport (`:25521`, JWT-ticket gated, signed by Core, validated by Node) that never exposes the node IP. `sftp` exposes a classic SFTP server (`:25520`). External/Warp nodes force `beam`.
- **Live data.** MC console logs, stats, and player data stream back through Redis streams; the browser receives them as Server-Sent Events.
- **Optional Gateway (separate repo).** Cross-repo communication is overwhelmingly through shared Redis keys/queues (e.g. `dylaris:hub:queue`, `route:{domain}`), with two exceptions. The Beam data plane (Beam client → relay → link → node) is a separate data path with its own wire protocol. And the gateway's **Warp client** and **kit Links** call Core's HTTP API directly — `POST /api/warp/enroll`, `GET /api/warp/assignment`, `POST /api/warp/link-boot`, and for a route-only Link, which has no Redis and no warp at all, `/api/warp/link/{edges,heartbeat,stats}` — so those host roles need HTTP reachability to Core.

## How it works

1. **Provision** — an admin creates a server via the Panel → Core writes it to Postgres and pushes a `create` command onto the target Node's Redis queue.
2. **Setup** — the user picks a Java/loader/software (or a modpack), Core pushes a `setup` command, the Node installs it and the server goes `stopped`.
3. **Run** — start/stop/restart commands flow Core → Redis → Node → Docker. Console, stats, and player data stream back over Redis streams + SSE.
4. **Reach the server** — depending on the platform **routing mode**:
   - `ip_port` — the Node binds a host port from `PORT_RANGE`; players connect to `node-ip:port`. This is the default and works without the Gateway.
   - `gateway` — the Node binds **no** host port; player traffic is routed through the optional Gateway **edge** via a reverse tunnel (no node IP exposed). Required for home/external (Warp) nodes.
   - `both` — direct ports *and* gateway routes.
5. **Files** — `sftp` exposes SFTP (`:25520`), `beam` uses an overlay gRPC transport (`:25521`) that never exposes the node IP. (External/Warp nodes force `gateway`+`beam` automatically via `NODE_EXTERNAL`.)

### Managed gateway provider

Instead of running the Gateway yourself, a platform can use the DYLARIS Managed
Gateway: DYLARIS runs the edges, and each of your nodes runs one link container.
It needs a managed gateway plan. Sales are not open yet; the waitlist is on
dylaris.com/pricing.

```
player -> DYLARIS edge -> link (on your node) -> server
             ^
your Core ---+ HTTPS: routes, link kits, usage
```

- **Opt-in.** Settings > Gateway offers "This platform's own gateway" (the
  default) or "DYLARIS Managed Gateway". The managed one needs that choice AND
  an API key; without a key Core makes no call to the provider. It also needs
  the routing mode set to Gateway or Both first (IP:Port, the install default,
  gives no server a gateway address, so the switch is refused there).
- **Configuration.** The provider address (default `https://panel.dylaris.com`,
  or `GATEWAY_PROVIDER_URL`) and the API key, set in the panel or by
  `GATEWAY_PROVIDER_KEY` / `GATEWAY_PROVIDER_KEY_FILE`. The environment wins. A
  stored key is only ever sent to the address in force. The settings page has a
  connection test and shows the month's usage.
- **What it does.** Each node gets a link deploy kit in the panel. Server
  addresses on the provider's domains are created, moved with the server and
  removed with it. Real player IP (on/off) works. A change the provider cannot
  take at once is retried and shown as pending. The deploy kit fills in the
  Docker network the node reports for its game servers; a node that cannot tell
  (an older node, or two matching networks) leaves the field editable.
- **Own domains.** A domain is proven twice, with two TXT records at the same
  name: one value for this platform, one for the gateway provider. A route on it
  needs both proofs; when either lapses, the route is removed. The server's
  owner manages them under "Your own domains" in the server's "Routes & Domains"
  dialog; collaborators and admins on someone else's server see a note instead.
  It needs the Custom Domains switch in Settings > Gateway and a plan that
  allows own domains. Bounds: at most 3 domains per user waiting for the
  provider's proof, one shared per-user limit of 10 adds, checks and removals a
  minute, and the plan's own-domain limit at the provider counts for the whole
  platform. The leader releases provider proofs no user here holds any more.
  With several Core replicas this works; a stale view is re-read before
  anything is removed. **Two installations on one provider account are not
  supported:** each would release the other's unused proofs.
- **Replicas, moving, recovery.** Several Core replicas on one database work;
  only the leader sends queued changes to the provider. A moved Core needs its
  database AND the same `CLUSTER_SECRET` (link keys and the provider key are
  sealed with a key derived from it), plus `GATEWAY_PROVIDER_KEY` again if the
  key came from the environment. After a lost database the old links still
  exist on the provider: the Gateway provider card lists links no node here
  has, to revoke them before deploying new ones. To replace a node, "Replace
  this node's link" keeps the old link working for 8 hours while it no longer
  counts toward the host limit (at most as many at once as the plan has hosts,
  4 per host per UTC month). Details:
  [the managed edge docs](https://dylaris.com/docs/managed-edge).
- **Voice chat.** Settings > Features > "Voice chat" and the voice access
  overrides below it are this platform's own permission, as with its own
  gateway. The server's owner turns on "Voice chat" in the server's "Routes &
  Domains" dialog; Simple Voice Chat or Plasmo Voice must be installed and
  have written its config. The voice address is the server's first address,
  alphabetically, on one of the provider's regional domains (a server has one
  voice address); the provider's relay hands out the port and the panel writes
  host and port into the mod's config. Restart the server after switching it
  on. Turning it off is never refused: it applies here at once and reaches the
  provider through the retrying queue. A deny here takes effect at the next
  sweep (up to five minutes), not within a minute as with an own gateway.
- **Bedrock.** Settings > Features > "Bedrock players" decides who may GIVE an
  address Bedrock; Off does not take Bedrock from addresses that have it. The
  owner sets one address to "Java + Bedrock" or "Bedrock" in the routes dialog;
  a server has one Bedrock address with the managed gateway, and the other
  addresses' Bedrock options are disabled. Core fetches that address's Floodgate
  key from the provider, stores it sealed (key derived from `CLUSTER_SECRET`)
  and puts it where the node reads it; the node writes `key.pem` at the next
  start, so restart the server once. Floodgate must be installed; there is no
  key download in this mode. Taking Bedrock off is never refused.
- **Bedrock, own Geyser (Mode B).** Gated by the operator setting `bedrock.own_enabled`
  (settings table, default off; `PUT /api/admin/settings/features` with
  `{"bedrockOwn": true}`, no panel control). While off, switching an address to
  "own" is refused with 409 `bedrock_own_disabled` and `own_available` is false,
  so the panel hides the option. Addresses that are already own keep publishing
  and can still be edited or left. Turn it on only after the gateway router and
  edge listener are live (spec 6.10).
- **Own domains and voice / Bedrock.** Voice chat works on an own-domain
  address: the provider checks the domain's DNS and answers the name the voice
  mod is told (its regional voice name), which Core stores and writes into the
  mod config; the customer's DNS needs no change. A regional address is still
  preferred when the server has one. Bedrock on an own domain is the
  provider's DNS check too: its refusal sentence (409 `bedrock_unavailable`,
  503 `dns_lookup_failed`) is passed through, and the routes dialog shows the
  provider's last stored DNS state of each own-domain address.
- **Player counts.** The sidebar shows each server's players, with Java and
  Bedrock in its tooltip. Counts are a few seconds old (the provider samples
  its edges every 3 seconds, this Core caches 5 seconds). When the provider
  cannot be read, `GET /api/servers/players` keeps the last counts for up to
  2 minutes with `stale: true` and `countsAt`, then answers no counts.
- **The sweep never switches off on one bad read.** Every 5 minutes the leader
  compares voice and Bedrock with the provider. On a difference it asks the
  provider again and acts only on that answer: an error, a timeout or "not
  found" changes nothing, and only a refusal that will not pass ("voice not
  allowed", "Bedrock disabled") given twice, a sweep apart, for an unchanged
  address switches the feature off here, with one line on the Errors screen.
  The owner then switches it on again. A Floodgate key that differs on the
  provider (the address was removed and added there) is taken over, with an
  Errors line asking to restart the server. At most 10 such re-checks per
  sweep. The sweep does not rewrite the voice mod's config.
- **Known limits.** A switch the
  sweep turned off looks like one that was never on; the Errors screen says
  which.
- **Not available with it yet:** the edge MOTD, automatic real-IP mode, Beam over the provider's relays, and BYON /
  route-only (those two belong to a platform's own gateway).

#### Running the provider side (your own gateway, managed customers)

- **Managed plans and voice / Bedrock.** An account with a managed gateway plan
  (the user `*` edge traffic row the store's activate writes, a paid plan and an
  admin grant alike) may turn on voice chat and Bedrock through
  `/api/external/gateway/*` whatever the global voice switch, role voice rows
  and the Bedrock audience say, and Bedrock "Off" does not pause its addresses.
  Still refused: an explicit per-user voice deny, a suspended owner, a retiring
  link, a link that cannot carry voice, no voice relay or a full port pool in
  the region, no Bedrock entry in the region. The panel path (`/api/gateway/*`)
  gets no exemption. When the plan ends (an activate without the row), new
  enables are refused at once, voice is revoked within a minute, and Bedrock
  is paused at the next publish while the audience is Off; with Admins or
  Everyone it stays until the address goes through the normal plan-end
  handling. A suspension keeps the row: the account is refused while
  suspended, but setting billing active again by hand restores the exemption.
- **Players and peaks.** The edge reports play sessions per route-only address
  and edition in its stats sample (an older edge reports none, so counts are
  empty, never wrong). The admin user dialog's "Managed gateway" tab
  (`topology.read`) shows players now, per address and in total, and "Player
  peaks": today, the last 30 days, a trend and the days with a row. The leader
  samples once a minute into `gateway_player_peaks` (owner id, UTC day, the
  day's highest Java, Bedrock and total; written only when a value rises) and
  purges rows older than 400 days. Peaks are lower bounds: a spike shorter than
  a minute, an edge mid-update or a Core restart can make a day's peak too
  low, never too high. Rows of a deleted account stay until they age out.
- **Two external endpoints.** `GET /api/external/gateway/players`
  (`gateway.read`, read class: 120 a minute per key) returns the caller's
  counts per address and its peaks. `GET
  /api/external/gateway/routes/{domain}/floodgate-key` (`gateway.write`, write
  class: 30 a minute per key, shared with its other writes) returns the
  address's Floodgate key as base64 with `Cache-Control: no-store`, to the
  address's owner only. **The key is a credential:** whoever holds it can sign
  in as any Bedrock player on that address. It stays the same while the address
  exists; removing the address and adding it again is the only way to replace
  it.
- **Deploy order.** The provider Core goes out first, before customers update
  their Cores: a newer customer Core against an older provider only gets
  refusals. The edge can follow in either order; the edge change needs no Hub
  first and no splice bump (`SPLICE_IMAGE` stays). Nodes are unchanged.
- **No rollback below 2026.11.14.2.** Once managed customers use voice or
  Bedrock, never roll the provider Core back below this release: an older Core
  revokes their voice within a minute (their Cores then switch it off on their
  side) and pauses their Bedrock while the audience is Off. If a rollback is
  unavoidable, first set the global voice switch and the Bedrock audience so
  the old rules allow those accounts. The earlier rule (never below
  2026.11.13.2 once a link replacement was used) still holds.
- **No rollback below 2026.11.15 while own-domain voice is on.** Do not roll the
  provider Core back below this release while managed-gateway or route-only
  addresses on a customer's own domain have voice switched on, or switch voice
  off on those addresses first. An older Core hands the link the customer's own
  domain as the voice name; a domain that reaches us by SRV record only has no
  address record, so voice stops silently while it still reads as on.
- **No rollback below 2026.11.15.3 while voice names on own domains are set.**
  Clear the white-label voice names (or accept the gap for the rollback window)
  before rolling the provider Core back below this release. An older Core
  ignores the name and nothing checks its record any more, so a hosted server
  keeps announcing the customer's name even after it stops pointing at the
  gateway. A customer Core below this release cannot follow the provider's
  switch back either.
- **Rolling update with voice names.** While an older and a newer Core replica
  run side by side, a server started through the older replica gets the
  gateway's voice name in its mod config instead of its active own-domain name;
  its next start through a new replica writes the name again.

### Main failure sources and operational gotchas

- **Core fails fast at boot on bad secrets.** It refuses to start if `JWT_SECRET`
  or `CLUSTER_SECRET` is empty or left at its placeholder (`change-this-secret` /
  `dylaris-cluster-secret`), and if `REDIS_PASSWORD` is empty (a passwordless
  Redis `default` user can read every queue and rewrite routing). Set strong
  random values. `REDIS_ALLOW_NO_PASSWORD=true` lifts the Redis check, for a
  throwaway dev or test setup only.
- **The first administrator needs the setup code.** On its first start (no users
  yet) Core logs one line, `SETUP CODE: XXXX-XXXX-XXXX (needed once to create
  the first administrator)`, and `/setup` asks for it, so whoever reaches the
  port first can no longer claim the platform. Find it with
  `docker compose logs core | grep 'SETUP CODE'`. It survives restarts until it
  is used and is deleted once the first admin exists. Lost it (for example the
  container was recreated and the log is gone)? Delete the stored hash and
  restart Core, which logs a new one (bundled database; for your own, run the
  same DELETE there):
  `echo "DELETE FROM settings WHERE key = 'setup.code_hash';" | docker compose exec -T timescaledb sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB"'`,
  then `docker compose restart core`.
  With several Core replicas only one of them generates and logs the code.
- **Core cannot run without Postgres and Redis.** Redis is mandatory (coordination
  bus); Postgres is the source of truth. Core fails at startup if it cannot reach
  them.
- **The Redis aclfile is mandatory and not auto-seeded.** The bundled Valkey runs
  the stock non-root image with `--aclfile`, which refuses to start against a
  missing file. Create the admin `default` user in `valkey-acl/users.acl` once
  before the first boot; its password must equal Core's `REDIS_PASSWORD`.
- **ACLs are recoverable from the DB, so a clean Redis is fine.** Core is the Redis
  ACL authority: per-node secrets live in Postgres, and on boot Core re-provisions
  the scoped per-node Redis users with the same derived passwords. You can
  wipe/rebuild Redis (or seed a fresh aclfile with just the `default` admin) and
  Core will redistribute the scoped users. Redis is in-memory by design
  (`--save "" --appendonly no`): losing it loses transient queue/discovery state,
  not your servers.
- **`BEAM_JWT_SECRET` is an optional fallback.** A node verifies a Beam ticket
  first by a proof derived from its own per-node secret, which is the only key a
  BYON node has, so BYON nodes leave it unset. When it is set it must equal Core's
  `BEAM_JWT_SECRET`, and it is only tried when the per-node proof fails (a ticket
  minted before Core could load that node's secret).
- **`BEAM_JWT_SECRET` is its own key, never `JWT_SECRET`.** Core signs beam
  tickets with it; the gateway beam relay and cluster nodes verify with it. They
  are HS256 keys, so whoever holds one can also sign: with the panel's
  `JWT_SECRET` that would be any panel session. Unset, Core falls back to
  `JWT_SECRET` and logs a warning at boot.
- **`FRONTEND_URL` must be externally reachable.** An internal Docker-only hostname
  makes every emailed verify/reset link unreachable outside the Docker network.
- **The Node needs the Docker socket.** Treat any host running a Node as trusted;
  it drives the host Docker daemon to launch MC containers.
- **New nodes no longer auto-register from a heartbeat.** A fresh node pairs over
  the gRPC enroll path: an in-cluster node proves possession of `CLUSTER_SECRET`
  and self-enrolls, a BYON node (which never holds that secret) presents a
  single-use `NODE_ENROLL_TOKEN` that binds it to its tenant. Already-paired
  nodes reconnect normally.

## Installer

The quickest way to a running platform. One script asks a handful of
questions, checks the machine, installs Docker if it is missing, writes the
files and starts everything. Linux (Debian, Ubuntu, 64-bit Raspberry Pi OS;
amd64 and arm64):

```bash
curl -fsSLO https://dylaris.com/install.sh
curl -fsSLO https://dylaris.com/install/SHA256SUMS
sha256sum -c --ignore-missing SHA256SUMS && sudo bash install.sh
```

Windows 10/11, in an elevated PowerShell (sets up WSL2 with Ubuntu, then runs
the same installer inside it):

```powershell
Invoke-WebRequest https://dylaris.com/install.ps1 -OutFile install.ps1
powershell -ExecutionPolicy Bypass -File install.ps1
```

What it asks, in order: one machine (Compose) or several (Swarm); generate
files only or also start; automatic updates (Watchtower updates Core and the
node every night at 04:00 and never touches the database, Valkey or game
servers; in a Swarm, run `install.sh update` instead); a bundled PostgreSQL (TimescaleDB) or an existing one
(connection and rights are tested, and an admin login can be used once to
create the database and user without being stored); a bundled Valkey or an
existing Redis 7+/Valkey (login, version and ACL management are tested); the
panel address and how it is reached (HTTPS with a self-signed certificate made
by Core, your own certificate files, your own reverse proxy, or plain HTTP in a
private network); the secrets (generated, can be regenerated before you
confirm); and the first administrator. It shows the full plan before changing
anything.

| Command | Does |
|---|---|
| `install.sh` | the interview above (default) |
| `install.sh add-node` | joins this machine to the DYLARIS Swarm as a node |
| `install.sh update` | pulls new images and restarts, keeping secrets and data |
| `install.sh uninstall` | removes this install's containers and game servers (only those on its network), keeps data; `--purge` deletes data too |
| `install.sh diagnostics` | writes a report with secrets masked |
| `--check` / `--dry-run` | only check the machine / show plan and files, change nothing |
| `--config FILE` | answers from `KEY=VALUE` lines, for unattended installs |
| `--output-dir DIR` | where the files go (default `/opt/dylaris`) |

There is one installer release, `installer-latest`, always the newest; no
version numbers. `install.sh --version` prints the date and commit it was
built from. The `dylaris.com` addresses redirect to that release on GitHub and
count the download (day, file and client kind such as curl or PowerShell; no
IP, User-Agent or cookie is stored). The installer itself reports nothing.

Files land in `/opt/dylaris`: `.env` (secrets, mode 600), `docker-compose.yml`
or `docker-stack.yml`, and `valkey-acl/users.acl`. A rerun keeps existing
secrets and volumes. In a Swarm the secrets are Docker secrets, read through
the `*_FILE` variables. A further machine joins with `add-node`: without the
managed gateway, several machines are only supported as a Swarm, because a
lone node would need Valkey reachable over the network. The Gateway is a
managed DYLARIS service and is not installed by this script.

Between Swarm machines, open 2377/tcp (cluster management), 7946/tcp+udp
(node discovery), 4789/udp (overlay traffic) and IP protocol 50 (ESP): the
installer's overlay network is encrypted, and a firewall that drops ESP leaves
a node on another machine unable to reach Core. Keep these ports closed to the
internet. Every machine that joins runs the node (it is a global service).

What the installer publishes, and which side of the firewall it belongs on:

| Port | Published by | Open to |
|---|---|---|
| `25443` | core | public when the panel uses HTTPS from DYLARIS (self-signed or your own files) |
| `25500` | core | public only for plain HTTP in a private network; with HTTPS or a reverse proxy keep it private (the proxy reaches it on `127.0.0.1`) |
| `25501` | core | private: node to Core gRPC; nodes from the installer reach it over the Docker network |
| `25520` | node | public if server owners use SFTP |
| `25523` | node | your LAN only (Beam LAN fast path) |
| `25600-25699` | game servers | public (Minecraft, direct routing), on every machine that runs a node |
| `25700-25799` | game servers | public, TCP and UDP (extra ports such as voice chat), on every machine that runs a node |

The bundled PostgreSQL and Valkey publish no port. In a Swarm, Core's ports
use the routing mesh and answer on every machine, so apply the same rules to
each one; the node's ports are published in host mode, on its own machine only.

Moving a single-machine install to Swarm: rerun `install.sh` and choose
several machines. It sees the running Compose install, asks, stops the node
and its game servers, runs `docker compose down` (volumes are kept), removes
the Compose network and `docker-compose.yml`, and deploys the stack on the same
volumes and secrets. Servers are offline for those few minutes. The reverse
move is not automated: on a Swarm install the installer refuses the
single-machine choice before changing anything.

In detail, the move keeps the `.env` (its secrets become Docker secrets named
`dylaris_<name>`), the volumes `dylaris_core_data`, `dylaris_dylaris_data` and,
with the bundled database, `dylaris_timescaledb_data`, and the `valkey-acl`
directory. It removes the game server containers (`mc_*` on the DYLARIS
network); their files stay in `dylaris_dylaris_data`. Core, the bundled
database and Valkey are pinned to the manager. It stops with nothing deployed
when another container still uses the old network. Check afterwards:

- `docker service ls`: core, node and the bundled services show their replicas.
- The panel shows the node online, and every server that was running is
  running again; start the ones that are not.
- The game host ports (`25600-25699`, extra ports `25700-25799`) are bound on
  the machine whose node runs the server, so a server placed on a new machine
  needs those ports open there, and players need that machine's address.
- The firewall: the Swarm ports above between the machines, and the published
  ports in the table on every machine.

After installing: extra ports (voice chat and the like) come from
`25700-25799` by default, so open that range for TCP and UDP. A node uses the
default only while neither it nor the global setting (Settings, Extra ports)
names a range; a saved range wins, and a global range saved empty means none.
The voice preset writes the node's public IP as the voice address. Where
players reach the node another way (NAT, a DNS name, the local network), set
the node's "Address players use for extra ports" under Settings, Extra ports;
the preset then writes that instead on every start. Editing a UDP port can turn
the voice preset on or off.

## Quick start (single host)

By hand instead of the installer. Everything on one machine (Docker + Docker
Compose v2 required).

```bash
git clone https://github.com/dylaris-dev/platform.git
cd platform

# 1. Configure secrets - set JWT_SECRET, BEAM_JWT_SECRET, CLUSTER_SECRET, DB_PASSWORD.
#    For every option with its explanation, run `cp .env.example .env` and edit
#    that instead. Core refuses to boot if JWT_SECRET or CLUSTER_SECRET is empty
#    or left at its placeholder default - set strong random values, e.g.:
cat > .env <<EOF
JWT_SECRET=$(openssl rand -hex 32)
BEAM_JWT_SECRET=$(openssl rand -hex 32)
CLUSTER_SECRET=$(openssl rand -hex 32)
DB_USER=dylaris
DB_PASSWORD=$(openssl rand -hex 24)
DB_NAME=dylaris
REDIS_PASSWORD=$(openssl rand -hex 32)
EOF

# 2. Seed the Valkey ACL file (mandatory: the --aclfile Valkey refuses to start
#    against a missing file and is NOT auto-seeded) with the same password.
#    Core refuses to start with an empty REDIS_PASSWORD.
mkdir -p valkey-acl && printf 'user default on >%s ~* &* +@all\n' "$(grep '^REDIS_PASSWORD=' .env | cut -d= -f2)" > valkey-acl/users.acl

# 3. Start the stack
docker compose up -d

# 4. Read the one-time setup code Core printed on its first start
docker compose logs core | grep 'SETUP CODE'

# 5. Open the panel and run the first-run setup wizard with that code
#    http://localhost:25500   →   /setup  (creates the first admin)
```

That's it: Core (which also serves the panel), a Node, TimescaleDB and Valkey are now running. Create your first server from the Panel.

> **Production note:** use HTTPS, either at a reverse proxy pointing to private `core:25500` or through Core's optional native TLS listener (see below; the installer offers both). Keep direct HTTP private. Core serves the panel and the API together, so leave `PANEL_API_URL` empty. Set `DB_SSLMODE=require` if the database is remote.

## Deployment

Two compose files are provided. They run the **same images** and differ only in topology.

### Single-host (`docker-compose.yml`)

All services on one host, a local **bridge** network, one Node. Best for a single VPS / homelab box.

The full file is [`docker-compose.yml`](docker-compose.yml) at the repo root, see it directly rather than a copy here, so this README can't drift out of sync with the real services (env vars, the Valkey ACL `command:` + aclfile setup, healthchecks, etc.). Four services on one bridge network: `core` (which serves the panel), `node`, `timescaledb`, `redis` (Valkey).

```bash
docker compose up -d          # start
docker compose logs -f core   # tail
docker compose pull && docker compose up -d   # update
docker compose down           # stop (keeps volumes)
```

### Docker Swarm (`docker-stack.yml`)

Multi-host fleet on an **overlay** network with `deploy:` blocks (replicas, placement, restart policy, resource limits). Best for scaling Core/Panel and running Nodes across many machines.

> **Portainer:** paste `docker-stack.yml` into a new Stack and set the variables in the stack's **environment** editor (and secrets via the `*_FILE` pattern below) — the CLI `set -a; . ./.env` step below is only for `docker stack deploy` from a shell.

The full file is [`docker-stack.yml`](docker-stack.yml) at the repo root, see it directly rather than a copy here. It ships **two active services** (`core`, `node`; Core serves the panel) and points at an external managed Postgres/Redis by default (`DB_HOST` / `REDIS_ADDR`); the bundled `timescaledb`/`redis` are opt-in commented blocks. On top of the single-host layout it adds `deploy:` blocks (replicas, placement constraints, `start-first` rolling updates, resource limits) and an `overlay` network.

```bash
# On a manager node:
docker swarm init                                  # (once)

# Only if you uncomment the bundled timescaledb service: label the DB host so
# its node-local volume stays put (skip this when using a managed/external Postgres):
docker node update --label-add dylaris.db=true <manager-node-id>

# Deploy (env from your shell / an env file):
set -a; . ./.env; set +a
docker stack deploy -c docker-stack.yml dylaris

docker stack services dylaris                      # status
docker service logs -f dylaris_core                # tail
docker stack rm dylaris                            # remove

# Add worker (Node) hosts:
docker swarm join-token worker                     # on the manager, get the token
# then run the printed `docker swarm join ...` command on each new host.

# Scale:
docker service scale dylaris_core=3                # more API replicas (leader election handles singletons)
```

In the stack, the `node` service is **global**: exactly one Node task runs on every swarm host. Each one pairs on first boot and Core assigns it its own id, which the node caches in `.node_id`; `NODE_HOSTNAME` is templated from the Swarm hostname (`{{.Node.Hostname}}`) and only names it, so every host becomes a distinct, recognisable Node automatically.

**External / home nodes (Warp, needs the Gateway):** a NAT'd home machine is not deployed through this stack and never joins the Swarm. Add it in the panel, which generates a compose kit for that machine: a `warp` WireGuard client, the `node` (with `NODE_EXTERNAL=true` and a single-use enroll token), a `link` beside it and `watchtower` for updates. Run it with `docker compose up -d` on the machine; warp joins the overlay over an encrypted WireGuard tunnel, and the node forces gateway+beam locally (no exposed ports/SFTP). See `NODE_EXTERNAL` / `NODE_TAGS` in [Configuration reference](#configuration-reference).

### The compose files explained

The single-host `docker-compose.yml` declares the four services below (the struck-out `panel` row only records where it went). The Swarm `docker-stack.yml` ships only the first two (`core`, `node`) active and points at an external managed Postgres/Redis by default; its `timescaledb` and `redis` are opt-in commented blocks (uncomment for a small single-region deploy):

| Service | Image | Role |
|---|---|---|
| **core** | `ghcr.io/dylaris-dev/platform-core` | REST API (`:25500`) + gRPC mesh endpoint (`:25501`). Auth, scheduler, RCON, SSE, leader election. |
| **node** | `ghcr.io/dylaris-dev/platform-node` | Per-host agent. Mounts `/var/run/docker.sock` to create/manage MC server containers; persists data to the `dylaris_data` volume. |
| ~~panel~~ | *(no image)* | Compiled into `-core`. See "Panel" in the layout table. |
| **timescaledb** | `timescale/timescaledb:latest-pg16` | PostgreSQL 16 + TimescaleDB for relational data and time-series stats. Data on the `timescaledb_data` volume. |
| **redis** | `valkey/valkey:8-alpine` | In-memory store for command queues, pub/sub, service discovery, settings mirroring and stats streams. **Valkey** is a drop-in, Redis-compatible fork; the service keeps the hostname `redis` so `REDIS_ADDR=redis:6379` works everywhere. |

Notable details:

- **`node` needs the Docker socket** (`/var/run/docker.sock`) — that is how it launches Minecraft containers on its host. Treat any host running a Node as trusted.
- **`core`, `node` and the four game images (`platform-mc-java25/21/17/8`) are published for `linux/amd64` and `linux/arm64`** under the same tags, so the whole platform runs on a 64-bit ARM machine (a Raspberry Pi 4/5, an ARM server) with the same compose file; Docker pulls the matching architecture. There is no separate ARM tag. On arm64 the Java 17 and 8 images use Liberica's Alpine JRE, because eclipse-temurin publishes those two for amd64 only; amd64 keeps eclipse-temurin. Raspberry Pi OS ships with the memory cgroup off: add `cgroup_enable=memory` to `/boot/firmware/cmdline.txt`, or Docker enforces no RAM limit (the node logs a warning). The booked RAM is also kept in the `dylaris.ram_mb` container label, so a restart never derives the heap from a limit that is not there.
- **`redis`/Valkey runs in-memory** (`--save "" --appendonly no`) — it is used as a coordination bus, not the source of truth (Postgres is). Losing it loses transient queue state, not your servers.
- **`redis` is capped** at `--maxmemory 512mb --maxmemory-policy volatile-lru` in `docker-compose.yml`. Only keys with a TTL (the metadata caches, the one thing that grows with use) can be evicted, so the node command streams, consumer groups and ACL users never are, and a full instance drops a stale cache entry instead of refusing writes such as queueing a node command.
- **`timescaledb` has a healthcheck** (single-host) so Core waits for the DB to accept connections on first boot.
- **The panel is served by Core**, compiled into the binary, so the pages and `/api` share an origin. Leave `PANEL_API_URL` unset or empty. A separate API hostname is unsupported for browser sessions because the host-only session cookie does not cross that split.
- **Swarm defaults to an external/managed Postgres** (set `DB_HOST`/`DB_PORT`/`DB_SSLMODE` on `core`). The bundled single-replica DB is an opt-in commented block: uncomment it (and the `timescaledb_data` volume), label the DB host so its node-local volume stays put (`dylaris.db=true`), and leave `DB_HOST` unset so it falls back to `timescaledb`. For real HA, use a managed/replicated PostgreSQL.

## Configuration reference

All configuration is passed as **Docker environment variables** — set them in the service's `environment:` block (compose), the **stack environment** in Portainer, or `docker service ... --env` (Swarm). There are no CLI flags. A `.env` file is only a convenience for local `docker compose` (interpolated into `${VAR}`) and for local dev (the Go services also auto-load a `.env` via godotenv); production / Portainer deployments set env vars in the orchestrator, not a file on disk.

Every variable below maps to a real env read in the code; nothing is invented. Core **refuses to boot** if `JWT_SECRET` or `CLUSTER_SECRET` is empty or left at its placeholder.

**Which of these actually reach the container.** This trips people up, so it is worth stating plainly: Compose and Swarm only pass a variable into a service if that service's `environment:` block lists it. A `.env` file is read when the YAML is *parsed*, to expand `${VAR}` placeholders; it is never injected into the containers by itself. A documented variable that is missing from the `environment:` block is therefore ignored no matter what you put in `.env`.

**A set-but-empty variable is not the same as an absent one.** Core reads its
configuration with `os.LookupEnv`, which returns a variable that exists even when
its value is `""`. So writing `SOME_VAR: "${SOME_VAR:-}"` in an `environment:`
block **overrides** whatever default `core/config/config.go` has for it. For most
variables the default is `""` anyway and it makes no difference; for the ones that
have a real default it matters, which is why the shipped files repeat those
defaults literally (`DYLARIS_GRPC_PORT: "${DYLARIS_GRPC_PORT:-25501}"`). Keep
those in sync with `config.go` if you add more.

That behaviour is also the supported way to *disable* something whose default is
non-empty: setting `UPDATES_URL_PLATFORM=""` (or `UPDATES_URL_HOSTED=""`) stops
Core fetching that release-notes file and pins it to the copy embedded in the
image, which is what an air-gapped install wants. Both are deliberately not
listed in the shipped files, because listing them with any shell default would
take that away.

Both shipped files now forward everything an operator normally needs, including
the owner/SaaS integrations (`STORE_URL`, `STORE_SHARED_KEY`, `CLAMAV_ADDR`)
and the identity/tuning knobs (`DYLARIS_CORE_ID`, `DYLARIS_GRPC_PORT`,
`REDIS_DB`). Earlier versions did not, and this section used to tell you to add
them by hand. They also still list the retired `DNS_*` variables, which Core
ignores (see [DNS records](#dns-records-are-written-by-the-gateway-hub)).

Still not forwarded, and why:

- `SETUP` (Core) and `MC_RUN_AS` (Node) - switches you set for a specific
  reason (an admin recovery, data owned by another uid). Add them to that
  service's `environment:` block when you need them.
- `UPDATES_URL_PLATFORM` / `UPDATES_URL_HOSTED` - see the disable-by-empty note above.
- `DB_MAX_OPEN_CONNS`, `DB_MAX_IDLE_CONNS`, `DB_CONN_MAX_LIFETIME`,
  `DB_CONN_MAX_IDLE_TIME` - the Postgres pool per Core replica. They take their
  code defaults; add them to Core's `environment:` block when you scale Core
  replicas against a database with a low `max_connections`.
- `BEAM_MANIFEST_URL` - a **Core** variable (see the Core table below), not a Node
  one. It is simply not forwarded in either `environment:` block, so Core falls back
  to its compiled-in manifest URL.
- `DYLARIS_STATS_BUFFER_MAXLEN`, `STATS_STREAM_MAXLEN` - these belong to the
  **Node**. Both shipped files *do* deploy a Node (`docker-stack.yml` runs it as a
  `global` service); these two are just absent from its `environment:` block and
  take their code defaults there. Add
  them by hand if you need them, or use the panel-generated env block for a BYON node.
- `BEAM_LAN_FASTPATH` - the same situation, and worth its own line because it is a
  listener rather than a tuning knob: leaving it out means `:25523` keeps serving
  the pinned-TLS fast path, and `docker-compose.yml` publishes that port. Setting
  it to `false` in `.env` does nothing here; add it to the Node's `environment:`
  block, or drop the `25523:25523` line. The **panel-generated BYON block writes
  it out**, so on a BYON node it is a one-word edit.
- **Port variables.** `SFTP_PORT`, `BEAM_GRPC_PORT`, `BEAM_LAN_PORT` and `MIGRATION_PORT` are not in the `environment:` blocks; they take their code default and the host publication uses literal numbers in `ports:`. `API_PORT`, `DYLARIS_GRPC_PORT`, `PORT_RANGE` and `CORE_GRPC_ADDR` *are* in the YAML (a literal or `${VAR:-default}`) next to their `ports:` line. Either way a port change means editing the `ports:` line too, so change these in the file, not `.env`.

### Secrets (Docker / Portainer secrets via `*_FILE`)

Every secret can be supplied from a **file** instead of a plain env value by setting `<NAME>_FILE` to a readable path. The service reads the file (whitespace-trimmed), so you can use Docker/Swarm secrets (`/run/secrets/...`) or Portainer secrets without ever putting the value in the environment. Precedence per secret: `<NAME>_FILE` → `<NAME>` → default; an unreadable or empty `*_FILE` logs and falls back rather than booting blank.

Supported:

- **Core:** `JWT_SECRET_FILE`, `BEAM_JWT_SECRET_FILE`, `CLUSTER_SECRET_FILE`, `ADMIN_SECRET_FILE`, `DB_PASSWORD_FILE`, `REDIS_PASSWORD_FILE`, `STORE_SHARED_KEY_FILE`
- **Node:** `CLUSTER_SECRET_FILE`, `BEAM_JWT_SECRET_FILE`
- **Log shipper:** `REDIS_PASS_FILE`. You will not normally set it: the Node injects a scoped per-node Redis credential when it launches the container. It exists for running the shipper standalone.

Example (Swarm / Portainer with external secrets):

```yaml
services:
  core:
    environment:
      JWT_SECRET_FILE: /run/secrets/jwt_secret
      CLUSTER_SECRET_FILE: /run/secrets/cluster_secret
      DB_PASSWORD_FILE: /run/secrets/db_password
    secrets: [jwt_secret, cluster_secret, db_password]
secrets:
  jwt_secret:     { external: true }
  cluster_secret: { external: true }
  db_password:    { external: true }
```

### Core

| Variable | Default | Required | Description |
|---|---|---|---|
| `JWT_SECRET` | `change-this-secret` (rejected) | **Yes** | Signing key for panel auth tokens. Must be a strong random value — boot fails on empty/placeholder. Hand it to no other service. |
| `BEAM_JWT_SECRET` | *(empty: falls back to `JWT_SECRET`, with a warning)* | Recommended | Signing key for Beam tickets, shared with the gateway beam relay and cluster nodes. A value of its own; never `JWT_SECRET`. |
| `CLUSTER_SECRET` | `dylaris-cluster-secret` (rejected) | **Yes** | Shared secret authenticating Core ↔ Node ↔ Link ↔ Warp and deriving service keys. Same value across the whole cluster. Boot fails on empty/placeholder. |
| `GATEWAY_HUB_URL` | *(empty)* | No | The gateway Hub's internal base URL (e.g. `http://hub:25530`), which lets the panel's DNS form reach it. Core stores no credential for the gateway's records: the Hub owns that row and is the only writer of them (Core's own direct-mode DNS accounts are separate, see below). Empty means no gateway, and the panel's DNS card says so instead of offering a form that cannot work. The Hub must share this `CLUSTER_SECRET` — that is what authenticates the hop. |
| `DB_USER` | `postgres` | **Yes** | Postgres user. |
| `DB_PASSWORD` | *(empty)* | **Yes** | Postgres password. |
| `DB_NAME` | `dylaris` | Recommended | Postgres database name. |
| `DB_HOST` | `localhost` | No (set in compose: `timescaledb`) | Postgres host. |
| `DB_PORT` | `5432` | No | Postgres port. |
| `DB_SSLMODE` | `disable` | No | Postgres TLS mode (`disable`/`require`/`verify-full`). Set `require`/`verify-full` for a remote DB. |
| `DB_TYPE` | `timescaledb` | No | Time-series backend for `server_stats`: `timescaledb` (hypertable + native retention, best for larger fleets) or `postgres` (plain table, retention via the hourly sweep — fine for small/medium setups, no extension needed). |
| `DB_MAX_OPEN_CONNS` | `25` | No | Max open Postgres connections per Core replica. Every replica holds up to this many, so keep `replicas x DB_MAX_OPEN_CONNS` (plus other clients) below Postgres `max_connections` (default 100). `0` = unlimited (not recommended). |
| `DB_MAX_IDLE_CONNS` | `25` | No | Idle connections kept open per replica. Keep it equal to `DB_MAX_OPEN_CONNS`: a low value makes Core open a new Postgres session for most queries under load. |
| `DB_CONN_MAX_LIFETIME` | `30m` | No | Recycle a connection after this long (Go duration). `0` = never. |
| `DB_CONN_MAX_IDLE_TIME` | `5m` | No | Close a connection idle for this long, so a quiet Core gives sessions back. `0` = never. |
| `API_PORT` | `25500` | No | Core REST API port. |
| `DYLARIS_GRPC_PORT` | `25501` | No | Core gRPC mesh port (Core ↔ Node). |
| `GRPC_TLS_ENABLED` | `true` | No | Server-authenticated TLS + fingerprint pinning on the Core ↔ Node gRPC control channel. **On by default**; set `false` to opt out into plaintext (only sane on an encrypted overlay). Must hold the SAME value on every Core AND every Node - a TLS listener refuses a plaintext dial, so a split disables the whole management plane. An unparseable value keeps the default rather than silently opting out. |
| `DYLARIS_CORE_ID` | *(hostname)* | No | Identifier for this Core instance; falls back to the OS hostname. |
| `CORE_SERVICE_NAME` | `core` | No | The name Core answers to on its own Docker network. Core resolves it and hands the result to each machine's warp, which proxies Core's gRPC on a local port — so the machine gets the service address rather than whichever replica answered, and never holds it in a config file. Set it only if the service is not called `core`. |
| `DYLARIS_REGION` | `default` | No | Region label stamped into heartbeat + system info. |
| `FRONTEND_URL` | `http://localhost:25500` | No | Core's own public URL, since Core serves the panel. Used for absolute links in verify/reset emails, for the same-site check against `TAB_PROXY_HOST_SUFFIX`, and for CORS. **Must be externally reachable**: a Docker-internal name here makes every emailed link unreachable outside the network. Host-level config, kept as env. |
| `TRUSTED_PROXY_CIDRS` | *(private ranges)* | No | Which reverse-proxy networks' `X-Forwarded-For` Core believes for rate limiting and the audit log. Unset trusts the private ranges (RFC1918, loopback, IPv6 ULA), correct for the reference proxy on the private Docker network. A CIDR/IP list trusts exactly those (proxy on a public IP); `none` ignores XFF entirely (Core exposed directly). |
| `TAB_PROXY_HOST_SUFFIX` | *(empty)* | No | DNS suffix each proxied custom tab is served under, one hostname per tab (`<label>.tabs.example.com`). Needs a wildcard DNS record and a certificate covering BOTH the suffix and its wildcard; wildcards are DNS-01 only. Empty = proxied tabs unavailable (direct tabs unaffected). Full setup: [CUSTOM-TABS.md](CUSTOM-TABS.md). |
| `REDIS_ADDR` | `localhost:6379` (compose: `redis:6379`) | No | Redis/Valkey address. |
| `REDIS_USER` | *(empty)* | No | Redis/Valkey username (ACL). |
| `REDIS_PASSWORD` | *(empty)* | **Yes** | Redis/Valkey password for Core's admin login; Core refuses to start while it is empty (see `REDIS_ALLOW_NO_PASSWORD`). Core is the Redis ACL authority: it connects as the aclfile `default` user and provisions per-node scoped users. The bundled Valkey runs the stock image (non-root) with `--aclfile` and is NOT auto-seeded, so this must match the `default` admin password you create in the aclfile before the first boot (see the redis service comment in the compose files). |
| `REDIS_ALLOW_NO_PASSWORD` | `false` | No | `true` lets Core start with an empty `REDIS_PASSWORD`, against a Redis whose admin user has no password. Only for a throwaway dev or test setup: that user can read every queue and rewrite routing. |
| `REDIS_DB` | `0` | No | Redis/Valkey logical DB index. |
| `EXTERNAL_TICKET_DB_URL` | *(empty)* | No | Optional external ticket DB URL; surfaces as a target in the migration/backup/restore UI. Live queries always hit the main DB. |
| `BILLING_SUSPEND_GRACE` | `48h` | No | Grace before a `suspended` (BYON) tenant is cut off, so a transient billing/DB fault cannot instantly kick a paying customer. At the cutoff their servers stop, their route-only links' tunnels are taken down, **and their warp peers are removed, so the overlay tunnel itself goes down** — until then everything keeps running. Go duration; `0` enforces on the next hourly tick. |
| `ADMIN_SECRET` | *(empty)* | No | RAM-only break-glass. When set (>=16 chars), creating an admin via `/setup` requires this exact value, which closes the fresh-install race; without it only a pristine install (no users at all) can create one. Once an admin exists, `/setup` is closed unless `SETUP=true`, and then still requires this value: that pair is how you recover or add an admin. Never written to the DB or logs; unset + restart to disable. Supports `ADMIN_SECRET_FILE`. |
| `SETUP` | `false` | No | Keeps `/setup` reachable on an instance that already has an admin; creating one there still requires `ADMIN_SECRET`. Ignored while no admin exists (a fresh install, or every admin lost), because `/setup` is always open then. An unparseable value counts as `false`. Set it for a recovery, restart Core, and remove it afterwards. |
| `STORE_URL` | *(empty)* | No (SaaS) | Hosted dylaris.com storefront base URL. Set together with `STORE_SHARED_KEY` to enable store-linking + demo showcase; both empty gives a clean open-core build with no store surface. |
| `STORE_SHARED_KEY` | *(empty)* | No (SaaS) | Service-to-service trust key between Core and dylaris.com (must match the key configured on the storefront). |
| `DYLARIS_HOSTED` | `false` | No (SaaS) | `true` or `1` marks the hosted service. Unset keeps subscription, plan and BYON wording out of the panel and gives non-admins no What's New. |
| `STORAGE_PRIVATE_ALLOW` | *(empty)* | No | Comma-separated CIDRs (e.g. `192.168.1.10/32,10.0.5.0/24`) a user's own storage target (backups, templates) may resolve to, such as a MinIO on your LAN. Empty refuses every private address. Loopback and link-local (including cloud metadata) stay refused even when listed. An invalid CIDR stops Core at startup. Core passes the list to platform nodes with each transfer (never to BYON nodes); older nodes keep refusing. List the storage host as `/32`; **never** list the network Redis, Postgres, the Hub or the Docker/Swarm overlay run on (often `10.0.0.0/8`), or every user with own storage can reach those services. |
| `UPDATES_URL_PLATFORM` | *(this repo's raw platform.md)* | No | Raw URL of the operator-facing release notes the Updates view reads. Setting it to `""` pins Core to the copy embedded in its image, which is what an air-gapped install wants. Fails open to that same copy when the fetch fails. |
| `UPDATES_URL_HOSTED` | *(this repo's raw hosted.md)* | No | The same for the customer-facing notes, which is what a BYON or route-only account sees. |
| `RELEASE_ENFORCE_MIN_VERSION` | `true` | No | When a release declares a mandatory update, Core warns affected nodes at connect and REFUSES them once the deadline passes. `false` keeps the warnings and drops the refusal - the break-glass for a wrong deadline or a mis-stamped image. |
| `BEAM_MANIFEST_URL` | *(GitHub Releases feed)* | No | **Is** the compiled-in fallback for the Beam desktop-client update manifest, read once at startup — the `beam.release_manifest` admin setting takes precedence when it is non-empty. Set this so a fork points at its OWN releases repo without a rebuild. |
| `CLAMAV_ADDR` | *(empty, scanning off)* | No | `host:port` of a `clamd` instance. When set, every ticket attachment is streamed through ClamAV (INSTREAM) and rejected on a hit, or when clamd cannot scan it (an error, an empty reply, a file over its stream limit), before it is ever stored. Empty means uploads are accepted unscanned. |

#### Who writes DNS records

The edge wildcards and the Beam relay names are gateway names, so the gateway Hub
owns that provider credential and is the only writer of those records.

Core writes records in exactly one case: direct-mode server domains (managed
mode), when an admin has enabled the DNS updater under Features and connected a
provider account under Settings > DNS. Those credentials are stored encrypted in
Core's database, not in env vars, and Core only changes or deletes records whose
name, type and value it wrote itself. Nothing else in Core touches DNS. Set `GATEWAY_HUB_URL` on Core so the panel's DNS form reaches
the Hub. `DNS_UPDATER_ENABLED`, `DNS_PROVIDER`, `DNS_API_TOKEN`, `DNS_ZONE` and
`DNS_ZONES` are ignored on Core; if any of them is still set, Core logs at boot
which ones and that they belong on the hub service instead (part of the
managed Gateway).

### Node

| Variable | Default | Required | Description |
|---|---|---|---|
| `CLUSTER_SECRET` | *(empty)* | For in-cluster | Cluster proof + gRPC TLS pin for in-cluster nodes; must match Core when set. Optional now: a node authenticates to Redis via its gRPC-bootstrapped per-node secret. BYON nodes omit it. |
| `REDIS_ADDR` | *(Core's answer on a node holding `CLUSTER_SECRET`; `127.0.0.1:25571` on an external node)* | Without `CLUSTER_SECRET`, unless external | A node holding `CLUSTER_SECRET` needs it only as an override: it is told Core's own `REDIS_ADDR` on every auth, caches it in `.redis_addr` in its first storage path and boots from that file when Core is unreachable. A different answer from Core is validated with the node's own credentials before it replaces the current address. Order at boot: the cached file, then this variable, then Core; an unreachable Core is retried, a missing `CORE_GRPC_ADDR` is fatal, and so is Core answering without an address. A node **without** `CLUSTER_SECRET` (BYON) never caches or follows Core: it uses this variable when set - the escape hatch for a port collision - and otherwise, on an **external** node, warp's local proxy, which holds the real overlay address and refreshes it from Core; with neither it exits. MC containers and the Link are given the node's address (or the per-network bridge gateway on the warp proxy). |
| `NODE_ID` | - | No | **No longer used** (2026-10). Core assigns the node's id at first pairing and caches it in `.node_id`; the display name is the enroll token's label, or `NODE_HOSTNAME` for a cluster node. An old file that still sets it keeps working; the value only still marks containers created before pairing. |
| `NODE_HOSTNAME` | *(kernel hostname)* | No | The machine hostname the node reports for display. Inside a Swarm task the kernel hostname is the task's container id, so `docker-stack.yml` sets it to `{{.Node.Hostname}}`. Only a node that holds `CLUSTER_SECRET` sends it in its heartbeat (the Hub ties a platform Link to its node by it); a BYON node never does. |
| `NODE_TAGS` | *(empty)* | No | Comma-separated placement tags (e.g. `eu,fast`). The tag `external` flags a home/external node. |
| `NODE_REGION` | *(empty)* | No | Region this Node belongs to. |
| `NODE_EXTERNAL` | `false` | No | If `true` (or `NODE_TAGS` contains `external`), the Node forces `gateway` routing + `beam` file access locally (no host ports, no SFTP). |
| `NODE_MANAGES_LINK` | *(read, then ignored)* | No | **Does nothing.** A Node no longer runs a Link: the Link is its own service, deployed beside the Node (the gateway stack's `link` service, or the `link:` service in the deploy file the panel writes). A Node that still finds this variable, or `LINK_IMAGE`, says so once at startup. It also removes, once, a `dylaris_link` container an OLDER Node created - but only when another Link is already running on the host, because removing the only one would lock every player out. The panel warns about a gateway-routed Node reporting no running Link. A Link is needed per MC Node whenever routing is `gateway`/`both` - not only for BYON. |
| `LINK_IMAGE` | *(read, then ignored)* | No | **Does nothing.** See `NODE_MANAGES_LINK`. |
| `REDIS_DB` | `0` | No | Redis/Valkey logical DB index. |
| `CORE_GRPC_ADDR` | *(empty; `127.0.0.1:25570` on an external node)* | For first boot | Core gRPC endpoint (`host:25501`). Needed for a first-boot node to bootstrap its per-node Redis secret over gRPC; a node with an already-cached secret can start without it (see the boot warning). Redis ACL is mandatory and there is no static-password fallback. Same rule as `REDIS_ADDR`: empty on an external node means warp's local proxy. |
| `GRPC_TLS_ENABLED` | `true` | No | TLS + Core-cert fingerprint pinning on the Node ↔ Core gRPC control channel. **On by default**; set `false` to opt out. Must match Core's `GRPC_TLS_ENABLED`. With it on, the node needs a pin source at boot or it exits: `CLUSTER_SECRET` (in-cluster) or `GRPC_TLS_FINGERPRINT` (BYON). |
| `GRPC_TLS_FINGERPRINT` | *(empty)* | No | Pins the Core control-channel cert fingerprint for a BYON node that does NOT hold `CLUSTER_SECRET` (in-cluster nodes derive it from `CLUSTER_SECRET` and leave this empty). Public pinning material, delivered out-of-band at enroll time. |
| `NODE_ENROLL_TOKEN` | *(empty)* | For BYON | One-time enroll token (minted in the panel) that binds a new BYON node to its tenant on first pairing. Not needed by a node that holds `CLUSTER_SECRET` — it self-enrolls via its cluster proof. |
| `PORT_RANGE` | `25600-25699` | No | Host port range for MC servers (`ip_port`/`both`) as `START-END`. Validated: a malformed or inverted range falls back to the default in full (never half-applied) and the reason is shown on the node card in Infrastructure. Replaces the removed `PORT_RANGE_START`/`PORT_RANGE_END`. |
| `NODE_DOCKER_NETWORK` | *(empty)* | No | The Docker network a host-networked node puts its servers on, by exact name. The panel's BYON and External kits set it (`byon_dylaris_net` / `external_dylaris_net`) so a leftover `dylaris_net` from an older node, or a second node on the same Docker daemon, is never picked. Empty keeps the old lookup: `dylaris_net` or any `*_dylaris_net`. |
| `LINK_AUTO_UPDATE` | `false` (kits set `true`) | No | BYON/External kits set `true`: once a day at `LINK_UPDATE_TIME` the node replaces the Link beside it (label `dylaris.component=link`) start-first, so the new Link takes new players while the old one drains for up to `LINK_DRAIN_TIMEOUT`. `false` leaves Link updates to the operator. The kit's watchtower service is labelled to leave the Link alone for this reason. |
| `LINK_UPDATE_TIME` | `04:00` | No | Local time (`HH:MM`, in `TZ`) of that daily Link update. |
| `TZ` | *(UTC)* | No | IANA zone the node reads `LINK_UPDATE_TIME` in. The kits fill in the browser's zone at generation, and set the same on their watchtower service. |
| `SFTP_PORT` | `25520` | No | SFTP server port (file access `sftp`/`both`). |
| `BEAM_GRPC_PORT` | `25521` | No | Beam file-transfer gRPC server port. |
| `BEAM_LAN_FASTPATH` | `true` (on unless `false`) | No | Toggles the Beam LAN fast-path TLS listener on `:25523` (pinned-TLS, direct client ↔ node). Set `false` to disable; any other value leaves it on. |
| `BEAM_LAN_PORT` | `25523` | No | Port for that LAN fast-path listener. Change it together with the `ports:` publication in the compose file, and never publish the plain overlay port `25521` instead. |
| `MIGRATION_PORT` | `25522` | No | Auto-move pull endpoint: the source node serves the staged archive to the target node, authenticated by a per-node-secret-derived HMAC token. |
| `BEAM_JWT_SECRET` | *(empty: tickets are verified by the per-node proof only)* | No | Optional fallback key. A Beam ticket is verified first by a proof derived from this node's own secret; this fleet key is only tried when that fails, for a ticket minted before Core could load the node's secret. When set it must equal Core's `BEAM_JWT_SECRET` and the gateway beam-relay's (never Core's `JWT_SECRET`). BYON nodes leave it unset. |
| `MC_RUN_AS` | `1000` | No | uid/gid the Minecraft containers run as (the `dylaris` user in the images). Set it to keep server data that is already owned by another uid; `0` restores the old root behaviour (a root server can rewrite the node's own files in its directory, so avoid it on a machine shared by several owners). A non-numeric value is logged and ignored. |
| `NETPOLICY` | auto | No | Per-server network rules. Auto: platform nodes separate every server (node, Link and its own proxy only, no host/LAN/metadata egress); external and BYON nodes do the same once Core reports servers of more than one owner on the machine, letting servers of the same owner reach each other, and otherwise only block the cloud metadata address. `on` separates an external node regardless, `off` removes the rules again (see [Network rules: rollback](#network-rules-rollback)). |
| `DYLARIS_CPUSET_CPUS` | *(empty)* | No | Default `cpuset-cpus` CPU pinning applied to all MC containers on this node. |
| `STORAGE_PATHS` | `./dylaris_data/servers` | No | Comma-separated list of storage roots (multi-disk). **Each path must belong to exactly one node** - see below. |
| `NODE_UPLINK_MBIT` | *(empty)* | No | This node's upload capacity in Mbit/s. While players are online on the node, backups upload with what it leaves after the players' traffic and the headroom from Settings, Backups. A value set on the node in the panel wins; with neither, backups are never slowed down. For a Swarm fleet with several hardware classes, run one node service per class (placement constraint on a node label) with its own value. |
| `NODE_BACKUP_SPOOL_DIR` | *(first storage path)*`/.dylaris-backup-spool` | No | Where a node packs backups first when spooling is on for it (Settings, Nodes). Needs free space the size of the backup plus 5 GB, checked before every run. A path outside the data volume must be mounted into the node container. |
| `MODPACK_MIRROR_HOSTS` | *(empty)* | No | Comma-separated extra hosts the Node may download Core-minted pack-build `.mrpack` files from (e.g. the Core public domain / S3 mirror). Merged into the built-in `.mrpack` allowlist (cdn.modrinth.com, github.com, ...). |
| `DYLARIS_STATS_BUFFER_MAXLEN` | `1800` | No | MaxLen of the per-server stats buffer stream (~1h at 2s). Reduce for very large fleets. |
| `STATS_STREAM_MAXLEN` | `360` | No | MaxLen of the node system-stats stream (~3h at 30s). |

#### Host-networked node (`--network host`)

A node started with `--network host` (typical for a standalone BYON node with no
Swarm overlay) behaves differently: it creates a LOCAL `dylaris_net` bridge for
its MC containers when no overlay is found (a non-host-net node instead treats a
missing overlay as a hard error), MC container addresses are
resolved via Docker inspect instead of Docker DNS (which a host-net container
cannot use), and disk quotas degrade to a `du`-based usage estimate instead of
enforced project quotas.

#### Shared node storage is not supported

A `STORAGE_PATHS` entry must be backed by a filesystem that belongs to exactly
one node. Pointing several nodes at one NAS share or one host directory is an
unsupported topology, and the reason is not that migrations are fragile:

- **Node identity lives in the first storage path.** `.node_id`,
  `.node_secret` and `.node_key` all sit there, so two nodes overwrite each
  other's identity.
- **A migration between two such nodes destroys the server.** The target extracts
  the archive over the live directory, and the source's cleanup then deletes the
  running server's data. Open file descriptors keep it alive until the next
  restart, and the panel reports the migration as successful.
- **Capacity accounting is wrong.** One 10 TB share behind five nodes is counted
  as 50 TB of free space by the scheduler.

Each node detects this itself: it writes a beacon into every storage path and
reads back the beacons it finds. A foreign one means the mount is shared, and the
node logs it and reports it in its heartbeat, so the Infrastructure page shows it
on the node card. The migration path refuses independently of that, so a shared
mount cannot destroy a server even if nobody reads the warning.

The fix is always the same: give each node its own path. There is no supported
way to share one.

A brand-new node no longer auto-registers from its heartbeat: the Core-minted,
unguessable node identity can only be created via the gRPC enroll path. There are
exactly two doors, and which one a node uses is decided by what it holds:

- **In-cluster node** — sends a `cluster_proof` (an HMAC of its id under
  `CLUSTER_SECRET`) and self-enrolls as an operator-owned node. No token, no
  panel step, so a first deploy comes up without a mint-and-redeploy round trip.
- **BYON node** — never holds `CLUSTER_SECRET`, so it presents a single-use
  `NODE_ENROLL_TOKEN`. That token is what binds the node to its tenant; it is the
  only path that can produce an owned node.

Admission control (IP allowlist, join toggle) runs before both. When a node
presents both, the enroll token wins: setting it is an explicit request for an
owned node.

Already-paired nodes log in by signing a fresh nonce from Core with their own
Ed25519 key, `.node_key`, which the node generates on first boot and Core
registers on first connect; only the public half leaves the machine. The
per-node secret is then a service credential (Redis ACL and derived keys), not
the login. A node whose row has never held a key is still admitted by proving
its per-node secret. To pair a machine as a NEW node, delete `.node_id`,
`.node_secret` and `.node_key` together and restart it.

### Panel

| Variable | Default | Required | Description |
|---|---|---|---|
| `PANEL_API_URL` | *(same origin - leave it empty)* | No | API base URL override, including `/api`. Leave it unset or empty for the shipped panel, which uses `/api` on its own origin. A different origin is unsupported for browser sessions because their host-only cookie does not cross the split; Core warns about it at boot. Runtime, not build-time. |
| `PANEL_TLS` | `off` | No | Additional native HTTPS listener: `self-signed` generates a local certificate, `files` loads the mounted certificate and key. HTTP stays active for internal clients and health checks; restrict its reachability. |
| `PANEL_TLS_PORT` | `25443` | No | Native HTTPS port. Publish it when native TLS is enabled. |
| `PANEL_TLS_HOSTS` | *(empty)* | With self-signed TLS | Comma-separated DNS names/IPs for the generated certificate. Clients must explicitly trust a self-signed certificate. |
| `PANEL_TLS_CERT_FILE` | *(empty)* | With `PANEL_TLS=files` | Mounted PEM certificate path. |
| `PANEL_TLS_KEY_FILE` | *(empty)* | With `PANEL_TLS=files` | Mounted private-key path; keep it private and read-only. |

The panel resolves its API URL in two steps: `window.__DYLARIS_CONFIG__.apiUrl` if Core injected one, else the same origin the page came from (`/api`). Core writes the runtime value into every HTML response as a nonced inline script directly after `<head>`, so it is set before the bundle runs. There is no `/config.js` file to mount or edit, and no build-time variable — a value baked into the bundle could not be corrected without rebuilding it:

```js
// what Core injects when PANEL_API_URL is set at all; empty leaves the
// panel to resolve /api on the origin it was served from
window.__DYLARIS_CONFIG__ = { apiUrl: "https://panel.example.com/api" };
```

### Log Shipper (inside the MC container)

These are set by the Node when it launches a container; they are listed for completeness. Note `REDIS_PASS` (not `REDIS_PASSWORD`) here. With mandatory Redis ACL, the Node injects a per-node SHIPPER ACL user (scoped to this node's server keys only) - not a static password.

| Variable | Default | Description |
|---|---|---|
| `SERVER_UUID` | *(empty — required)* | Server UUID; used to build the log stream key `dylaris:server:{uuid}:logs`. |
| `SUB_SERVER` | *(empty)* | Optional sub-server name appended to the log stream key. |
| `REDIS_ADDR` | `localhost:6379` | Redis/Valkey address. |
| `REDIS_USER` | *(empty)* | Redis/Valkey username. |
| `REDIS_PASS` | *(empty)* | Redis/Valkey password. |
| `REDIS_DB` | `0` | Redis/Valkey logical DB index. |

## Ports

| Port | Service | Purpose |
|---|---|---|
| `25500` | core | Panel + REST API over HTTP (`API_PORT`; keep private behind public HTTPS) |
| `25443` | core | Optional native panel/API HTTPS (`PANEL_TLS_PORT`) |
| `25501` | core | gRPC node mesh / Cluster-Sync (`DYLARIS_GRPC_PORT`) |
| ~~`25510`~~ | *(retired)* | The panel is served by Core on `25500`. |
| `25520` | node | SFTP (`SFTP_PORT`; file access = `sftp`/`both`) |
| `25521` | node | Beam gRPC (`BEAM_GRPC_PORT`; overlay-only, JWT-gated) |
| `25522` | node | Auto-move pull endpoint (`MIGRATION_PORT`; per-node-secret-HMAC) |
| `25523` | node | Beam LAN fast-path (`BEAM_LAN_PORT`; pinned-TLS, direct client<->node). Publish on the node's LAN (self-host/BYON) to enable the fast path even when a gateway is present; unpublished simply falls back to relay/public. |
| `25600-25699` | node | MC server host ports (`PORT_RANGE`; `ip_port`/`both` routing) |
| `25700-25799` | node | Extra ports per server, TCP and UDP (default range when none is set under Settings, Extra ports; `ip_port`/`both` routing). Must not overlap `PORT_RANGE`. |
| `5432` | postgres | Database (internal) |
| `6379` | redis | Cache + queues (internal) |

> The optional Gateway stack adds public ingress ports (`25565` Minecraft) and the Warp leader (`25599/udp`); it no longer serves HTTP(S) (`80`/`443`). The Gateway is a hosted Dylaris service, not part of this repo.

### Bedrock players (Mode A, managed gateway)

Bedrock players join gateway-routed servers through Geyser at the gateway; the server needs only Floodgate:

- The edge hosts run a Geyser entry listening on `19132` (TCP signaling and UDP gameplay) (one per edge host, opened in the firewall).
- The server owner installs Floodgate (plugin or mod) on the server; Dylaris does not install it.
- Each server gets its own Floodgate key. The node writes it to `plugins/floodgate/key.pem`
  (or `config/floodgate/key.pem`) before every start.
- Each route takes Java, Bedrock or both, chosen in the routes dialog once a Bedrock entry runs in
  the region. Core publishes the choice as `sys:route:editions`; the edge refuses Java on a
  Bedrock-only address, the bridge refuses Bedrock on a Java-only one.
- Settings, Features, "Bedrock players": Off (default), Admins or Everyone decides who may give a
  route Bedrock. Off pauses every Bedrock route without forgetting it, except the addresses of
  accounts with a managed gateway plan (see [Managed gateway provider](#managed-gateway-provider)).
- Players add the route domain without a port. Consoles are not supported (no custom servers).
- Signaling is plaintext, so each player sees a one-time trust prompt per region.
- An address on an own domain gets Bedrock only after Core checks its DNS when Bedrock is added:
  it must lead to one of the gateway's regions with a Bedrock entry (a CNAME to the address shown
  under Your own domains is enough; SRV only, a proxy in front, a foreign or IPv6 record are refused with the record to
  fix). The leader re-checks those addresses once a day and only shows the result
  (`address_dns_checks`); nothing is switched off by DNS.

What a server owner does, once per server:

1. Install Floodgate, not Geyser: the Spigot build in `plugins/` (Paper, Spigot, Purpur), the
   Fabric build plus Fabric API in `mods/`, or the NeoForge build in `mods/`. Forge has no
   Floodgate build and cannot take Bedrock players.
2. In the routes dialog, set a route to "Java + Bedrock" (one address for both) or "Bedrock".
3. Restart the server once, so the node writes the Floodgate key before the start.

Minecraft 26.3 creates new servers with `white-list=true`. Bedrock players are added with
Floodgate's `/fwhitelist add <name>` (after one join through Geyser), not `/whitelist add`.
Route-only addresses (no Dylaris node) work the same way: the route list under My Infrastructure
has the same choice, stored in `link_route_editions` with the address's own Floodgate key. Core
publishes that key as `dylaris:server:owner:<owner>:bedrock:<domain>:floodgate` for the bridge,
and the customer downloads it as `key.pem` and copies it into Floodgate's folder themselves.
Customer docs: https://dylaris.com/docs/bedrock.

### DNS (minimal single-IP setup)

Everything behind one IP, with a reverse proxy terminating TLS for the web surfaces:

```
example.com.        A    <ip>     ; landing + web
panel.example.com.  A    <ip>     ; panel + REST, both on core (25500)
play.example.com.   A    <ip>     ; MC players

; lets players omit ":25565"
_minecraft._tcp.play.example.com.  SRV  0 5 25565 play.example.com.
```

Optional, per used features:

```
sftp.example.com.   A    <ip>     ; node SFTP (25520), when file access = sftp/both
beam.example.com.   A    <ip>     ; Beam desktop sync (via the Gateway relay)
warp.example.com.   A    <ip>     ; Warp leader (UDP 25599), external/home nodes
```

> The `_minecraft._tcp` SRV and `play` record assume the Gateway edge fronts
> `:25565`. In standalone `ip_port` mode (no Gateway) players connect directly to
> `node-ip:port` in the `25600-25699` range instead.

## Reverse proxy and TLS

Keep Nodes, Postgres, Redis and Core's HTTP listener private. Serve the panel
and API over HTTPS on one origin, using a reverse proxy or Core's native TLS.

**Same-origin (the default, and now the shape of the software).** Point the host at `core:25500`. Core serves the panel and the API together, so the browser only ever talks to one origin: no `PANEL_API_URL`, no path rule, and **no CORS** to configure.

**A second hostname for the API is not a supported layout any more.** The session is a host-only cookie, so a browser cannot carry it across two names: the panel would load and then answer 401 to everything. Core warns at boot if `PANEL_API_URL` names another origin. There is one host, and `/api` lives on it.

**Native TLS without a proxy:** set `PANEL_TLS=self-signed` and
`PANEL_TLS_HOSTS` to the names/IPs clients use, or `PANEL_TLS=files` with mounted
`PANEL_TLS_CERT_FILE` and `PANEL_TLS_KEY_FILE`. Publish `25443` (or
`PANEL_TLS_PORT`) and set `FRONTEND_URL` to the resulting HTTPS URL. A
self-signed certificate requires explicit client trust; it is not publicly
trusted. Core still listens on HTTP `25500` for health checks/internal clients,
so firewall that port rather than exposing an unencrypted alternative. The
installer writes the required configuration; the repository's manual compose
files need these variables, port and certificate mounts added explicitly.

**With a reverse proxy:** terminate TLS there (for example Let's Encrypt) and
forward to private `core:25500`. Core's native TLS can remain off. For a remote
database set `DB_SSLMODE=require` (or `verify-full`).

### Nginx Proxy Manager (the reference production setup)

Add a **Proxy Host** for `panel.example.com` to `core:25500` and request a
Let's Encrypt certificate. Core serves pages and API on that host; there is no
second upstream. Enable **Websockets support** if needed by applications, and
add the following to the host's *Advanced* tab for Server-Sent Events (system
events, live console). A WebSocket toggle alone does not disable SSE buffering:

```nginx
location /api/ {
    proxy_pass http://core:25500;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_buffering off;          # required for SSE (events, console stream)
    proxy_read_timeout 1h;        # keep long-lived SSE connections open
}
```

Core reads the real client IP from `X-Forwarded-For` (set above) for rate
limiting and the audit log, but only from a **trusted** proxy. It trusts the
private ranges by default, which covers a proxy on the private Docker network
like this one — so no extra config is needed. If your proxy reaches Core from a
public address instead, set `TRUSTED_PROXY_CIDRS` to that address; if Core is
exposed directly with no proxy, set `TRUSTED_PROXY_CIDRS=none`. See
`.env.example`.

### Traefik (alternative)

Terminate TLS with a cert resolver and route the host to Core. One router, because Core serves the pages and the API together:

```yaml
labels:
  - "traefik.enable=true"
  - "traefik.http.routers.dylaris.rule=Host(`panel.example.com`)"
  - "traefik.http.routers.dylaris.tls.certresolver=le"
  - "traefik.http.services.dylaris.loadbalancer.server.port=25500"
```

Traefik streams responses by default (no extra SSE buffering tweak needed).

### Gateway ingress

Minecraft routing goes through the separate **Gateway** stack, not this proxy: the Edge is a pure Minecraft-TCP router and maps public `25565` to the player ingress. It no longer serves HTTP/HTTPS (the 80/443 web data-plane was removed in WS7). The Gateway is a hosted Dylaris service, not part of this repo.

### Real player IP (PROXY protocol)

Behind the gateway every player reaches a server from the gateway's address, so IP bans (`/ban-ip`), alt detection by IP, anti-bot/anti-VPN plugins, per-IP limits and IP logs see one address for everyone. **Real player IP** (Routes settings of a server; feature flag `proxyProtocol`) makes the link put a PROXY protocol v2 (TCP) header with the player's address in front of the connection. A server that does not expect the header reads it as garbage and drops the player, hence three modes:

- **Auto** (default): the node's status ping finds out whether the server refuses a connection without the header; only then does Core switch forwarding on (within a minute). Nobody is locked out.
- **Always**: every connection carries the header. Not set up = nobody can join.
- **Off**: never.

Route-only routes have an on/off switch instead. New Paper, Velocity, BungeeCord and Waterfall servers that get a gateway address at setup are configured by the node automatically.

| Software | Setting |
|---|---|
| Paper, Purpur, Folia | `config/paper-global.yml`, `proxies:` section: `proxy-protocol: true` |
| Velocity | `velocity.toml`, `[advanced]`: `haproxy-protocol = true` |
| BungeeCord, Waterfall | `config.yml`, on the listener: `proxy_protocol: true` |
| Fabric | mod [HAProxyCompat](https://modrinth.com/mod/haproxycompat) or [Proxy Protocol Support](https://modrinth.com/mod/proxy-protocol-support) |
| NeoForge 1.21+ | mod [HAProxyCompat](https://modrinth.com/mod/haproxycompat) |
| Forge 1.20.1 | mod [NG Proxy Support](https://modrinth.com/mod/ng-haproxy-support) |
| Vanilla, Spigot | not supported; switch to Paper or Fabric |

The mods trust the header only from listed addresses (default `127.0.0.1`). The link dials the server container over the node's Docker network (`dylaris_net`; on Swarm an overlay), so the source is the link task's address on that network, which changes on every link update; on route-only it is `127.0.0.1` or the link machine's LAN address. Trust the private ranges `127.0.0.1/32, 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16` (HAProxyCompat `trusted_proxies`, the others `proxyServerIPs`). For Auto the server must also refuse plain connections (HAProxyCompat `require_proxy_protocol`/`requireProxyProtocol` true; the others: keep those ranges out of `directAccessIPs`). Behind Velocity/BungeeCord only the front proxy enables it; backends use modern forwarding and must not enable `proxy-protocol`. Only safe while the server port is reachable through the gateway alone (gateway-routed containers publish no host port).

## Scalability

DYLARIS scales on three axes:

- **More API throughput → scale Core.** Run N Core replicas behind a load balancer. Redis leader election keeps singleton jobs (discovery, Warp resync) on one replica while all replicas serve traffic. `docker service scale dylaris_core=N`.
- **More server capacity → add Nodes.** Every Docker host you join to the swarm becomes a Node (global service) and a scheduling target. Use **regions** + **tags** to steer placement; the scheduler picks a node by region/tag/capacity.
- **Reach beyond the DC → Warp.** Pull NAT'd home/off-site machines into the overlay over WireGuard (with a panel-generated compose kit; they never join the Swarm) and run servers on them; player traffic is routed back through the DC edge. Requires the Gateway, which is currently managed-only.

**State & HA notes**

- **Postgres is the source of truth.** For real HA, point Core at an external/managed PostgreSQL (or a replicated TimescaleDB) instead of the bundled single-replica container — the in-stack DB volume is node-local.
- **Redis/Valkey** is a coordination bus (in-memory by design). A single replica is fine; for HA, run Valkey with replication/Sentinel and update `REDIS_ADDR`.
- **Ingress** scales via the separate Gateway stack (multiple edges), keeping node IPs private.

**Core file storage across multiple Cores**

Every online Core must be able to write to and read from the SAME shared Core file storage (ticket attachments, ticket backups, templates, and modpacks or server backups pointed at it). A per-host volume that only *looks* shared is a silent failure: blobs split across hosts and nothing errors, because each Core reads its own writes back perfectly. Core proves the share rather than assuming it:

- **A filesystem share must be writable by uid 1000.** Core runs as the non-root `dylaris` user (uid 1000), so the configured path has to be writable by that uid on every host. This is the most common reason a first multi-Core setup is refused: the check reports `write-denied` on every Core, which is loud and names the remedy, but only once you try to save. Either own the share as 1000 (NFS: the exported directory itself on the server, or squash the export with `anonuid=1000,anongid=1000,all_squash`; SMB/CIFS: mount with `uid=1000,gid=1000`, not `uid=0`), or leave the mount root as it is and point the panel at a subdirectory you created once with `chown 1000:1000`, after which Core's own mkdir creates everything below it as uid 1000. The commented fstab recipe in `docker-stack.yml` carries the exact mount lines. S3 has no uid semantics and sidesteps this entirely.
- **Saving a shared storage config is proven, not assumed.** On a deployment with more than one online Core, saving the Core file storage settings (or switching the target backend mid storage-migration) runs a reachability round across every online Core: each one must prove it can write its own file, read every peer's, and cross-write into every peer's namespace. The save is refused unless **all** of them pass. The round has a 15-second deadline and no override, with a worst case of about 16 seconds: the coordinator's own probe gets up to one more second of grace past that deadline before it is ruled on, so a healthy-but-slow final check is not mistaken for a hang. A deployment with only one online Core skips the round (there is nothing to prove). This covers S3 as well as filesystem paths — the previous guard only counted Cores and ignored S3 entirely.
- **Every Core re-verifies on its own, too.** Independent of any config save, each Core re-checks its own access to the persisted config at boot and every 120 seconds.
- **A failing Core is gated, not taken down.** A Core that fails its check keeps serving auth, server management and every other route; only the storage-dependent routes — ticket attachment upload/download/delete, and ticket backup create/list/download/delete/restore-init/restore-execute — return `503` with a machine-readable reason and an operator-facing remedy. The storage settings routes themselves (viewing, saving or test-connecting the config) are deliberately never gated, so a broken config can always be inspected and fixed. The reason is one of: `ok`, `offline`, `no-response`, `unreachable`, `write-denied`, `not-shared`, `fingerprint-mismatch`, `cross-write-denied`.
- **Faults are visible fleet-wide.** Each Core's current fault (which Core, since when, why) is recorded in Redis and shown on the panel's Core file storage tab; `GET /api/settings/storage-reach` backs a read-only fleet-health view.
- **Rolling upgrades block storage config changes, but not ordinary traffic.** A Core still running the pre-upgrade binary keeps sending heartbeats, so it still counts as an online participant in a config-save round, but it never runs the storagereach service loop at all — no self-check, no round participation, no beacon-write claim — so it never answers and is reported `no-response`. Every storage-settings save and every storage migration's backend switch is refused until the **whole fleet** runs the upgraded binary — this is the intended fail-closed behavior, not a bug. Already-upgraded Cores, however, keep serving their storage routes normally throughout the rollout: each one's own periodic self-check only expects peers that recently published a beacon-write claim, so an old-binary peer that writes no claim at all is simply not expected, never miscounted as a `not-shared` fault. If a save is refused naming a Core, check whether that Core is still on the old image before assuming the storage itself is broken.
- **A wedged mount leaks a goroutine, not the service.** A hung NFS/CIFS mount blocks inside plain syscalls that no context cancellation can interrupt. Three separate paths run their storage probe on a watchdogged child goroutine with a bounded budget instead of inline: the periodic self-check, a Core's participation in a round it did not start (both in the background service loop), and — the one that matters most for an admin saving the config, since it otherwise runs inline on that HTTP request — the coordinator's own probe when it starts a round. Past the budget the affected path is correctly reported `unreachable`/`no-response` and keeps moving — the service loop ticks on, and a save request returns its refusal — but the underlying goroutine cannot be reclaimed until the syscall itself returns. This is a deliberate trade-off (a leaked goroutine beats a stalled Core, or a save that never returns while holding the config-round lock): the periodic self-check and round-participation loops never start a second check against the same wedge while one is still outstanding, so those two do not compound into one leaked goroutine per tick — but an admin retrying a save past the config-round lock's own TTL can still start another coordinator probe against the same wedge.

## Operations

```bash
# Update to the latest images
docker compose pull && docker compose up -d                                              # single host
docker service update --with-registry-auth --force --image ghcr.io/dylaris-dev/platform-core:latest dylaris_core   # swarm (per service; without --force the same tag is a no-op)

# Logs
docker compose logs -f core                            # single host
docker service logs -f dylaris_core                    # swarm

# Backups (most important: the database). Custom format, as the built-in platform backup writes it
docker compose exec -T timescaledb sh -c 'pg_dump --format=custom --no-owner --no-acl -U "$POSTGRES_USER" "$POSTGRES_DB"' > dylaris-backup.dump
```

The single quotes matter: the variables are expanded inside the container, where they are set, not on the host. `-T` matters too: without it the binary dump passes through a terminal and is damaged.

Restore into a NEW database, never over the one Core is running on, and as a superuser, because the dump contains TimescaleDB extension objects that an ordinary role cannot recreate. The bundled image's `POSTGRES_USER` is a superuser:

```bash
docker compose exec -T timescaledb sh -c 'createdb -U "$POSTGRES_USER" dylaris_restored'
docker compose exec -T timescaledb sh -c 'pg_restore -U "$POSTGRES_USER" --no-owner --no-acl --single-transaction -d dylaris_restored' < dylaris-backup.dump
# Check it, then point Core at it: DB_NAME=dylaris_restored in .env, and
docker compose up -d core
```

This is the restore Core itself runs (`--single-transaction`: either all of it applies or nothing does; never `-j`). With an external database and a non-superuser application role, restore as a superuser and then hand the database over: `ALTER DATABASE ... OWNER TO ...; REASSIGN OWNED BY ... TO ...`.

### Platform backup and restore

Built in, under Settings, Platform Backups. A job has a schedule (the grammar under [Backup schedules](#backup-schedules)), a selection, a destination and a retention count:

- **Selection**: the platform database (`database.dump`, a `pg_dump` custom-format dump), the statistics database when one is configured (`metrics.dump`), the Core storage of published modpacks, and servers. A selected server is not copied into the bundle: the run asks every backup job of that server to run, and records the references.
- **Destination**: the job's backup storage, else the default backup storage (add one under Settings, Server Backups first). Storage on a single node is refused. Bundles land under `platform-backups/<job id>/` as `.dylaris-bundle` files.
- **Retention**: the newest N bundles of a job are kept and older ones deleted; 0 keeps everything.
- **Encryption**: one passphrase for all jobs (Settings, Platform Backups), stored encrypted at rest. A run without it is refused. The bundle is encrypted under a key derived from the passphrase; only a two-line header (format version, creation time, source release) is readable without it. The bundle also carries the source's `CLUSTER_SECRET`, so keep the passphrase outside DYLARIS: without it a bundle cannot be opened.

A bundle is restored through the panel (Settings, Platform Backups, restore card) or the API: `POST /api/platform-backups/inspect` reads a bundle's header (and its contents with the passphrase), `POST /api/platform-backups/restore` takes an uploaded bundle, `POST /api/platform-backups/runs/{id}/restore` one from its storage. The database goes into a NEW database you name, never one this Core runs on; a target that already holds tables is refused unless you confirm overwriting. The restore runs `pg_restore --clean --if-exists --no-owner --no-acl --single-transaction` with the client matching the target server. On a server with TimescaleDB the target role must be a superuser, or the restore stops with nothing written. Credentials in the restored database are re-encrypted from the bundle's `CLUSTER_SECRET` to this Core's. Core keeps running on its own database: check the result, then restart Core with the new `DB_*` values. The statistics database needs a second, empty database and its own procedure, under Backup schedules below.

Server files live on the Node host under the `dylaris_data` volume; back that up alongside the database.

### Network rules: rollback

The node writes per-server rules (table `inet dylaris` in each game container) and one host table (`inet dylaris_host`, the cloud metadata block). To take them away on one node:

1. Set `NETPOLICY=off` on that node and restart it. On start it removes `inet dylaris` from every running game server and `inet dylaris_host` from the host, and opens every server's start gate; servers keep running.
2. On an external or BYON node that Core separates by owner, also delete the flag, or a later `NETPOLICY=auto` picks it up again: `DEL dylaris:node:<node token>:netpolicy_tenancy` in Redis. A Core older than 2026.11.02.2 never writes or clears it, so rolling Core back alone leaves it set.

Back to normal: remove `NETPOLICY` (or set `auto`) and restart the node; the next round, within 15 seconds, applies the rules again.

### Backup schedules

Server backup jobs (`/api/servers/{id}/backup-jobs`) and platform backup jobs (`/api/platform-backups/jobs`) share one grammar in `schedule`, read in the IANA zone in `timezone`:

| Schedule | Runs |
| --- | --- |
| `manual` | only by hand |
| `every <n>h`, `every <n>d` | n hours or days after the previous slot; the original form, the zone is not read |
| `every <n>h from HH:MM` | at HH:MM and every n hours around the day from it; n divides 24 (`every 6h from 12:00` = 00:00, 06:00, 12:00, 18:00) |
| `daily HH:MM` | once a day |
| `weekly <mon..sun> HH:MM` | once a week |
| `cron <min> <hour> <dom> <month> <dow>` | standard 5 fields; the minute must be a single value, so at most once an hour |

The panel sends the viewer's zone; an API call without one gets `UTC`, and jobs from before zones existed are `UTC` (their relative schedules never read it). Daylight saving: a wall time skipped when the clocks go forward runs shifted by the gap (02:30 -> 03:30), and a wall time that happens twice runs once, at the first. A daily job therefore runs exactly once on both change days. Scheduled tasks follow the same rule. `POST /api/backup-schedules/preview` with `{"schedule", "timezone"}` returns `valid`, an `error`, or the next five `nextRuns`; an invalid schedule on a job write is a `400` naming the reason.

A platform backup (Settings, Platform backups) with **Statistics database** selected puts a `pg_dump` of the TimescaleDB statistics database into the bundle (`metrics.dump`, with the TimescaleDB version it came from in `metrics.version`). A configured statistics database that cannot be dumped fails the run. TimescaleDB restores such a dump only through its own procedure ([docs](https://docs.timescale.com/self-hosted/latest/backup-and-restore/logical-backup)). The restore API (`POST /api/platform-backups/restore` or `/runs/{id}/restore` with the `metricsDb` component and a `metricsTarget` connection, which must be a superuser on a new, empty database) runs it as follows, which is also the procedure for a `metrics.dump` file restored by hand:

```sql
CREATE DATABASE metrics_restored;
\c metrics_restored
CREATE EXTENSION IF NOT EXISTS timescaledb VERSION '<metrics.version>';  -- same version as the source
SELECT timescaledb_pre_restore();
-- shell: pg_restore --no-owner --no-acl --single-transaction -d metrics_restored metrics.dump   (never -j)
SELECT timescaledb_post_restore();
```

## HTTP API

Every route Core serves is listed in **[API.md](API.md)**: path,
methods, the credential it accepts, the capability that gates it, the middleware
in front of it and the handler behind it.

That file is generated from the router, not maintained by hand. Regenerate it
after touching a route:

```bash
cd core && go run ./cmd/apidocs
```

A route's description comes from its handler's doc comment, so that is where to
write one. `TestAPIDocIsCurrent` fails the build if the checked-in file no
longer matches the router, and `TestAPIDocCoversEveryRegisteredRoute` fails if a
registration exists that the generator did not recognise.

### Gateway API for route-only customers

`/api/external/gateway/*` exposes the route-only gateway to a user API key with
the scopes `gateway.read` / `gateway.write`: link kits, routes, custom domains,
regions and per-region usage. On a hosted install (a store is attached) a user
with an active route-only entitlement may mint such a key even while user API
keys are off; everywhere else the normal user-key switch applies. A key can be
rolled (`POST /api/me/api-keys/{id}/roll`, or the key itself via
`POST /api/external/api-key/roll`); the previous key keeps working for 24 hours.

Rules worth knowing:

- Every call runs as the key's owner, never as an admin, even for an admin's key.
- Rate limits per key, shared across Core replicas through Redis: reads 120/min,
  writes 30/min, kit/key minting 10/hour.
- Route targets through this API must be one of your servers (`mc-<uuid>`) or a
  private address; public targets need an admin to enable them for the account
  (admin user settings, Gateway tab). The panel's own route form is unchanged.
- Errors are JSON with a stable `code` (`route_limit`, `custom_domain_limit`,
  `link_limit`, `target_not_allowed`, `route_suspended`, `domain_blocked`, ...).
- Admins can suspend a single route-only route (`POST /api/gateway/routes/{domain}/suspend`);
  it stays off the edges and cannot be re-created by anyone until an admin
  unsuspends or deletes it. Players already connected are not disconnected.

## Custom-tab reverse proxy

Custom tabs can run in two modes. A **direct** tab renders a browser-reachable
URL in an iframe (or popout). A **proxied** tab streams a Minecraft server
container's own web UI (BlueMap, squaremap, Dynmap, plugin dashboards) through
Core over the existing reverse gRPC mesh, so no public container port and no
extra ingress is needed. It works even on gateway-routed / BYON nodes with no
browser-reachable node address.

**Setup guide: [CUSTOM-TABS.md](CUSTOM-TABS.md).** Proxied tabs need a
wildcard DNS record and a certificate; direct tabs need nothing.

- Each proxied tab is served at the ROOT of its own hostname,
  `<label>.$TAB_PROXY_HOST_SUFFIX`. The root is what makes an application's own
  absolute asset paths resolve - BlueMap asks for `/js/app.*.js` and Dynmap for
  `config.js` from the origin root, and neither can run under a path prefix. The
  separate hostname is also a separate ORIGIN, so a container's scripts cannot
  make same-origin, cookie-authenticated calls to the panel's `/api`.
- Reached in the panel under Custom Tabs (a module, off by default) or per
  server; shared standalone as `/c/<token>`, where a `public` link serves anyone
  holding the unguessable token and a `private` link needs a signed-in session
  with access to that server.
- HTTP and WebSocket are both proxied.
- Cookies are NOT passed in either direction, deliberately: cookies are scoped
  per domain rather than per hostname, so a container could otherwise set one the
  panel host would receive. Applications whose login is a cookie (Plan with
  authentication, Dynmap with `login-enabled`, Grafana) cannot be used this way -
  use a direct tab with a real public URL for those.
- A proxied tab can be pinned to ONE sub-server. It points at a port inside the
  container and the container runs whichever sub-server is started, so an
  unpinned tab follows what is running (right for a plugin every world has) and
  a pinned one is refused while another is up (right for a map only one serves).
- A share link is unguessable by default; a user may pick a readable name
  instead, which is a trade that only affects a `public` link since a private
  one is gated by the session, not the name.
- Admin gates live in Settings -> Features: master toggle
  (`feature_tab_proxy_enabled`, default off), anonymous public links
  (`tab_proxy_allow_public_links`, default off) and three PER-USER caps -
  `tab_proxy_max_per_user_per_server` (3), `tab_proxy_max_per_user_total` (10)
  and `tab_proxy_max_share_links_per_user` (20). The total is the real ceiling;
  a per-server figure alone lets somebody with twenty servers hold twenty times
  it.

> **Security:** a proxied page is software you or your customer chose, not
> software this project wrote, and it runs with `allow-same-origin` inside its
> frame. That is why it is served from its own hostname rather than the panel's:
> a separate origin cannot make same-origin calls to the panel's `/api` with
> the panel's HttpOnly session cookie. With no
> `TAB_PROXY_HOST_SUFFIX` there is nowhere safe to serve it, so proxied tabs stay
> switched off rather than falling back to the panel's origin.

## Templates

A template is a saved server or proxy (Paper, Fabric, Forge, NeoForge, Vanilla, Velocity, Waterfall, BungeeCord) with its files, such as configs and worlds. Installing it in server setup lays the software fresh and the template's files on top. It replaces the removed Library.

**Turning it on (operators).** Settings > Features > Templates sets the audience: off, admins or everyone. The module then appears in the top navigation. Further settings:

- Templates per user (default 10) and size per template (default 512 MB). Both follow the platform limit convention: empty is the default, `unlimited` is no cap, `0` is none.
- Content policy: `no-jars` (default) keeps every `.jar` out of templates, `uploads` allows any file within the size limit. Under `no-jars` a jar in `mods/` or `plugins/` that Modrinth has byte for byte (sha1 and sha512) is kept as a reference instead of a copy; other jars are skipped on upload and capture, and the panel lists what was left out and why. "Add from Modrinth" adds a reference directly. Installing downloads references on the node from `cdn.modrinth.com` (sha512 verified) and needs a node from 2026.11.01.4; a node that reports no release is refused too (409), unless Core itself is an unstamped dev build, because an older node would install the template without the jars and report success.
- Platform templates visible to users (default off), and "creating needs the `templates.create` role right" (default off).
- Storage: Core storage, or a storage connection.
- Size per template for admins (default 2048 MB), separate from the user cap (512 MB).

**Three levels.**

- Personal: owned by the creator, private until shared. Share by username with `use` (install only) or `edit`, for one template or for all of the owner's templates.
- Admin: created by admins, visible to admins and holders of the `templates.admin.read` right.
- Platform: created by admins, visible to every user while "Platform templates visible to users" is on.

**Creating one.** Upload a zip, capture from a running server (pick files and folders in the file picker, or use "Save as template" in the server's Files view), or start empty. Afterwards edit the file tree and text configs in the panel. A capture starts with `logs/`, `crash-reports/`, `*.log` and `usercache.json` unticked because they hold player names and IP addresses; ticked anyway, the response carries a `warning` naming them.

**Software and versions.** A template installs one of `paper`, `vanilla`, `fabric`, `forge`, `neoforge`, `velocity`, `waterfall`, `bungeecord` (Purpur is not supported: the node has no installer for it). Create, update, upload and capture check software and versions with the same rules the install applies (`services.ValidateTemplateSoftware`) and store them normalised:

| Software | Minecraft version | Software version |
|---|---|---|
| paper, vanilla | required, e.g. `1.21.4` | not used; the newest build of that version is installed |
| forge | required | Forge build, e.g. `47.3.0`; `1.20.1-47.3.0` is split; empty = recommended |
| fabric | required | Fabric loader, e.g. `0.16.10`; empty = newest |
| neoforge | optional, derived | NeoForge version, required, e.g. `21.1.265` (`26.1.0.5` from 26 on); a Minecraft version is refused |
| velocity, waterfall | not used | release, e.g. `3.4.0` / `1.21` |
| bungeecord | not used | build, e.g. `#2104` |

A capture fills empty fields from the sub-server's install record and pins the loader actually installed (the recorded loader, else the single version folder under `libraries/` for Forge, NeoForge and Fabric), so later installs get the loader the files were made with.

**Installing.** Server setup has a Template tab, for servers and proxies. Proxy templates need a node from this release; an older node is refused with a message. While Real player IP is on and not in auto mode, a template install is refused (409), like an upload.

**Where templates are stored.** Each user picks, under Account > Storage ("Backups go to" / "Templates go to"), platform storage ("Dylaris storage" on the hosted service) or one of their own S3 targets (`/api/me/storage-prefs`). Settings > Features > Own storage sets who may use own targets (off, admins, everyone; default everyone); turned off, new backups and templates go to platform storage and existing data stays reachable. An own target on a private address (a MinIO on your LAN) needs `STORAGE_PRIVATE_ALLOW`. The choice applies to NEW data only; existing templates and backups stay where they are. On an own target the size and count limits do not apply and Dylaris never deletes from it. A storage target still used by a preference, job or template cannot be deleted (409).

**Download.** `GET /api/templates/{id}/download` returns the template as a zip, with no suspension gate, so it works also while the owner's subscription is suspended (install, capture and writes are refused then).

**Uploading folders.** Add-files accepts bundles of up to 200 files / 100 MiB per request (a single file may be larger, up to the template size cap); one bad file (path traversal, a jar under `no-jars`, over the cap) is skipped and listed while the rest is stored. Add-files is limited to 60 requests per minute.

**Retention.** Personal templates on Dylaris storage follow the backup retention (`billing.r2_retention`, per-user override): they are deleted that long after the suspension, never during an admin hold, never on an own target. Admin and platform templates are never removed by retention.

**Janitor.** Hourly, on the leader only, the janitor deletes template files on Dylaris storage that have no template row. A candidate must be seen in two passes at least one hour apart, and the row is re-checked right before each delete. It never lists or deletes on a user's own bucket.

**Operator note.** Never point a development or test Core's Core storage, or a storage connection, at the same bucket and prefix as production: each janitor would treat the other's templates as orphans and delete them.

Routes live under `/api/templates`; see [API.md](API.md).

## Beam desktop client

Beam is the optional desktop client for browsing and transferring server files
over the overlay gRPC transport (LAN fast-path, relay, or pinned-TLS direct) that
never exposes a node IP. It is a Wails app in `beam/app/`, released from the
`beam-release.yml` workflow on `beam-v*` tags as Ed25519-signed GitHub Release
assets.

**Platform builds**

- `linux/amd64` - `DylarisBeam-linux-amd64`.
- `windows/amd64` - `DylarisBeam-windows-amd64.exe`, a **single** artifact that is
  both the double-click download and the in-app updater's target (the signer derives
  the manifest URL with the `.exe` extension, so the signed and published bytes are
  one file - there is no extensionless duplicate and no installer asset).
  Cross-compiled from the Linux CI runner: Wails renders Windows through the pure-Go
  go-webview2 loader, so no CGO and no Windows runner are needed.

The release publishes exactly six assets: `DylarisBeam-linux-amd64`,
`DylarisBeam-windows-amd64.exe`, `latest.json`, and a `.sig` for each.

**Windows: known limitations**

- Unsigned binary. The `.exe` is not Authenticode-signed, so
  Windows SmartScreen shows an "unknown publisher" warning on first run. Click
  "More info", then "Run anyway". This first manual download is not verified at
  download time, so only get it from the official GitHub Releases page;
  subsequent in-app auto-updates are covered by the fail-closed sha256 +
  Ed25519 verification chain (below). OV/EV Authenticode signing (a paid
  certificate) would remove the warning and is a documented follow-up, not
  shipped in this build.
- WebView2 runtime. Beam renders through the Microsoft Edge WebView2 Evergreen
  runtime, preinstalled on Windows 11 and most current Windows 10. If it is
  missing the app cannot render its UI; install the free WebView2 runtime from
  Microsoft. Beam ships as a bare `.exe`, so nothing installs it for you.
- Auto-updates. The in-app updater covers `windows-amd64` with the same
  fail-closed sha256 + Ed25519 verification as Linux; the real signing key is
  already embedded in `beam/app/update_pubkey.go`. The release workflow signs a
  `windows-amd64` entry into every manifest it produces (stable and dev channel
  alike) and the updater keys on `runtime.GOOS-runtime.GOARCH`, so Windows
  auto-update is live as soon as a release exists.

## Development

The backend is a Go workspace (`go.work`) with `core`, `node`, the `log-shipper`, the `agent` library, the Beam desktop app (`beam/app`), and shared `pkg`/`proto` modules. The frontend is a Next.js app in `panel/`.

```bash
# Backend (Go workspace)
go work sync

# Build, vet and test PER MODULE. The workspace root is not a runnable package
# set (`go test ./...` from the root fails with "directory prefix . does not
# contain modules listed in go.work"), so run these inside each module.
# Repeat for core, node, pkg, log-shipper and beam/app (beam/app first needs a
# stub frontend/dist/index.html, see TESTING.md):
(cd core && go build ./... && go vet ./... && go test -count=1 ./...)

# Build the log-shipper binary baked into the MC container image (from the repo root):
./build_shipper.sh

# Frontend - this is an npm workspaces monorepo; the lockfile lives at the repo
# root (root package.json declares "workspaces": ["packages/*", "panel"]), so
# install from the root, not from panel/:
npm install --workspaces --include-workspace-root
cd panel && npm run dev      # dev server
cd panel && npm run build    # production build
```

The dev server is a SECOND origin, and Core has to be told about it. `next dev`
proxies `/api` to Core so the session cookie works, but the browser still sends
`Origin: http://localhost:3000`, and Core's CSRF gate compares that against
`FRONTEND_URL`. Leave them disagreeing and reads work while every WRITE and the
SSE ticket answer 403 "Cross-origin request refused" - which reads as settings
that silently refuse to save and a panel that only updates on reload. So while
developing the panel, run Core with:

```
FRONTEND_URL=http://localhost:3000    # and use :3000, not :25500
```

Set `DEV_CORE_ORIGIN` if Core is not on `http://localhost:25500`. Testing the
SHIPPED panel (the bundle inside Core) is the other mode: leave `FRONTEND_URL`
at Core's own URL and use that, not the dev server.

CI (`ci.yml`) gates every build job on: the Go matrix over `core`, `node`,
`pkg`, `log-shipper` and `beam/app` (build, vet, **gofmt**, **staticcheck**,
test and **govulncheck**), a `-race` gate over every Go module, a `db-tests` job
against a real Postgres, panel `npx vitest run`, and `relnotes validate` on the
release notes - all must pass before an image is built. Details in
[TESTING.md](TESTING.md).

**Code conventions**

- **Go:** keep the **Handlers / Services / Store** separation strict. Core's handlers live in one package per area under `core/handlers/<area>/`, each taking a `Deps` struct; the import layers are enforced by `core/layering_test.go` (see [TESTING.md](TESTING.md)). Always handle errors (`if err != nil`, wrap with `fmt.Errorf("...: %w", err)`); no runtime panics. After changing any module, run `go work sync`. Platform and Gateway are separate workspaces — never import across the repo boundary; cross-repo communication goes through shared Redis keys/queues, Core's warp HTTP API, the Hub's internal HTTP API and frozen wire contracts (such as the Beam stream header), never Go imports.
- **Panel (Next.js, App Router):** use the App Router (`/app`) — no Pages Router. Server Components are the default; add `'use client'` only when you need state/effects/browser APIs. TypeScript strict, with interfaces for props and API responses.
- **Tailwind v4:** there is **no** `tailwind.config.{js,ts}`. Theme lives in the `@theme` directive in `panel/src/app/globals.css` (the single source of truth for design tokens — colors, spacing, radius, fonts). Don't scatter hardcoded values.
- **Panel UI parts:** interactive widgets come from the Vercel UI SDK (`@ui-sdk/react`, pinned to an exact beta) through the kit in `panel/src/components/ui/` (Menu, Tabs, Select, Segmented, Switch, Tooltip, NumberField, PageHeader, Section, EmptyState, RowList). Use the kit instead of hand-rolling roles, focus traps or click-outside handling. Every route renders inside a non-scrolling flex row, so a page or its `layout.tsx` supplies `main className="flex-1 min-h-0 overflow-y-auto app-page"`.
- **Secrets** are env-only; never hardcode them.

## Tech stack

- **Backend:** Go (gorilla/mux, gRPC, go-redis), structured as a `go.work` workspace (`core`, `node`, plus the log-shipper and shared libraries).
- **Frontend:** Next.js (App Router) + TypeScript + Tailwind CSS v4 + Vercel UI SDK (`@ui-sdk/react`).
- **Data:** PostgreSQL 16 / TimescaleDB, Redis-compatible **Valkey**.
- **Runtime:** Docker / Docker Compose / Docker Swarm.

## No telemetry

Dylaris sends nothing anywhere. There is no usage heartbeat, no phone-home, no
opt-out to configure, and no endpoint to block. Your instance talks to your
database, your Redis, your nodes, and whatever mod/plugin sources you ask it to
fetch from. Nothing else. The one exception is one you switch on yourself: with
the [managed gateway provider](#managed-gateway-provider) selected and a key
set, Core talks to that provider about your routes, link kits and usage.

## Release notes and updates

Release notes live in [`core/updates/`](core/updates/README.md): `platform.md`
for operators and `hosted.md` for hosted customers, with one CalVer version per
repo. Core shows them in the panel's Updates view and compares each component's
stamped version against them, so the panel can show which node is behind.

A release can carry an `**Update required by <when>**` line. When that release
names `node`, Core warns affected nodes at connect and refuses them once the
deadline passes. `RELEASE_ENFORCE_MIN_VERSION=false` on Core keeps the warnings
and drops the refusal.

## Contributing

Bug reports, questions and pull requests are welcome. Build with Go 1.26.x (CI
and the images use 1.26.12) and Node 22, follow the code conventions under
[Development](#development), and read [TESTING.md](TESTING.md): new code ships
with tests, and CI must be green. A change a user would notice also needs a
release-notes entry (see [Release notes and updates](#release-notes-and-updates)).

## Security

Please do not report a vulnerability in a public issue. Report it privately to
the maintainers via
[GitHub security advisories](https://github.com/dylaris-dev/platform/security/advisories/new).

## License

Apache License 2.0, see [LICENSE](LICENSE).

---

<div align="center">
Maintained at <a href="https://github.com/dylaris-dev/platform">dylaris-dev/platform</a>. Self-host it, own it.
</div>
