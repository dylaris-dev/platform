# Platform updates

Release notes for people who RUN the platform: self-hosters and operators.
Customer-facing notes for BYON and route-only live in `hosted.md`.

Newest release first. The format is fixed and checked in CI - see the
"Release notes" section of the repository's CLAUDE.md before editing.

<!-- Everything in this file is English, including text dictated in German. -->

## 2026.12.18

### Features
- A customer's own Geyser can sit behind your edge for Bedrock (Mode B). It is OFF until you set `bedrock.own_enabled`
  (`PUT /api/admin/settings/features` with `{"bedrockOwn": true}`); while off, switching an address to "own" is
  refused and the panel hides the option. Turn it on only after the gateway router and edge listener are live. `core` `panel`
- The node runs a second media forwarder for the Bedrock key, uplink on UDP 25563. Update nodes before you turn the
  setting on. `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.12.17

### Features
- Nothing.

### Breaking
- Addresses of a customer's servers on your domains now count against their address limit in the over-limit check,
  as they already did when one was created. A customer over it gets the warning mail and 72 hours first. `core`
- After "Roll key", a node that lost its stored secret no longer comes back by itself: it waits under Connection
  attempts until you admit it. A healthy node reconnects as before. `core`
- `GET /api/nodes` no longer returns `linkSecret`, and the external API shows JVM flags, start command and CPU
  pinning only to keys with `server.settings.write`. `core`

### Security
- When the sign-in settings or an API key cannot be read, Core answers "try again in a moment" instead of
  continuing without the 2FA, email and security-question rules. `core`
- Where 2FA is required, turning it off signs the user out, and adding rights to a panel role asks for your
  password. Ten wrong passwords in the account settings pause further attempts for up to 15 minutes. `core` `panel`
- A password change or reset cancels an email change that was still waiting for confirmation, and a revoked warp
  key loses access on disabled leaders too. `core`

### Fixes
- Billing, suspension and account deletion re-check the customer right before they act, so a payment or sign-in
  that arrives meanwhile counts, and traffic is no longer billed twice. `core`
- Moving storage can no longer delete or misplace files: the source is not deleted while something else uses
  it, and copies to AWS S3 no longer fail for a missing length. `core` `panel`
- Real player IP forwarding stays on when a link is briefly silent, and a server whose software was changed no
  longer gets it switched back on too early, which locked players out. `core`
- Backups: a platform backup covers every job of a server, refuses storage on a single node, and a finished
  archive is no longer deleted when two Cores record it. `core`
- Scheduled restarts apply pending port, RCON and voice changes, and a schedule that can never run is refused
  instead of restarting the server again and again. `core`
- Modpacks: failed imports clean up after themselves, the same version is imported only once, and an export or
  import with a missing file reports it instead of leaving the file out. `core` `panel`
- DNS records you made by hand next to ours are kept at Porkbun, GoDaddy, IONOS and Netcup, and Porkbun SRV
  records are updated and removed correctly. `core`

## 2026.12.15

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- File and upload requests no longer write their body to Core's disk before the access check, and temporary
  upload files are always removed, also when a request fails. `core`
- Exported panel pages always carry the CSP and frame protection, and an open server tab keeps re-checking
  the viewer's access instead of staying open after it was revoked. `core`
- Deleting an account, by hand or by the cleanup sweep, also deletes the files attached to its support tickets. `core`
- Built with Go 1.26.12, golang.org/x/net 0.64.0 and pkg/sftp 1.13.13, which fix flaws in Go's HTTP and
  multipart handling and a crash of the node's SFTP server under pipelined requests. `core` `node`

### Fixes
- Users with a ticket role now get the ticket inbox and the staff actions, not only admins. `core` `panel`

## 2026.11.26

### Features
- Disk Analysis and the node card say when a storage path is not mounted or a server has two copies the node
  cannot tell apart, instead of listing those servers as missing from disk with a Remove from DB button. `panel` `node`

### Breaking
- A server with a disk limit now also has a file limit: 1,000,000 files or 64 per MB of the disk limit, whichever
  is higher. A server that already holds more keeps 25% room above its current count instead of being stopped.
  A full file limit stops the server like a full disk, and the panel says "File limit reached". `node` `core` `panel`

### Security
- Turning Beam off ends open Beam sessions within about 10 seconds and refuses tickets already issued; when Core
  cannot read the Beam settings it answers 503 instead of issuing a ticket. `core` `node`
- SFTP logins keep working while a few addresses flood the node's SFTP port with stalled handshakes. `node`
- Renaming an account no longer resets its daily Beam and SFTP upload quota, and the audit trail credits Beam and
  SFTP changes to the real account after a rename. `core` `node`

### Fixes
- Restoring a selective backup overwrites only the files it holds and keeps everything else; before, it deleted
  what the backup left out. On a node too old for this, Core refuses with an "update the node" message. `core` `node`
- Setup, reinstall, version moves, sub-server switches, backups, restores and storage moves no longer race each
  other: a conflicting action is refused with a clear message, and a failed one leaves the old software and state. `node` `core`
- With "Share quota with server" off, node-local backups no longer count against the server's disk limit, and a
  backup of a world that was written while it was read shows as failed instead of success. `node` `core`
- On a BYON host the node agent no longer stops and deletes the owner's own containers whose names start with
  mc_, and a console command sent during a restart reaches the restarted server. `node` `log-shipper`

## 2026.11.25.2

### Features
- Nothing.

### Breaking
- Once, after this node update: every running server created before 2026.11.25 is restarted (world saved first)
  so it runs under the tenant seccomp profile. One server at a time, 30 seconds apart; players are disconnected. `node`

### Security
- Servers that were already running when 2026.11.25 arrived kept their old container profile and could still move
  files into another server's disk quota. The node now moves every such container onto the profile, and a stopped
  one gets it at its next start. `node`

### Fixes
- Nothing.

## 2026.11.25

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- On project-quota storage, code inside a server could move its own files out of the server's quota project, so
  the disk limit and the disk guard stopped counting them. Server and installer containers now run under Docker's
  default seccomp profile minus the two ioctls that change a file's quota project. A running server gets it at its
  next restart. `node`
- gorilla/websocket and OpenTelemetry are updated past two published advisories (GO-2026-6278, GO-2026-6974).
  Tabs and their live connections work as before. `core` `node`

### Fixes
- Nothing.

## 2026.11.23

### Features
- The panel has a new look: calmer pages, lists as rows with an action menu per row, a server header with one
  Server settings panel, and menus, dialogs and selects that work by keyboard. Nothing was removed. `panel`
- Server Content filters sit in a sidebar next to the results, each scrolling on its own, and the server state
  shows Starting, Stopping or Restarting while a power action runs. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Several settings, account and infrastructure pages showed an empty list when loading failed; they now say it
  failed and offer Try again. `panel`
- World Type and other server.properties values written with escapes (`minecraft\:normal`) show the saved
  value instead of a wrong one. `panel`

## 2026.11.18

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Members without admin rights can no longer list a platform node's storage paths or move a server onto one,
  and the deploy wizard no longer lists other customers' BYON machines. `core`
- An upload ClamAV could not scan is rejected instead of stored as clean, and an account anonymized by
  retention loses its SFTP keys. `core`
- Op and de-op need the RCON permission, and password guesses on re-authentication are limited per account. `core`

### Fixes
- A server set up quickly or after a node restart starts with its real start command, and a failed reinstall,
  setup or restart brings it back on its old software. `node`
- A storage move, backup or restore no longer races a reinstall or start of the same server: the second job is
  refused with a clear message. `node` `core`
- Core fixes: a BYON machine pairs even during a short Redis outage, a broken-off backup download shows as failed, restores
  survive a closed tab, ticket inboxes show every matching ticket, and real Modrinth packs import. `core`

## 2026.11.17.2

### Features
- Backups compress about a third faster. The file manager caches folder sizes for up to 30 s, so a folder a
  server writes into can show a slightly older size; uploads through the panel update it at once. `node`

### Breaking
- Nothing.

### Security
- Nodes prove their hostname to the gateway hub with the cluster secret, so a BYON node can no longer take over
  a platform host's link. `node`

### Fixes
- A storage path whose disk did not mount is skipped with a warning instead of running servers on an empty
  tree on the OS disk; a move of a server with two unkeyed copies is refused. `node`
- A backup restarted after a node update starts a fresh upload instead of failing on the earlier parts. `node` `core`
- Node fixes: a server moved back onto a node where it was once deleted starts, an install upload whose top
  folder clashes is refused, and an out-of-memory banner no longer depends on the node's clock. `node` `core`
- Warp leaders of a region whose subnet was saved with host bits register again, and a revoked warp key
  can no longer be re-added by a racing enrol. `core`

## 2026.11.17

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Crash-restart detection reads each console line once. A server flooding its console made the node re-read
  up to 5000 lines from Valkey on every failed ping. `node`

### Fixes
- A backup whose node restarted while Core completed its object-storage upload is kept and shows as
  successful; before, the redelivered run deleted the finished archive. `core`
- A console stop shortly after an in-game /restart, or after a /say that mentions a restart, keeps the
  server stopped instead of bringing it back. `node`
- Node fixes: reinstall and version move of one server exclude each other, setup survives a failed container
  create, free-space checks count per disk, and a server on an unmounted storage path is not reported deleted. `node`
- A copy that fails on the node right away no longer leaves a sub-server with mods in the panel. `core`

## 2026.11.16

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- The per-sub-server disk breakdown measures at most 64 valid sub-server folders, two at a time. A server
  with thousands of folders made the node start one `du` per folder. `node`

### Fixes
- A server in disk grace whose Valkey keys were lost (a Valkey restart, then a node restart) kept the grace
  ceiling as its limit; the node now restores the plan limit at boot. `node`
- A mod stuck in installing for more than 15 minutes no longer blocks a version move or switching it off. `core`
- Node fixes: a backup deleted during a server move no longer reappears on the target, saving through a
  symlink at the disk limit works, the installer's network helper is removed at boot, and a quota mount
  no longer covers a sibling path (`/mnt/data` and `/mnt/data2`). `node`

## 2026.11.15.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The gateway API's check-domain answers `unverified` for an own domain the key's owner has not
  verified yet. It said available, and the route create then refused it. `core`
- The per-key rate limit's 429 carries `code: rate_limited`, like every other API error. `core`
- The voice chat refusal for an own domain that points somewhere else names the address it found. `core`

## 2026.11.15.3

### Features
- Voice chat can announce a name on a user's own domain (for example `voice.play.example.com`) once its
  record points at the gateway and Check again confirms it; if it stops, Core switches a hosted server's
  voice mod back to the gateway's name and asks for a restart. `core`
- A managed-gateway customer can set such a name only once the provider Core runs this version, and
  follows the provider's switch back only on this version. Update the provider first. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.11.15.2

### Features
- Bedrock on an address on a user's own domain, once its DNS points at one of the gateway's regions (a CNAME
  to the address shown is enough). When it does not, the panel says which record to create. `core`
- Each own-domain Bedrock address shows whether its DNS still points at the gateway. Nothing is switched
  off when it stops. `core`
- A managed-gateway customer can add Bedrock on an own domain only once the provider Core runs this
  version. Update the provider first. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Giving an address Bedrock now checks that address's own region, not the server's first address. `core`

## 2026.11.15

### Features
- Voice chat works for a server whose only address is on its own domain: the voice mod is given our
  regional voice address, `voice.<region domain>`. Turning it on checks that the domain already points
  at one of our regions. `core` `panel`
- A managed-gateway customer can use own-domain voice only once the provider Core runs this version.
  Update the provider first. `core`
- `voice` is a reserved route name on platforms that never saved their own reserved list. If you saved
  one, add `voice` to it under Settings, Gateway. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.11.14.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A server moved to another node, or restarted after a crash, now starts with its current Bedrock
  (Floodgate) key. Before, it could keep an old key and refuse Bedrock players until the next manual restart. `node`

## 2026.11.14.2

### Features
- With the managed gateway, servers get voice chat and Bedrock (one Bedrock address per server) in the
  Routes & Domains dialog; restart the server after switching either on. Not on own domains yet. `core`
- With the managed gateway, the sidebar shows how many players are on each server, and its tooltip
  splits them into Java and Bedrock. `core`
- With your own gateway, the admin user dialog's "Managed gateway" tab shows a customer's players now
  and a daily peak for the last 30 days, sampled once a minute and therefore "at least". `core`

### Breaking
- Accounts with a managed gateway plan get voice chat and Bedrock through the gateway API whatever the
  global voice switch says, and Bedrock "Off" no longer pauses them; a per-user voice deny still refuses. `core`

### Security
- Nothing.

### Fixes
- Turning on voice chat or Bedrock for a route-only address while the database cannot be read now
  answers a server error to retry, instead of "not found" or "not allowed". `core`

## 2026.11.14

### Features
- Own domains on the managed gateway: a domain is proven with two TXT records at the same name, one for
  this platform and one for the gateway provider. The server's owner adds it under Routes & Domains. `core`
- The managed link deploy kit fills in the server network the node reports. Where a node cannot tell,
  the field stays editable as before. `core` `node`
- With your own gateway, the admin user dialog has a "Managed gateway" tab: one customer's links,
  addresses, own domains, traffic and keys, each part shown only to roles that may read it. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The routes dialog no longer shows a refused address as created, for example during maintenance, for
  the read-only demo account or a cross-origin request; it shows the reason. `core`
- The Gateway provider card's routing-mode warning now updates as soon as the routing mode is saved. `core`

## 2026.11.13.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- After a tenant's managed gateway plan ends, the hourly over-limit check counts their routes on their own
  domains against the custom-domain cap (warning, then the full cutoff after 72 hours); no other tenant. `core`
- A managed plan sync no longer deletes per-region traffic limits set by hand on that tenant. `core`

## 2026.11.13.2

### Features
- With the managed gateway a node can be replaced without losing its addresses or hitting the host
  limit: its link keeps working for 8 hours while you move its servers. `core` `panel`
- Settings > Gateway lists links the provider holds that this platform does not know, for example
  after a lost database, and can revoke them. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The managed gateway now gives addresses to servers created in the panel, and the settings say when
  the routing mode or the provider's real player IP setting stands in the way. `core` `panel`

## 2026.11.13

### Features
- Settings > Gateway can switch to the DYLARIS Managed Gateway: provider address, API key, connection
  test and the month's usage. Opt-in, and it needs a managed gateway plan, which is not on sale yet. `core`
- With the managed gateway each node runs one link from a deploy kit in the panel, and server addresses
  follow the server through create, move and delete. Voice, Bedrock and own domains are not available with it. `core`
- The gateway API adds `GET /api/external/gateway/account` and `/check-domain`, and lists each link
  kit's `region` and `caps`. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.11.12

### Features
- Data traffic notices now also go out by mail and start at 75 %, then 90 % and 100 %, once each per
  month. Needs mail configured; without it the panel notice still appears. `core`
- `GET /api/external/gateway/usage` says whether a month is `final` or an estimate `asOf` a time, and
  shows a managed plan's `pool` with the percent used. `core`

### Breaking
- `GET /api/external/usage` is now limited to 120 requests a minute per API key, like the other key
  routes. `core`

### Security
- Nothing.

### Fixes
- Traffic could be counted twice when Core stopped between saving usage and marking it counted, or
  when Redis lost its data. Both are now saved together in Postgres; no action needed. `core`

## 2026.11.11

### Features
- Server owners can set a monthly data budget under My infrastructure, shown where BYON or route-only
  is on. Past it, Beam 0.9.17+ asks the owner or an admin per transfer and refuses members; older apps are not stopped. `core`

### Breaking
- The traffic-limits admin API refuses a per-user edge row for all regions (`*`) with 400: the store
  owns that row for managed-gateway plans. Per-region user rows and relay rows work as before. `core`

### Security
- Built with Go 1.26.11, which fixes GO-2026-6859 in Go's net/http. `core` `node`

### Fixes
- Nothing.

## 2026.11.08.4

### Features
- The store can now set traffic allowances per account, for one region or all of them, and mark
  address and custom-domain caps as unlimited; nothing changes until the store sends them. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.11.08.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The link API serves route-only links from a 10 s cache and limits each link key to 300 calls a
  minute instead of one budget per IP, so many links behind one address no longer slow each other. `core`

## 2026.11.08.2

### Features
- A gateway API for route-only customers: link kits, routes, custom domains, regions and usage
  under `/api/external/gateway/*`, with keys that can be rolled. Do not roll keys or suspend
  routes until every Core replica runs this version. `core`
- Admins can suspend a single route-only route; it stays off the edges and nobody can re-create it
  until an admin lifts the suspension. `core`
- The custom-domain cap can be set per account, and public route targets through the API need
  an admin to enable them per account. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.11.08

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- A storage move no longer follows a link out of a server folder, which could copy the node's
  secret or another server's files into that server. `node`
- A BYON node no longer sends its hostname in its heartbeat, so it cannot claim the link mapping
  of a platform machine with the same name. `node`
- Beam file changes are recorded in the audit trail again; every Beam audit entry used to be
  dropped. `core`

### Fixes
- A move the target already finished is never pulled again over the moved server, and a server
  stopped while its node starts stays stopped. `node`
- `MC_RUN_AS=0` runs servers as root as documented, and sub-servers with a `+` in their name start
  once the Minecraft images are rebuilt. `node` `log-shipper`
- Over 100 further fixes from the second node audit pass: disk limits, backups and restores, moves,
  installers and mods, ports, stats and Beam. `node` `core`

## 2026.11.06

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Tenant code can no longer overwrite node-managed files in a server folder through backslash names,
  hard links or planted links over SFTP, Beam or the panel. `node`
- A Beam ticket is dated when the account was read, so a demotion, password reset or account
  deletion in that window revokes it. `core`
- Tab apps are capped per server and node, and their requests end when the browser leaves. `core` `node`

### Fixes
- A Kill or Stop now wins over a running Start, Restart, sub-server switch or crash restart, and a
  stop the node cannot complete is reported instead of shown as done. `node`
- Storage moves, restores, setups and version moves refuse to run against a server the node could
  not stop, and every writer holds a storage move off instead of losing its files. `node` `core`
- Over 250 further fixes from an audit of the node: quotas and disk limits, backups, cross-node
  moves, installers (Quilt packs, NeoForge 1.20.1), tab apps, ports and stats. `node` `core` `log-shipper`

## 2026.11.05

### Features
- Servers can now move between nodes on IP:Port too, by hand or with auto-move; before, both needed
  the gateway. A moved server takes the new node's address, keeps its port when that node's range has
  it free, and its managed domain follows. Proxy networks are not moved yet. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.11.04.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Without gateway routing, Admin no longer shows a Routes tab and the navbar no longer shows
  My infrastructure; both only led to empty pages. External nodes stay under Infrastructure
  and Settings, Nodes. `panel`

## 2026.11.04.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The DNS updater could not create the SRV record for a server on a non-default port with
  Cloudflare, which rejected it; the A record was written, the SRV was not. `core`

## 2026.11.04.2

### Features
- Backups yield to players: while anyone plays on a node, a backup uploads only what the uplink
  spares, and runs at full speed again when nobody is online. Set each node's upload speed
  under Settings, Nodes, or with NODE_UPLINK_MBIT; with neither, nothing changes. `node` `core` `panel`
- Every backup storage can have its own upload cap, and a speed test measures how fast a chosen
  node reaches it; customers get both for their own buckets. `node` `core` `panel`
- A node can pack a backup to its own disk first so the world saves again before the slow upload,
  and pacing gives way after 20 minutes of saving being off. `node` `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.11.04

### Features
- Servers in direct routing can have domains: a manual one you point yourself, or a managed one
  where Core writes the A and SRV records at your DNS provider. Off by default under
  Settings, Features; no new environment variables. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.11.03.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Installing or updating a plugin or mod no longer picks a build the server's Java cannot
  load; it takes the newest build that fits, or says which Java the build needs. `core` `panel`
- Invited users see only the power actions they hold, and the Content tab follows the
  view-mods permission instead of the configuration one. `core` `panel`
- The file editor and the file dialogs are real dialogs for keyboard and screen readers, and
  Escape no longer throws away unsaved edits. `panel`

## 2026.11.03.5

### Features
- Settings, Status counts cluster nodes and external nodes as two separate entries, each with
  its own online count. Customer machines stay out of it, as before. `core` `panel`
- The panel and the Beam app work down to 1024 px wide (Beam: 1024x576), so the window fits
  a screen corner. Below 1280 px the top bar shows icons without labels. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Dialogs no longer slide under the top bar or the sidebar in a narrow window, and a dialog
  taller than the window scrolls instead of losing its header. `panel`
- Checking the sub-server limit no longer makes the node add up every folder size on the
  server first, which was slow on servers with large worlds. `core` `node`

## 2026.11.03.4

### Features
- Beam app 0.9.15 checks for updates at start and every full hour and asks in a popup, and
  switches between saved panels from a button beside its settings button. `panel`
- The server audit log shows new entries as they are written, without a reload. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Console, CPU and memory graphs and live updates work in the Beam app: streams now go to Core
  directly, which allows the Beam origin on ticketed streams. `core` `panel`
- Beam app 0.9.15 keeps its web profile in one fixed folder, so a renamed download no longer
  signs the user out, and the panel asks Core before showing the login form. `panel`
- Favorites and Help left the module bar; their icons on the right remain. `panel`

## 2026.11.03.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Beam downloads survive a lost connection: Beam app 0.9.14 retries with a growing pause and
  starts the file over, and gives up only after 15 minutes without progress. `panel`
- A running Beam download can be cancelled from the download manager (Beam app 0.9.14). `panel`
- Beam app 0.9.14 opens a wider receive window on direct and LAN connections, worth about a
  quarter more download speed in a loopback measurement.

## 2026.11.03.2

### Features
- Downloads have a manager in the top bar: several at once, each with percent, speed and time
  left, and they keep running while you move to other pages. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Folder downloads over Beam were held near 40 MB/s even on a fast LAN: the node sent the zip in
  4 KB pieces. It now sends full chunks and stores already-compressed files as they are. `node`
- A folder download shows a real percentage; the bar used to sit at a third. `node` `panel`

## 2026.11.03

### Features
- Folder listings in the file browser cost the node about a third less CPU; folder sizes are
  still shown in full. `node`

### Breaking
- Nothing.

### Security
- The installer's closing firewall hint no longer tells you to open port 25500 when the panel
  runs behind TLS or a proxy: that port is plain HTTP. It now also lists SFTP on 25520.

### Fixes
- On ext4 hosts the node reads disk usage from the quota instead of falling back to a
  full directory scan. `node`
- What's New fetches the release notes from the repository's current address. `core`

## 2026.11.02.4

### Features
- A panel request needs far fewer database queries: settings and the module list are read from a one-second
  in-process snapshot and a request loads its user and server once. `/api/system/features` went from 12 to 2. `core`
- A setting or feature flag changed on one Core replica applies on the others within a second; it used to take up to
  a minute. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.11.02.3

### Features
- Core keeps a sized Postgres connection pool instead of opening a new session for most queries, which capped a
  replica near 80 requests per second. Tune it with `DB_MAX_OPEN_CONNS` and three siblings (see the README). `core`
- All live panel streams of one Core share a single Valkey connection; every open panel tab used to hold two. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The installer now reads the setup code on a Swarm install, so it can create the first administrator; it used to
  fail with "invalid setup code" and send you to /setup. The published installer carries the fix.
- The setup check on every API request asks whether any user exists instead of counting admins and users. `core`

## 2026.11.02.2

### Features
- API keys count like invited members: auditing turns on for the servers a key reaches, the log names it as
  "key: name (owner user)", each write is an entry, reads and refusals one per 10 minutes. `core` `panel`
- A new key can expire after 30, 90 or 365 days. `core` `panel`

### Breaking
- Nothing.

### Security
- Game servers no longer see the log-shipper's Redis login: the server process gets an environment without it and
  the shipper hides its own. The node also deletes oversized values on those keys. `node` `log-shipper`
- External and BYON nodes separate servers once they hold servers of more than one owner: other owners' servers and
  the LAN behind the machine are unreachable, the same owner's still talk. `NETPOLICY=off` on the node removes the rules. `node` `core`
- The cloud metadata address is blocked on the host and in every server before its code runs, and servers no longer
  reach the host behind their network, Postgres or the platform's ports over UDP. `node` `log-shipper`
- The operator's list of capabilities allowed on user keys now also covers power actions of keys minted earlier, and
  no key can hold a capability that manages keys, roles or members. `core`
- An anonymized account's API keys are revoked, and creating or revoking a key is in the identity log. `core`

### Fixes
- A disk limit shows as enforced only where the node proved it can set one (it needs `CAP_SYS_ADMIN`), and the
  storage card warns when a filesystem runs low on inodes. `node` `core` `panel`
- A runtime image must be one of the platform's Java images or sit under an allowed prefix at a name boundary;
  similar-looking names used to pass. `core`
- A server keeps its host port when its container is rebuilt after Redis lost the port list (a move to Swarm, a
  reinstall, a Redis restart). Servers used to swap ports, so players reached the wrong server. `node`
- A key name over 64 characters is refused with a message instead of a server error, and one account cannot have
  two live keys with the same name. `core`
- The per-IP limit counts only failed key attempts, so a valid key reaches its own rate from one host, and using a key
  counts as activity for the inactive-account cleanup. `core`
- `uninstall` says that the stack's Docker secrets are kept too, and `uninstall --purge` says when the machine is
  still in a Swarm. Download the installer again.

## 2026.11.02

### Features
- Backup schedules can run every n hours at fixed times (every 6h from 12:00 = 00:00, 06:00, 12:00, 18:00), daily
  or weekly at a time, or on a cron expression, in the job's own time zone, with the next runs previewed. `core` `panel`
- Real player IP explains what it is for and what the server's own software needs: the setting or mod (linked),
  the address ranges a mod must trust, and Auto versus Always. `panel`

### Breaking
- Nothing.

### Security
- The Core and node images now build the panel from the committed lockfile (`npm ci`) on base images pinned by
  digest, so a rebuild of the same commit gets the same dependencies.
- The installer's `diagnostics` report no longer contains the one-time setup code and is readable by root only.
  Download the installer again to get it.

### Fixes
- The installer moves a running single-machine install to Swarm (data and secrets kept) instead of failing half-way,
  and `update`, `diagnostics` and `uninstall` work on Swarm installs. Download the installer again.
- A scheduled task or backup that runs every hour or more often now also runs in the hour that repeats in autumn;
  fixed-time ones still run once. `core`
- A platform backup with no backup storage is refused with what to do instead of a server error, and a restored
  database no longer shows the run that wrote the bundle as running for six hours. `core`
- A template with Modrinth mods or plugins is refused on a node that reports no release, unless Core itself is an
  unstamped dev build. Such a node used to install the template without the jars and report success. `core`
- A scheduled task at a time the clocks skip (02:30 on the spring change) no longer misses that day, and one at a
  time that repeats in autumn no longer runs twice. `core`
- Saving a backup job shows why Core refused it instead of a generic failure. `panel`
- Creating a server through the API keeps the name you give it instead of a generated one. `core`
- Templates check software and versions on save with the install's rules: Purpur and unknown software are refused,
  `1.20.1-47.3.0` is Forge 47.3.0, NeoForge needs a NeoForge version. They used to fail only at install. `core` `panel`
- A template captured from a Forge, NeoForge or Fabric server pins the loader it runs, and the capture starts with
  logs, crash reports and the name cache unticked; Core warns when they are included. `core` `panel`
- Forge and NeoForge servers report online once they answer a status ping instead of while still loading, and no
  longer keep the installer's log in their folder. `node`

## 2026.11.01.6

### Features
- Extra ports work out of the box: a node without a range uses `25700-25799` (open it for TCP and UDP). A range
  you saved still wins. `core` `panel`
- Each node can set the address players use for its extra ports, which the voice chat preset writes instead of the
  public IP, and editing a UDP port can turn the voice preset on or off. `core` `panel`
- Settings > Users shows the storage targets a user connected themselves (bucket, prefix, what uses them, never
  the keys), and an admin can delete one that nothing uses. `core` `panel`

### Breaking
- Core refuses to start with an empty `REDIS_PASSWORD`. Set it to the password of the Redis admin user; a throwaway
  dev setup can set `REDIS_ALLOW_NO_PASSWORD=true` instead. `core`

### Security
- Creating the first administrator on a fresh install needs the one-time setup code Core prints to its log
  (`docker compose logs core | grep 'SETUP CODE'`). Before, whoever reached `/setup` first got it. `core` `panel`

### Fixes
- The template file browser marks Modrinth references and no longer offers to open, rename or copy them, which
  failed with an error before. `panel`

## 2026.11.01.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Storage on a plain http:// S3 endpoint (a LAN MinIO, for example) failed "Test", saving a server as a template and
  streamed uploads with "request stream is not seekable". Such uploads are now spooled first. `core`

## 2026.11.01.4

### Features
- Under the no-jars policy, jars in mods/ and plugins/ that Modrinth has byte for byte are kept in a template
  as links, never as copies; the node downloads them from Modrinth at install. `core` `node`
- Templates have "Add from Modrinth" to pick a mod or plugin version for the template's software. `core` `panel`
- A template with Modrinth links needs a node from this release; older nodes are refused with a message. `node`

### Breaking
- Nothing.

### Security
- Under no-jars, jars renamed to another extension are recognised by their content and refused. `core`

### Fixes
- Nothing.

## 2026.11.01.3

### Features
- Settings > Features has an "Own storage" switch (off, admins, everyone; default everyone) for users' own S3
  targets. Turned off, new backups and templates go to platform storage and existing data stays reachable. `core` `panel`
- `STORAGE_PRIVATE_ALLOW` lets users' own storage targets reach listed private addresses, e.g. a MinIO in your
  LAN as a /32. Never list the network Redis and Postgres run on; BYON nodes never get the list. `core` `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A self-hosted panel no longer shows texts meant for the DYLARIS service (subscriptions, plans, the BYON
  teaser), and users without admin rights no longer see its release notes. `DYLARIS_HOSTED` stays unset. `core` `panel`

## 2026.11.01.2

### Features
- Account > Storage: each user chooses where new backups and new templates go, Dylaris storage or one of
  their own S3 targets. Size and count limits do not apply on an own target. `core` `panel`
- Templates can be downloaded as a zip (also while the subscription is inactive) and folders upload in
  bundles of up to 200 files / 100 MB. `core` `panel`
- Settings > Features has a separate size cap per template for admins (default 2048 MB). `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Personal templates on Core storage are deleted when the backup retention after a suspension runs out
  (never during an admin hold, never on an own target); an hourly janitor removes orphaned template files. `core`

## 2026.11.01

### Features
- Templates: save a server or proxy (from a zip, from a running server, or empty), edit its files, share it by
  username and install it in setup. Turn it on under Settings > Features. `core` `panel`
- Limits per user and per template, a no-jars content policy (default) and a storage choice
  (Core storage or a storage connection) are set in the same place. `core` `panel`
- Proxy templates install only on a node from this release; older nodes are refused with a message. `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Files view selective download: unticking one entry under Select All keeps the others, a ticked
  folder shows its contents ticked, and selections over 200 paths are refused with a message. `panel`

## 2026.10.31.3

### Features
- A thin footer carries Mojang's "not an official Minecraft service" line; a panel connected to
  the store also links the operator's imprint, privacy policy and terms there. `core` `panel`
- Modrinth files are no longer copied into modpack storage: replace, matching uploads and imports
  keep a reference. Builds published on Modrinth install from Modrinth's own file. `core`

### Breaking
- Server setup refuses an install until the caller has accepted the Minecraft EULA once (409
  minecraft_eula_required); the panel asks, API clients send "acceptMinecraftEula": true. `core` `panel`
- The Library is gone: its files are deleted from Core storage on the first start, and setup no
  longer offers it. Templates will replace it. `core` `panel`
- Public build share links are gone (old links answer 410). The server ZIP is built on request for
  the owner and editors only; stored server packs are deleted on the first start. `core` `panel`

### Security
- The pack mirror serves only a build's .mrpack behind a signed URL that expires after 24 hours;
  unsigned mirror URLs stop working. `core`

### Fixes
- Nothing.

## 2026.10.31.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Beam desktop app: the file browser shows a native download's progress (it read 0 B until done),
  and Beam 0.9.12 sends the saved file's name. Toasts and the download card clear the launcher. `panel`

## 2026.10.31

### Features
- CPU pinning spreads servers over physical cores: auto gives each server both threads of its own
  core while free ones are left, and a manual pin offers the best free cores for its limit. `core` `panel`

### Breaking
- A manual CPU pin must hold exactly as many cores as the CPU limit, no longer "at least". Wider pins
  keep running; the next resources save asks for a matching pin. `core` `panel`

### Security
- Nothing.

### Fixes
- Beam desktop app: the file browser could not get the panel sign-in, because Core required the
  webview's host on a request Beam forwards with the panel's host. Core now checks the origin. `core`

## 2026.10.30.3

### Features
- Route-only addresses take Bedrock players too: the route list under My Infrastructure has the
  Java / Bedrock choice and a download for the address's own Floodgate key. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.29.2

### Features
- **Each route takes Java, Bedrock or both,** chosen in the routes dialog; the per-server Bedrock switch is
  gone. Update the gateway hub and edge too, they enforce the choice. `core` `panel`
- **Bedrock has its own switch under Settings, Features:** Off, Admins or Everyone. Off pauses every
  Bedrock route without forgetting it; taking Bedrock off a route always works. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.29

### Features
- Core, node and panel are ready for Bedrock players through the managed gateway: a per-server Floodgate key
  is written for you and players will add the route domain without a port. The switch appears in the routes
  dialog once a Bedrock entry runs in the server's region. `core` `node` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.28.10

### Features
- Modpack access follows the Modrinth team: members see a pack with the rights their team role
  gives them, each through their own token. New pack creates a draft Modrinth project. `core` `panel`
- A rejected token keeps packs read only for a day, with Renew token and Clear. `core` `panel`

### Breaking
- Panel modpack collaborators are removed; manage the team on modrinth.com. Modrinth tokens
  now also need PROJECT_READ and ORGANIZATION_READ, or packs turn read only. `core` `panel`

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.28.9

### Features
- Imported Modrinth packs stay current: new Modrinth versions are imported when the pack is
  opened and every 6 hours in the background. Import from Modrinth moved to the sidebar. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Importing a Modrinth pack created the pack but no builds: the pack was saved without its
  Modrinth project. `core`

## 2026.10.28.8

### Features
- **Import from Modrinth.** Your existing Modrinth modpacks appear in the panel; importing one
  turns every version into a read-only build you can copy into new builds. `core` `panel`
- Sync from Modrinth imports versions published since; projects can be hidden from the list. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.28.7

### Features
- **Modrinth page for each pack.** Edit name, summary, description, tags, links, license, icon
  and environment in the panel, see Modrinth's publishing checklist and submit for review. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Published versions get an environment (client and server by default). Modrinth blocked
  review while it was unknown, and an upload could not set it. `core`

## 2026.10.28.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Published modpack versions now appear in the Modrinth project's version list. They were
  uploaded unlisted, which Modrinth hides from that list even for the owner. `core`

## 2026.10.28.5

### Features
- Modpack content is a compact list: one row per entry with sides and actions beside
  the name, about twice as many entries per screen. Add content cards are shorter too. `panel`
- Empty packs, builds and config folders say what to do next; a read-only build says
  so once instead of showing disabled buttons, and Sharing hides while links are off. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Install put client-only mods such as Sodium on both sides, so they reached the server
  download. It now follows Modrinth's sides; dependencies stay on both. `core` `panel`
- New pack opens the new pack; dialog close buttons sit beside the title; Publish says
  it freezes the build; alerts and filters use the panel's own checkboxes and selects. `panel`

## 2026.10.28.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **The installer's uninstall removed every `mc_` container on the machine,** including
  game servers of another panel on a shared Docker host. It now removes only its own.

### Fixes
- Uninstall also removes the install's network again; it stayed behind before. Download
  the installer again to get the fix.

## 2026.10.28.3

### Features
- Modpack Add content loads the next page of Modrinth results as you scroll; Load more
  stays as a button. Inside a build, pack settings move to the pack overview. `panel`
- New build suggests the next version after a suffixed one (0.2.0-beta -> 0.2.1)
  instead of falling back to 0.1.0. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- On laptop-height windows the Add content list showed about two results; it now gets
  the height the pack toolbar used. Replace and Upgrade dialogs scroll again. `panel`
- A mod's only remaining Client/Server side no longer looks switched off. `panel`

## 2026.10.28.2

### Features
- **A focused modpack content editor.** Build navigation gives way to shared Server Content
  categories, compatible Install/Remove controls and paginated Modrinth results. `panel`
- Recommended and latest-release badges have distinct colors; the Delete build trigger
  is neutral and final deletion still requires confirmation. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- New Modrinth projects use the valid all-rights-reserved SPDX expression instead of `arr`.
  Toasts pause without resetting, run 35% shorter and fade after halfway. `core` `panel`

## 2026.10.28

### Features
- **Pack actions where they belong.** Recommendations, alerts, collaborators and New build
  share the pack header. Wider build navigation clearly highlights the selected view. `panel`
- **Favorites and guided help.** A personal library and safe example tours explain server
  creation, BYON, route-only, content, custom tabs and modpacks without live changes. `panel`

### Breaking
- Nothing.

### Security
- Deleting frozen or published builds requires the exact version name in the API and panel.
  Delete rights remain required; external Modrinth versions and installed files remain. `core` `panel`

### Fixes
- Published builds stay read-only and cannot be published again; failed frozen publications
  remain retryable. Narrow layouts open build details on demand to preserve editor space. `core` `panel`

## 2026.10.27.3

### Features
- **Fork and edit modpacks.** Copy builds into new or empty packs, edit configs in the shared
  file browser, and preview Minecraft/loader migrations in New build. `core` `panel`
- **Recommended build alerts.** Save favorite mods and check Minecraft availability daily;
  pack alerts follow Recommended or the latest release and notify once per Minecraft version. `core` `panel`
- **Copy feedback with one click.** Panel toasts stay longer, show a countdown outline and
  pause on hover. Published builds can open their exact version in Modrinth App. `panel`

### Breaking
- Nothing.

### Security
- Availability alerts, favorites and folder operations are scoped to the caller and pack
  permissions; alert delivery is deduplicated transactionally across Core replicas. `core`
- Forks require source read and target authoring rights. Uploaded objects and catalog
  records become independent; new packs inherit no source publication binding or grants. `core`

### Fixes
- Modrinth project creation sends required empty arrays and creates drafts as required by
  the upstream API. Resource availability checks do not require a mod-loader tag. `core`
- Creating a file uses the selected folder instead of the root; copying and renaming
  pack folders also preserve nested empty directories. `panel`
- Publishing a draft now submits Beta by default, matching the visible selection. `panel`

## 2026.10.27.2

### Features
- **More room for modpack authoring.** Wider build/details columns, a searchable sidebar
  with owned and invited packs, and expandable mod cards matching Server Content. `panel`
- **Choose Client and Server independently.** Filter and sort installed content by
  environment, inspect full project descriptions and open Modrinth in a new tab. `panel`
- **Download a client or server build directly.** Separate guides explain .mrpack import,
  panel installation and manual Windows/Linux loader setup. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The modpack sidebar now shares the Servers width/collapse control and aligns with
  navbar branding. Server exports retain pack read access and exclude client-only files. `core` `panel`

## 2026.10.27

### Features
- **Modpacks have their own workspace.** Browse packs and builds beside installed content,
  with project icons, search, build details and recent activity. `core` `panel`
- **Create builds on a dedicated page.** Choose compatible Minecraft/loader versions,
  start empty or copy a build without sharing mutable config records. `core` `panel`
- **Manage modpack access from Access.** Grant read, edit/publish and delete rights
  separately, for individual packs or all your packs. `core` `panel`

### Breaking
- Nothing.

### Security
- Modpack additions validate project/version compatibility; config uploads and exports
  reject unsafe paths and conflicting output files. `core`

### Fixes
- Folder-aware config/KubeJS uploads preserve relative paths and export environment sides.
  Partial build edits retain omitted settings, and deleting content requires delete access. `core` `panel`

## 2026.10.26.11

### Features
- **The installer can keep DYLARIS up to date by itself.** It asks for nightly automatic updates
  of Core and the node (Watchtower); there is now one installer download, always the newest.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.26.10

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Players reach servers in direct routing again on platform nodes.** The per-server network rules
  let only the node and the Link in; they now also let in the ports Docker publishes. `node`

## 2026.10.26.9

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Game servers no longer look names up in the host's DNS domain.** On a network whose domain
  answers every name, a failed lookup of the platform's Redis went to a stranger's address. `node`

### Fixes
- Nothing.

## 2026.10.26.8

### Features
- **Core runs on 64-bit ARM too**, so the whole platform installs on a Raspberry Pi 4/5 or an ARM
  server. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.26.7

### Features
- **An installer for Linux and Windows.** One script checks the machine, installs Docker if needed,
  asks a few questions and starts DYLARIS; see the README, section Installer. `core`
- **The panel over HTTPS without a reverse proxy.** `PANEL_TLS=self-signed` (or your own files) makes
  Core serve it on 25443 as well; 25500 stays as it is. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.26.6

### Features
- **The panel says when a machine cannot limit RAM.** A node on a host without memory control
  (Raspberry Pi OS by default) shows a warning with the one-line fix. `node` `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.26.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A server on a host without memory control restarts again.** On Raspberry Pi OS (no memory
  cgroup) a restart started Java with no heap and the server crash-looped. The node now warns. `node`

## 2026.10.26.4

### Features
- **Nodes run on 64-bit ARM.** The node and the game images are published for arm64 under the
  same tags, so a Raspberry Pi 4/5 or an ARM server works with the same compose file. `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Accounts that bought nothing are no longer metered.** Admins and hand-made accounts read
  as 0 GB included: "90 % used" at 0 bytes, and beam slowed at the first byte. `core`

## 2026.10.26.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Velocity proxies start with their backends.** The backend address shown on a proxy is now
  `mc-<uuid>`; Velocity refused the old `mc_<uuid>` and would not start. Restart a backend once. `node` `core` `panel`
- **A Velocity proxy with real player IP no longer waits 5 minutes on "starting".** The node's
  status check sent a header Velocity drops. `node`

## 2026.10.26.2

### Features
- **An own domain can be removed again** from Your own domains, once no route uses it. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.26

### Features
- **Add an own domain without a route.** "Your own domains" takes a domain, shows its TXT record
  and checks it on request (at most every 5 minutes); routes on it work once it is proven. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Reserved labels no longer refuse an own domain.** `play.` or `mc.` on a customer's proven
  domain impersonates nobody; the list still guards the hoster domains. `core`

## 2026.10.25.10

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A route-only link can learn the exact targets of its routes** (`GET /api/warp/link/targets`), so
  an updated link dials only those host:port pairs. `core`

### Fixes
- Nothing.

## 2026.10.25.9

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Signing out survives a Redis restart.** The sign-out list is kept in Postgres too; before, a
  restart of the unpersisted Redis brought every signed-out session back. `core`
- **A custom domain is proven before its route goes live.** It used to be routed at once with four
  hours to add the TXT record, so a CNAME left pointing at us served whoever claimed it. `core` `panel`
- **A server's network rules apply right after it starts,** not at the next 15 s round, so a
  new server no longer runs unfiltered for those seconds. `node`

### Fixes
- Nothing.

## 2026.10.25.8

### Features
- Nothing.

### Breaking
- **Beam tickets have a key of their own, `BEAM_JWT_SECRET`.** Give the same new value to Core, the
  gateway beam relay and cluster nodes; unset falls back to `JWT_SECRET` with a warning. `core`

### Security
- **A token signed with the session key alone is no longer a session.** Core demands the password
  fingerprint and an expiry every login issues; before, a key holder could sign in as any admin. `core`

### Fixes
- Nothing.

## 2026.10.25.7

### Features
- **Voice chat on route-only addresses.** A route gets a voice port from the same per-region pool
  as servers; the customer's link fetches it from Core and carries the UDP. `core` `panel`
- **Edge MOTD "Auto, without host status".** Like Auto, but an unreachable host shows a neutral
  "Server Offline" instead of "Node Offline". Needs the 2026.10.25 edge. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.25.6

### Features
- **Real player IP has an Auto mode, the new default.** The player's address is forwarded once the
  server's own status ping shows it expects it: install any PROXY protocol plugin or mod, restart. `core` `node` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A server in Auto is never locked out:** forwarding stays off until the server shows it can
  read the header, and an install that cannot read it no longer needs the switch off first. `core` `node`

## 2026.10.25.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **The health page flags an edge that runs no voice relay** while servers have voice on. It
  counted relays per region, so one dead relay of two still read as healthy. `core`
- **A server that starts without its voice mod gives its voice port back,** instead of holding
  it for good; turning voice on again takes a new port. `core`
- **A mod switch can no longer get stuck** when saving fails after the jar moved: the jar is put
  back, so the next try works. `core`

## 2026.10.25.3

### Features
- **The extra ports overview shows each server's network traffic,** since its start and right now,
  so a server moving far more than its players explain stands out. `core` `node` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.25.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Members with the network write right can manage a server's extra ports** in the panel, not only
  its owner and administrators. `core` `panel`
- **The panel's fonts ship with it** instead of being fetched from Google Fonts when the image is
  built. `panel`

## 2026.10.25

### Features
- **Extra ports per server in direct routing.** Users add named TCP or UDP ports (voice chat, a map's
  web view) from a range you set; you control who may, and how many, under Settings, Extra ports. `core` `node` `panel`
- **Voice chat without the gateway.** The voice preset publishes Simple Voice Chat or Plasmo Voice on
  an extra UDP port and writes the mod's address for you. `core` `node` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Backup retention counts days on the UTC calendar.** With a TZ set, a day of a daylight saving
  change was 23 or 25 hours long. `core`

## 2026.10.24.2

### Features
- **Modpacks can be shared.** An owner invites users to all or chosen packs with create, edit and
  delete rights; they publish through the owner's token, and every change lands in an activity log. `core` `panel`
- **Player and data traffic have separate overage switches.** Without data overage, beam and custom
  tabs slow to a set speed (Settings, Limits, default 50 Mbit/s) at 100 % until the month resets. `core` `node` `panel`
- **Custom tabs get their own sidebar** with search, an admin view and links that survive a reload,
  and a map tab offers "Render whole map". `panel`

### Breaking
- **Custom tab traffic now counts as data traffic** against the tenant's data allowance. `core`
- **A CPU pin must hold at least as many cores as the CPU limit.** A smaller pin is refused with an
  explanation; servers already running are not changed. `core` `panel`

### Security
- Nothing.

### Fixes
- **The rebalancer no longer moves a Real player IP server onto a link that cannot carry the
  address.** `core`
- **The server header shows loader and version,** and route addresses explain the copy on hover. `panel`

## 2026.10.24

### Features
- **Time zones per account and per server.** The panel shows times in the account's zone and 12- or
  24-hour clock; a server runs in its own zone or its owner's, its console from the next start. `core` `node` `panel`
- **Scheduled tasks run in a time zone of their own,** daylight saving included. New tasks start in
  the server's zone; tasks created before keep UTC. `core` `panel`
- **Mods and plugins can be switched off without removing them.** The jar moves to `.disabled/`
  and back, effective at the next restart. `core` `panel`

### Breaking
- **The first panel load sets an account's zone to its browser's,** and servers that inherit it run
  in that zone from their next start. Set UTC under Account, Time & date to keep the old clock. `core` `node` `panel`

### Security
- **The node writes its own files in a server's directory through os.Root,** so a link planted
  there by code in the container cannot carry the write out of it. `node`
- **File names from an imported archive are checked** before they reach node file operations. `core`

### Fixes
- **Traffic billing writes a tick whole or not at all.** A failed region write used to lose those
  bytes from overage while the total landed; the tick is now retried. `core`
- **Real player IP can no longer lock players out on a version update or a move.** Either is refused
  when the target cannot expect the header; an unconfirmed default switches back off. `core`
- **The mod config editor no longer saves one file's text into the next one opened,** and Update
  all leaves paused or switched-off dependencies alone. `panel`
- **Loading fades in from placeholders,** route addresses copy on click, Start counts down after a
  power action, and scheduled restarts show "restarting". `core` `node` `panel`

## 2026.10.23.7

### Features
- **The status page shows voice chat per region,** amber from 80% of a region's port pool and red
  when servers hold voice ports where no relay runs. `core`

### Breaking
- **NODE_ID is no longer read.** A node is named after its enroll token's label, or its hostname
  (NODE_HOSTNAME); an old file that still sets NODE_ID keeps working. `core` `node` `panel`

### Security
- Nothing.

### Fixes
- **The daily platform backup includes the statistics database again.** Its dump failed on
  pg_subscription through PgBouncer since 2026-10-17; dumps now skip subscriptions. `core`
- **A failed pg_dump logs its reason,** not only the tail of the query it ran. `core`

## 2026.10.23.6

### Features
- **Web map presets for custom tabs.** A proxied tab fills in squaremap, BlueMap, Pl3xMap or
  Dynmap with its default port; the map itself is installed from the Content tab. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.23.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Turning voice back on right after it was revoked keeps it working.** A slow node's late
  config write-back no longer switches the mod off again, and the relay gets the current row. `core`
- **The beta config editor no longer lists hidden folders,** such as Paper's own remapping cache
  under plugins/.paper-remapped. `panel`

## 2026.10.23.4

### Features
- **Mods can be paused for updates.** Update all skips a paused mod and names it in its confirm; a
  rollback now asks first and shows both version numbers. `core` `panel`
- **Gateway-routed servers show a player count in the sidebar,** counted at the edges rather than
  asked from the server. Needs an edge from gateway fab5e58 or later. `core` `panel`
- **Per-core CPU for pinned servers.** Members see it while no other server can use their cores,
  admins always, with shared cores marked. `core` `node` `panel`
- **Beta config editor for mods and plugins** under Configuration, offered to nobody, admins or
  everyone from Settings, Features. It uses the file manager's permissions. `core` `panel`

### Breaking
- **Roll back all is removed from the Content tab.** It moved every mod to its previous build,
  including mods the last Update all never touched. `panel`

### Security
- Nothing.

### Fixes
- **The sidebar separates your servers, invitations and admin access.** Admin mode frames servers
  you reach only as an admin; servers an admin was invited to are listed as invitations. `core` `panel`
- **Mod icons show on Installed, and Modrinth category icons render again.** Search fields no
  longer type over their magnifier icon. `panel`
- **CPU no longer reads above 100%,** and the memory tooltip lists Container above JVM heap, as
  the chart does. `node` `panel`

## 2026.10.23.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Updating a mod installs the dependencies its new build needs.** The row Update only warned, and
  Update all skipped such mods; both now plan the update and install what is missing first. `panel`
- **An installed build that does not fit the server no longer counts as a satisfied dependency.**
  A Forge jar on a NeoForge server is replaced by a fitting build when a mod needs it. `core`

## 2026.10.23.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **The status no longer steps backwards on a restart.** Core wrote "starting" and the node then
  reported "restarting", so the panel showed starting, restarting, starting, online. `core`
- **A restore, reinstall or move no longer flips between its own status and "stopping".** The stop
  inside it now leaves the operation's status alone. `node`

## 2026.10.23

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A region that stayed quiet for 30 days while another kept moving no longer counts its traffic
  twice.** Its per-region marker expired and the next tick re-added its lifetime bytes. `core`

## 2026.10.22.2

### Features
- Nothing.

### Breaking
- **Voice relay protocol v2.** Nodes and the voice relay now name a server by a hash of its id; a
  2026.10.22 node cannot carry voice, so Core asks for 2026.10.22.2 before it turns voice on. `core` `node`

### Security
- Nothing.

### Fixes
- **Voice chat finds Plasmo Voice on Fabric, Forge and NeoForge.** Core looked for its config in the
  wrong folder and answered "install the mod"; the Paper plugin was not affected. `core`

## 2026.10.22

### Features
- **Groundwork for voice chat (Simple Voice Chat, Plasmo Voice).** Core, panel and node carry the voice
  relay integration; it stays hidden until the voice relay is deployed and you enable it. `core` `node`
- **Infrastructure has a Voice tab and Settings a "Voice chat access" section** (allow or deny per role,
  user or server); player traffic pools show their voice share once voice runs. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.21.2

### Features
- **New servers pass the real player IP by default.** With real player IP enabled, a first setup of Paper 1.19+,
  Velocity, Waterfall or BungeeCord with a domain in gateway routing configures it and turns it on. `core` `node` `panel`

### Breaking
- **A server passing the real player IP refuses what would lock players out:** installing software that cannot
  take it, switching to a sub-server not set up for it, and linking it to a proxy answer 409. `core`

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.20

### Features
- **Servers read Starting until they answer.** A started server stays Starting until it answers a status
  ping; with `enable-status=false`, or after 5 minutes without an answer, it counts as online. `node`
- **Delete moved into the power menu.** The red header button is now the last entry under "...", also on
  a stopped server; the confirmation and its 5 s countdown are unchanged. `panel`
- **Routes come first in the connection row:** a globe button with the route count, or "Add route" when
  there is none. The row no longer pulses. `panel`

### Breaking
- **Power requests during a transition are refused.** Start, stop and restart answer 409 while a server is
  starting, stopping or restarting, and 429 within 3 s of the last one. Force kill is never refused. `core`

### Security
- **Built with Go 1.26.10.** It fixes GO-2026-6809 (crypto/x509 trusted compromised intermediate
  certificates), which Core reaches when it downloads over HTTPS. `core` `node`

### Fixes
- **A move no longer copies a server that is starting.** Moves and rebalancing stop a starting or
  restarting server first, and a manual move or a sub-server copy waits while one is between states. `core`
- **The console shows every line.** Repeated lines are no longer folded into one row with a count. `panel`
- **Live streams no longer die after five minutes.** They now rotate before their ticket expires and
  reconnect within a second. `core`
- **No more doubled power actions.** Start, Stop and Restart stay locked for 5 s after an action
  finishes. `panel`

## 2026.10.19.5

### Features
- **Content tab filters by what players need.** "Server only" shows mods players do not need, "Client +
  Server" mods they must install too; every mod carries that tag, and client-only mods are hidden. `core` `panel`
- **Modpack builder gets modrinth.com's Client / Server filter** and environment tags on results. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.19.4

### Features
- **Mods install their required dependencies.** The Content tab lists what else gets installed, for the
  server's loader and exact Minecraft version, and installs it first. `core` `panel`
- **Environment filter like modrinth.com.** Client and Server toggles replace All/Server/Client, and
  every result shows where it runs. `core` `panel`
- **Wrong builds are marked.** The installed list flags a Forge build on a NeoForge server or a build for
  another Minecraft version, with a button to swap it to the matching one. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Mods install the build for the server's exact Minecraft version.** Servers stored only the line
  (1.21 for 1.21.1) or, for NeoForge, nothing, so installs picked other versions; existing rows are corrected. `core` `panel`
- **Core refuses a mod build that does not fit the server's loader or Minecraft version** instead of
  installing it. Plugins accept builds of the same Minecraft line. `core`
- **Switching loaders recommends clearing mods, and a cleared mods folder clears the list too;** a
  failed Modrinth search shows an error instead of "No projects match". `core` `panel`

## 2026.10.19.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Switching a server to NeoForge no longer keeps starting Forge.** A Forge or NeoForge install now
  clears the old loader's start files first, so the newly installed loader is the one that runs. `node`

## 2026.10.19.2

### Features
- The Content tab can filter mods by where they run: Server shows mods players do not need, Client
  shows mods players must install too. Works in Browse and on the installed list. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.19

### Features
- Servers behind the gateway can receive the real player IP (PROXY protocol), opt-in per server and per
  route-only route. Off until you enable it under Features and the gateway's splice is updated. `core` `panel` `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.17.5

### Features
- The Content tab now treats Technic and uploaded server packs as modpacks too: it shows the modpack
  banner and the same warnings as for Modrinth packs. `core` `panel`
- Removing a mod that ships with the modpack now asks first. `panel`
- Updating or rolling back a mod that players need on their own client now says so before it runs. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.17.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Stopping a server no longer shows it as online again for a few seconds before it is stopped. A
  restart right after the server started no longer logs a failed save-all. `node`
- The NeoForge version list no longer puts betas and alphas first, and names Minecraft 26.x builds
  26.x instead of "1.26". Release candidates sort below their release everywhere. `core` `panel`
- A node started without NODE_ID inside Swarm is named after its machine, not its container id. `node`

## 2026.10.17.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A region with two warp leaders no longer makes External and BYON nodes reconnect every few seconds.
  Each node now sits on one leader and moves to another within about two minutes if it dies. `core`

## 2026.10.17.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Moving a server to another node now asks for confirmation first, naming the source and target node.
  The picker lists nodes by name, kind and region instead of their id. `panel`
- The move dialog shows which node the server is on and, during a move, from where to where. `panel`

## 2026.10.17

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Moving a server between nodes on different networks works with a default backup storage set up as
  a storage connection. Before, it failed with "requires an S3/R2 backup storage". `core`

## 2026.10.16.3

### Features
- **Velocity, Waterfall and BungeeCord now install directly from Setup** on a server created as a
  proxy. Before, the proxy jar had to be brought in by hand. A node older than this release refuses it. `core` `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Paper, Velocity and Waterfall downloads are checked against the sha256 PaperMC publishes. A mismatch
  fails the install and keeps the previous jar instead of starting a broken one. `node`
- BungeeCord and Waterfall now stop cleanly instead of running until Docker kills them, and a backup
  of a running proxy no longer waits three minutes for a world save that never comes. `node`
- A custom domain is now blocked after five missed 4-hour verification windows instead of two. `core`

## 2026.10.16.2

### Features
- **Turning on metered traffic or backup billing now shows its price and asks to confirm** the exact
  sentence the store records. Without a readable price it cannot be turned on. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A per-user backup quota set by an administrator is no longer billed as bookable storage. `core`
- `GET /api/store/usage` takes `period=YYYY-MM`, so the store can bill the end of a month. Update Core
  before the store. `core`

## 2026.10.16

### Features
- **RAM, CPU and storage now have a slider under the field** when creating a server and in Edit
  Resources: 512 MB, one core and 10 GB steps, ending in unlimited. The field still takes any value. `panel`
- **Server memory now shows the JVM heap against its maximum,** with the whole process against the
  container limit beside it and an explanation of both. Before, it showed only the process figure. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The console's stats bar no longer breaks when a server's disk passes 80 % of its limit. `panel`

## 2026.10.15.4

### Features
- **Per-user node, link and address limits are now your ceiling over what the tenant bought.** A
  renewal no longer overwrites them, and clearing one no longer takes a paying tenant's access. `core` `panel`
- A ceiling never gives access to a tenant who bought nothing; that is what a grant is for. Without a
  store, existing per-user limits move into this layer when Core starts. `core`

### Breaking
- `PATCH /api/admin/users/{id}/limit-overrides`: `maxNodes` and `maxLinks` set to null now follow the
  purchase; send `"unlimited"` for no ceiling. `core`

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.15.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **The store's calls to Core are no longer rate-limited with the login routes.** They all come
  from one address, so anyone with a store account could starve activations and suspensions. `core`

### Fixes
- An operator hold no longer deletes the tenant's backups after the retention window; nothing is
  deleted while a hold lasts. `core`
- Payment links in the panel banner and billing emails pointed at a page that does not exist; they
  now open the store page, unless `billing.payment_url` is set. `core`
- SFTP access is removed for a tenant cut off for holding more than they bought, as every other
  write path already was; the billing emails now say how long backups are kept. `core`

## 2026.10.15.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Reset pairing, Roll key and deleting a node now cut its live connection** within 15 seconds.
  Before, Core kept sending that node commands until it reconnected on its own. `core`

### Fixes
- Nothing.

## 2026.10.15

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A node no longer drops out of reach for commands and file access after it re-applies its Redis
  login (for example after Redis lost its ACL file); it used to stay unreachable until it reconnected. `core`

## 2026.10.14.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The deploy files for customer nodes and route-only links now cap each container's own log at
  30 MB; before, Docker kept every line. `panel`

## 2026.10.14.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Stop and kill no longer wait behind long backups, installs or restores** on a busy node; a
  start queued before a stop that already ran no longer brings the server back up. `node`
- After a node restart, commands it had already read are picked up in full instead of the oldest
  sixteen first, so a stop among them no longer waits for a backup to finish. `node`

## 2026.10.14.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A node whose clock is off no longer shows as offline**: heartbeats follow Redis's time once the
  machine's clock is more than ten seconds off, and the node log says to set up NTP. `node`
- **Power actions queued while a node was away no longer replay against what you want now**: a start
  or stop that contradicts the server's current state is dropped when the node returns. `core` `node`

## 2026.10.14.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A node no longer stops taking commands for good** when Redis was briefly away while it started,
  and no longer piles up connections to a Core that hangs while signing it in. `node`
- **A node update no longer leaves half-finished work on disk**: interrupted installs, copies,
  uploads, migrations and node-local backups are removed at the next start. `node`
- Old server runtime images and leftover installer containers are removed, container logs are
  size-capped, and disk measuring no longer stacks up on slow disks. `node`

## 2026.10.14.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A Minecraft server now starts while the console service is unreachable**; its console output
  arrives once the service is back. A server gets this when its container is next recreated. `log-shipper`
- A server stopped in game no longer comes back because a player wrote "restart" in chat or it had
  crashed shortly before, and a /restart during a log spam is no longer missed. `node`

## 2026.10.14.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Opening a server's overview or console no longer stutters** while its recent statistics load,
  and live charts pause in background tabs. `core` `panel`
- A server changing state no longer makes every open panel tab reload the server list when
  nothing in it changed. `panel`

## 2026.10.14

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **One account can hold at most 8 open consoles, 8 stats views and 16 panel tabs per Core.**
  Open consoles could exhaust Core's Redis connections and stall power actions for everyone. `core`

### Fixes
- **A log spam during a Redis outage no longer freezes the Minecraft server.** Console lines are
  buffered, and a server picks this up when its container is next recreated. `log-shipper`
- The last lines a crashing server printed are no longer lost, and one console line is capped
  at 64 KB instead of 1 MB. `log-shipper`
- A download cancelled in the browser stops the transfer from the node instead of finishing
  it in the background. `core`

## 2026.10.13.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **The console no longer freezes the browser when a server spams its log.** New lines are drawn
  in batches, and a repeated message shows once with a count instead of filling the view. `core` `panel`
- While you are scrolled up, new lines wait behind the "new lines" button instead of growing the
  console without limit. `panel`

## 2026.10.13.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A platform restore refuses the database Core is running on**, and the statistics database it
  writes to; with overwrite it replaced the live platform with the snapshot. `core`
- **Backup download links last five minutes** instead of an hour. `core`

### Fixes
- **A platform backup or restore started by hand keeps going when the browser tab closes**, and a
  scheduled and a manual run of one job no longer run at the same time. `core`
- **Editing a backup schedule no longer pushes its next run back**, unless the schedule itself
  changed; lifecycle rules of two storages on one bucket no longer remove each other. `core`
- A restore waits for a backup of the same server to finish, and a restore whose node just came
  back is not marked failed while it is still about to run. `core` `node`

## 2026.10.13.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A backup waits until the server confirms its world is saved** instead of a fixed five seconds,
  which a large modded world can take longer than; an archive could hold half-written regions. `node`
- **Deleting a schedule or server cancels a backup upload still in progress**, a platform backup
  left running by a Core restart is closed after six hours, and a storage in use can no longer be
  moved to another bucket or prefix. `core`
- **Restores wait while the node installs or updates the server**, share the disk with other
  writes, and node-local backups no longer fill a node's disk. `core` `node`

## 2026.10.13.4

### Features
- Nothing.

### Breaking
- **Update Core before the nodes**: a node on this release starts a server after a setup or
  reinstall only when Core says to run it, and a Core before it does not say so for a reinstall. `core` `node`

### Security
- **An owner cut off while an install runs no longer gets the server booted** at the end of it, and
  a scheduled restart now respects the over-limit cut-off too. `core` `node`

### Fixes
- **SFTP and Beam are read-only while a server is being moved**; a file written during a move was
  lost with the source copy. `core`
- A finished setup or reinstall shows "starting" instead of "stopped" for the server it just
  started. `node`

## 2026.10.13.3

### Features
- **The storage path chosen in the create wizard is used**; it was ignored and the node always
  picked one itself. `core` `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Deleting an account whose node still runs other people's servers is refused up front**; it
  used to take that node off the network first and then report that nothing was deleted. `core`
- **A failed install puts the server back on its previous sub-server and loader**, and a setup,
  reinstall or create that never reached the node no longer leaves a half-made server. `core`
- **A move that fails no longer leaves a full copy on the target node**, and file edits wait while
  a server is being moved instead of being lost. `core` `node`
- Re-installing a sub-server at the sub-server limit works again, and deleting the active
  sub-server shows the server as not set up instead of offering a Start that cannot work. `core` `node`

## 2026.10.13.2

### Features
- **"stop" in the console or in game now stops the server** instead of restarting it, and no
  longer counts towards the crash-loop limit; Start brings it back. `node` `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Setup, reinstall, switching, copies and deletes wait while a server is being moved,
  installed or restored**, and a move waits for those too; running them together could leave a
  half-moved world or a copy on the other node. `core`
- **Power actions for one server run one after another on the node**, and changing RAM, JVM flags
  or the sub-server saves the world first instead of stopping it after 15 seconds. `node`
- **Switching sub-server after a crash loop no longer leaves the server flickering** between online
  and offline with Stop refused. `node` `core`

## 2026.10.13

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Signing out also ends that session's live views and dashboard tabs**: their tickets used to
  keep a console or stats stream running after the sign-out. `core`

### Fixes
- **Identifying a modpack's jars asks Modrinth once per folder** instead of once per jar, so a large
  pack no longer uses up the shared Modrinth budget. `core`
- **Beam reports a folder that does not exist** instead of showing it as empty, like the panel's
  file manager does. `node`
- The node's "Show setup values" help no longer mentions a link token; the values hold no secret. `panel`

## 2026.10.12.3

### Features
- **The panel keeps you signed in for 30 days after your last visit** (at most 90 days after you
  typed your password), instead of signing everyone out once a day. `core`

### Breaking
- Nothing.

### Security
- **Signing out ends that session on the server too**, so a copied cookie stops working with it.
  Sign out everywhere and a password change still end every session at once. `core`

### Fixes
- **A tab whose session ended goes to the login page by itself**, including idle tabs, live views
  and the other open tabs, instead of sitting there failing every click. `panel`
- **A Core restart no longer sends open tabs to the login page or the setup wizard**; a moment of
  502 or a database error is shown as unreachable instead. `core` `panel`

## 2026.10.12.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Mods identified from their jar show the mod's name and link**, not the version name; ones
  identified earlier heal the next time the mod list loads. `core`
- **"Run now" on a backup no longer moves its schedule**, and a scheduled platform backup no longer
  drifts later by its own run time each day. `core`
- **Addresses ending in a dot are accepted and stored without it**; names with empty labels or
  hyphens at a label's edge are refused, and an admin's route belongs to the server's owner. `core` `panel`
- The members API answers an empty list instead of null for a server without members. `core`

## 2026.10.12

### Features
- **External nodes are managed in one place, Settings -> Nodes -> External nodes:** add a machine,
  show its deploy file, or get a new key with the file filled in. `panel` `core`
- **A new key moves the Link over without disconnecting anyone.** Redeploy warp and the node only;
  the node starts the new Link on the new key before the old one stops (needs LINK_AUTO_UPDATE on). `node` `core` `panel`
- **Node cards show the LAN address**, with Docker networks and tunnels behind "Show all"; the node
  reports which interface each address is on. `node` `core` `panel`

### Breaking
- Nothing.

### Security
- **A rolled overlay or link key keeps working for one more hour**, so a restart before the redeploy
  does not take the machine offline. Revoke still cuts it off at once. `core`

### Fixes
- Nothing.

## 2026.10.11.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **File names with spaces, '+' or accents can be created, renamed and uploaded in the file manager.**
  Before, they were refused or quietly rewritten; renaming to one needs the node on this release. `panel` `core` `node`
- **Opening a folder that does not exist shows an error** instead of an empty folder, and files sort
  by number (world2 before world10). `panel` `node`
- **A node whose region was already set before 2026.10.11.6 now gets its region created too**, and a
  customer node reporting an unknown region is logged once instead of every five seconds. `core`

## 2026.10.11.6

### Features
- **Regions are no longer something you manage in the panel.** A node's region comes from its own
  `NODE_REGION`, created on first report by your own nodes; badges and region filters are gone. `core` `panel`

### Breaking
- **Per-user region access and the Regions settings page are removed**, together with
  `/api/admin/regions`, `/api/admin/users/{id}/regions` and `/api/me/regions`. `core` `panel`

### Security
- Nothing.

### Fixes
- **Creating a server without choosing a node places it automatically** on any eligible node; before,
  that only worked when a region or tag was picked. `core` `panel`

## 2026.10.11.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Creating, editing and deleting staff and server roles is now in the identity log**, with the role's
  capabilities before and after. Assigning a role was logged already, changing what it grants was not. `core` `panel`

### Fixes
- **The "players" and "backups" keys of the server members API now grant those tabs in full**, backups
  including delete and restore. They used to grant nothing; only a holder of the full set may hand them on. `core`

## 2026.10.11.4

### Features
- **The console shows whether it is live**: Live, Reconnecting or Disconnected with a Reconnect button,
  and after a dropped connection it fills in the lines it missed. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **"Update all" on the Content tab no longer risks breaking a modpack**: it keeps releases on releases,
  skips updates whose required mods are missing, stays on the server's own loader and Minecraft version,
  and asks for confirmation with the list of skipped mods. It now checks hundreds of mods in a handful of
  requests instead of running into the rate limit. `core` `panel`

## 2026.10.11.3

### Features
- **Infrastructure > Statistics is one screen**: headline numbers sit on their charts, a fleet row counts
  platform, External and BYON nodes plus BYON and route-only customers, and live players list their servers. `core` `panel`
- **Backups show every kept run** with count, total size, last and next run, and say when a scheduled run
  was skipped and why. `core` `panel`
- **The server's memory chart shows container memory and Java heap together**, live and in history, and
  history leaves gaps where the server was offline. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Disk capacity counts what servers have not written yet**: it read the whole filesystem's use, so a node
  looked up to ~60 GB freer than it was and placement could promise space twice. `core`
- **A skipped scheduled backup no longer shows as "last run"**, and schedules no longer drift a minute per run. `core`
- **Small display fixes**: admin server list showed every disk limit as "0 MB", a stopped server showed
  old live values, the console CPU bar was divided twice, the network-policy warning never cleared and CPU %
  went wrong after a live CPU change. `core` `panel` `node`

## 2026.10.11.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Statistics show only numbers that mean what they say**: the "Gateway connections" and handover cards
  are gone (they counted health checks, scanners and refused connections), and Beam shows only relay
  connections that reached a node (3 instead of 413 over 30 days). `core`

## 2026.10.11

### Features
- **Live "Players online now" in Infrastructure > Statistics**, refreshed every 5 seconds from what each
  Minecraft server itself reports. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Player numbers are real players now**: peak and the players graph count what each server reports
  (they counted gateway streams incl. server-list pings, so 7 instead of 5). Proxies are not counted
  twice. `core` `panel`
- **A server that stops answering pings reports 0 players** after three failed pings instead of its last
  count forever. `node`
- **"Player sessions carried" is now "Gateway connections"**: it counts every TCP connection incl. the
  gateway's own health checks, which is why it read 519.8k. `core` `panel`
- **Statistics no longer fail intermittently with "bind message supplies 4 parameters"** when the metrics
  database sits behind a transaction pooler. `core`

## 2026.10.10.9

### Features
- **spark can use its precise async profiler**: the Minecraft runtime images (Java 8, 17, 21, 25) now ship
  libstdc++. A server picks it up when its container is next recreated, not on a plain restart. `log-shipper`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.10.8

### Features
- **Proxied custom tabs (e.g. a BlueMap map) load much faster**: compressed responses now pass through
  unchanged (a map tile 46 KB instead of 820 KB) and the browser may keep them for up to five minutes,
  the lifetime of a tab ticket, so revoking access still takes effect as fast as before. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.10.7

### Features
- **Player actions are greyed out for members without Manage players**, with the reason on hover, instead of
  failing with a permission error after the click. `core` `panel`
- **Mod installs survive a page reload**: installs still running show up in the progress widget again once
  the Content tab is open. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Input borders are visible**: text fields meet 3:1 contrast (they sat at 1.4:1) and react on hover; in
  High contrast mode hover borders work again. `panel`

## 2026.10.10.6

### Features
- **Profile split into General, Account and Security**: the Minecraft name and High contrast no longer ask
  for your password; username and email moved to Account. The Minecraft name is marked unverified. `panel` `core`
- **The Players tab explains itself**: a short note says actions run as Minecraft commands over RCON. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Player actions Minecraft refuses now show an error** ("That player does not exist") instead of a success
  tick; the API answers 422 with the server's reply. `core` `panel`
- **Player action errors show the real reason** (RCON off, node unreachable) instead of "failed". `panel`

## 2026.10.10.5

### Features
- **Readable panel**: text and muted labels meet WCAG AA contrast now (they sat as low as 1.7:1), and a
  High contrast switch in your profile raises everything further. `panel`
- **The Audit tab reads like sentences** ("BartisD set RAM to 16 GB"); click an entry for all details and the
  raw JSON, and page through with the arrow keys. `panel`
- **Platform backups include the statistics database** (TimescaleDB). If it cannot be dumped, the run
  fails visibly instead of skipping it. Restoring it is API-only for now (the panel card does not offer it). `core`

### Breaking
- **A platform backup that selects the statistics database now fails when that dump fails.** Untick it
  under Platform Backups if you do not want it backed up. `core`

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.10.4

### Features
- **Mod installs show their progress and result** without reloading, keep running when you switch pages,
  and are listed in a small widget; failures say why (checksum, disk full, download). `core` `panel`
- **The Setup tab shows the full settings of the active sub-server** read-only, with Edit to change them;
  clicking another sub-server previews it instead of doing nothing. `panel`
- **The file editor colours values and more file types** (YAML values, TOML, SNBT, ZenScript, mcmeta)
  instead of plain grey. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Configuration shows every property** under fixed category headings with a jump list, instead of
  collapsed groups. `panel`
- **A mod install that the node finished very quickly could stay "installing"**; the row is now written
  before the node is asked. `core`

## 2026.10.10.3

### Features
- **New power controls**: one main button that fits the state (Start or Stop), Restart beside it and Force
  kill in a menu. The clicked button shows the progress ("Stopping... 12s") until the server got there. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Power actions show their effect at once**: the "stopping" and "starting" states reach the page
  immediately, and the server status is checked every 2 seconds instead of 5. `core`
- **After Force kill nothing else is clickable** until the server is really off, and Stop and Force kill
  no longer look alike. `panel`

## 2026.10.10.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Scheduled platform backups never ran.** A new job was never given a next run time, so only manual runs
  happened; existing jobs now run at the next scheduler tick and then on schedule. `core`
- **Platform Backups shows the last and next run** and warns when an enabled job has no next run or is
  overdue. `panel`
- **The orphan scan recognises every server ID**, so orphans of servers with a suffixed ID are found too,
  and the files it never deletes are listed. `core` `panel`

## 2026.10.10

### Features
- **Find and remove orphaned backup files** under Settings > Backups > Maintenance: a dry-run scan lists
  archives no backup record points to, and only the ones you select are deleted after a fresh check. `core` `panel`
- **Lifecycle rules for your own buckets** with one click: unfinished uploads are aborted after 3 days and
  temporary server-move archives expire; rules managed elsewhere are kept. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Deleting a platform backup job now deletes its archives** instead of leaving them in the bucket. `core`

## 2026.10.09.15

### Features
- **Customer kits update themselves**: Watchtower keeps node and warp current every 15 minutes, and the
  node replaces the link start-first each night so no player is disconnected. `node` `panel`
- **Memory guard**: near the container limit a server saves its world and its owner is told; an
  out-of-memory kill is now named in the panel. Stop or restart can be switched on per server. `core` `node` `panel`
- **Players shows whether the whitelist is on** and turns it on or off, plus an "All players" list;
  toggles and player actions land in the audit log. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **An invited member sees the server at once** instead of only after reloading the page. `core`
- **The resources dialog is wider and scrolls**; headroom and ports moved under Advanced, and ports are
  greyed out while traffic runs through the gateway. `panel`
- **No more "PORT_RANGE not set" notice** for nodes that simply use the default range. `node`

## 2026.10.09.14

### Features
- **The container RAM headroom is configurable**: a global default under Settings > Nodes, an override per
  node and per server, each with a reset to the level above. It was a fixed 512 MB. `core` `panel` `node`
- **Node capacity counts the headroom**, so a full node reads full: each server now counts its RAM plus
  its headroom (512 MB unless changed). `core`
- **More text files open in the file browser**: .snbt, .zs, .mcmeta, .lang, .csv and .bat. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.09.13

### Features
- **The console keeps 5000 lines and loads older ones as you scroll up.** The text no longer slides
  while you read further up. `core` `panel` `log-shipper`
- **Setup uploads the chosen file at once**, with progress, so Install starts without waiting for it. `panel`
- **Compressed logs (.log.gz) open read-only in the file browser** instead of only downloading. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Large modded servers were killed without a log line.** The JVM heap filled the whole booking and
  left the JVM itself no room; above 2 GB the heap now keeps a reserve. Restart once to apply. `node`
- **Resource changes:** CPU limit, pinning and disk apply without a restart, the dialog asks before one,
  and port changes reach the node instead of being dropped. `core` `panel` `node`
- **Long files scroll in the file browser again**, search arrows jump to the match, and the setup's Java
  advice follows the selected tab instead of the Online tab. `panel`

## 2026.10.09.12

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A new email address in the profile waits for its confirmation link.** It used to replace the old
  one at once, and a typo locked the account out at its next sign-in. `core` `panel`

### Fixes
- **Player heads load again.** They came straight from cravatar.eu, which is down; Core now fetches
  and keeps them, with a second service behind the first. `core` `panel`
- **Profile > Security asks for the current password first** and marks each field that needs
  attention, jumping to the first one, instead of one banner over the form. `panel`
- **Signing in no longer depends on capitals in the username**: "Bob" reaches the account "bob". `core`

## 2026.10.09.11

### Features
- **An uploaded server pack picks its own Java.** Setup reads the Minecraft version from the pack's
  manifest.json or variables.txt; when it names none, a warning asks you to check. `panel`
- **After installing from the Setup tab you land in the console**, where the install log runs. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **The console no longer jumps to the bottom while you read further up**; a button takes you back. `panel`
- **Routes created during setup show in the server header at once, all of them side by side**;
  it said "No gateway route configured" until a reload. `panel`
- **Setup's install-method buttons no longer overflow**, and the Configuration search bar no longer
  lets rows show above it while scrolling. `panel`

## 2026.10.09.10

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **The BYON and External node files deploy again on current Docker Compose.** Each kind now has its
  own network and volumes; an External node from an older file keeps `byon_data` as its volume. `panel` `node`

## 2026.10.09.9

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A Redis read error no longer bills a server's whole traffic history again.** The marker is
  only read as zero when it is missing; any other error skips that server for the minute. `core`
- **Only one backup of a server runs at a time.** Two jobs due together used to run side by side
  and could leave an inconsistent world archive; the second now starts when the first ends. `core` `node`
- **A backup run is no longer closed while its node is offline**, so a node back from days away
  does not find a queue of backups of one server to run at once. `core`

## 2026.10.09.8

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Uploads one after another no longer each get a server's full disk headroom.** A finished
  upload now counts at once instead of at the next disk measurement, minutes later. `node`

### Fixes
- Nothing.

## 2026.10.09.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Parallel SFTP uploads share one server's disk headroom.** Each open file used to get the
  whole of it, so many at once wrote far past the limit. `node`

### Fixes
- Nothing.

## 2026.10.09.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Copies, archive extraction, imports and modpack installs now stop at the server's own disk
  limit** on nodes without project quotas. Before, only the node's free space bounded them. `node`

### Fixes
- Nothing.

## 2026.10.09.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A restore whose result was lost no longer shows "queued" forever.** After six hours, with
  the node connected and not restoring that server, it is marked failed. `core`

## 2026.10.09.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Copies, archive extraction and import downloads can no longer fill a node's disk or inodes.**
  They stop at the node's free space less a reserve and at two million files. `node`

### Fixes
- Nothing.

## 2026.10.09.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Beam no longer serves node-local backups;** it did to anyone with file read access. Backups
  are downloaded from the server's Backups page, which needs the backups permission. `node`

### Fixes
- Nothing.

## 2026.10.09.2

### Features
- **Modpack server packs install from an upload,** such as a CurseForge "Server Pack" zip: the
  node installs the Forge, NeoForge or Fabric version the pack declares. `node` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A server installer run stops after 30 minutes and keeps only the end of its output,**
  so an installer that never finishes no longer holds a server in "installing". `node`

## 2026.10.09

### Features
- Nothing.

### Breaking
- **`POST /api/files/upload` needs `server_uuid` in the query string;** in the form alone it is
  refused, because the caller is now checked before the body is read. The panel sends it. `core`

### Security
- **A named pipe a plugin created in a mods folder could stop a node answering Core for every
  server on it.** File requests also no longer run on the node's connection loop. `node`
- **The node's own server config and node-local backups are no longer readable with file access,**
  neither directly, through a link, nor by a plugin off the mount. `node`
- **Uploads are checked before their body is read, and save, create, rename and copy refuse a
  suspended tenant** the way the upload already did. `core` `panel`
- **Built with Go 1.26.9 and golang.org/x/net v0.60.0,** fixing the published flaws in HTTP/2,
  TLS, html/template and os that 1.26.7 carried. `core` `node`

### Fixes
- **A file request that waits over 20 seconds for its server's turn is answered busy,** instead of
  running after Core already reported a timeout. `node`

## 2026.10.08.7

### Features
- Nothing.

### Breaking
- **A backup storage that a backup or a schedule still uses can no longer be deleted,** the request
  answers 409. Before, those backups silently fell back to the default storage. `core` `panel`

### Security
- **A backup upload whose storage stops reading now ends after two minutes,** instead of holding a
  node command slot for up to 90 minutes per part. `node`
- **The admin backup-storage routes accept platform storages only.** A tenant's own storage could
  be switched to an unguarded provider or clear the platform default from there. `core`

### Fixes
- **Commands picked up again after a restart no longer stop the queue reading new ones:** a
  recovered backup used to hold every other command on its node until it finished. `core` `node`
- **"Default storage" on a backup schedule is saved again;** it used to keep the old storage. `panel`

## 2026.10.08.6

### Features
- Nothing.

### Breaking
- **A restore is refused while its server is being moved, and a second restore of the same server
  fails while the first runs.** Deleting a backup schedule waits for a restore of it. `core` `node`

### Security
- **A demo server no longer hands its backup archives to every signed-in account.** They carried
  the whole world unredacted, configs and credentials included. `core`
- **A stalled or crafted backup restore can no longer block a node or exhaust its disk:** downloads
  that stop sending end after two minutes, and every archive entry counts against the budget. `node`
- **Completed backups whose node never reported now count against the storage allowance,** so
  withheld reports cannot stack archives past it. `core`

### Fixes
- **A node-local backup no longer copies earlier backups into itself through a symlink,** and a
  restore stash that had to be kept is no longer deleted a day later. `node`

## 2026.10.08.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Deleting a modpack, a build or an account now removes its stored files** (.mrpack and server
  pack). Renaming a draft version removes the old ones. They used to stay in storage for good. `core`
- **A failed content upload no longer leaves its file in modpack storage.** `core`

## 2026.10.08.4

### Features
- Nothing.

### Breaking
- **Moving a server onto a customer's node now respects that node's server limit,** the same
  limit that applies when creating one there. Admins stay exempt. `core`

### Security
- Nothing.

### Fixes
- **Temporary R2 objects from cross-network node moves are deleted again once their upload links
  expire.** A late upload used to leave an object behind for good. `core`

## 2026.10.08.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A server move no longer trusts the source node's address and size.** The target follows no
  redirects, refuses loopback and link-local sources, and caps the download at its free space. `node`
- **A stalled or oversized move ends instead of blocking the node:** downloads that deliver
  nothing for two minutes stop, and archives with millions of entries are refused. `node`

### Fixes
- Nothing.

## 2026.10.08.2

### Features
- Nothing.

### Breaking
- **Staff with user management can no longer manage accounts that hold rights they lack** outside
  panel roles: the support role, resource changes, or another support team. `core`

### Security
- **Staff could take over a support or resource-changing account to gain its rights,** or move a
  colleague into another support team to read that team's tickets. Both are refused now. `core`

### Fixes
- Nothing.

## 2026.10.08

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Member lists match real access after an admin changes a server's owner.** The roster, the
  member counts and the previous owner's Access page no longer list grants that stopped working. `core`
- **Flagging a server as a demo can no longer race a delete** on another Core replica and put the
  deleted server back on the demo list. `core`

## 2026.10.07.4

### Features
- Nothing.

### Breaking
- **Adopting an orphaned server folder is admin-only now.** Staff roles with node write access
  get a refusal; they could name any owner, themselves included. `core`

### Security
- **Access given by a server's previous owner ends when an admin changes the owner.** Their
  invites and server roles used to keep working on the moved server. `core`
- **Removing a member under a proxy can no longer widen their access.** If the proxy would pass
  them more than their own grant allowed, only the owner can remove it. `core`

### Fixes
- **A deleted demo server no longer leaves its demo flag behind** for a later server that reuses
  the same id. `core`

## 2026.10.07.3

### Features
- Nothing.

### Breaking
- **A server-pack share link can answer "being built, try again" on its first download** of a
  large pack. The pack is then stored and served at once until its content changes. `core`

### Security
- **Server-pack share links are no longer rebuilt on every download.** Each hit downloaded and
  compressed up to 2 GiB with no limit on how many ran; now one build per change, two at a time. `core`

### Fixes
- **A modpack file on local storage is never visible half-written.** An interrupted write could
  leave a truncated pack that was then served as complete. `core`

## 2026.10.07.2

### Features
- Nothing.

### Breaking
- **Only a server's owner can link it to a proxy now.** Members with network access could do it
  before; they can still unlink. Admins keep it, except on a customer's own node. `core`

### Security
- **Linking a server to a proxy could hand out rights the owner never gave.** Grants that flow
  down from a proxy reached the newly linked server, so a member could widen their own access. `core`

### Fixes
- Nothing.

## 2026.10.07

### Features
- Nothing.

### Breaking
- **Beam's throttle and upload limits are now re-published every 30 seconds** from what the Beam
  page saved. If that page shows an upload limit of 0, uploads are refused from now on. `core`

### Security
- **Turning Beam off now stops it.** Core issued Beam connections while it was switched off, and
  it now also refuses them for the demo account and rate-limits them. `core`
- **The Beam settings are no longer readable by every user.** Without settings access the page
  returns only whether Beam is on; it used to include relay addresses and all limits. `core`

### Fixes
- Nothing.

## 2026.10.06.9

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Beam 0.9.11 for Linux answers only the panel's own page.** A page shown in a frame of the
  panel, or one the window was sent to, could call the app's file functions with your session.
- **Ticket attachments that are XML or SVG are always served as a plain download,** never with a
  type a browser renders as a page. `core`

### Fixes
- Nothing.

## 2026.10.06.8

### Features
- Nothing.

### Breaking
- **Beam uploads to a BYON node no longer count toward the daily upload limit.** The customer's
  node could change any user's counter, so it no longer gets access to them. `core`

### Security
- **A Beam or SFTP rename can no longer move a link to the top of a server,** where a
  following save overwrote the node's own config. Reads of a named pipe are refused instead of hanging. `node`
- **Revoking Beam access now also ends it on a proxy's backends, on unlink and on owner change.**
  A ticket no longer shows a node's public IP to anyone the server list hides it from. `core`
- **Support staff no longer see servers' JVM flags, start command or CPU pinning** in the admin
  server list, as they already did not see the node address. Admins still do. `core`

### Fixes
- Nothing.

## 2026.10.06.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **The Forge and NeoForge installer runs behind the same egress rules as the server,** on
  the shared network and with a CPU cap. It ran on Docker's default bridge with neither. `node`
- **Backups and file copies can no longer be stalled by a file swapped for a named pipe**
  while they run; such a file now fails that backup instead of blocking it forever. `node`

### Fixes
- Nothing.

## 2026.10.06.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **The node refuses any server id that is not one.** An id of "." reached the storage root,
  where the node keeps its own secret; backup commands now check every id they read. `node`
- **A named pipe in a server's files can no longer stall the node.** An install that met one
  where it expected an archive waited forever, and eight of them stopped every command. `node`
- **A restore no longer brings back the node's own files from the archive,** and a host port
  is refused when it is privileged or one of the node's own listeners. `node`

### Fixes
- Nothing.

## 2026.10.06.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **The admin server list applies the same rule as the server list** to an admin's row on a
  customer's machine: JVM flags, start command and CPU pinning only with the settings right. `core`

### Fixes
- **Saving a server's resources no longer resets its CPU pinning to shared.** The dialog
  never received the pinning or auto-move a server had, so it showed and sent the defaults. `core`

## 2026.10.06.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Server members only see a server's JVM flags, start command and CPU pinning when they
  may change its settings.** They went to every member, a console-only guest included. `core`

### Fixes
- Nothing.

## 2026.10.06.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **The server audit trail no longer stores a server's JVM flags,** only whether they
  changed. A flag can hold a secret, and old values stayed in the trail. Core removes the
  values already stored when it starts. `core`

### Fixes
- Nothing.

## 2026.10.06.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **The member list API no longer returns members' email addresses.** Anyone with
  members.read on a server saw every other member's email. `core`
- **Inviting or editing members honours permissions mode "off",** as granting access already
  did; only panel admins can delegate then. Nobody can invite themselves any more. `core`
- **Inherited members are only listed from a proxy of the same owner.** `core`

### Fixes
- Nothing.

## 2026.10.06

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A public share link to a draft pack renders it at most once a minute while it is unchanged,**
  not on every download. One link could keep Core's two render slots busy and stall pack installs. `core`
- **Uploading a jar, resourcepack or config file no longer holds it in memory twice,** and the
  text editor no longer reads a whole stored file to show 1 MiB of it. `core`

### Fixes
- **An owner can revoke a share link while pack authoring is switched off.** It was refused,
  while the link itself kept working. `core`

## 2026.10.05.8

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A member can no longer change their own access.** Doing so dropped the restrictions the
  owner had set on their grant and gave them their role's full rights back. `core`
- **Supporters limited to their team can no longer reply to, re-status, reassign or watch
  other teams' tickets;** read-only support can no longer delete attachments. `core`
- **Warp enrolment answers only the key that enrolled a public key,** and ticket creation and
  adding watchers are rate limited. `core`

### Fixes
- Nothing.

## 2026.10.05.7

### Features
- **The setup wizard hands out backup codes when it sets up 2FA,** shown once before the panel
  opens. The first admin had 2FA on and no codes. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.05.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Deleting a sub-server that is not running no longer kills the running server.** Players
  were dropped and the world lost everything since its last save. `node`

## 2026.10.05.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A routing-mode switch no longer force-kills a server that is slow to settle.** It is
  reported as failed instead; the kill could cost a shutting-down server its last world save. `core`
- **A routing-mode switch leaves servers that are installing, moving or stopping alone,** and
  counts a booting one as done; the others pick up the new routing on their next start. `core`

## 2026.10.05.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Changing a server's resources or the routing mode no longer starts a server that has no
  container,** suspended or stopped ones included. The change applies on its next start. `node`

### Fixes
- **A routing-mode switch keeps each server's CPU pinning;** every pinned server came back
  unpinned. `core`
- **A resource change no longer saves a generic start command for the server.** A Forge or
  NeoForge server later rebuilt from that saved config crash-looped. `node`

## 2026.10.05.3

### Features
- Nothing.

### Breaking
- **Do not roll Core back below this release.** An older Core cannot read the encrypted 2FA
  secrets and rejects every authenticator code; backup codes still work. `core`

### Security
- **2FA secrets are stored encrypted,** under a key derived from `CLUSTER_SECRET`, and existing
  ones are converted when Core starts. Database backups taken before still hold them. `core`
- **An admin who sets up 2FA in the setup wizard is now asked for it at login,** and should
  create backup codes in the profile menu. The wizard checked the code but left 2FA off. `core`

### Fixes
- Nothing.

## 2026.10.05.2

### Features
- Nothing.

### Breaking
- **A server move needs the target node on 2026.10.05.2 or newer.** An older target is refused
  before anything is stopped. `core` `node`

### Security
- **A moved server starts with the settings Core holds,** not with the image, memory, CPU and
  command in the source node's copy of its config. `core` `node`
- **Unpacking a moved server is bounded by the target's free disk** and drops setuid bits. `node`

### Fixes
- Nothing.

## 2026.10.05

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Copying a folder into a sub-server can no longer overwrite the node's server config.** A link
  planted by the running server was followed out of the destination. `node`
- **A container rebuilt from its saved config takes the server and sub-server from where the file
  lies,** never from the file. `node`

### Fixes
- **New files and folders made in the file browser, over SFTP or by a mod install belong to the
  server,** which could not write them before. `node`
- **Forge, NeoForge and Technic installs work in a fresh sub-server again;** the installer could
  not write its directory. `node`

## 2026.10.04.12

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Plugins that load native libraries work again** (SQLite for WorldGuard or CoreProtect, Netty
  epoll). The scratch folders were mounted noexec; applies when a container is recreated. `node`

## 2026.10.04.11

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **The file browser scrolls again.** A folder taller than the window was cut off with no way to
  reach the files below. `panel`

## 2026.10.04.10

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A server installed into an existing folder can write its files again.** Files an install
  wrote stayed root's, so an uploaded Paper server failed every start on cache/. `node`

## 2026.10.04.9

### Features
- **An uploaded server now asks for its server software and version,** prefilled from the archive,
  and installs it over the files; worlds, plugins and configs stay. `core` `panel` `node`

### Breaking
- **Installing software over an upload needs the node on this release.** An older node is refused
  with a message; keeping the upload's own jar works as before. `core` `node`

### Security
- Nothing.

### Fixes
- **An upload with no server jar in its top folder no longer installs and then fails every start.**
  Paper keeps its jar under versions/; such an upload is now refused at setup instead. `node`

## 2026.10.04.8

### Features
- Nothing.

### Breaking
- **Moving a server between nodes needs both nodes on this release.** A move with an older node is
  refused up front instead of stopping the server first. `core` `node`

### Security
- **A transfer no longer lifts a suspension,** and a suspended server or a cut-off account cannot
  be transferred by its owner. `core`

### Fixes
- **Moving a server between nodes works again.** Every move failed after stopping and archiving the
  server; the source is now named the way it publishes itself. `core` `node`
- **A failed move no longer leaves a full copy of the server behind,** and the old copy is not
  restarted on the source after a successful one. `node`
- **One move per server at a time;** a source node that is offline fails the move at once. `core`

## 2026.10.04.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **An upload or a save the node could not write is no longer reported as done.** A full disk
  quota or a failed write now shows as an error in the file manager, the editor and server settings. `core`

## 2026.10.04.6

### Features
- Nothing.

### Breaking
- **Saving a file in the editor is capped at 40 MB.** It followed the upload limit, 500 MB by
  default; bigger files go through the upload. `core`

### Security
- **A file disabled in the library could still be downloaded or listed** by writing its path
  another way, such as ./folder/file. Those spellings are refused now. `core`
- **A supporter could add or delete attachments on tickets of another team.** The ticket's own
  visibility decides now. `core`
- **Editor saves and modpack exports could exhaust Core's memory** when sent in parallel. Both are
  bounded now. `core`

### Fixes
- Nothing.

## 2026.10.04.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A mistyped password when confirming an action no longer signs you out.** Creating an API or SSH
  key, saving security questions and admin account actions show the error instead. `core` `panel`

## 2026.10.04.4

### Features
- **Account owners are told about address and password changes.** The previous address gets a mail
  when the address changes, from the profile or by an operator; editable under mail templates. `core`

### Breaking
- **Changing your email or password needs a 2FA code when 2FA is on.** It asked for the password
  alone, so a taken session plus a phished password could lock the owner out. `core` `panel`

### Security
- **The per-account limit on wrong 2FA codes now covers every code check,** including turning 2FA
  off and re-authenticating, not only the login. `core`

### Fixes
- **A wrong password or code in the profile or 2FA settings no longer signs you out.** It shows
  the error instead. `core` `panel`

## 2026.10.04.3

### Features
- **Sign out everywhere.** Settings > Security ends every other session of the account; turning
  2FA on or off and an operator's 2FA reset now end them too. `core` `panel`

### Breaking
- Nothing.

### Security
- **Required 2FA could be skipped.** The token handed out to set up 2FA could be turned into a full
  session through the profile page; it now only reaches the setup steps. `core`
- **Wrong 2FA codes are limited per account,** not only per address: 10 in 15 minutes, then even
  the right code waits. Re-enrolling while 2FA is on now needs turning it off first. `core`
- **A backup code can no longer be used twice** by two logins at the same moment. `core`

### Fixes
- Nothing.

## 2026.10.04.2

### Features
- Nothing.

### Breaking
- **A tenant's own backup bucket must be on a public address.** Core and the nodes now refuse
  private, loopback and metadata addresses for it; the platform's own storage is unaffected. `core` `node`

### Security
- **Any account could make Core and the nodes connect to internal addresses** through its own
  backup bucket, and "Test connection" showed the answer. Those connections are now refused. `core` `node`
- **A misspelled config field could move a stored storage secret to another host.** Fields under
  another spelling are now rejected. `core`

### Fixes
- **A modpack download from Core's own mirror no longer follows a redirect to another host.** `node`

## 2026.10.04

### Features
- Nothing.

### Breaking
- **Verified custom domains are re-checked daily and must keep their TXT record.** Without it for
  7 days their routes are removed; domains verified before this release get a record to publish. `core` `panel`

### Security
- **A tenant kept routing a custom domain after it expired or was sold,** and its new owner could
  not route it. The proof is now re-checked instead of kept forever. `core`

### Fixes
- Nothing.

## 2026.10.03.9

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A suspended BYON tenant's own machine no longer serves players through the gateway.** The
  cutoff switches their node links off in the Hub and payment switches them back on; update the Hub too. `core`
- **Lifting an operator's hold returns the account to what its payments say.** It used to make
  the account active, so a tenant who had stopped paying came back with everything. `core`
- **A cut-off account is refused everywhere.** Over-limit tenants can no longer start servers,
  suspended ones cannot create servers, addresses or nodes, and a hold applies at once. `core`

### Fixes
- **A payment landing during the hourly billing pass no longer ends in a suspension,** and a
  dunning retry no longer reopens the grace window over a fresh suspension. `core`

## 2026.10.03.8

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **One slow download no longer stalls every other request to its node.** Consoles, file
  lists and tabs used to hang behind it for up to 30 seconds; transfers now pace per request. `core` `node`
- **A node now serves downloads side by side** (up to four per server) instead of one at a
  time, and keeps answering other requests while one runs. `node`

## 2026.10.03.7

### Features
- Nothing.

### Breaking
- **Nodes older than 2026.10.03.6 can no longer find Core.** Their Redis login loses
  keyspace scans; update every node first. `core`

### Security
- **The node agent's Redis login can no longer list every key name,** link tokens included.
  No principal on the platform can scan the keyspace any more. `core`

### Fixes
- Nothing.

## 2026.10.03.6

### Features
- Nothing.

### Breaking
- **Update nodes after Core.** Nodes now find Core from an index Core keeps; the next release
  takes keyspace scans away from nodes, and an older node then cannot find Core. `core` `node`

### Security
- **Nodes no longer walk the Redis keyspace** to find Core, their ports or held servers. A
  walk lists every key name on the platform, link tokens included. `node`

### Fixes
- **A stopped server's disk usage was never published,** so the panel showed none and its
  disk-full hold could not lift. Servers with the panel's own ids were skipped. `node`

## 2026.10.03.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **The log-shipper and link sidecar Redis logins could list every key name on the
  platform,** link tokens included. They no longer can; only the node agent keeps SCAN. `core`

### Fixes
- Nothing.

## 2026.10.03.4

### Features
- Nothing.

### Breaking
- **Only an admin can change a server's owner or the ticket settings.** Staff roles with
  servers.write or tickets.write no longer can. Owner changes now appear in the identity log. `core` `panel`
- **Staff with plans.write can no longer change their own account's entitlement, limits or
  billing,** and a staff account cannot be the demo account. `core`

### Security
- **Staff with servers.write could take over any server on the platform's nodes,** by making
  themselves its owner or moving it onto a node of their own. `core`
- **The support role could switch off ticket team isolation and erase the ticket audit
  trail** through the ticket settings. `core`

### Fixes
- Nothing.

## 2026.10.03.3

### Features
- Nothing.

### Breaking
- **`STORE_SHARED_KEY` must be at least 32 characters when set,** or Core refuses to start.
  Installs without a store are not affected. `core`

### Security
- **A short store key was accepted.** It lets its holder activate any account with any node
  count, so a short one is now refused at boot. `core`

### Fixes
- Nothing.

## 2026.10.03.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A suspension set by an operator could be lifted by the store,** on any renewal or when the
  tenant changed a billing option. Only an operator lifts it now. `core`
- **The store's backup-defaults endpoint answered without the store key.** `core`

### Fixes
- Nothing.

## 2026.10.03

### Features
- **Routes on a tenant's own domains are capped per account,** 50 unless you change it under
  Settings > Gateway > Custom Domains. `core` `panel`

### Breaking
- **A custom domain is proven by a TXT record with a token for that account,** no longer by
  pointing at us. Domains already verified stay verified. `core` `panel`
- **Server routes now count against the route allowance,** charged to the server's owner. They
  were not counted at all. `core`

### Security
- **A tenant could keep an unproven custom domain forever on a server route** and with it
  take the name from its real owner. Unproven server routes are now removed. `core`
- **A domain that merely pointed at us was "proven" for whoever claimed it first,** such as a
  CNAME a former customer left behind. `core`
- **Many slow custom-domain checks could make the verifier fail other tenants' domains.** Each
  one is now judged at the time it was checked. `core`

### Fixes
- Nothing.

## 2026.10.02.6

### Features
- Nothing.

### Breaking
- **A server's runtime image must be one of the platform's Java images,** or match a prefix in
  the `runtime.allowed_images` setting. Servers already on another image keep it. `core`
- **Game servers can no longer reach the cloud metadata service, the platform's own ports or
  private networks** other than their Redis. The internet and game ports stay open. `node`
- **Game containers run with no capabilities, a 4096-process cap and an in-memory /tmp.**
  The cap is in Settings > Placement; 0 still means unlimited. `core` `node`

### Security
- **An image of the tenant's choosing could become root in its container** and rewrite the
  node's settings for that server, such as its RAM and CPU limits. `core` `node`
- **A server's code could exhaust the host's processes or fill its disk through /tmp.** `node`
- **Forge and NeoForge installers ran as root with no limits.** They run as the server does. `node`

### Fixes
- Nothing.

## 2026.10.02.5

### Features
- Nothing.

### Breaking
- **Rotating a tab's share link also moves the tab to a new address;** open copies of the tab
  need a reload. `core`

### Security
- **A tab's page could crash a Core replica or the node agent with one huge WebSocket message,**
  or cut every tenant on a node off from console and files with oversized headers. `core` `node`
- **Rotating a share link, or making a tab panel-only, did not shut out holders of the old link.**
  It does now. `core`
- **A tab's page could lock its viewer out of other tabs or sign them out of the panel.** `core`

### Fixes
- **RCON commands are size-limited and refuse control characters,** as the console already did.
  `core`
- **One server can no longer hold every live tab connection on a node.** `node`

## 2026.10.02.4

### Features
- Nothing.

### Breaking
- **A server is stopped when its setup begins,** not only when it restarts at the end, so a
  Forge or modpack install keeps it offline for the length of the install. `node`

### Security
- **A link planted in a server could steer an install outside it:** the Technic installer's
  work folders, the modpack work folder and eula.txt followed it. They no longer do. `node`
- **An uploaded archive or backup import could be a link to another server's archive,** which
  the installer then unpacked here. Archives are opened without following links. `node`
- **Unpacking an upload, a modpack or a backup import stops before the disk fills,** as a
  restore already did. `node`

### Fixes
- Nothing.

## 2026.10.02.3

### Features
- Nothing.

### Breaking
- **Writes through a linked folder inside a server are refused** in the panel, Beam and SFTP;
  reading still follows links. An open Beam session ends after a day and must reconnect. `node`

### Security
- **A link inside a server let a save, upload or mod install write the node's own files,**
  such as the config the container is rebuilt from. Writes no longer follow links. `node`
- **An open Beam session kept its rights after access was withdrawn,** a password was reset or
  a role changed. It now ends within seconds, and those changes now end its tickets. `core` `node`
- **Parallel Beam uploads each had the whole daily quota and disk headroom,** and opening a
  file as text had no size limit. Both are bounded now. `node`

### Fixes
- **Beam changes now appear in the server's audit trail.** `core` `node`

## 2026.10.02.2

### Features
- Nothing.

### Breaking
- **Accounts with two-factor authentication sign in to SFTP with an SSH key, not their password,**
  added under Account > SSH keys. Key sign-in needs the updated node. `core` `node` `panel`
- **Accounts suspended for non-payment no longer reach SFTP or the panel's upload,** as Beam
  already refused them. Downloads and deletes stay open. `core`

### Security
- **An open SFTP session ends within about a minute when its password or key changes,** and
  loses a server when access to it is withdrawn. It used to run until the client left. `node`
- **SFTP sign-in limits count per address and per account,** IPv6 by /64, and unknown names are
  answered like wrong passwords. Handshakes time out and connections are capped. `node`
- **Recovering an account removes its SSH keys,** like its API keys. `core`

### Fixes
- **SFTP changes now appear in the server's audit trail.** `core` `node`
- **Resumed uploads and in-place edits no longer empty the file first,** parallel uploads share
  one daily quota, and two servers of the same name are both reachable. `node`

## 2026.10.02

### Features
- Nothing.

### Breaking
- **A backup job's sub-server cannot be changed once it has backups;** create a new job instead.
  A restore no longer starts a server that was stopped before it. `core` `node`

### Security
- **A named pipe in a server's folder froze its backups, and eight of them every command on
  the node.** Backups now take only files and folders. `node`
- **A file linked under many names was backed up once per name,** and restoring an archive could
  fill the node's disk. Each file is stored once, and a restore stops before the disk fills. `node`
- **A restore brought back the node's own settings for the server,** such as RAM and CPU from
  before a downgrade. They now stay as they are. `node`

### Fixes
- **Restoring a backup after its job was pointed at another sub-server replaced the wrong folder**
  and could delete the other sub-servers. A restore now goes where the backup was taken. `core`
- **Scheduled backups ran twice at once, and a storage that failed made a failed run every
  minute** until good backups dropped off the list. Scheduled backups also record what they contain now. `core`
- **A failed restore left the server stopped,** and retention could delete a backup while it was
  being restored. `core` `node`

## 2026.10.01.9

### Features
- Nothing.

### Breaking
- **Admitting a connection attempt needs the attempt's address and key in the request body.**
  The panel sends them; a script calling the endpoint must too. `core` `panel`

### Security
- **A node could speak for another node:** report the port of a server it does not host, mark
  another node offline, or feed placement its numbers. Core now trusts the key a node writes, not its claim. `core`
- **A customer's link could post its telemetry as one of your edges.** The stream now decides. `core`
- **Admitting a connection attempt admits the address and key you were shown.** If the attempt
  changed in between, Core refuses and asks you to reload. `core` `panel`

### Fixes
- **Large downloads from a node to a slow browser arrived corrupted** while reporting success.
  They now arrive whole, and a transfer cut short fails visibly instead of saving a partial file. `core`
- **Opening a file in the editor is capped at 10 MB,** and a node's error no longer signs the
  visitor out. Restoring a node-local backup refuses an archive cut short. `core`

## 2026.10.01.8

### Features
- Nothing.

### Breaking
- **Everyone signs in once more after this update.** Over HTTPS the session cookie has a new
  name, and the old one is no longer read; plain-HTTP installs keep the old name. `core`

### Security
- **A custom tab's page could set the panel's session cookie** from its sibling host and run
  a visitor's requests in the tenant's account, or lock them out. The cookie now carries
  the `__Host-` prefix, which no other host can set. `core`
- **HSTS and nosniff are sent on every panel and API response over HTTPS.** Neither was. `core`
- **Modrinth category icons are no longer inserted into the panel as raw HTML,** and iframe
  modules need an http(s) address and are sandboxed like custom tabs. `core` `panel`

### Fixes
- Nothing.

## 2026.10.01.7

### Features
- Nothing.

### Breaking
- **An operator's API key no longer carries the operator overrides** the panel asks to confirm:
  it cannot start suspended servers or act during installs and moves. `core`
- **A key's rate is capped at 600 requests a minute,** and a backup job runs once at a time;
  a trigger while it runs is refused. `core`

### Security
- **Recovering an account now revokes its API keys** - a reset by mail, or an operator setting
  the password or resetting 2FA. A key minted by an intruder used to keep working. `core`
- **Console, RCON and backup actions taken with a key are on the server's audit trail.** They
  left no record before. `core`
- **The operator's list of allowed key permissions is enforced on every request,** and a key
  can only name servers its creator has access to. `core`
- **The external server list filters like the panel's,** and the demo account cannot write
  through a key. `core`

### Fixes
- Nothing.

## 2026.10.01.6

### Features
- Nothing.

### Breaking
- **Verification links expire after seven days,** and an account may change its email address
  once a minute. An expired link reads as invalid and a new one can be requested. `core`

### Security
- **Sending mail had no timeout.** A relay that accepted the connection and went quiet hung
  password resets, registrations and the billing pass that suspends accounts. `core`
- **Reset, verification and registration mail goes out in the background,** so the response
  time no longer tells which email addresses are registered. `core`
- **A password reset link now works exactly once,** spent in the same write as the new
  password; two requests with one link both used to succeed. `core`
- **The profile save is rate limited.** It could mail strangers without end through address
  changes, and let a stolen session guess the account password. `core`

### Fixes
- **Adding an existing ticket watcher again no longer notifies them each time.** `core`

## 2026.10.01.5

### Features
- Nothing.

### Breaking
- **Deleting a user now asks the administrator to sign in again,** like a password, email or
  role change already does. `core` `panel`

### Security
- **An admin password reset now revokes the account's API keys.** It ended the sessions, and
  the keys kept working. `core`
- **Staff can no longer set their own permissions or support team,** or rename themselves past
  the cooldown, through the admin routes. `core`
- **Pack and ticket events no longer reach every signed-in session** with other tenants' ids;
  pack events go to the pack's owner. `core`

### Fixes
- **The online-players list is served from a short cache** instead of one RCON call per
  request. `core`

## 2026.10.01.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A demoted admin kept every staff capability** through the admin panel role and any per-user
  overrides, which stayed assigned. A role change now resets both. `core`
- **A profile save could undo an admin's demotion, password reset or 2FA reset** made while it
  ran, because it wrote the whole account row back. It now writes only its own fields. `core`
- **A member holding members.write could let a grant flow down to child servers** they cannot
  reach, and overwrite a stronger member's grant. Both now need the owner or members.delete. `core`
- **An email change now ends any outstanding password-reset link,** and a billing change can no
  longer be aimed at an account with more rights than the operator's own. `core`

### Fixes
- **An admin created in the panel is no longer demoted by the next save of their permissions,**
  and no account can be created with two-factor sign-in it can never complete. `core`
- **Creating an account, setting a password and changing a billing status now appear in the
  identity log.** They left no record before. `core` `panel`

## 2026.10.01.3

### Features
- Nothing.

### Breaking
- **Console commands are refused while a server is not running,** and limited to 1,024
  characters with no control characters. One sent to a stopped server used to run on its next start. `core`

### Security
- **A live-stream ticket opened every read endpoint and outlived a password change.** It now
  opens the console, stats and event streams only, and ends with the password. `core`
- **A node could write stats history for servers it does not host,** so a BYON machine could
  fake another tenant's history. Only the node's own servers are recorded now. `core`
- **Live streams end every five minutes and reconnect through the permission check,** so a
  removed member or a revoked permission stops receiving console and stats output. `core` `panel`

### Fixes
- **The console resumes exactly where it left off after a reconnect,** without losing lines. `core` `panel`
- **Starting a stopped server no longer runs commands that were waiting for it.** `core`
- **The profiling page keeps watching for the result across stream reconnects.** `panel`

## 2026.10.01.2

### Features
- Nothing.

### Breaking
- **With BYON switched off, only an administrator can create servers.** Every node is the
  operator's then, and there is no plan to limit what a user creates on it. `core`

### Security
- **With BYON off, any signed-in user could create a server on any node,** with any amount
  of memory: the node check only ran while BYON was on. `core`
- **Uploads to a stopped server now count against its disk limit.** Usage was only measured
  while a server ran, so a stopped one accepted any amount and could fill the node. `node`

### Fixes
- **A server moved to another node or storage path keeps its disk limit.** It ran with none
  there until its resources were next changed. `core` `node`
- **The storage-limit message on uploads is in English.** It was German. `core` `node`

## 2026.10.01

### Features
- Nothing.

### Breaking
- **Power actions wait while the node installs, restores or moves a server.** They are
  refused with a message instead of running alongside that work and being undone by it. `core`

### Security
- **A suspension now stops every server that is meant to run.** Servers that were starting,
  restarting or installing at the cutoff used to stay up until the next hourly pass. `core`

### Fixes
- **A resource change or a routing-mode switch no longer starts stopped servers,** including
  those of suspended tenants and those Core keeps down because their disk is full. `node`
- **A server deleted during an install no longer comes back** as a running container with
  no server behind it, holding its memory and port. `node`
- **A stop or kill can no longer be undone seconds later,** a final status can no longer be
  lost, and a refused setup no longer leaves a server "installing". `core`

## 2026.09.30.5

### Features
- **Installing a server from the library works on any node.** The node used to look for
  the file on its own disk, where the library never is; it now downloads it from Core. `core` `node`

### Breaking
- **Library installs need Core's public URL set to an https address,** because the node
  downloads the file from there, as it does a built pack. Without one it is refused. `core`
- **The reinstall API accepts only paper, vanilla, fabric, forge and neoforge.** Every
  other install source goes through setup, which resolves and checks it. `core`

### Security
- **A library setup could copy any file on the node into the server,** such as the node's
  environment or another server's world, for anyone allowed to change server settings. `core` `node`
- **Install downloads can no longer reach the node's private network.** Reinstall passed
  any URL through unchecked; the node now refuses non-public addresses for them. `core` `node`

### Fixes
- **A reinstall that names no type or version now keeps the server's own.** It used to
  delete the server's jars and then fail, leaving a server that could not start. `core`

## 2026.09.30.4

### Features
- **Scheduled tasks now have a per-server cap,** set under Settings > Servers: 25 by
  default, 0 for none, or no cap at all. It is checked when a task is created. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A schedule can no longer repeat faster than once a minute.** Shorter intervals ran on
  every executor tick anyway, and one server could delay everyone else's tasks. `core`

## 2026.09.30.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A scheduled restart no longer starts a server that was stopped on purpose,** nor one in
  setup, out of disk or finishing an install; the run shows as skipped. `core`
- **Schedules always run in UTC,** as the panel says; a time zone in a schedule is refused
  instead of being honoured, or crashing the request. `core`
- **A schedule can no longer fire twice** when Core instances hand leadership over. `core`

## 2026.09.30.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Modpack, upload and backup installs can no longer be steered outside a
  server's own directory,** finishing the file-access hardening from earlier today. `node`

### Fixes
- Nothing.

## 2026.09.30

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A server can no longer reach files outside its own directory** through the
  file manager, SFTP, the Beam app or a backup, even under a timing trick. `node`

### Fixes
- Nothing.

## 2026.09.29.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Every panel dialog now works from the keyboard and a screen reader.** Focus moves into
  it and stays there, returns where it was on close, and Escape closes any dialog a click
  beside it already closed - the top one only. `core`

## 2026.09.29.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Changing the address in your own profile now works like the admin change.** It kept
  the verified mark, sent nothing and checked nothing, so an account could claim another
  address and block its owner from ever registering. `core`

### Fixes
- **New customers no longer trigger a 403 on My infrastructure.** The page asked for the
  deploy snippet before it knew the account could use one. `core`
- **The profile form works with password managers,** and the empty server list points at
  what a new account can actually do. `core`

## 2026.09.29.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Deleting a server or a ticket now removes the notifications about it.** They used to
  stay in every inbox as links to something that no longer existed. `core`
- **The admin view labels a customer's server as Admin, not Owner.** Every server an
  operator could see in that view read as their own. `core`
- **The empty server list points at the button that exists.** It named a "New Container"
  button; it is Create, then New server. The notification bell also has a proper name
  for screen readers now. `core`

## 2026.09.29

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Restoring a platform backup now says when it needs a superuser.** With TimescaleDB an
  ordinary target role failed on the first statement with a bare pg_restore error. It now
  names the requirement and the steps, and the restore form says so up front. `core`

## 2026.09.28.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Taking file access away now reaches a ticket that was already issued.** A beam
  ticket is valid for 30 minutes and nothing re-read it, so a removed member or a
  suspended account kept file access until it expired. Core now stamps the server and
  the node refuses an older ticket at connect. `core` `node`
- **A refused beam authentication is logged on the node.** It left no trace at all, so
  an attempt against a machine was invisible to whoever runs it. The reason is logged,
  never the ticket. `node`

### Fixes
- Nothing.

## 2026.09.28.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A beam ticket's file permissions are now covered by the per-node proof.** On the
  path a node uses when it holds no fleet key, nothing checked the signature, and the
  permission claim was not part of what the proof covered - so a read-only ticket could
  be edited into one granting write and delete. `core` `node`
- **A Redis outage no longer removes the beam bandwidth cap on a node.** The reload
  swallowed the error and installed no limit until the next successful poll. The relay
  already kept its limits; the node does now too. `node`

### Fixes
- Nothing.

## 2026.09.28.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **The deploy snippet's values need a BYON or route-only subscription.** The overlay
  range and the gRPC certificate fingerprint used to answer any signed-in account. They
  authorize nothing on their own, but with open registration that made them free to read
  rather than to guess. Admins and entitled tenants are unaffected. `core`

### Fixes
- Nothing.

## 2026.09.28.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A support account no longer receives the node's address.** The admin server list
  embeds the whole server row, so the seeded support role - which exists for read-only
  oversight - was handed infrastructure it has no use for. `core`
- **A route-only link no longer chooses its own metrics region.** It is taken from the
  key, like the component and the id beside it, so a link cannot mint a new long-lived
  series label on every report. `core`

### Fixes
- Nothing.

## 2026.09.28.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Deleting a warp leader that is still running is now refused.** A running leader
  registers itself, so the row came back within a minute while the delete reported
  success. Disable it instead - a disabled leader stays disabled. `core`
- **A revoked route-only link can no longer leave its stats stream behind.** A stats
  report arriving during the revoke recreated the stream the revoke had just deleted,
  and every Core then kept a reader on it for as long as it ran. `core`
- **Deleting a warp region or leader that is not there now answers "not found".** Both
  reported success, so a typo looked like a deletion. `core`

## 2026.09.28

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Health now checks all three storefront routes, not two.** Metered-billing consent was
  left unprobed, so the storefront could read "up" while nobody could switch traffic or
  backup billing on. It is checked without a key on purpose: only the store answers 401,
  which is what tells a missing route apart from a healthy one. `core`

## 2026.09.24.9

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Moving the platform's data is named in the identity log.** Starting a database or
  storage migration, cancelling one, converting the statistics table and deleting a
  manifest were all recorded as "maintenance mode changed", with the real action buried
  in a metadata field. `core`

## 2026.09.24.8

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Platform backups could not be started at all.** The passphrase they are encrypted with
  had never been set on a fresh install, and every path that reads it treated the missing
  setting as a database fault: the status endpoint answered 500, setting the first
  passphrase answered 500 before storing anything, and a run failed with a raw driver
  message instead of saying a passphrase is needed. `core`
- **A failed platform backup run answered 200.** The body was written before the status
  code, so the 409 for a refusal and the 500 for a broken queue never reached the wire.
  `core`

## 2026.09.24.7

### Features
- Nothing.

### Breaking
- Revoking a node enroll token that does not exist, or is not yours, answers 404 instead of
  200. Nothing was ever removed across accounts; the answer was simply wrong. `core`

### Security
- **Restoring a backup asks who before it answers what.** The run's state was checked
  before the caller's rights, so run ids could be walked to learn which backups exist and
  which of them succeeded. `core`

### Fixes
- **A backup job cannot name storage it may not use.** One that does not exist came back as
  the database's own error with a 500; one belonging to another account was accepted,
  listed, enabled, and failed every time it ran. `core`

## 2026.09.24.6

### Features
- **The identity log is readable.** Settings, Access, Identity log: registrations, address
  and role changes, two-factor resets and deletions. It has been recorded all along and no
  screen read it, so a deleted account's name was reachable only in the database. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **The support panel role works.** Giving somebody the "support" role left them unable to
  read, answer or even be notified about a single ticket: the ticket system consulted only
  the older role column. `core`
- **Seeing the ticket queue and acting on it are now separate.** `tickets.read` opens the
  queue, `tickets.write` answers, sets status and assigns. The legacy support role keeps
  both. `core`

## 2026.09.24.5

### Features
- Nothing.

### Breaking
- **A refused RCON or player command now answers with a real status.** It used to answer
  200 with the reason in the body, so nothing outside the panel could tell a command that
  ran from one that never reached the server. The body is unchanged. `core`

### Security
- **Backups are on the record.** Triggering, restoring and deleting a backup left no trace
  in the server's activity log, and restoring overwrites the world. `core`

### Fixes
- **A sub-server could be unswitchable for five minutes after you created it.** The check
  read a disk report the node refreshes every five minutes when disk quotas are
  unavailable, and skipped itself entirely when that report was missing. `core`

## 2026.09.24.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A custom tab now names the site it is showing.** Managing tabs is part of the Server
  admin preset, so a delegated member can point one anywhere, and the page filled the
  panel with nothing on screen saying whose it was. `core`

### Fixes
- **Notifications no longer vanish when the ticket system is switched off.** The inbox was
  gated with tickets and has since grown notices that have nothing to do with them,
  including the one telling an owner their server failed to install. `core`

## 2026.09.24.3

### Features
- Nothing.

### Breaking
- An address given to the API as a plain hostname is now held to the same rules as the
  picker and the custom-domain field. Operator tooling is unaffected. `core`

### Security
- **A tenant could claim an address with none of the checks applied.** Sending the same
  hostname in the raw field skipped the custom-domain switch, the ownership proof, the
  name format and the per-account allowance - and first registration wins. `core`
- **A server's activity log now records what the people you invited actually do.** It
  listed power actions and membership only, so deleting files, running console commands
  and changing backups, schedules, addresses or tabs left no trace at all. `core`

### Fixes
- Nothing.

## 2026.09.24.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **The deletion record is actually written now.** Its reference to the removed account was
  refused by the database - the column is a foreign key onto the accounts table - so the row
  never appeared and the removal stayed unrecorded. The id, username and address are in the
  row itself. `core`

### Fixes
- Nothing.

## 2026.09.24

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Deleting an account is now on the record.** The admin delete wrote no audit row at all,
  so the removals an operator performs left no trace. The row carries the username and
  address, because the account row it points at is gone. `core`

### Fixes
- **The automatic inactivity sweep records which account it removed.** Its row said only
  that some account had been deleted: the reference to the user is nulled by the delete
  itself. `core`

## 2026.09.21.6

### Features
- Nothing.

### Breaking
- **Seven admin account actions now ask for the operator's own password.** Setting an
  account's password, removing its second factor, changing its address, creating a
  privileged account, and the role, permission-flag and panel-role grants. An API client
  driving these sends a `reauth` object. `core` `panel`

### Security
- **An admin session alone can no longer take over an account.** None of those actions
  asked for anything beyond the session, so a stolen admin session was silent access to
  every account on the platform. `core` `panel`

### Fixes
- Nothing.

## 2026.09.21.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A two-factor code can now be used only once.** The same six digits logged the same
  account in repeatedly, and the neighbouring 30-second codes worked too, so a code seen
  once was good for about 90 seconds and for as many sessions as its holder wanted. `core`

### Fixes
- Nothing.

## 2026.09.21.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Setting file access to beam-only now switches SFTP off.** The panel already refused to
  hand out credentials, but the node kept accepting SFTP logins and Core kept republishing
  every user's password hash for it. `core` `node`

### Fixes
- **Deleting an account that still owns servers says so.** It answered a plain server error
  and put the reason in the log instead of in front of the operator. `core`

## 2026.09.21.3

### Features
- Nothing.

### Breaking
- **A scheduled task now needs the capability it performs**, not only the right to manage the
  schedule: a restart task needs `power.restart`, a message task needs `console.send`. `core`

### Security
- **A server can only be linked to a proxy owned by the same account.** A link across two
  accounts put that account's proxy on the server's ingress allow-list and listed the server
  in their network view. `core`
- **RCON errors no longer carry the container's private address.** A friend holding only
  `rcon.exec` read the server's internal IP and port out of one failed command. `core`

### Fixes
- **A failed installation now tells the server's owner why.** It wrote the status "stopped"
  and left the reason in the node's log, so the server looked installed and simply idle.
  `core` `node`
- **Editing a member's permissions refuses a body it does not understand**, as the invite
  already does. A mistyped field name answered "success" and removed every permission the
  member had. `core`
- **The member list reports what a member can actually do.** It read the legacy permission
  blob only, so anyone added through the access page appeared with no permissions at all.
  `core`

## 2026.09.21.2

### Features
- Nothing.

### Breaking
- **Inviting a member through the API now requires an explicit `permissions` object,** and
  refuses a field or a permission key it does not recognise. Leaving permissions out used to
  grant everything except member management. `core`

### Security
- **A published tab no longer shows the node's own error text.** Someone holding a share link
  to a stopped server was handed its container name, which carries the server's UUID, and the
  fact that it was not running. `core`

### Fixes
- **The sub-server limit holds now.** It was counted from a cache that a stopped server does
  not write, so it lapsed exactly when sub-servers get added, and copying one never checked
  it at all. `core`
- **An upload carrying no file is refused** instead of answering "0 files uploaded
  successfully". The part has to be named `files`, and the error says so. `core`

## 2026.09.21

### Features
- **A new ticket now tells support it exists.** Admins and support get a notification when a
  ticket is opened and when a customer reopens a closed one; before, the only way to learn
  about a waiting customer was to open the inbox and look. `core`

### Breaking
- Nothing.

### Security
- **A suspended account can no longer make its node work.** The cutoff covered the Start
  button only, so a reinstall brought the server back up. It now covers installing,
  reinstalling, switching sub-server, resources, mods, storage moves, restores and beam. `core`

### Fixes
- **A reply on a ticket reaches whoever answered it.** Only the creator, the assignee and
  explicit watchers were told, so a supporter who had answered heard nothing about the
  customer's next reply. A customer writing on a resolved or closed ticket now reopens it. `core`
- **The status page no longer reports the gateway as degraded because of a link registration
  that outlived its link.** A registration lives 24 hours, so a link redeployed under a new
  token left a ghost; links are now counted, and only routes with no link at all are a fault. `core`
- **The storefront check tests every call Core makes to the store,** not only the first one.
  It reported the storefront healthy while account details and billing consent were
  unreachable. `core`

## 2026.09.20.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A node's public address is no longer handed to every user who can see a server.**
  It is kept where it is needed: for admins, for direct (non-gateway) routing, for SFTP
  file access and on a customer's own machine. `core` `panel`
- **The power endpoint checks permission before it answers about a server's state,** so a
  server's id and rough state can no longer be probed from any account. `core`

### Fixes
- **The SFTP line above the upload box says what it knows** instead of loading forever. It
  now names the host, or says SFTP is off on this platform. `core` `panel`
- **Creating a server through the API names the wrong field.** A node uuid where the numeric
  id belongs used to answer "Node not found", and leaving the owner out answered "Owner not
  found"; the owner now defaults to the caller. `core`

## 2026.09.20.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Deleting a backup schedule or a server deletes its archives too.** Only the database
  rows went before, and the files stayed in object storage with nothing naming them, so
  they could not even be listed as leftovers. `core`

## 2026.09.20

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A pack built in the panel can be installed again.** A node is now told Core's public
  address when it connects, so `MODPACK_MIRROR_HOSTS` no longer has to be set by hand -
  set "Core public URL" under Settings, Modpacks. `core` `node`
- **The CurseForge CDN is no longer in the node's pack download allowlist.** Those files
  have needed an API key since July, so such a download could only end in a 401. `node`

## 2026.09.19.4

### Features
- **Technic Platform modpacks in server setup,** next to Modrinth: the author's server
  pack when there is one, otherwise the client pack with a warning. Update nodes first. `core` `panel` `node`

### Breaking
- Nothing.

### Security
- **Technic downloads refuse internal addresses:** a pack author chooses the host, and a
  node shares a network with Redis and Postgres. `node`

### Fixes
- **Forge 1.12 to 1.16 servers start:** the node did not recognise the jar those installers
  write and stopped with "no runnable server found". `node`
- **Modrinth and Technic are asked less aggressively:** a 429 pauses calls until the reset,
  and every request names DYLARIS with a contact URL. `core` `node`

## 2026.09.19.3

### Features
- **Route-only has its own switch** under Features. Unset it follows BYON, so nothing
  changes until you set it; usage, billing and grants open with either. `core` `panel`
- **Customers reset and re-admit their own machines.** The owner enters the key fingerprint
  the node now logs, and only that key is admitted, from any address. `core` `panel` `node`

### Breaking
- Nothing.

### Security
- **Admitting a node binds the admission to the key it presented,** not only to its
  address; an operator can no longer admit a key onto a customer's machine. `core`

### Fixes
- **Deleting a server tells the hub by the server,** so its addresses no longer come back
  after Redis lost its route keys. Deploy the hub before Core to skip one warning. `core`
- **A suspension keeps a customer machine's tunnel until its servers report stopped,**
  at most two hours; before, the stop never arrived and they kept running. `core`
- **The deploy file remembers Linux or Windows** per browser, and says in its header
  which machine it is for. `panel`

## 2026.09.19.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Removing a customer's machine now takes it off the overlay.** Its warp key is revoked
  and its WireGuard peer dropped; its Link token goes with it. `core`
- **A retried failed payment no longer lifts a suspension,** and repeated dunning or
  suspend calls no longer restart the grace window. `core`
- **Claiming a route-only address checks the subscription on the server,** not only in
  the panel, so a suspended tenant cannot take addresses through the API. `core`
- **An admin's immediate suspension now revokes the tenant's node keys too,** dropping
  their BYON tunnels at once instead of after the grace window. `core` `panel`

### Fixes
- **Maintenance mode no longer blocks warp and link.** Their endpoints are exempt; enrol,
  assignment and link-boot share a new limit of 300 a minute per address, not login's. `core`
- **A tenant whose product lapsed still sees what they hold,** with its remove and revoke
  buttons, instead of a notice that hid the only way out. `panel`
- **The route-only file allows every target of that link,** not only one; a database
  fault while checking a kit key answers 503, not "revoked". `core` `panel`

## 2026.09.19

### Features
- **Route-only links talk to Core, not Redis.** New `/api/warp/link/{edges,heartbeat,stats}`;
  Core writes the link's token and presence keys. The kit is one container. `core` `panel`

### Breaking
- **The warp-based route-only kit is gone.** Warp enroll refuses a route-only key and
  link-boot hands it no Redis login; kits must redeploy with the new file. `core` `panel`

### Security
- **Route-only kits get no Redis login and cannot join the overlay.** Existing `link-*` ACL
  users are not removed for you: delete them once with `ACL DELUSER`. `core`

### Fixes
- Nothing.

## 2026.09.18

### Features
- Nothing.

### Breaking
- **The XDP DDoS filter is removed.** Settings -> Gateway loses its "DDoS Protection" tab and
  `/api/admin/xdp/config` is gone. It was off by default; volumetric filtering belongs to
  your hosting provider's network. `core` `panel`
- **The edge card no longer shows XDP drop counters,** and the `edge.xdp_*` series are no
  longer recorded. History already stored stays until you delete it. `core` `panel`

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.16.4

### Features
- Nothing.

### Breaking
- **Solder is removed.** The Technic launcher API, Solder keys and clients, "Publish to
  Solder" and the Solder import are gone; Core drops their tables and columns on boot. `core` `panel`
- **That schema change is one way.** An older Core no longer starts on a database this
  release has booted; to roll back, first run the restore SQL in `core/database/db_solder_removal.go`. `core`
- **The pack builder stays; built packs now download from `/mirror/`.** If you used the
  public delivery mode, add your Core host to the nodes' `MODPACK_MIRROR_HOSTS`. `core` `panel`

### Security
- Nothing.

### Fixes
- **The "this file runs no Link" warning no longer shows to owners whose machines are
  all set up.** It sat under a list of connected machines and told them to bind a key
  they had already bound; their own file is the one behind "Deploy file". `core` `panel`

## 2026.09.16.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Deleting an account now removes its overlay tunnels.** The WireGuard peers of a
  deleted account stayed configured on the leader with no row left to name them, so the
  machine kept its place in the overlay for good. Revoked keys are included, which is
  where a suspended tenant's peers live. `core`
- **Deleting an account revokes every overlay key it holds.** In the default
  "anonymize" mode the account row survives, so nothing cascaded and the machine
  re-enrolled into the overlay on its own timer. `core`

### Fixes
- **Deleting a machine removes the addresses and Redis keys of the servers on it.**
  Only the single-server delete did this, so a force-delete or a customer removing
  their own machine left both behind. `core`
- **Deleting a route from the admin screen clears its cached entry.** The address kept
  resolving at the edge until a background sweep happened to notice. `core`
- **Force-deleting a machine removes its Redis user and keys.** It was the only
  delete path that left both behind, and neither expires. `core`

## 2026.09.16.2

### Features
- **A customer sees whether their Link is connected.** My infrastructure shows it per
  protected address and per customer machine, with a sentence saying what to do. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.16

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **gRPC updated for an advisory (GO-2026-6443).** A request with no authority or Host
  header could crash a gRPC server; Core and the node both serve one. `core` `node`

### Fixes
- **A customer's node file carries its Link again.** Since 2026.09.12 the file the panel
  wrote left the Link out, so no player could reach a server on that machine. `panel`
- **A route-only file now allows the address the routes point at,** instead of always
  127.0.0.1, when every route of that customer agrees on one. `panel`
- **A limit of zero machines no longer reads as unlimited** in My infrastructure, and the
  node file no longer sets NODE_MANAGES_LINK, which nodes ignore. `panel`

## 2026.09.15

### Features
- **An External node now gets a deploy file that includes its Link.** Settings -> Warp adds
  the machine in one step, and it joins as a platform node instead of the admin's own. `core` `panel`

### Breaking
- **The Warp deploy dialog offers External nodes only.** Its BYON and route-only files could
  never start a Link; customers get working ones on their own pages. `panel`
- **External nodes added before this release keep their old key and owner.** Their key
  cannot start a Link; add the machine again to move it to the new setup. `core` `panel`

### Security
- **Only an admin can add an External node, and customer node-key actions no longer reach
  its key.** A platform node receives other customers' servers. `core`
- **An External node re-pairs only through an admission in the panel,** never through the
  cluster secret, like a customer's machine. `core`

### Fixes
- **Automatic rebalancing no longer moves servers between the datacenter and External
  nodes,** and a manual move there takes the same transfer path as a customer machine. `core`
- **Stale labels corrected:** the Billing setting is now "Migration link lifetime", since
  backups and restores no longer use it. `panel`

## 2026.09.14.2

### Features
- **Backups on object storage can reach about 600 GiB, within the backup storage allowance.**
  The node uploads parts through URLs Core signs as it goes, without staging to disk. `core` `node`
- **"Test" on a backup storage now also proves a multipart upload.** It sends two parts
  from Core, completes, checks the size and deletes the object. `core`

### Breaking
- **Update core and node together.** A node older than this release cannot back up to or
  restore from object storage; Core refuses it with a clear message. `core` `node`

### Security
- **No node receives object-storage credentials any more.** A node on an s3 storage got
  the access key in its command stream; now every node gets signed URLs only. `core` `node`
- **If your nodes backed up to a plain s3 storage, rotate that key pair.** Earlier backup
  commands carried it, and a node's command stream keeps its recent commands.

### Fixes
- **A backup upload URL no longer expires while the backup waits or archives.** Its
  lifetime counted from dispatch; URLs are now signed when each part starts. `core` `node`
- **A failed backup no longer leaves an unfinished upload, and a refused restore no longer
  stops the server first.** `core` `node`
- **A backup still uploading after six hours is no longer marked failed.** Core measures a
  stalled upload from its last part, not from the start of the backup. `core`

## 2026.09.14

### Features
- Nothing.

### Breaking
- **Only an admin can create an admin or give the admin or support role.** A role holding
  the user rights could, including for itself. `core`

### Security
- **Staff can no longer take over an account with more panel rights than theirs.** Password,
  2FA, email, name, role, limits and delete refuse those and admins. `core`

### Fixes
- Nothing.

## 2026.09.13

### Features
- Nothing.

### Breaking
- **With BYON on, admins no longer reach a user's servers directly.** Files, beam, console
  and grants need that user's invite; resetting their password still works. `core`
- **An External node is only its enrolling admin's for now.** Other admins no longer open its
  servers or change it; its token makes that admin the owner. `core`
- **Only a server's owner can transfer it.** A member holding the settings right could move
  it onto their own machine. `core`

### Security
- **A Core restart no longer verifies accounts or grants regions.** Every boot marked
  unconfirmed emails as verified and gave all regions to users limited to none. `core`
- **Staff can no longer change a user's machine, its servers or its warp keys.** Reassign,
  move, demo flag, pairing, CPU pool, overcommit, key rolls and key ids went unchecked. `core`
- **Ownership checks fail closed.** A settings or server read that fails no longer opens a
  user's machine to admins. `core`

### Fixes
- **Accounts an admin creates are stored as verified.** They get no verification mail, and
  used to depend on a restart to be allowed in. `core`
- **Deleting a route from a server's page deletes only that server's route.** For an admin
  it deleted any route by name. `core`

## 2026.09.12.3

### Features
- Nothing.

### Breaking
- **With BYON on, a user's machine shows its node tools to its owner, not to admins.**
  Server list, storage, CPU view and disk tools; its servers still open by URL. `core`
- **Force-delete is refused for a machine that belongs to a user.** It deleted every
  server on it, of every owner. `core`

### Security
- **"View nodes" no longer reads the files of live servers.** The orphan file browser
  accepted any server's id, not only orphaned folders. `core`

### Fixes
- **A member's server list now matches what they can open.** Account-wide and inherited
  access was missing, and a grant with no server rights still listed servers. `core`
- **Region limits no longer hide a server a user was invited to.** `core`
- **Deleting an orphaned folder stops when the database cannot answer.** It used to read
  that as "no such server". `core`

## 2026.09.12.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A node now recognises a Link whatever the container is called.** It reads the
  `com.dylaris.role=link` label the Link image carries, so a Link from your own
  registry under a generated name is no longer refused by every server. `node`
- **A Link with no Docker address is reported instead of silently ignored.** A
  host-networked one cannot appear in any rule, so every server on that host refused
  it while nothing warned about it. `node`

## 2026.09.12

### Features
- **Deploy files now set how long a Link keeps its players when it is stopped.** It
  finishes the sessions it has instead of dropping them, and the new file gives it
  six hours. `panel`

### Breaking
- **A node no longer starts a Link.** `NODE_MANAGES_LINK` and `LINK_IMAGE` do nothing;
  deploy the Link beside the node, as the current deploy file does. `node` `core` `panel`
- **A Link started from an older deploy file will not come up on the current image.**
  `LINK_DRAIN_TIMEOUT` is required and has no default; regenerate the file or add the
  line. `panel`
- **A node deploy file written with a key that is not bound to a machine now carries a
  warning instead of a Link,** because only a bound key can start one. `panel`

### Security
- Nothing.

### Fixes
- **Docker Desktop machines get the Link beside the node too.** It was held back
  because the Link reached the overlay proxy through Docker's host gateway, which is
  Windows there; it now uses its own network's gateway. `core` `panel`

## 2026.09.11.2

### Features
- **The panel warns about a gateway node without a Link**, on Infrastructure and in
  Settings -> Nodes. `panel` `core` `node`
- **BYON machines run their Link beside the node,** booted by Core through the
  machine's warp key. `core` `panel`
- **Roll key no longer restarts a node that logs in with a key;** its Redis logins stay.
  Reset pairing still replaces everything and restarts it. `core` `panel`

### Breaking
- **With `NODE_MANAGES_LINK=false` a node removes the Link it started.** Bring the
  Link service up first. `node`
- **A node that registered its key is refused on an older image.** Before rolling one
  back use Roll key; without `CLUSTER_SECRET` it needs Admit on every reconnect. `node`

### Security
- **A node logs in with its own Ed25519 key,** registered on its first connect; a
  database dump plus `CLUSTER_SECRET` no longer computes that login. `core` `node`
- **Core no longer re-pairs a customer's node on the cluster secret alone,** and a
  database error no longer enrols a known node as a new one. `core`

### Fixes
- **Node deploy files carry the control-channel pin again;** some wrote
  `GRPC_TLS_ENABLED: "false"` and never reached a TLS Core. Redeploy those. `core` `panel`

## 2026.09.11

### Features
- **An in-cluster node no longer needs a Redis address.** Core tells it where
  Redis is when it connects, and the node keeps the answer on disk so it also
  starts while Core is unreachable. `REDIS_ADDR` is only a fallback now. `core`
  `node`
- **Roll key.** Settings -> Nodes replaces an online node's secret in one step.
  A node without the cluster secret re-pairs by itself within a minute instead
  of waiting to be admitted. `core` `panel`
- Core now learns from the hub which Link serves each node and binds routes to
  it. Nothing changes yet; it lets a Link run as a cluster service. `core`

### Breaking
- **Tenant network isolation is removed, and `SIDECAR_REDIS_ADDR` with it.** The
  per-server network policy is the isolation now; remove the variable. `node`
- **A node that had isolation on restarts its servers once.** If
  `SIDECAR_REDIS_ADDR` held an IP, the first start moves every running server to
  `dylaris_net`; leftover `dylaris_tenant_*` networks can then be removed. `node`

### Security
- **A node no longer puts its enroll token into its Redis heartbeat.** Nothing
  read it there. `node`

### Fixes
- **The stale-node sweep no longer deletes operator nodes that cannot re-pair
  by themselves.** It now only removes nodes that were enrolled with the
  cluster secret. `core`

## 2026.09.10.6

### Features
- A node now reports which machine it runs on. Groundwork: it lets a Link be
  tied to its node without being configured with one, which is what a Link
  running as a cluster service rather than a node sidecar will need. Nothing
  changes for you yet. `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.10.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Correction to 2026.09.10.4.** That entry said Link bandwidth would appear
  under Gateway. It does not: a Link reports no throughput of its own and is
  deliberately left out of the bandwidth view, because a permanent 0 bps cannot
  be told apart from an outage. What the fix restored is a Link's counters -
  tunnels established and lost, resumes served and refused, dial and handshake
  failures - and those appear under Statistics. Nothing to install; the fix
  itself shipped with 2026.09.10.4.

## 2026.09.10.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Link bandwidth appears under Gateway.** Every Link has been publishing its
  throughput since the feature shipped and none of it was ever stored: the
  Redis account a Link is given covered its error stream but not its statistics
  stream, so each write was refused and the panel had nothing to draw. Nodes
  pick the corrected account up within a minute of the deploy, with no restart.
  `core`

## 2026.09.10.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Unlinking a server from its proxy now withdraws the proxy's access at
  once.** It waited for the next publish, so for up to half a minute the proxy
  could still reach a server somebody had just disconnected it from. Linking
  already took effect immediately. `core`

### Fixes
- Nothing.

## 2026.09.10.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **The per-server rules from the last release reached no node.** The server
  list Core builds them from carried the node's NAME but not its id, so every
  server was filed under a machine that does not exist and each real node was
  sent an empty policy. Nothing failed anywhere - a missing id reads as zero.
  `core`

## 2026.09.10

### Features
- **A game server now refuses connections from other game servers.** It accepts
  the node, the Link, and the proxy it is linked to in the panel - nothing else.
  The rules live in the server's own container and are re-applied after every
  restart. `core` `node`
- **Settings -> Nodes shows whether a node is enforcing them**, how many of its
  servers carry the rules, and says so plainly when something is not holding.
  `core` `panel`

### Breaking
- **Servers on your own nodes can no longer reach each other directly.** In a
  BungeeCord or Velocity network nothing needs that - cross-server plugin
  messages travel through the proxy - and plugins sharing a database or Redis
  are unaffected, because outbound traffic is not filtered. If you run something
  that opens a direct socket between two servers, it will be refused. Nothing is
  enforced until Core has sent the node a policy, so an older Core cannot switch
  this on by surprise. `core` `node`

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.09.11

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **The isolation badge in Settings -> Nodes was answering from the database
  instead of from the node.** It read "Shared network" on every machine,
  including ones isolating perfectly well, and said the same about nodes that
  had reported nothing at all. A node that has not reported now shows no badge.
  `core`
- **A host-networked node no longer claims to isolate.** It cannot join a
  per-tenant network, so its servers stay on the shared one - but it reported
  the setting instead of the fact and showed a green "Isolated". `node`
- **"Isolation off" now names which of the three reasons applies.** Host
  networking and the warp proxy both pointed the reader at SIDECAR_REDIS_ADDR,
  which is irrelevant on the first and must not be set on the second. `node`

## 2026.09.09.10

### Features
- **Settings -> Nodes says whether a node isolates its tenants.** It was one
  line in the node's log at boot, on a machine whose logs die with the
  container. Three states, because isolation can be on and a server still end up
  on the shared network: Isolated, Shared network, and Isolation not holding
  with the reason and the count. `core` `node` `panel`

### Breaking
- **`SIDECAR_REDIS_ADDR` is now required on the node; without it the node
  refuses to start.** Set it in the node's environment BEFORE deploying this
  release. In Swarm it is the leader node's private IP, e.g. `10.0.0.5:6379`;
  on a single host it is the Redis service name. It used to fall back to
  `REDIS_ADDR` silently, and that fallback is also what decided whether tenant
  isolation was available - so the setting governing isolation was one nobody
  had to make. External/BYON nodes are unaffected: they reach Redis through
  warp's local proxy, where the address is resolved per network. `node`

### Security
- Nothing.

### Fixes
- **Enlarging a tenant's network no longer destroys their servers.** Growing a
  tenant past ~60 servers on one node removed their containers, then failed to
  remove the old network because the Link was still attached to it, and returned
  before putting any container back. Every failure path now restores both the
  containers and the recorded subnet. `node`

## 2026.09.09.9

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Signing in inside the Beam app no longer bounces straight back to the
  sign-in form.** Beam is shown the panel through its own proxy, and the step
  that hands the session to the page only runs on a full page load - which
  signing in was not doing. `panel`
- **A Beam file operation that cannot start now says why.** Every one of them
  reported "not logged in", including to somebody plainly signed in: one failed
  handshake between the panel and the app was remembered as the answer for the
  rest of the session, and nothing retried it. It retries now, and reports the
  real reason when it cannot. `panel`
- **The Beam app no longer offers you a download of itself.** The Files page
  showed the "Download Beam" bar inside Beam. `panel`

## 2026.09.09.8

### Features
- **Settings -> Mailing now holds both halves of mail**: how it is sent, and
  what it says. The transport settings were filed under User settings, where
  most of what sends mail here has nothing to do with accounts. `panel`
- **Roles shows who actually holds one.** Two lists side by side: everyone with
  a panel role, an override or admin, and a searchable list of every user to
  assign from. The old table showed the legacy role in a column beside a button
  that edits the panel role. `core` `panel`
- **A node's addresses are on its card**, public and private, blurred until you
  ask for one and blurred again on the next load. Click a value to copy it
  without revealing it. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A node in an unknown region was told to fix the wrong setting.** The error
  named DYLARIS_REGION, which is Core's own region and does nothing on a node.
  The node reads NODE_REGION. `core`
- **Settings opens on Status** instead of Modules. `panel`
- **A renamed region shows its new name** in the node list and the create-server
  wizard. Both read a built-in table of labels, so renaming a region in
  Settings -> Regions changed nothing outside that page. `panel`

## 2026.09.09.7

### Features
- **A running backup now shows how much it has archived**, updated every few
  seconds. Not a phase: the archive and the upload run at the same time through
  one pipe, so bytes is the only number that is true at every moment of a run.
  `core` `node` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Backups of a running server are consistent again.** Saving is paused and
  flushed before the files are read, and switched back on afterwards. Until now
  the archive held only what the server had happened to write to disk, so a
  restore could put players back where they last saved rather than where they
  were - and a large world could be captured mid-write and fail only at restore
  time. `node`
- **The backups page no longer flickers while a backup runs.** It replaced the
  job list with placeholders on every five-second refresh. `panel`
- **A failed backup says why, where you can read it.** The message was rendered
  after the delete button, truncated, with the text only in a tooltip. The
  status word is now coloured too - a failure used to be the same grey as
  everything else. `panel`

## 2026.09.09.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Restarting a node no longer disconnects the players on it.** The Link
  sidecar was destroyed and rebuilt on every node start, so a stack deploy took
  every gateway-routed player on every host offline for 10 to 30 seconds and cut
  any file transfer running through it - whether or not anything about the Link
  had changed. The node now compares the running container and leaves a correct
  one alone. `node`
- **The link count on the Infrastructure page always read zero.** It matched an
  image name nothing has ever shipped, so a node running its Link reported none.
  `node`

## 2026.09.09.5

### Features
- **Tickets and Library keep the audience you give them.** Settings -> Modules
  offers All/Admin for both, and every Core start used to write that column
  back, so the choice held only until the next restart. Tickets now starts
  admin-only. `core`
- **Reordering those two modules sticks as well**, for the same reason. `core`

### Breaking
- **A node's region and tags come from the node, always.** The Configure dialog
  in Settings -> Nodes is gone: `NODE_REGION` and `NODE_TAGS` on the machine are
  now the only place they are set, and the first heartbeat after this release
  replaces whatever the panel holds. Check those two variables on any node you
  configured by hand before you deploy. `core` `panel`

### Security
- Nothing.

### Fixes
- **The panel named the wrong variable for a node's region.** It asked for
  `DYLARIS_REGION`, which is Core's own region; a node reads `NODE_REGION` and
  ignores the other one entirely. `panel`

## 2026.09.09.4

### Features
- **A node Core is refusing is now listed in the panel.** Settings -> Nodes
  shows the attempt with the address Core observed and what the machine reports
  about itself, and one click admits it: the node picks up a new secret on its
  next retry, about a minute later. `core` `node` `panel`
- **NODE_RECOVERY_TOKEN is gone.** Re-pairing a node no longer means editing its
  environment and restarting it - on a Swarm stack that was a stack edit and a
  redeploy to re-admit one host. If you run the Swarm stack, take the new
  `NODE_HOSTNAME: "{{.Node.Hostname}}"` line with it, or the panel shows a
  container id where the machine's name should be. `core` `node`
- **A node that has lost its secret keeps dialling instead of stopping at
  startup.** That is what makes it visible and admittable. It still refuses to
  re-register as a NEW node, which is the thing that guard was written for.
  `node`

### Breaking
- **NODE_RECOVERY_TOKEN is no longer read by the node.** Remove it from your node
  environment; a token minted before this release can no longer be redeemed.
  Settings -> Nodes replaces it. `node`

### Security
- **An admission is bound to the address Core saw the node connect from and
  lapses after 15 minutes.** The identity on a refused attempt is self-reported,
  so an approval that stood indefinitely, or for any address, would admit
  whoever presented that identity next. `core`

### Fixes
- **A refused node connection left no record anywhere.** It was one line on
  Core's stdout, which goes when the container restarts, so a node retrying for
  hours looked exactly like a machine that had been switched off. `core`

## 2026.09.09.3

### Features
- **Settings -> Features is four tabs instead of one long page**: Subsystems,
  Infrastructure, User API keys and Custom tabs. Each tab saves only what it
  shows, so one tab can no longer revert a switch on another. `core` `panel`
- **Tickets has one switch, not two.** Its navbar module now follows the feature
  itself. With the feature on and the module off, the whole ticket API used to
  be live with nothing in the panel leading to it. `core` `panel`
- **The file library has its own switch** under Features -> Subsystems. Who sees
  it stays in Settings -> Modules. `core` `panel`

### Breaking
- Nothing.

### Security
- **The file library was readable by any signed-in user even with its module
  switched off.** A module row hides a navbar entry; the page and every
  `/api/library` endpoint had no check of their own. All six now refuse when the
  library is off. `core` `panel`

### Fixes
- **Infrastructure offered a working-looking off switch** in Settings -> Modules
  that Core then refused. It is locked like Servers and Admin. `panel`
- **A derived module row could stay stale forever.** Custom Tabs was only
  recalculated when the tab-proxy card was saved, so an install that got its
  flag first had no navbar entry until someone saved that form again. Every
  derived row is now recalculated at startup. `core`

## 2026.09.09.2

### Features
- **Servers on a customer's own node no longer appear in operator lists.** Admin
  -> Servers and the admin view of the sidebar now show the platform's own
  machines plus anything you own or were invited to. They used to be sent to the
  browser and merely hidden there. `core` `panel`
- **Settings -> Nodes is split into Nodes and External nodes**, and no longer
  lists machines a customer brought. Configure, Reset pairing and the setup
  values have no meaning on hardware somebody else owns. `core` `panel`
- **Deleting a node moved to Settings -> Nodes.** Infrastructure is a read-only
  view of how the fleet is doing again, so one machine is managed from one
  screen. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Twenty inputs and one button rendered as unstyled browser controls** on the
  Platform backups, Restore, Users and Mailing screens: they named a CSS class
  that was never defined. `panel`

## 2026.09.09

### Features
- **Every mail the platform sends can now be edited.** Settings -> General ->
  Mailing holds the subject and wording of the confirmation and password-reset
  mails, with the available variables as buttons that insert at the cursor, a
  preview, and a test send to yourself. Untouched templates keep the wording
  they always had. `core` `panel`
- **Mails now go out as HTML with a plain-text copy**, instead of text only. `core`
- **A fresh install starts with support categories.** With none, the ticket form
  refused every submission rather than showing an empty list, so a new install
  had a closed support inbox and nothing said so. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A ticket category can be deleted again, even with tickets on it.** Each
  ticket keeps the category name it was filed under, so nothing loses its label;
  it just stops being filterable by a category that no longer exists. Deleting
  used to be refused outright, which made a name typed wrong during setup
  permanent. `core` `panel`
- **A subject line with a non-ASCII character no longer arrives as gibberish.**
  It could not happen while every subject was fixed in code; it can now that
  they carry names. `core`

## 2026.09.08.6

### Features
- **The user picker puts you first.** Owner and assignment lists now open with
  your own account, then everyone holding a role, then everyone else, each
  alphabetically. `core` `panel`

### Breaking
- Nothing.

### Security
- **A tenant's own machine is no longer a placement target for operators.** The
  target-node picker and the transfer dialog now offer only machines you may
  actually place on, and the create and transfer calls refuse the rest.
  Auto-placement and the rebalancer already worked this way; the explicit
  node choice did not. `core` `panel`

### Fixes
- **A node could be locked out of the platform for good.** When several Core
  replicas issued a node's credential at the same moment, the node kept one and
  Core stored another, and every reconnect after that was refused. Re-pair such
  a node from Settings once this release is running. `core`

## 2026.09.08.5

### Features
- **Every "Test connection" in Settings now says which step failed.** It reaches
  the host first and only then authenticates, so a hostname typo, a firewall, a
  wrong password and a missing database stop arriving as the same sentence.
  Buttons grey out while a test runs, and an unreachable host answers in about
  three seconds instead of hanging. `core` `panel`
- **Four new Link metrics in the statistics picker**, covering how often a
  player was carried across an edge restart and how much data that took. One of
  them, "Resumes refused", counts the sessions that were ended rather than
  resumed with a gap in them. `core`

### Breaking
- **Long-term statistics need a database of their own now.** Recording into the
  platform's own database at hour resolution is gone, and so is the mode that
  chose between the two. Name a PostgreSQL with TimescaleDB in Settings; with
  none named nothing is recorded, and the switch cannot be turned on without
  one. Switching recording OFF still works with the form empty. `core` `panel`

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.08.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Scheduled platform backups now actually run, and retention now actually
  prunes.** The schedule and retention fields were saved and read back but
  nothing acted on them, so a job set to "every 24h" never ran and old bundles
  were kept forever. A backup started by hand prunes too, so a job you only run
  yourself no longer keeps every bundle it ever wrote. `core`

## 2026.09.08.3

### Features
- **Restore a platform bundle.** Upload one - from this installation or from
  another Dylaris - and pick what comes back: the database, the Library, the
  Modpacks, or any combination. The screen tells you what the bundle holds
  before you commit to it. `core` `panel`
- **A restored database goes into a new, empty database you name, never over the
  one Core is running on.** The platform keeps working throughout, a failed
  restore costs nothing, and you switch over by restarting Core with the new
  `DB_*` values once you have checked the result. `core` `panel`

### Breaking
- Nothing.

### Security
- **Restored credentials are re-encrypted for the installation that receives
  them.** Node secrets, storage credentials, the Modrinth token and secret
  settings are stored under the cluster secret of whichever platform wrote them;
  without this step a restore looks like it worked while every node fails to
  authenticate. Anything that cannot be re-encrypted is left untouched and
  reported, never rewritten. `core`
- A bundle entry that would write outside its own area is skipped and reported
  rather than obeyed. A bundle is a file somebody hands you, and it may not have
  come from Dylaris. `core`

### Fixes
- Nothing.

## 2026.09.08.2

### Features
- **Settings, Platform Backups.** Back up the platform itself: the database,
  the Library, Modpacks, and servers you select individually, by owner, or all
  at once. Each run says what it covered and what it skipped. `core` `panel`
- Selected servers are backed up by their OWN backup job, so each archive keeps
  that owner's quota, retention and destination and stays individually
  restorable. A server with no enabled job is reported rather than silently left
  out. `core`
- The statistics database is shown but not yet covered - it is TimescaleDB and
  needs its own handling. Selecting it records the gap in the run instead of
  backing it up half way. `core` `panel`

### Breaking
- Nothing.

### Security
- **A platform bundle is encrypted with a passphrase you set once, and losing it
  loses every bundle taken under it.** There is no recovery: a bundle is restored
  on machines that hold no copy of the passphrase, which is what makes it safe to
  keep anywhere. Write it down outside Dylaris. `core` `panel`
- Downloading a bundle needs the settings WRITE permission, not read: it contains
  the whole database, and with it every node secret and stored credential.
  Downloads stream through Core rather than a pre-signed link, so no URL that
  opens the installation outlives the session. `core`

### Fixes
- Nothing.

## 2026.09.08

### Features
- Groundwork for platform-wide backups: Core can now assemble one bundle from a
  selected set of components and seal it under the backup passphrase. Nothing
  offers it yet. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.07.14

### Features
- **Import a backup archive as a new sub-server.** Setup has a Backup tab: pick
  a `.tar.gz` you downloaded from Dylaris and its files are restored into a
  fresh sub-server. An archive written by 2026.09.07 or later also carries its
  own description, so the loader, versions and mod list are set for you instead
  of being retyped. `core` `node` `panel`
- An archive from an older Dylaris, or from somewhere else, still imports its
  files - you then set the start command and the loader yourself, which is what
  an archive that describes nothing can honestly offer. `core` `node` `panel`

### Breaking
- Nothing.

### Security
- An imported description can no longer name anything on the platform that
  wrote it. The pack reference inside an archive is a row id in the source
  installation's database, so it is dropped on import rather than pointed at
  whatever holds that id here. `core`

### Fixes
- Nothing.

## 2026.09.07.13

### Features
- Groundwork for platform-wide backups: Core can now re-encrypt every stored
  credential from one CLUSTER_SECRET to another, which both a bundle restore on
  a different instance and a secret rotation need. Nothing offers it yet. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.07.12

### Features
- Groundwork for importing a backup archive into a new sub-server: the node can
  now unpack one and read the description it carries. Nothing offers it yet -
  the panel side follows - but the node has to understand it first, so deploy
  this node before the release that does. `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.07.11

### Features
- **A backup now describes itself.** Each archive carries what it contains -
  how each sub-server was installed and which mods were on it - written as its
  first entry, so a downloaded archive can be read on any Dylaris rather than
  only on the one that made it. `core` `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Restoring a backup now restores the mod list too.** Before, only the files
  rolled back: a mod installed after the backup stayed listed in the panel with
  no jar behind it, and a mod uninstalled after the backup came back as a
  running jar the panel knew nothing about. Archives made before this update
  carry no mod list, and a restore of one leaves the list untouched rather than
  guessing. `core` `node`

## 2026.09.07.10

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Backups to a saved storage connection work again.** Every one of them failed
  with "presigned upload not supported for this backend", including
  S3-compatible targets like R2 that can presign perfectly well. Backup rows
  pointing straight at S3, a shared path or node-local storage were never
  affected. `core`
- Settings, Backups is now called **Server Backups**, and says so: it covers the
  archives of game servers, not the platform's own database. `panel`

## 2026.09.07.9

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A modpack's `.mrpack` is no longer stored under a guessable path.** The Node
  downloads it over the unauthenticated Solder mirror, and the old path started
  with the pack owner's user id, which the public Solder API prints in every mod
  download URL. The directory is now derived from `CLUSTER_SECRET`. Builds you
  have already published keep working; nothing to migrate. `core`

### Fixes
- Nothing.

## 2026.09.07.8

### Features
- **Solder is addressed per account.** Each user claims a handle under Account,
  Solder Keys and gets their own URL, `/solder/u/{handle}/api/`. Their pack list
  contains only their packs, and a key only verifies on its owner's address.
  `core` `panel`
- **Pack slugs are unique per account instead of platform-wide.** Two customers
  can both call a pack `skyfactory`; before, the first one to take a name held
  it for everybody. `core`

### Breaking
- **The shared `/solder/api/` is retired** and answers with the new address
  instead. Anyone who linked a Solder there has to enter their own URL on the
  Technic Platform again. A bare slug on a shared URL has no single answer once
  slugs are per account, so the two changes are one. `core`
- **A Solder handle is set once and cannot be changed.** The Technic Platform
  stores the address inside every linked modpack and a launcher keeps it in the
  installed copy, so a rename would silently stop each of them updating. `core`

### Security
- Nothing.

### Fixes
- Renaming a pack's Solder slug onto one that is taken answers 409 with the same
  message creating one does, instead of a flat server error. `core`

## 2026.09.07.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Solder Keys and Solder Clients are now in the account menu.** Both pages
  existed and neither was reachable: the keys page was linked from nowhere at
  all, so the key that links a Solder to the Technic Platform could only be
  found by typing the URL. `core` `panel`

## 2026.09.07.6

### Features
- **A Solder API key issued by the Technic Platform can now be entered under
  Account, Solder Keys.** Linking a self-hosted Solder to technicpack.net was
  impossible before: Technic issues the key on your Technic profile and verifies
  that exact value, while Core could only mint one of its own that Technic has
  never seen. Leave the field empty for a launcher key, which still works as
  before. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A key already registered here is refused with a clear message instead of a
  server error. `core` `panel`

## 2026.09.07.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **The Solder API root answered only with a trailing slash.** `/solder/api`
  fell through to the panel and returned HTML, so the Technic Platform reported
  an invalid Solder URL for a Solder that was working one character away. Both
  spellings now answer the same JSON. The URL to enter at technicpack.net is
  `https://<your panel>/solder/api/`. `core`
- **Solder key verification now returns `created_at`**, which upstream
  TechnicSolder has always sent alongside `valid` and `name`. It was missing,
  and a platform that reads the field would have rejected a valid key. `core`

## 2026.09.07.4

### Features
- Nothing.

### Breaking
- **Route-only locations no longer bring backup storage.** The included
  allowance is per purchased NODE now. A route-only location routes traffic to a
  server the customer runs themselves, so there is nothing of theirs here to
  back up - and a customer holding one of each was given twice what their node
  includes. Traffic allowances are unchanged and still count both. `core`
  `panel`
- **A customer holding only route-only locations falls through to the allowance
  under Settings, Backups**, like any owner without a node, instead of getting a
  node's worth of storage. Unset there still means no limit. `core`

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.07.3

### Features
- **The backup allowance for users without a subscription moved to Settings,
  Backups.** It used to sit under Settings, Billing as "Flat quota per tenant" -
  a screen that is hidden unless the hosted store is linked, so on a self-hosted
  install the one control over every user's backup storage was on a page nobody
  could open, while the guard reading it ran on every backup. `core` `panel`

### Breaking
- **The flat quota field is gone from Settings, Billing and its value moves on
  first start.** A stored `0` is NOT carried across: the old screen wrote one by
  itself when saved, so it says more about that defect than about anyone's
  policy. If you meant a cap of none, set it again under Settings, Backups.
  `core`

### Security
- Nothing.

### Fixes
- **Administrators are no longer subject to the backup allowance.** The operator
  of a hosted install had to sell themselves a subscription before their own
  servers could be backed up. The per-server node-local cap still applies to
  everyone, because it bounds a real disk. `core`
- **A backup to storage the user connected themselves no longer counts against
  the platform allowance.** Those bytes were already excluded from the usage
  figure and from retention; only the gate still charged for them, so a customer
  with their own bucket could pass the ceiling once and never back up again.
  `core`
- **The Usage screen judged backup storage by a different number than the guard
  did.** It read the per-user override alone, so a customer on their purchase's
  allowance was never shown as over while their backups were being refused.
  `core` `panel`

## 2026.09.07.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A backup storage limit of 0 GB refused every backup with an unfollowable
  message.** The refusal read "0 / 0 GB used - delete old backups", which
  neither names the cause nor can be acted on. It now says the allowance is
  zero and where to change it, and usage below a gigabyte is no longer rounded
  to 0. `core`
- **The user override screen called a platform quota of 0 GB "unlimited".** The
  API reported an unset platform limit as `0`, and the panel labelled that as no
  cap - the opposite of what the platform enforces, which is a cap of NONE.
  Check Settings, Billing if backups are being refused: a `0` stored there
  before this caps every tenant who holds no entitlement. `core` `panel`

## 2026.09.07

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Backups to S3-compatible storage failed with a checksum error.** The AWS SDK
  now attaches a CRC32 to every upload, and for a body whose size is not known
  in advance it sends that checksum in a trailer some providers do not
  implement, which answered `BadDigest ... Actual CRC32 was: 00000000`. Seen on
  Cloudflare R2. Backups and Core file storage share the client, so both are
  fixed. `core`
- The self-hosting guide described a separate `panel` container pulling
  `platform-panel`. That image does not exist: Core builds the panel into its
  own image and serves it on the API port. The guide now deploys four
  containers, not five. `core`
- **A backup target's prefix was collected, shown back, and then ignored.** An
  account's own S3 backup storage wrote every archive to the bucket root while
  the panel displayed it as `bucket/prefix`. If one of yours has a prefix set,
  new archives now land under it - the ones already in the root stay where they
  are and are no longer listed, so move them if you want them kept. `core`

## 2026.09.06.3

### Features
- The overlay key of a machine, and the key of a protected address, can now be
  replaced from the panel without taking anything apart. The machine keeps its
  name, its address and its servers; only the key in your compose file changes,
  and the old one stops opening new connections at once. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **The deploy snippet named images that do not exist.** After the move to the
  new registry the templates kept the old middle segment, so the compose file
  the panel handed out said `dylaris-dev/dylaris-gateway-warp` instead of
  `dylaris-dev/gateway-warp`, for warp, link and the node agent alike. Copy a
  fresh snippet. `core` `panel`
- An enrollment key that had already been used, or had expired, stayed in the
  list of keys waiting to be used. Adding one machine therefore looked like two
  entries to delete, next to the overlay key of that same machine. The list now
  shows exactly what counts against your plan. `core` `panel`

## 2026.09.06.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A Minecraft server created before the registry move kept starting from the
  old image address.** The stored runtime image was rewritten in the database,
  but a container never reads that column again: a restart reuses the previous
  container's image and a manually deleted one is rebuilt from the node's saved
  config. Both now rewrite the old address, so the server keeps starting once
  the local copy of the deleted image is gone. `node`

## 2026.09.06

### Features
- Nothing.

### Breaking
- **Every image moved to a new registry path.** The project now lives in the
  `dylaris-dev` organisation, so `ghcr.io/bartis-dev/dylaris-platform-*` is now
  `ghcr.io/dylaris-dev/platform-*` and `ghcr.io/bartis-dev/dylaris-gateway-*` is
  now `ghcr.io/dylaris-dev/gateway-*`. Update your compose or stack files before
  your next deploy; the old paths are not redirected. `core` `node` `panel`
- The stored Minecraft runtime image of every existing server is rewritten
  automatically on first boot after this update, so servers created before the
  move keep starting. Nothing to do, but the count appears in the Core log. `core`

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.04.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A ticket is now filed under the region of the server it names, instead of
  always under `default`. The support inbox shows a region badge per ticket and
  offers a region filter once you run more than one region, both reading that
  field, so on a multi-region install every ticket looked like `default` and
  picking a real region emptied the list. Tickets opened before this update keep
  their old value. `core`
- The ticket API no longer accepts a `serverRegion` from the client. It is taken
  from the server row the request was already authorised against, so a ticket
  cannot claim a region its server does not have. `core`

## 2026.09.04.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A node's self-reported region is now checked against your configured regions
  before it is stored, the same rule that already applied when an admin sets one
  by hand. A typo in `DYLARIS_REGION` used to be written straight through, which
  quietly misdirected Beam transfers, hid the node's servers from regional staff
  and let a region be deleted while servers still ran in it. An unknown value is
  reported once on the Errors screen instead. `core`
- Region access checks now ignore case and surrounding whitespace, matching how
  every other region comparison in the platform already worked. A region stored
  as `EU` no longer hides its servers from staff granted `eu`. `core`

## 2026.09.04.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Failures inside the shared-storage verifier now reach the Errors screen instead
  of the log alone - including the one that stopped a storage fault from being
  recorded at all, which used to hide every other fault with it. `core`
- A backup whose upload failed left the half-written archive behind, and nothing
  ever removed it: retention only prunes successful runs. On node-local storage it
  counted against the per-server backup quota and showed as used space while
  appearing in no backup list. It is now cleaned up. `node`

## 2026.09.04.2

### Features
- An account's email address can now be seen and changed under Users. Neither
  was possible before: the screen showed it nowhere and no endpoint could write
  it. The new address is stored unverified, and a verification goes out when the
  policy requires one. `core` `panel`

### Breaking
- Deleting servers is now ADMIN-ONLY. A non-admin who was granted the
  "can delete servers" flag loses it, including for their own servers - the
  stored flag is no longer read. Grant an admin role if someone must delete.
  `core` `panel`

### Security
- Nothing.

### Fixes
- The Region Access section no longer renders as a heading over empty space with
  a Save button under it. The picker hides itself when only one region exists;
  now the section around it follows. `panel`
- Region access can no longer be saved when the account's current access failed
  to load. The form falls back to "all regions", and saving that would have
  granted more than anyone chose. `panel`

## 2026.09.04

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Error streams from components that are gone now age out after 30 days instead
  of living forever. Each redeploy started a new stream under a new instance id
  and abandoned the old one, so Infrastructure, Errors was scanning and reading
  an ever-growing set - 88 streams here against a handful of live components.
  A stream still being written keeps its record. `core`

## 2026.09.03.15

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A backup restore whose node goes offline is now shown as paused, with the
  reason. It stayed on "queued" with a pulsing spinner forever, because only the
  node's reply ever moves that row. Nothing is lost either way - the restore
  resumes when the node returns. `core` `panel`
- The backups screen no longer refreshes every five seconds forever behind such
  a restore. It treated the stuck row as work in progress and kept polling for
  as long as the tab was open. `panel`

## 2026.09.03.14

### Features
- Password-reset and registration mail failures now appear under Infrastructure,
  Errors. The reset endpoint reports success either way so that it cannot be
  used to tell a real address from an invented one, which left nobody able to
  see that mail was failing. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The authentication policy screen now says when no mail transport is
  configured. Every switch on it promises a message - verification links,
  password resets, inactivity warnings - and none of them were being sent.
  `core` `panel`
- The Tickets switch now warns when no enabled ticket category exists. A ticket
  must name one, so turning the module on without a category makes every ticket
  a customer submits fail. `core` `panel`

## 2026.09.03.13

### Features
- Core's own failures now reach Settings, Infrastructure, Errors. Its periodic
  jobs - dunning, the backup scheduler, the retention sweeps, the route
  republisher - reported only to the container log, which is discarded when Core
  is redeployed. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.03.12

### Features
- The statistics record now covers the DDoS shield: whether it is loaded on each
  edge, the packets it passed, the packets it dropped by block or by rate limit,
  and how many addresses it is holding out. The edge has always published these
  and nothing had ever read them. `core` `panel`

### Breaking
- Nothing.

### Security
- Settings, Gateway, DDoS Protection now says when the shield is not loaded on
  an edge. Its only warning meant "no config saved yet", so one save made the
  page look settled while edges ran with no filter attached. An edge loads the
  shield when `XDP_ENABLED` is set in its deployment. `core` `panel`

### Fixes
- Nothing.

## 2026.09.03.11

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Node CPU, RAM and server count are read from the node's heartbeat, which the
  long-term recorder was not reading. Every machine was recorded at 0% CPU with
  0 servers, and node memory was never recorded at all. `core`
- A node that is online but has not reported now records no load figures rather
  than zeros, so "no measurement" stops looking like an idle machine. `core`

## 2026.09.03.10

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Gateway components publish their counters every 3 seconds as "events since my
  last message", and the recorder sampled one message every 30 seconds, so nine
  out of ten events were dropped. Player sessions, beam transfers and both
  handover figures now count every event. Earlier history stays low. `core`
- The bandwidth alert required every single reading in the window to be over the
  threshold, and a reading is a one-second sample, so one quiet second cleared
  it. It had never fired. It now asks whether the link was over the threshold
  for most of the window. `core`
- Warp rebalancing decides which hosts are hot from those same alerts, so it had
  never run either. `core`

## 2026.09.03.9

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The Statistics headlines "Peak player throughput" and the per-player figure
  were recorded in bytes per second under a bits-per-second name, so both read
  an eighth of the truth while the edge charts beside them read it correctly.
  Corrected from this update on. `core`
- Statistics still spelled throughput "Mbps" while the rest of the panel had
  moved to "Mbit/s". Same numbers, one spelling. `core` `panel`
- Warp placement and rebalancing judged a host by its OUTBOUND traffic alone, so
  a host saturated inbound looked wide open and could still be handed new peers.
  Both directions now count, and the busier one decides. `core`
- The Gateway tab showed outbound throughput only. Each row now shows out and
  in, because a link carries its rated speed in each direction at the same time.
  `core` `panel`

## 2026.09.03.8

### Features
- Warp leaders and beam relays now record throughput as well as CPU and RAM, so
  the long-term record finally covers all three gateway components. It starts at
  this update; there is nothing to backfill. `core`
- Bandwidth is one row per host. Each service on it gets its own chart, framed
  at its cap, with outbound above the centre line and inbound below it, and a
  window switcher for 1 hour, 6 hours, 24 hours and 7 days. `core` `panel`
- Throughput is written as **Mbit/s** rather than Mbps everywhere. Mbps is read
  as megaBYTES often enough to matter on a screen used to judge headroom.
  `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Edge throughput in the long-term record was stored in BYTES per second under a
  bits-per-second name, so every long-term edge figure was an eighth of the
  truth. Corrected from this update on; anything recorded before it stays eight
  times too low. `core`
- Utilisation and the bandwidth alerts only ever measured OUTBOUND traffic. A
  component saturating its inbound direction read as idle and raised nothing -
  the likelier failure for a beam relay taking uploads. Both directions are now
  measured, and an alert says which one tripped. `core` `panel`
- The statistics catalogue offered beam traffic in and out, which nothing had
  ever recorded. Picking either drew an empty chart forever. `core`

## 2026.09.03.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A Core that started before its statistics database was reachable stopped
  recording for good. During a stack deploy that is a matter of seconds, and it
  cost every statistic on the platform: recording runs on one Core, so that one
  starting first switched it off for the whole cluster. It now keeps trying, and
  says so in the log. `core`

## 2026.09.03.6

### Features
- On the Gateway tab, CPU and RAM each get their own box with a fixed 0-100%
  scale and the live value beside the chart. One chart carrying both lines made
  the reader match colours to tell two unrelated things apart. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.03.5

### Features
- Warp leaders and beam relays now record CPU and RAM once a minute. The
  long-term record had this for edges only, so the two components without a
  screen had no history either. It starts from the update - there is nothing to
  backfill. `core`
- The Gateway tab draws a CPU and RAM graph per component, with one range
  switcher for the whole screen (15 min, 1 h, 6 h, 24 h). The rows are taller
  and the meters much wider. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.03.4

### Features
- Infrastructure has a **Gateway** tab: edges, warp leaders and beam relays in
  one list, each with CPU, RAM and its own number - players, peers, transfers in
  flight. Warp leaders and beam relays had no screen at all before. `core` `panel`
- Bandwidth is now one row per host and one column per service, so services
  sharing a machine line up side by side. Every card carries a sparkline, and
  the range switcher offers 15 min, 1 h, 6 h and 24 h. `core` `panel`
- Routes moved from Infrastructure to Admin, next to Users. The old address
  redirects. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The long-term statistics summary called a line **Edge restarts survived**. It
  counts restarts and does not measure whether anyone came through one, so it
  now reads **Edge restarts**. `core`

## 2026.09.03.3

### Features
- The statistics database form has a **This database has no password** tick box.
  A blank field means "keep the stored password", so it could not also say
  "there is none" - a password saved once had no way back off. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.03.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A database password that was EMPTY or contained a space could not connect.
  Connection strings were built unquoted, so an empty password consumed the
  field after it and the error named a database nobody had typed
  (`database "<user>" does not exist`); a space failed while quoting part of the
  password back at you. Affects the statistics database form and the
  cross-database migration screen. `core`

## 2026.09.03

### Features
- Nothing.

### Breaking
- `METRICS_DB_URL` is gone. Where the long-term statistics are written is set
  in the panel only, under Settings, Features, Long-term statistics, and stored
  in the Core database. `core`
- If you had that variable set, enter the same host, database, user and password
  in that card once and press Test connection - it is ignored now, and until
  then recording falls back to hour buckets in the Core database. `core`

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.02.21

### Features
- The long-term statistics switch and the database it records into are now one
  card under Settings, Features, saved by one action. They were two, and the
  switch could be turned on before anyone had chosen a target - which cannot be
  corrected later, because nothing is backfilled. `core` `panel`

### Breaking
- `/api/admin/settings/features` no longer carries `metrics`. The recording
  switch moved to `/api/admin/settings/metrics-db`, which writes it together
  with the target. The stored setting is unchanged, so nothing needs migrating -
  only a script that toggled statistics through the feature bundle. `core`

### Security
- Nothing.

### Fixes
- Turning recording on with a database that cannot be reached no longer half
  applies. The target is checked and stored first, so a refused one leaves the
  switch exactly where it was. `core`

## 2026.09.02.20

### Features
- Long-term statistics now choose their database in the panel, under Settings,
  Features. Either the Core database at hour resolution, or a separate
  TimescaleDB at minute resolution, with a connection test that reports what
  that target would actually give you before you commit to it. `core` `panel`
- Changing that target takes effect immediately. The recorder is swapped in
  place, finishing the pending flush on the way out, so no restart is needed and
  the minutes since the last write are not lost. `core` `panel`
- `METRICS_DB_URL` still wins where it is set: the form shows the stored target
  read-only and says which variable decides it, rather than silently accepting
  edits that would never be used. `core` `panel`

### Breaking
- Nothing.

### Security
- `golang.org/x/crypto` moved to v0.56.0. Two of the vulnerabilities it fixes
  were reachable from the node agent; the same version is now used everywhere
  this platform builds. `core` `node`

### Fixes
- No switch under Settings, Features could be saved. The card never registered
  as changed, so its save bar never appeared and nothing on it persisted -
  tickets, modpacks, BYON, auto-move, long-term statistics and user API keys
  alike. `core` `panel`

## 2026.09.02.19

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The statistics counted customer machines in your own availability. `node.up`
  and the node and link totals now cover your cluster and external nodes only,
  so a tenant powering their box down at night cannot understate the uptime this
  platform delivered. `core` `panel`
- Customer nodes and links are recorded as their own counts instead - the
  hardware customers brought is worth measuring, it just cannot sit inside a
  figure about you. `core` `panel`

## 2026.09.02.18

### Features
- Infrastructure now always shows all three kinds of machine as their own tab -
  Nodes, External nodes and BYON - instead of hiding a tab until you have one of
  that kind. `core` `panel`
- BYON and route-only estates are counted on the BYON tab: how many nodes, links
  and warp peers your customers run, and how many are up. Counted only, never
  warned about. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- What's New listed your customers' BYON nodes among your own, so "is anything
  of mine behind" was answered with hardware you cannot update. It now shows
  your cluster and, separately, your external nodes. `core` `panel`
- Settings, Status counted customer nodes and customer links, so a tenant
  switching their own machine off turned the platform amber. It reports the
  cluster and your external nodes only. `core` `panel`

## 2026.09.02.17

### Features
- The statistics now cover the gateway. Every edge restart is counted along with
  how many players were carried through it and how many were dropped, so the
  handover you rely on is measurable rather than assumed. `core` `panel`
- Warp reports its tunnels and the link reports its own, which had no telemetry
  at all until now - a customer's tunnel dropping and reconnecting was visible
  only in their own log. `core` `panel`
- Core, Postgres and Redis now record what they cost: memory, CPU, connections,
  query and cache rates, and the size of the database over time. `core` `panel`
- A Statistics tab under Infrastructure charts all of it over any period up to a
  year, with headline figures and a CSV or JSON export. `core` `panel`
- Concurrent panel users are counted for the first time, once per person however
  many tabs they have open. `core` `panel`
- None of this records anything until you switch it on under Settings, Features.
  It is off by default and history cannot be collected backwards, so the record
  starts the day you enable it. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The beam relay reported a live transfer count that was always zero: the field
  existed on both sides and nothing ever set it. `core`

## 2026.09.02.16

### Features
- Long-term statistics. Switch it on under Settings, Features and the platform
  starts recording what it handles - players, traffic, CPU and RAM per machine,
  and uptime per component - in buckets that survive rather than the 24 hours
  the live graphs keep. Off by default. `core` `panel`
- The record goes into this database at hour resolution by default, which needs
  no extension and costs a few hundred megabytes a year. Point `METRICS_DB_URL`
  at a TimescaleDB instance for minute resolution; `docker-stack.yml` carries a
  ready service to uncomment. `core`
- Nothing leaves the installation. This is a local record, and the platform
  still sends nothing anywhere. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.02.15

### Features
- Infrastructure is now one address per tab. Every tab has its own URL, so a
  reload keeps you where you were and a screen can be sent to somebody. `panel`
- Machines are separated into Nodes, External and Customer nodes instead of one
  mixed list. The External and Customer tabs appear only when you have machines
  of that kind. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A tab whose backend is missing now says so and offers the way back, instead of
  rendering an empty panel. Edges, Routes and Bandwidth are reachable by URL now,
  so each one checks for itself rather than relying on its button being hidden.
  `panel`

## 2026.09.02.14

### Features
- A tenant's metered traffic allowance can now be set on the tenant. Settings
  listed per-tenant overrides and offered no way to create one, so an exception
  for a single customer was reachable only through the API. `panel`
- The three warn-only traffic fields in the billing dialog say "warn only" now.
  They raise a banner on the tenant's usage page and are not the metered pools
  that are billed, which the new control beside them sets. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.02.13

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Deleting a customer now removes the nodes they brought, instead of turning
  their machine into a platform node. It used to keep its cached secret, its
  scoped Redis users and its heartbeat, and became eligible to receive other
  people's servers - the platform went on trusting hardware belonging to
  somebody who is no longer a customer. `core`

### Fixes
- Deleting an account that still owns servers no longer destroys anything first.
  The refusal came AFTER the cleanup, so the link kit, its Redis credentials and
  the protected addresses were already gone while the account survived. The
  check runs up front now and says how many servers are in the way. `core`

## 2026.09.02.12

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Automatic placement and rebalancing no longer put a server on a node that
  belongs to a different party. A tenant's own machines were already fenced off
  from everyone else, but a platform-owned server had no such rule and could be
  moved onto a customer's own hardware, which that customer has root on. Only
  reachable with BYON on; auto-move made it automatic. `core`
- Naming a node explicitly is unaffected, so an operator can still place
  anywhere deliberately. Only the pick nobody made is restricted, and when that
  leaves nothing to pick, the message now says how many customer nodes were
  passed over rather than reporting a capacity problem that is not there. `core`

### Fixes
- The deploy wizard's node preview and the actual placement now answer the same
  question. The preview is what tells an admin which machine a tag-based deploy
  will use, so the two being scoped differently would have named a node the
  deploy then refused. `core`

## 2026.09.02.11

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- The demo server's file browser now shows the content of `server.properties`
  (without its RCON password) and `eula.txt`, and nothing else. It used to show
  every file except those two, so anyone with an account could read a plugin's
  database credentials or a proxy forwarding secret off it. `core`
- Removing a ticket watcher no longer accepts a removal that matched nothing.
  Any account could write an audit entry into a stranger's ticket, and count
  upwards to learn which ticket numbers exist. `core`

### Fixes
- Failing to remove a ticket watcher now says so and refreshes the list. It used
  to leave the watcher on screen with nothing said. `core` `panel`

## 2026.09.02.10

### Features
- Jars placed by hand - by SFTP, the file manager or the desktop client - are
  now listed on the Content tab and can be identified against Modrinth from
  there. Identified ones become ordinary entries with update checks. This only
  existed on the Minecraft-version screen before. `core` `panel`
- A file that identify cannot link now shows the reason, and can be deleted
  from the list. That is how the duplicate jars left by the pre-fix update path
  are cleared: they resolve to a project that is already installed under
  another name, and Core says so. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The unknown-jar check reported a server whose node could not be reached as a
  server with nothing out of place. Core already distinguished the two; the
  panel flattened them. `core` `panel`

## 2026.09.02.9

### Features
- Roll a mod or plugin back to an earlier build. The three most recent builds a
  server actually ran are kept per mod, and going back uses the same install
  path, so it is verified and the current jar is replaced rather than joined.
  `core` `panel`
- Update all installed mods in one run, with a per-mod summary at the end that
  names what failed and what could not be checked, not only what worked.
  `core` `panel`
- Roll every mod back to the build it had before its last update, for when a
  bulk update turns out to be the problem. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.02.8

### Features
- The build list of a mod now marks the build that is on the server, and says
  when one is still installing or failed to install. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Updating a mod or plugin left the old jar in place beside the new one, so the
  server loaded both builds. The new file is downloaded and verified first, then
  swapped in, and only then is the old one deleted - a failed download now
  leaves the working build alone. `core` `node`
- An install that never landed was listed as installed. The node reports the
  outcome and a failed one says so, with the reason. Update the node to get
  this; an older node still installs correctly and is recorded the way it was
  before. `core` `node`

## 2026.09.02.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The Link status panel said "No node is reporting its Link status yet" when it
  had failed to read the status at all. It now tells the two apart and keeps
  the last answer it got. `core` `panel`
- A server's Content tab said "No mods installed" when the installed list could
  not be loaded, which also cleared the installed badge from every browse
  result. `core` `panel`

## 2026.09.02.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A failed request no longer reads as an ordinary state in the custom-domain
  panel. It used to hide itself entirely when the list could not be loaded,
  report a failed TXT check in success green, and do nothing visible when the
  unblock button failed. `core` `panel`
- A custom tab whose list request failed said "Tab not found. It may have been
  deleted." The three screens that read that list now tell a failure apart from
  a server that has no tabs. `core` `panel`

## 2026.09.02.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The Content tab scrolls in three panes now - categories, results and the mod
  details each scroll on their own instead of moving the whole window. The
  players list does the same. `core` `panel`
- A server's custom tabs rendered their page in a frame 150 pixels tall
  regardless of the window. The frame now fills the tab. `core` `panel`

## 2026.09.02.4

### Features
- The Modrinth panel now has an "Open on Modrinth" button, in place of the small
  text link that sat next to the download count. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A mod's full description showed raw HTML markup instead of the badges,
  screenshots and tables it is written with. It now renders, sanitized, and the
  panel's image policy accepts any https host because mod authors host their
  screenshots wherever they like. `core` `panel`

## 2026.09.02.3

### Features
- Nothing.

### Breaking
- SFTP and the beam client now enforce the file capabilities per operation, as
  the panel's file API already did. An account whose role grants writing but not
  deleting can no longer delete through either. `core` `node`

### Security
- A member invited as a Builder could remove any file on the server over SFTP or
  through the beam client, while the same account was refused that over HTTP.
  Both surfaces asked only whether a session was allowed at all. `core` `node`

### Fixes
- Nothing.

## 2026.09.02.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Removing an account now removes what the account ran. The automatic
  inactive-account sweep deleted the row and left the tenant's route-only link
  credential, its tunnel key and its protected addresses in place, and nothing
  could ever find them again once the row was gone. `core`

### Fixes
- An account whose teardown fails is left in place instead of being removed
  anyway, so the record of who owned a live credential survives to the next
  attempt. `core`

## 2026.09.02

### Features
- Nothing.

### Breaking
- Two gateway settings are gone: the per-server address cap and the number
  beside the Minecraft port. Both were stored, shown back, and enforced by
  nothing. The port's on/off switch stays and still works. `core` `panel`

### Security
- Nothing.

### Fixes
- A comped account no longer gets unlimited backup storage. The included
  allowance is per unit held, a grant counted as none, and the resolution fell
  through to the platform-wide setting - which is unset by default and means no
  cap. A live grant is now worth one unit, so it brings the same allowance one
  purchase does. `core`

## 2026.09.01.14

### Features
- Nothing.

### Breaking
- The over-limit cutoff now takes effect. A tenant past the 72-hour grace loses
  their route-only links as well as their servers, and the change is kept: both
  admission gates and both reconciler queries ask about it. Until now the cutoff
  reversed itself within a minute and did nothing at all to a route-only tenant.
  `core`

### Security
- Nothing.

### Fixes
- Reactivating a tenant no longer hands the links back while they are still over
  their limits, which used to issue a working credential for one minute. `core`
- A lapsed entitlement on one product is now noticed while another is still
  active. The over-limit sweep asked whether a tenant was entitled to anything
  at all, so an expired grant on one product left what it had granted running
  for as long as anything else was paid for. `core`

## 2026.09.01.13

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Saving the gateway settings with the per-user address default left blank
  switched off the limit below it, so every tenant became uncapped while the
  page still showed a number. A blank field now clears that scope instead of
  answering for it. `core` `panel`
- A route limit of 0 no longer survives a restart as a broken value. A startup
  migration from an older convention rewrote it on every boot, and the result
  read as a cap that nobody could ever be under. `core`

### Fixes
- The two per-user address limits say what they do. The first was labelled as a
  total across all users and servers, which is not what it caps. `panel`

## 2026.09.01.12

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- The system event stream sent every account's identifier to every signed-in
  session. A frame naming an account now reaches that account and admins only.
  `core`

### Fixes
- Nothing.

## 2026.09.01.11

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- A node's Redis credential could write the daily upload counter of any account
  on the platform, because that key is named after a USER and the grant was
  fleet-wide. A node now holds only the counters of the users it actually serves.
  `core`

### Fixes
- Nothing.

## 2026.09.01.10

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- A node could write any server's migration progress, not just its own. The key
  now carries the reporting node's token, so Redis refuses a cross-node write
  and Core reads the key of the node it is waiting on. `core` `node`
- SCAN is withdrawn from the log-shipper, the link sidecar and route-only links.
  Redis does not filter SCAN by key permissions, so it returned every key name
  on the platform to a credential that lives in a tenant's own container. Only
  the node agent keeps it, because it genuinely walks the keyspace. `core`
- A route-only link's error stream is named by its link ID rather than by eight
  characters of its authentication token. `core`

### Fixes
- Nothing.

## 2026.09.01.9

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The data-traffic panel is shown even when nothing has moved through the relay
  this month. It only appeared once a row existed, so "you have used none" and
  "this is broken" looked identical. `core` `panel`
- A tenant entitled by an admin grant was told "there is no active
  subscription", which reads as broken access. A panel grant creates no store
  subscription by design, so the panel now says that is why - and that nothing
  is charged or stopped for going over. `core` `panel`

## 2026.09.01.8

### Features
- Traffic usage is now two panels - player traffic at the edge and data traffic
  through beam - and each pool shows how much of it came from a tenant's own
  node versus their protected addresses. `core` `panel`
- Metered-traffic consent is switched beside the usage bars on My
  Infrastructure instead of on the store page, where the person watching an
  allowance fill up could not reach it. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A tenant with a one-node allowance could never add their first machine. A BYON
  machine needs two credentials and both counted against `max_nodes`, so the
  overlay key filled the allowance and the enroll token seconds later was
  refused. The unit of the cap is a machine now. `core`
- The same double count would have suspended a tenant after 72 hours for holding
  exactly the one machine they bought, and the panel's "used of limit" counted a
  third thing again. Both read the machine count now. `core` `panel`
- A traffic pool with no configured allowance is shown with its usage instead of
  being hidden, so transferred bytes nobody has set a limit for are visible.
  `panel`

## 2026.09.01.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A manual grant wrote its quantity into the same column a Stripe purchase
  writes, so a granted tenant read as a paying one and kept the product for good
  once the grant expired. A grant is worth one machine of its kind now, derived
  rather than stored, and the quantity box is gone with it. `core`
- Buying BYON or route-only ends the manual grant it covers, so the account runs
  as a normal subscription from that moment. A cancellation does not end a
  grant. `core`
- Setting a node up from inside the Beam app is withdrawn, along with its button
  on My Infrastructure. The deploy snippet on that page is unchanged and is the
  way to do it. `core`
- Beam's settings button keeps its place when the window is resized. It
  remembered a pixel offset, so dragging it to the right edge of a small window
  left it in the middle of a large one. Update Beam to 0.9.8.

## 2026.09.01.6

### Features
- A tenant can remove their own machine. Two steps, and the second one names
  every server and sub-server it would delete; the servers go only if asked.
  `core`
- The deploy snippet for a bring-your-own node now has a Windows option, like
  route-only already had. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- At the node limit the panel only offered the store, so a tenant who wanted to
  MOVE their machine was told to buy a second one. It now points at removing the
  machine holding the slot. `core`
- The deploy snippet no longer runs to full height, and the two columns on the
  infrastructure page line up again. `core`

## 2026.09.01.5

### Features
- A tenant whose own machine stops answering now sees it on every page, not only
  on My Infrastructure. It waits out a restart before speaking and says nothing
  while everything is connected. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.01.4

### Features
- The grant rows under a user's billing now show how many days are left, not
  only the date they run out. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A user's BYON and route-only grants always read "Not granted", even with a
  live grant, which also hid the Extend and Remove buttons on those rows. The
  grant itself was working the whole time. `core`

## 2026.09.01.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Beam 0.9.5 could freeze on a white window. Its settings button re-attaches
  itself when the page removes it, and that retry had no ceiling, so a page that
  kept removing it locked the window up. Update Beam to 0.9.6.
- Beam wrote its settings file to disk on every proxied response, which put file
  access in front of every script and image the panel loads. It only happens on
  sign-in and sign-out now. Update Beam to 0.9.6.

## 2026.09.01.2

### Features
- Setting a node up on this machine has moved out of Beam's settings and onto My
  Infrastructure, beside the rest of your machines. Beam still runs the checks
  and writes the file. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- "Your machines" showed an admin every tenant's BYON machine rather than their
  own. It is scoped to the signed-in account now; the full fleet is still on the
  node list. `core`
- Beam asked for a sign-in on every launch. It held the session in memory only,
  so closing the app threw it away. Update Beam to get this.
- Beam's settings button could vanish for the rest of a session and started in
  the bottom left, under the sidebar. It defaults to the bottom right now and
  puts itself back. Update Beam to get this.

## 2026.09.01

### Features
- Granting BYON or route-only now takes a quantity as well as a duration, so a
  grant no longer hands out access with no ceiling behind it. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A node managed the Minecraft containers of OTHER nodes on the same machine.
  Every node drives the host's Docker socket and nothing distinguished whose
  container was whose, so a second node's startup restarted the first node's
  running servers and both published stats for the same ones. Containers are
  labelled with the node that created them now. `node`
- The file manager's transfer limits could express neither "no limit" nor "none":
  a stored 0 fell through to the built-in default, so the one value meaning
  nobody may upload granted the default allowance instead. `core`
- A user created by assigning an orphaned server got no region access, which the
  server list reads as "no regions" rather than "not decided". `core`

## 2026.08.31.20

### Features
- Beam can set a node up on the machine it is running on. It checks whether
  Docker is installed, running and reachable by your account, says which of those
  failed and what to do about it, then reserves a pairing token and writes a
  ready-to-run compose file - starting it for you, or leaving it for you to read
  first.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.08.31.19

### Features
- Beam now notices updates while you are working. It re-checks in the background
  and marks the settings button with a dot when a new version is waiting, instead
  of only looking once at startup on a screen you had already left.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.08.31.18

### Features
- Beam's panel settings are one list now. The panel this build is for is always
  the first entry and cannot be removed or repointed; the ones you add sit under
  it with Edit and Remove, and the form at the top names them.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.08.31.17

### Features
- BYON and route-only can now be granted to a user separately, each with its own
  duration. Granting one used to replace the other, so holding both meant picking
  "Both" up front and giving them the same deadline. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Deleting a route from the admin Routes screen reported success and left the
  address routing. Route-only addresses are Core's own, and the delete only told
  the gateway - so the stored row was written straight back a minute later.
  `core`
- A customer could not see their own servers. Region access is a staff filter and
  it was applied to owners too, so an account with no regions assigned - the
  default for a self-registered one - got an empty list while an admin saw the
  server running. `core`
- The sidebar divider now lines up with the sidebar edge in both the expanded and
  the collapsed state, and runs the full height of the bar. `core`
- Beam no longer shows a button offering to download Beam. `core`

## 2026.08.31.16

### Features
- Settings now explain themselves. The screens whose right answer is not on the
  label - overcommit, maintenance block levels, the database migration, backup
  targets, route allocation, regions - grew a help icon with the reasoning and
  the consequence behind it. `core`
- The node card's "Deploy bundle" is now "Show setup values" and says what it is
  for: getting a node's connection values back when you rebuild the host or lose
  the compose file. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The per-user limits screen described its own numbers backwards. It said 0 meant
  unlimited when 0 has always meant none, so an admin setting a tenant to
  "unlimited" gave them zero. The stored values were never wrong - only the text
  was - so nothing needs correcting beyond re-reading limits you set from that
  screen. `core`
- The per-user backup quota carried the same inverted description, and a test now
  fails the build if either wording comes back. `core`

## 2026.08.31.15

### Features
- The Dylaris Store page shows the subscription itself: which units, how much of
  the traffic and backup allowance is gone, and two switches deciding whether
  running out bills you or stops you. `core`
- The Beam desktop app can hold several panels and switch between them, each
  keeping its own sign-in, and its settings are reachable from a small button you
  can drag along the bottom of the window.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.08.31.14

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- What's New shows only what you have not read yet, as a summary you can expand,
  instead of every release it was sent. A current operator no longer opens it to
  a span reaching back days. `core`
- The red "mandatory" badge now means a component you run is below a required
  version, not that some release in the window once carried a deadline. `core`
- Buttons on the backup-storage page, the Solder pages and a modpack page render
  correctly. They named a style modifier without the base button class, so they
  had no padding and no rounded corners. `core`
- At rail width the sidebar shows the product icon instead of a lone letter, and
  Create becomes a single plus. `core`

## 2026.08.31.13

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The Configure and Placement buttons on a node stay put and light up when their
  editor is open, instead of disappearing. Clicking the lit one closes what it
  opened. `core`

## 2026.08.31.12

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The DNS check no longer reports a missing "API domain". Core serves the panel
  and the API together, so the browser calls /api on the panel's own domain and
  there is nothing to create; the row said no API address was set and pointed at
  a modpack setting that does not decide it. `core`
- Signing in to the Beam desktop app no longer bounces straight back to the
  login screen. The app now holds the panel session itself instead of relying on
  the embedded browser to store it.
- Beam's "cannot reach the panel" screen retries on its own and offers the app's
  settings, so a panel that is briefly down recovers without restarting the app.

## 2026.08.31.11

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A node Core has no record of was told to re-pair with a recovery token, which
  is minted per node and cannot be issued for one that is not listed - a dead
  end. It now says to clear the cached identity on the node instead. `core`

## 2026.08.31.10

### Features
- Who sees the Custom Tabs entry in the navigation bar is now set under
  Settings -> Features, beside the rest of the custom-tab settings. The Modules
  screen shows the value but no longer lets you edit it there, because that row
  follows this one. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.08.31.9

### Features
- The Beam desktop app can be downloaded from the navigation bar. It used to be
  reachable only from a server's Files page - the one screen that needs Beam to
  be useful in the first place. `core`
- The Custom Tabs module can no longer be deleted from Settings -> Modules. It is
  seeded by Core and re-created on every start, so deleting it only stranded the
  tabs that already existed. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A node whose identity Core no longer knew was enrolled again as a brand-new
  node every thirty seconds. The node refused to adopt the new identity, so it
  stayed down while the node list filled with rows that were never used. Core
  now refuses and names the recovery path instead. `core`
- The panel no longer compresses below 1100px; the page scrolls sideways
  instead. Narrower than that, navigation entries folded away and dense tables
  stopped being readable. `core`

## 2026.08.31.8

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Navigation entries past the first collapsed into the "More" menu at window
  widths where they fit, and once collapsed only a page reload brought them
  back. `core`

## 2026.08.31.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A server that crashed while any of its files were still owned by root would be
  restarted into the same error and then stay down. The node now repairs
  ownership before EVERY start, not only when it creates the container. `node`

## 2026.08.31.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Minecraft servers no longer run as root. A plugin or mod now runs as an
  unprivileged user that can write its own world and nothing else - not the files
  the node keeps beside it, and not the host if it ever escapes the container.
  `node`
- The node hands each world to that user on the next start, so nothing is needed
  from you. Set `MC_RUN_AS=0` on the node to keep the old behaviour, or another
  uid if your server data is already owned by one. `node`

### Fixes
- Nothing.

## 2026.08.31.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Every page for ONE thing was blank: a server, a modpack, a module, a ticket, a
  proxied tab, a share link. They all reported "not found" while the list pages
  and the API were fine. `core`
- Creating the first admin left you at the login screen instead of signing you
  in. `core`
- Client-side navigation into any of those pages did a full page reload, because
  the data Next fetches for a soft navigation was not being served. `core`

## 2026.08.31.4

### Features
- Nothing.

### Breaking
- `api.dylaris.com` and any second hostname for the API are retired. Core serves
  the panel and `/api` on one host; point your reverse proxy there and drop the
  other rule. The build-time `NEXT_PUBLIC_API_URL` is gone with it. `core`

### Security
- Nothing.

### Fixes
- The Beam desktop app was refused on every save, upload and power action. It
  proxies the panel onto its own address, and the cross-site check did not
  recognise that address as the panel's. `core`

## 2026.08.31.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The Beam desktop app could not authenticate its native side, so the file
  browser failed to open a transfer. It sent the panel an address the app is
  built to reject, and the refusal was silent. `core`

## 2026.08.31.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The 2026.08.31 Core image was built WITHOUT the panel in it: every page
  answered with a placeholder saying so, while the API worked normally. Pull
  this release and the panel is there. `core`
- Proxied custom tabs stopped opening in 2026.08.31: the panel could no longer
  prove who it was to the tab's own hostname, so every private tab showed the
  "open it from the panel" card instead of its content. `core`
- `PANEL_API_URL` was documented but never reached Core from the bundled compose
  and stack files, so setting it did nothing. It is passed through now, and Core
  warns when it names a different origin than `FRONTEND_URL` - a browser cannot
  carry the session across that split. `core`

## 2026.08.31

**Update required now** - the panel is no longer a separate image.

### Features
- The panel is served by Core. It is compiled into the binary as a static
  bundle, so there is one image, one port and one version instead of two, and
  the API is on the same origin as the pages by construction. `core`
- The session is an HttpOnly cookie and the panel no longer stores a token
  anywhere. A script that runs on the page can no longer read the credential and
  carry it off; download links stop putting a JWT in the URL. The Authorization
  header keeps working for API keys and anything driving this API
  programmatically. `core`
- Backups on our storage are now kept for one week after suspension rather than
  three months. Backups on a bucket a tenant connected themselves are never
  deleted at any deadline. `core`

### Breaking
- The `panel` image and service are GONE. Remove the `panel` service from your
  compose or stack file and point your reverse proxy at Core on `:25500`; it
  serves the pages and `/api` together. Nothing else to configure - no path
  rule, no CORS. `core`
- `PANEL_API_URL` should now be EMPTY. Core serves the panel, so the API is
  same-origin and is found without being told. Set it only if you terminate the
  API on a second hostname; Core then renders it into both the page config and
  the CSP. `core`
- `FRONTEND_URL` is Core's own public URL now, not a separate panel host. It
  still drives email links and the tab-proxy same-site check. `core`
- `TAB_PROXY_HOST_SUFFIX` is set on Core ONLY. It used to be needed on the panel
  container as well, because the panel wrote its own CSP - and nothing compared
  the two values, so a mismatch broke every proxied tab silently. `core`

### Security
- Nothing.

### Fixes
- A local `docker build` no longer bakes a developer's `.env` into the image.
  The ignore pattern matched the repository root only, so `panel/.env` was in
  the build context and Next inlined its `NEXT_PUBLIC_*` values. CI never saw
  it, which is why it went unnoticed. `core`

## 2026.08.30.5

### Features
- Traffic allowances are now set per region for player traffic, and once for file
  transfers, under Settings, Traffic limits. The two are counted apart, so a
  tenant past one is not past the other. `core` `panel`
- Changing the Java version or the JVM flags no longer reinstalls the server. It
  used to run the installer over a live server directory because that was the
  only path that could rebuild a start command. `core` `node` `panel`
- The setup tab remembers how each sub-server was installed, the exact modpack
  included, and a version or modpack change now asks what to clear first with the
  usual answers ticked. Worlds are never on that list. `core` `node` `panel`
- Settings, Billing now carries the included and bookable backup storage per
  purchased unit. Lowering the bookable figure notifies every tenant who agreed
  to be charged for storage, since it moves the ceiling they agreed to.
  `core` `panel`
- Users can connect an S3 bucket of their own for backups, under Account, Backup
  storage. It needs the new `backupstorage.*` capabilities, which no preset
  grants: connecting arbitrary endpoints makes Core talk to hosts you did not
  choose. `core` `panel`

### Breaking
- Backup storage now scales with the purchase: 50 GB per unit held, editable
  under Settings, Billing. It was one figure for the whole account, so a tenant
  with three units got three times the addresses and traffic and one times the
  backup space. `core` `panel`
- Traffic allowances have no account-wide fallback any more. Until something is
  set under Settings, Traffic limits, nothing is capped and nothing is billed.
  The screen says so when it is empty. `core`
- The "Platform default" traffic scope is gone. Its rows were moved to the tenant
  default on upgrade, and writing to it is now refused. `core`

### Security
- Nothing.

### Fixes
- Backup archives now record which storage they went to. Changing a job's storage
  used to make every earlier archive unrestorable, undownloadable and
  undeletable while the panel still listed it as present. `core`
- Saving the Billing screen no longer caps every tenant's backups at zero. An
  unset R2 quota read back as "0", which the next save stored as a real cap of
  none, while the help text beside it called that "no cap". `core` `panel`
- Metered traffic consent reached Core again. It stopped being recorded when the
  ceiling left the provision payload: the receiving side required BOTH, so a
  tenant who switched metered billing on stayed recorded as having refused it
  and was stopped instead of billed. `core`
- The module bar no longer loses entries for good when the window is narrowed.
  They now come back when it is widened, and its overflow menu opens instead of
  being clipped out of sight. `panel`
- A domain route added during setup appears straight away. It used to read as
  already taken until the routes dialog was opened or the page reloaded. `panel`
- The Java version is now recognised from a selected modpack, which previously
  left whatever was chosen last in place. `panel`

## 2026.08.30.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Deleting a user now removes their protected addresses. Those rows had no
  constraint tying them to the account, and the republisher wrote every stored
  row back into Redis each minute, so a deleted user's address kept routing
  players indefinitely - and came back within a minute if the key was cleared
  by hand. `core`

### Fixes
- A region that starts carrying traffic on a server already being metered is now
  counted. Its first reading was mistaken for history and skipped, so the
  per-region breakdown fell permanently short of the total it breaks down.
  `core`
- Setting one half of a traffic limit to "default" is refused instead of stored
  as "no limit". An override meant to cap purchases alone silently granted
  unlimited included traffic. `core`
- Region and kind are validated when a limit is written. A misspelt one saved
  fine and limited nothing, which looks identical to a working limit. `core`
- The Errors tab no longer leaves an empty panel when the last error ages out
  while it is open. `panel`

## 2026.08.30.3

### Features
- Settings has a Traffic limits tab: the included allowance and the purchase cap
  per region, for player traffic and for file transfers separately. It lists
  every region an edge reports, including the ones nothing limits yet, because
  "no row" and "no limit" look the same from the database and only one of them
  is something an operator meant. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.08.30.2

### Features
- Traffic allowances can be set per region and per kind, with a purchase cap
  beside each one, and overridden per user. A cap of zero is a region where
  extra traffic cannot be bought at all, which is a different thing from no cap
  and is now expressible. `core`
- `/store/usage` returns the per-region breakdown with the allowance that
  applies to each cell, so the store can judge a ceiling per region instead of
  against one summed number. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.08.30

### Features
- The Infrastructure view has an Errors tab. Every service already wrote its
  diagnostics to Redis and Core already sent them with the overview, and the
  panel dropped the field - so six components reported into nothing. Only
  errors and warnings drive the tab's count. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The two columns on "My infrastructure" have a floor and stack when the window
  cannot hold both, instead of squeezing the compose file into a column too
  narrow to read it in. `panel`
- The scrollbar on that page sits at the edge of the content area again rather
  than floating mid-screen next to the centred column. `panel`

## 2026.08.29.15

### Features
- Traffic is now recorded per region and per kind, not just as one monthly
  total. Player traffic is attributed to the edge that served it and file
  transfers to the relay that carried them, which are not always the same
  region for the same account. `core`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.08.29.14

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Route-only traffic is now measured. Those addresses carry no server UUID, and
  metering was keyed on the server, so every byte a protected address moved
  reached no counter and no tenant's monthly usage. `core`
- The traffic aggregator no longer stops when a tenant owns no server. An
  account holding only route-only addresses was skipped entirely, which was the
  second half of the same gap. `core`

## 2026.08.29.13

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Five permissions that did nothing are gone from the role editor: "Delete any
  server", "Delete plans" and the three staff modpack ones. No endpoint ever
  checked them, so granting one conferred nothing and withholding it withheld
  nothing. Roles keep working; only the entries disappear. `core`

## 2026.08.29.12

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- The Redis credential inside a Minecraft container is now limited to the six
  keys the log shipper actually uses. It held the whole `dylaris:server:<uuid>:`
  namespace, which includes the marker that enforces the disk quota - so a
  plugin could delete it and the server was started straight back up. Applied on
  the next node connect; containers keep their credential. `core`

### Fixes
- A warp key that names a region with no leader is no longer placed there. The
  automatic choice already refused such a region; a key stating a preference
  skipped that check, and a machine enrolling into one gets an overlay address
  nothing ever programs. `core`

## 2026.08.29.11

### Features
- Nothing.

### Breaking
- A machine outside the cluster can no longer reach an edge's tunnel port
  through the warp overlay. Its edges must publish `:25560` publicly; until
  they do, route-only and BYON links have no path at all. `core`

### Security
- A tenant can no longer route their players through our overlay. Everything a
  customer machine could claim about itself is environment on that machine, so
  the warp allowlist is now what decides it. `core`
- A bring-your-own node now sends its link to the public edge address whatever
  `NODE_EXTERNAL` and `NODE_TAGS` say. Holding no `CLUSTER_SECRET` is what makes
  a node external, and that is not a claim the machine can clear. `node`

### Fixes
- Nothing.

## 2026.08.29.10

### Features
- The file you deploy on your own machine now sits permanently beside the form
  for both bring-your-own-node and protected addresses, instead of behind a
  fold-out. `panel`
- The address picker says what the region choice decides, and that a domain you
  own can be pointed at us with a CNAME. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Protected addresses now survive Redis losing its data. They are recorded in
  the database and written back within a minute; before, each one existed only
  as a Redis key that nothing ever rewrote, so a restart without persistence
  lost every one of them for good while managed routes came back on their own.
  `core`
- Revoking a link kit now removes its addresses even when Redis no longer lists
  them. The teardown read the live routing table, so an emptied cache made it
  report nothing to remove and leave the addresses behind. `core`
- Deleting a protected address whose Redis entry had gone answered "not found".
  Ownership is read from the stored record as well as the cache. `core`
- Addresses that already existed are recorded once at startup, so the repair
  above covers them too rather than only the ones created from now on. `core`

## 2026.08.29.9

### Features
- Nothing.

### Breaking
- `GET /api/gateway/links` now names each link by a digest instead of returning
  its tunnel token. Announced last release as a security fix; naming it here
  because a script reading the `token` field will not find it. `core`

### Security
- Nothing.

### Fixes
- A failed read of the warp region registry could rewrite a live region's
  subnet and re-enable a disabled one. Absence and "could not tell" arrived as
  the same answer, and the write path treated both as absent. `core`
- A peer is no longer assigned to a region that has no leader at all while a
  region with a leader is merely offline. `core`
- Editing a protected address only skips the address allowance for a
  route-only entry, not for a managed server's route on the same name. `core`

## 2026.08.29.8

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The Gateway settings screen no longer shows its own defaults when it cannot
  load. Both panels used to lift the skeleton either way, so a failed request
  rendered as "no limits, no domains, everything off" - and nothing typed in
  could be saved, without saying so. `panel`

## 2026.08.29.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Route and link listings no longer return the tunnel token a link
  authenticates with. For a managed server that token is derived from the NODE,
  so it was the same credential for every server that node hosts, and reading
  it needed only `network.read` on one of them. `core`
- A holder of that token could open a tunnel to the edge and receive a share of
  the player connections meant for the real link. Nothing on the client side
  ever read the field. `core`

### Fixes
- Nothing.

## 2026.08.29.6

### Features
- Protected addresses can be edited. Change a route's link, local address or
  port in place instead of deleting it and creating it again. `core` `panel`

### Breaking
- Nothing.

### Security
- The route listing no longer returns each link's tunnel token. That token is
  what a link presents to claim its tunnel at the edge, and nothing read it.
  `core`

### Fixes
- Editing a route no longer counts as a new address, so an account at its
  address limit can still change a route it already owns. `core`

## 2026.08.29.5

### Features
- A link on a customer machine now reaches the edge over the internet instead of
  through the warp tunnel. Players no longer share that tunnel with the same
  customer's uploads, and a warp restart no longer drops their sessions.
  `core` `node` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.08.29.4

### Features
- Warp leaders register themselves. A leader announces its region, subnet and
  public endpoint, so adding an edge host no longer means typing a row into
  Settings -> Warp. Existing rows are kept, and a leader you disable stays
  disabled. `core` `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.08.29.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Enrolling into a region with no leader endpoint is now refused with a reason.
  It used to succeed and hand out an address with nothing to dial, so the
  machine retried a config that could not work, every five seconds, silently.
  `core` `panel`

## 2026.08.29.2

### Features
- Every setting in a deploy snippet is now marked "keep" or "EDIT", so it is
  clear what must stay as it is. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A route limit stored as -1 refused every route instead of allowing any. It is
  the old spelling of "unlimited", and caps are tested as "count is at the
  limit", which a negative meets with nothing held. `core`
- The Gateway settings screen no longer starts its four route limits at that
  -1, which saving before the screen had loaded wrote to the database. `panel`

## 2026.08.29

### Features
- The deploy snippets now say how to create the compose file, with separate
  steps for Linux and for Windows, and a note for Portainer. `panel`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- BYON and route-only deploy snippets took Core's address from the panel's own
  URL. An install that serves the API on a second host handed the customer a
  file that could never enroll. `panel`

## 2026.08.28

### Features
- Updates now have a version. Core, the panel and every node report the release
  they were built from, and the updates view shows which of yours are behind.
  `core` `panel` `node`
- The updates view is no longer admin-only. Anyone signed in sees the releases
  that concern them and what their own machines report. `core` `panel`
- Releases are announced on our Discord. Pick the **Platform** role under
  Channels & Roles. The panel shows the same releases either way.
- One control and one meaning for every operator-set limit: no limit, or a
  number where 0 means none. Covers sub-servers, the node backup quota, ticket
  attachment quotas, beam uploads and route allowances. `core` `panel` `node`

### Breaking
- STARTTLS is now required when the mail encryption setting says starttls. It
  used to fall back to plain text and report success. Send a test mail before
  opening registration. `core`
- Changing the SMTP host, port or username now requires re-entering the
  password. Same for the mod-cache Redis address. `core`

### Security
- A blank password field no longer keeps the old credential when the server it
  belongs to has changed. SMTP and the mod-cache Redis both transmit theirs, so
  repointing a configuration would have handed it to the new host. `core`
- Changing a password now ends every other session for that account. A reset
  used to leave open sessions alive for up to 24 hours. `core`

### Fixes
- A limit of 0 now means none instead of switching the check off. Backup
  quotas, ticket attachment quotas and beam upload limits all tested "greater
  than zero" and so skipped themselves on that one value. `core` `node`
- The sub-server limit could express neither extreme: a saved 0 fell back to
  the built-in default, so none and unlimited both produced a cap of three.
  `core` `panel`
- A server whose node dies mid-install now says so instead of showing a
  spinner. The install resumes on its own when the node reconnects. `core`
  `panel`
- A node that missed a mandatory update is warned at connect and refused past
  the deadline, with the reason stated. `RELEASE_ENFORCE_MIN_VERSION=false`
  warns without refusing. `core` `node`
- A node cap now counts every pending node identity. Enrolment tokens and warp
  keys were counted by separate gates, so a cap of 2 could hand out 4. `core`
- A plan with zero protected addresses now means zero, not "unset". `core`
