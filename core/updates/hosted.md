# Service updates

Release notes for DYLARIS customers: BYON (you run a node on your own hardware)
and route-only (you run one small link container, we route).

Route-only entries name no service on purpose. When there is something to do on
your machine, the entry says so in words.

Newest release first. The format is fixed and checked in CI - see the
"Release notes" section of the repository's CLAUDE.md before editing.

<!-- Everything in this file is English, including text dictated in German. -->

## 2026.12.22.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Creating a server: the progress bar stays inside the dialog, and the address field shows a format hint only after
  you leave the field instead of while you type.

## 2026.12.22

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Bedrock: when a server moves from your own node to a Dylaris node, an address on Own Geyser switches back to
  Geyser at Dylaris and stays reachable for Bedrock players. Remove your own Geyser from the server after the move.

## 2026.12.21

### Features
- Bedrock: an address can now use your own Geyser instead of Geyser at Dylaris. Pick "Own Geyser" in the address's
  Bedrock settings, enter where Geyser runs and paste the config lines the panel shows; players still join on port 19132.
- Own Geyser works for servers on your own node and for route-only addresses. Players and traffic are counted as
  usual, and your Geyser sees each player's real IP.
- Before you switch: update your own node to 2026.12.18 or newer, which carries the Bedrock traffic. A route-only
  link must be current; the panel says so if it is not.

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
- The addresses of your servers on our domains now count against your address limit in the regular check, as they
  already did when you created one. If you are over it you get an email and 72 hours before anything is switched off.
- API keys see JVM flags, the start command and CPU pinning of a server only with the "server settings" write
  permission.

### Security
- Changing or resetting your password cancels an email change that was still waiting for confirmation.
- Ten wrong passwords in the account settings pause further attempts for up to 15 minutes, and where two-factor
  sign-in is required, turning it off signs you out.

### Fixes
- Billing: backups on your own node's disk are no longer charged or deleted, traffic from before a server moved to
  your node is not billed, and a payment during our hourly check keeps everything running.
- The data overage switch in My infrastructure works again; it answered "Nothing to change" before.
- Real player IP forwarding no longer switches off when your link is briefly silent. There is nothing to do on
  your machine.
- Modpacks: a failed Modrinth import no longer uses up your storage, the same version is imported only once, and an
  import or export with a missing file says so instead of leaving it out.
- Scheduled restarts apply pending port, RCON and voice changes, and a schedule that can never run is refused.

## 2026.12.15

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Uploads to the panel are now checked before anything is stored, and leftover temporary files are removed.
  This is a fix on our side; there is nothing to do on your machine.
- An open server tab keeps checking your access, so it closes when that access is taken away.
- Deleting your account also deletes the files you attached to support tickets.
- Nodes are built with Go 1.26.12 and an updated SFTP library, which fix flaws in Go's HTTP handling and
  a crash of the SFTP server. Your node picks this up on its own within about 15 minutes. `node`

### Fixes
- Bedrock players on the newest app version (26.64 to 26.70) can join again; they were refused as outdated.
  The Bedrock translator at our edge was updated on 2026-12-15; there is nothing to do on your machine.

## 2026.11.26

### Features
- Nothing.

### Breaking
- A server with a disk limit now also has a file limit: 1,000,000 files or 64 per MB of the disk limit, whichever
  is higher. A server that already holds more keeps 25% room above its current count instead of being stopped.
  When the file limit is full the server stops like a full disk and the panel says "File limit reached". `node`

### Security
- When Beam is turned off or your access to a server changes, open Beam sessions end within seconds and tickets
  issued before are refused. Renaming your account no longer resets your daily upload quota. `node`

### Fixes
- BYON: the node agent no longer stops and deletes your own Docker containers whose names start with mc_. Your
  node updates itself. `node`
- Restoring a selective backup overwrites only the files it holds and keeps everything else; before, it deleted
  what the backup left out. `node`
- Setup, reinstall, version changes, sub-server switches, backups, restores and storage moves no longer get in
  each other's way: a conflicting action is refused with a clear message, and a failed one keeps your old setup. `node`

## 2026.11.25.2

### Features
- Nothing.

### Breaking
- Your servers restart once when your node picks up this update (it updates itself): the world is saved first,
  then each server restarts on its own, about 30 seconds apart. Players on them are disconnected for a moment. `node`

### Security
- This finishes the 2026.11.25 disk limit fix for servers that were already running: they now get the same
  protection, so code inside one server cannot fill another server's disk limit. `node`

### Fixes
- Nothing.

## 2026.11.25

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Code inside a Minecraft server (a plugin, for example) could take its files out of the server's disk limit on
  nodes that use project quotas. Servers now run under a profile that refuses this; your node updates itself and
  each server picks it up at its next restart. `node`

### Fixes
- Nothing.

## 2026.11.23

### Features
- The DYLARIS panel has a new look: calmer pages, lists as rows with an action menu per row, and menus, dialogs
  and selects that work by keyboard. Nothing was removed and there is nothing to update on your side.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Pages that showed an empty list when loading failed now say it failed and offer Try again. Fixed on our side,
  nothing to update.

## 2026.11.18

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- The deploy wizard no longer shows other customers' machines in its tag and region lists. Fixed on our side,
  nothing to update.

### Fixes
- BYON: a server set up quickly or after a node restart starts with its real start command, and a failed
  reinstall or restart brings it back on its old software. `node`
- BYON: a storage move, backup or restore no longer races a reinstall or start of the same server; the second
  job is refused with a clear message. `node`
- Fixed on our side, nothing to update: pairing a machine survives a short outage, a broken-off backup download
  shows as failed, and a route-only domain cannot be taken by another route after a restart.

## 2026.11.17.2

### Features
- BYON: backups compress about a third faster, and the file manager shows folder sizes faster; a folder your
  server writes into can show a size up to 30 seconds old. `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- BYON: a storage disk that did not mount is skipped instead of running servers on an empty folder, and a
  backup restarted after a node update starts a fresh upload instead of failing. `node`
- Route-only: a newer link uses less CPU and keeps other players connected when one player stalls during an
  edge restart. To get it, run `docker compose pull && docker compose up -d` where your link runs.

## 2026.11.17

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A backup whose node restarted during the upload is kept and shows as successful instead of being
  deleted. This was fixed on our side; there is nothing to update.
- BYON: a console stop shortly after an in-game /restart keeps the server stopped, a reinstall and a
  version move of one server can no longer run at once, and free-space checks count per disk. `node`

## 2026.11.16

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A mod stuck in installing for more than 15 minutes no longer blocks a version move or switching it off.
  This was fixed on our side; there is nothing to update.
- BYON: a server in disk grace keeps the right disk limit after a restart, a backup deleted during a
  server move no longer reappears on the target, and saving through a symlink at the disk limit works. `node`

## 2026.11.15.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A route created for a server on a brand new node, before the node's link had connected, could be
  lost although it was confirmed. It now goes live as soon as the link connects. Nothing to update.
- The gateway API's check-domain answers `unverified` for your own domain until it is verified,
  instead of saying it is available.
- The voice chat refusal for your own domain names the address the domain points to now.

## 2026.11.15.3

### Features
- Voice chat can announce a name on your own domain (for example `voice.play.example.com`): create the
  CNAME the panel shows, then press Check again. If the record stops pointing at us, we switch your
  server's voice mod back to our name and the panel asks you to restart it.
- On a route-only address you put the voice host line the panel shows into your mod's config by hand,
  both for your name and again after a switch back, then restart.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.11.15.2

### Features
- Bedrock on your own domain: give an address on your own domain Bedrock as usual, once its DNS points
  at one of our regions (a CNAME to the address shown under Your own domains is enough).
- When the DNS does not point at us, the panel says which record to create. Each own-domain Bedrock
  address shows whether its DNS still points at us; nothing is switched off when it stops.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Giving an address Bedrock now checks that address's own region, not the server's first address.

## 2026.11.15

### Features
- Voice chat on your own domain: switch it on as usual on a server or route-only address whose address
  is your own domain. The voice address players get is on our domain, so your DNS needs no change.
- Turning voice chat on for an own domain checks that the domain already points at one of our regions,
  and says what to change when it does not.
- `voice` is now a reserved route name: a route called `voice.<your hoster domain>` can no longer be
  added.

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
- A server moved to another node, or restarted after a crash, now starts with its current Bedrock key.
  Before, it could refuse Bedrock players until the next manual restart. Applies once your node is updated. `node`

## 2026.11.14

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- When the panel refuses a new address in a server's Routes & Domains dialog, for example during
  maintenance, the dialog now shows why instead of listing the address as created.

## 2026.11.13.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- After a managed gateway plan ends, own-domain addresses above your new limit count as over the limit.
  You get a warning; after 72 hours over it your account is disconnected until you are back within it.

## 2026.11.13.2

### Features
- The gateway API can retire a link kit to replace a node: `POST /api/external/gateway/link-kits/{id}/retire`.
  It keeps working for 8 hours, and kit lists show its `retire_at`.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.11.12

### Features
- You now get a mail when your data traffic reaches 75 %, 90 % and 100 % of your allowance, once
  each per month, in addition to the notice in the panel.
- The usage API (`/api/external/gateway/usage`) says whether a month is final or still an estimate,
  and as of when.

### Breaking
- `/api/external/usage` accepts 120 requests a minute per API key. A script polling faster gets 429.

### Security
- Nothing.

### Fixes
- In rare cases traffic could be counted twice after a restart on our side. That can no longer
  happen. Nothing to do on your end.

## 2026.11.11

### Features
- Set a monthly data budget under My infrastructure to keep traffic for your players. Past it, Beam
  asks you before each transfer and, from Beam 0.9.17, stops your members; your plan's limit applies first.

### Breaking
- Nothing.

### Security
- Built with Go 1.26.11, which fixes a flaw in Go's HTTP stack (GO-2026-6859). Your node picks it
  up with its normal update. `node`

### Fixes
- Nothing.

## 2026.11.08.2

### Features
- Route-only: create an API key with the Gateway scopes under Account, API keys, and manage
  your link kits, routes and custom domains from your own tools. Roll a key at any time; the
  old one keeps working for 24 hours.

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
- BYON: a storage move on your node can no longer copy files from outside a server's folder into
  that server. Your node updates itself. `node`

### Fixes
- BYON: a server you stop while your node is starting stays stopped, and a finished server move is
  never repeated over your server. Your node updates itself. `node`
- A mod that is still downloading can no longer be removed or copied half-installed; the panel says
  to wait until it has finished.
- Over 100 further fixes to disk limits, backups, server moves, mod installs and stats, on our side
  and on BYON nodes. `node`

## 2026.11.06

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- BYON: code running in one of your servers can no longer overwrite the files your node keeps in
  that server's folder. Your node updates itself. `node`

### Fixes
- BYON: Kill and Stop now always win over a start that is still preparing, and server moves,
  restores and version changes no longer run against a server that could not be stopped. `node`
- Restoring a full backup that does not contain the active sub-server is now refused with a clear
  message; switch to a sub-server in the backup first. Tab apps such as live maps keep streaming.
- Over 250 further fixes to uploads, quotas, backups, server moves, mod and modpack installs and
  server stats, on our side and on BYON nodes. `node`

## 2026.11.04.2

### Features
- BYON: set your machine's upload speed under Nodes, and backups of your servers take only what
  your players do not need while anyone is playing. Your node updates itself. `node`
- BYON: your machine can pack each backup to its own disk first, so the world saves again
  sooner; it needs free space the size of the backup. `node`
- Your own backup bucket can have an upload cap, and a speed test shows how fast the node of one
  of your servers reaches it (Account, Storage).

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
- Installing or updating a plugin or mod no longer picks a build your server's Java cannot
  load; it takes the newest build that fits, or tells you which Java it needs.
- Friends you invite see only the power actions you gave them, and the Content tab opens
  for anyone allowed to view mods.
- The file editor and the file dialogs work with keyboard and screen readers, and Escape no
  longer throws away unsaved edits.

## 2026.11.03.5

### Features
- The panel and the Beam app work down to 1024 px wide, so the Beam window fits a screen
  corner. In a narrow window the top bar shows icons without labels.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Dialogs no longer slide under the top bar or the sidebar in a narrow window, and a dialog
  taller than the window scrolls instead of losing its header.
- Creating or copying a sub-server on a server with large worlds answers faster.

## 2026.11.03.4

### Features
- Beam app 0.9.15 checks for updates at start and every full hour and asks in a popup, and
  switches between saved panels from a button beside its settings button.
- The server audit log shows new entries as they are written, without a reload.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Console, CPU and memory graphs and live updates now work inside the Beam app.
- Beam app 0.9.15 no longer signs you out after an update that was downloaded under a new
  file name.
- Favorites and Help left the module bar; their icons on the right remain.

## 2026.11.03.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Beam downloads survive a lost connection: Beam app 0.9.14 retries with a growing pause and
  starts the file over, and gives up only after 15 minutes without progress.
- A running Beam download can be cancelled from the download manager (Beam app 0.9.14).
- Beam app 0.9.14 downloads faster over a direct or LAN connection.

## 2026.11.03.2

### Features
- Downloads have a manager in the top bar: several at once, each with percent, speed and time
  left, and they keep running while you move to other pages.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Folder downloads from your own node over Beam were held near 40 MB/s even on a fast LAN; the
  node now sends them in full chunks. Update your node to get it. `node`
- A folder download shows a real percentage; the bar used to sit at a third. `node`

## 2026.11.03

### Features
- Folder listings in the file browser cost your node less CPU. Update your node to get it.
  `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.11.02.4

### Features
- The panel needs fewer database round trips per click, so pages load faster when many people are online.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.11.02.3

### Features
- The panel answers faster under load, and an open panel tab uses fewer server resources.
- The server list ping of a server behind the gateway is answered by the gateway itself, at most a second old,
  so your server sees far fewer status requests however often players refresh.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Joining with a mistyped server address now shows "Unknown server address" right away. A flood of such joins
  could also slow the gateway down for players on other servers; that is fixed and already live.

## 2026.11.02.2

### Features
- API keys count like invited members: auditing turns on for every server a key can reach, and the audit log shows
  each action as "key: name (owner you)". Reads and refused requests appear once per 10 minutes with a count.
- A new key can expire after 30, 90 or 365 days.

### Breaking
- Nothing.

### Security
- On your own node, game servers no longer see the console service's Redis login, and the cloud metadata address is
  blocked for them before their code runs. `node`
- If servers of more than one owner share your node, each owner's servers are separated from the others' and from
  your LAN. `NETPOLICY=off` on the node removes the rules. `node`
- No API key can hold a permission that manages keys, roles or members, and keys stop working once their account is
  removed for inactivity. Using a key counts as activity.

### Fixes
- On your own node, a server keeps its port when its container is rebuilt after a Redis restart. Two servers could
  swap ports before, so players reached the wrong one. `node`

## 2026.11.02

### Features
- Backups can run every few hours at fixed times, daily or weekly at a time you pick, or on a cron expression, in
  your time zone. The editor shows the next runs before you save; existing schedules keep running as they did.
- Real player IP in a server's Routes settings now explains why it matters (IP bans and IP logs see one address
  without it) and what your server software needs: the setting to change or the mod to install, linked.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A scheduled task at a time the clocks skip in spring no longer misses that day, and one at a time that repeats in
  autumn no longer runs twice. A task or backup every hour or more often keeps running through that repeated hour.
- Templates are checked when you save them: unsupported software such as Purpur and versions the install cannot
  use are refused with what to enter instead. Before, the template saved and failed when you made a server from it.
- Saving a server as a template keeps the loader version that server runs, and leaves logs and the player name cache
  unticked so a shared template does not carry player names or IP addresses by accident.
- Forge and NeoForge servers show online once players can join, not while they are still loading. BYON nodes pick
  this up with their next update.

## 2026.11.01.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- In a template's files, mods and plugins added from Modrinth are now marked as such and can only be removed.
  Opening, renaming or copying them failed with an error before.

## 2026.11.01.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Your own S3 bucket on a plain http:// address now passes "Test" and takes templates saved from a server.
  This is server-side and needs nothing from you.

## 2026.11.01.4

### Features
- Templates keep your Modrinth mods and plugins: saving a server as a template links them instead of
  leaving them out, and installing the template downloads them from Modrinth.
- In a template, "Add from Modrinth" picks a mod or plugin version that fits its software.
- BYON: templates with Modrinth mods or plugins need the current node; it updates itself. `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.11.01.2

### Features
- Account > Storage: choose where new backups and new templates go, Dylaris storage or your own S3
  bucket. Nothing already stored is moved, and size and count limits do not apply on your own bucket.
- Templates can be downloaded as a zip, also while your subscription is inactive.
- Folders upload into a template in bundles of up to 200 files / 100 MB, instead of one request per subfolder.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Templates on Dylaris storage are now kept as long as backups after a suspension, then deleted. Files on
  your own bucket are never touched. This is server-side and needs nothing from you.

## 2026.11.01

### Features
- Templates: save a server or proxy as a reusable starting point, from a zip, from a running server
  or empty, then edit it, share it by username and install it in server setup.
- Templates hold no jar files by default; they are skipped and listed when you upload or save one.
- Proxy templates need your node to be up to date. BYON nodes update themselves (Watchtower), so
  they work once your node has picked up this release.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Selecting files to download: unticking one entry under Select All keeps the others, a ticked
  folder shows its contents ticked, and selections over 200 paths are refused with a message.

## 2026.10.31.3

### Features
- Every panel screen now links the imprint, privacy policy and terms at the bottom.
- Modpacks keep Modrinth files as links to Modrinth instead of copies, and builds published on
  Modrinth install straight from Modrinth.

### Breaking
- Installing a server asks you once to accept the Minecraft EULA. Over the API, send
  "acceptMinecraftEula": true with your first setup call.
- The Library tab in server setup is gone. Servers installed from it keep running unchanged.
- Public pack share links are removed and answer 410. Only the pack owner and members with edit
  access can download a build's server ZIP.

### Security
- Pack download links handed to your node now expire after 24 hours.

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
- Beam desktop app: a download now shows its progress while it runs; it sat at 0 B until the file
  was complete. Beam 0.9.12 also shows the name you saved it under.
- Inside the Beam app, messages and the download card no longer sit under Beam's settings button.

## 2026.10.31

### Features
- BYON: CPU pinning places each server on its own physical core while free ones are left, and the
  manual pin suggests the best free cores. A manual pin now has exactly as many cores as the CPU limit.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The file browser in the Beam desktop app works again. It stopped at "The panel could not hand
  your sign-in to Beam" for everyone; the fix is on our side, nothing to update.

## 2026.10.30.3

### Features
- Route-only: Bedrock players can join your server. Set Players on the route to Java + Bedrock,
  install Floodgate and save the key.pem from the route list in its folder, then restart.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.30.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A player who logs out now leaves your server within a second instead of up to 25 seconds.
  Your link updates itself; nothing to do.

## 2026.10.30

### Features
- Bedrock players can join your server: give a route "Java + Bedrock" or "Bedrock" in the routes
  dialog and install Floodgate on the server. Players use the address with no port.
- Available in the EU region first. Floodgate exists for Paper, Spigot, Fabric and NeoForge;
  Forge cannot take Bedrock players.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.28.10

### Features
- Who may work on a modpack is now its Modrinth team, with the rights you set on modrinth.com.
  New pack creates a draft Modrinth project right away.
- If Modrinth stops accepting your token, your packs stay read only for a day; renew it to continue.

### Breaking
- Modpack collaborators in the panel are gone; invite people to the Modrinth team instead.
  Renew your Modrinth token with PROJECT_READ and ORGANIZATION_READ, or packs turn read only.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.28.9

### Features
- Imported Modrinth packs stay current: new Modrinth versions are imported when you open the
  pack and every few hours in the background. Import from Modrinth is now in the sidebar.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Importing a Modrinth pack created the pack but no builds. Fixed; open the pack and use
  Sync from Modrinth once.

## 2026.10.28.8

### Features
- **Import from Modrinth.** Your existing Modrinth modpacks appear in the panel; importing one
  turns every version into a read-only build you can copy into new builds.
- Sync from Modrinth imports versions published since; projects can be hidden from the list.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.28.7

### Features
- **Modrinth page for each pack.** Edit the pack's Modrinth texts, tags, links, license, icon
  and environment in the panel, see Modrinth's checklist and submit the pack for review.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Published versions get an environment, so Modrinth no longer blocks the review for it.

## 2026.10.28.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Published modpack versions now appear under the Modrinth project. Versions published
  earlier were hidden; open them by direct link on Modrinth and set them to listed.

## 2026.10.28.5

### Features
- The modpack content list is compact, about twice as many mods per screen, and empty
  packs and builds show what to do next.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Installing a client-only mod such as Sodium no longer puts it into the server download.
  Mods added earlier keep their sides; check them in the list.
- New pack opens the new pack, and Publish says that it freezes the build.

## 2026.10.28.3

### Features
- Modpack Add content loads more Modrinth results as you scroll, and inside a build
  the content list gets the full height. Pack settings sit on the pack overview.
- New build suggests the next version after a suffixed one (0.2.0-beta -> 0.2.1).

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- On smaller screens Add content showed only about two results at a time; fixed.
  Replace and Upgrade dialogs scroll again.

## 2026.10.28.2

### Features
- **More room for modpack content.** Categories, compatible Install/Remove actions and
  Load more sit in the build editor. All builds returns to version selection.
- Recommended and latest-release badges have distinct colors; the Delete build trigger
  is neutral and final deletion still requires confirmation.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Modpack publication uses a valid license identifier. Feedback pauses without restarting,
  lasts 35% less time and fades after halfway; hovering restores full visibility.

## 2026.10.28

### Features
- **Clearer modpack navigation.** Pack-wide recommendations and alerts sit beside
  Collaborators and New build; the wider build list highlights the current view.
- **A personal Favorites area and guided help.** Explore example workflows for server
  creation, BYON, route-only, content and modpacks without creating or buying anything.

### Breaking
- Nothing.

### Security
- Frozen and published builds require version-name confirmation before local deletion.
  Existing server files and versions on Modrinth remain; your normal delete rights still apply.

### Fixes
- Published builds cannot be edited or republished. Build details can open on demand
  in narrower windows, leaving more room for content.

## 2026.10.27.3

### Features
- **Fork, build and migrate packs.** Copy a build into a new or empty pack, edit configs
  in the file browser, and preview another Minecraft version or loader.
- **Favorites and daily availability alerts.** Choose Minecraft releases and a loader for
  a mod or pack. Pack alerts follow Recommended or the newest release; messages stay until deleted.
- Click panel feedback to copy it, with longer display times and a paused countdown on
  hover. Uploaded Modrinth versions can open directly in the app.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Fixed Modrinth project creation and the draft publish channel selection.
  No customer-side update is required for this release.

## 2026.10.27.2

### Features
- **A roomier modpack workspace.** Search your own and invited packs, expand mod details,
  and choose/filter Client and Server with separate controls. No customer-side update is needed.
- **Guided build downloads.** Download a client .mrpack or server ZIP with installation
  instructions for the launcher, panel or a manual Windows/Linux server. No customer-side update is needed.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Modpack navigation aligns with the panel sidebar and uses the same collapse behavior.
  No customer-side update is needed.

## 2026.10.27

### Features
- **A clearer modpack workspace.** Packs, builds and installed mods now have separate
  columns, project icons and build details in the managed panel. No customer-side update is needed.
- Create builds on a dedicated page with compatible version choices, independent draft
  copies and collaborator rights under Access. No customer-side update is needed.

### Breaking
- Nothing.

### Security
- The managed panel validates modpack compatibility and config destinations more strictly.
  No customer-side update is needed.

### Fixes
- Config/KubeJS uploads preserve folder paths, exports retain client/server sides,
  and partial build edits keep existing settings. No customer-side update is needed.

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

## 2026.10.26.6

### Features
- **The panel says when a machine cannot limit RAM.** A node on a host without memory control
  (Raspberry Pi OS by default) shows a warning with the one-line fix. `node`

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
  cgroup) a restart started Java with no heap and the server crash-looped. See the Pi notes in the docs. `node`

## 2026.10.26.4

### Features
- **Bring your own node on ARM.** The node kit now runs on a 64-bit Raspberry Pi 4/5 or an ARM
  server, with the same setup as on x86. Nothing to change on an existing machine. `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.26.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Velocity proxies start with their backends.** The backend address shown on a proxy is now
  `mc-<uuid>`; Velocity refused the old `mc_<uuid>` and would not start. Restart a backend once. `node`
- **A Velocity proxy with real player IP no longer waits 5 minutes on "starting".** `node`

## 2026.10.26.2

### Features
- **Remove a domain from Your own domains** with the bin icon, once no route uses it.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.26

### Features
- **Your own domain.** Under My infrastructure, Protected addresses, add it, publish the TXT record
  shown and press check; once found, create a route on it and point it at us with a CNAME.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.25.10

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Your link only connects to the server addresses of your routes.** Before, it would connect to
  any port on the target host it was allowed. It updates itself overnight; nothing to do.

### Fixes
- Nothing.

## 2026.10.25.9

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Signing out of the panel now stays signed out,** even across a restart on our side.

### Fixes
- Nothing.

## 2026.10.25.8

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Panel sign-ins were hardened and re-keyed.** Everyone is signed out once and signs in again;
  nothing to do on your machine.

### Fixes
- Nothing.

## 2026.10.25.7

### Features
- **Voice chat on route-only.** Turn on Voice chat on a route, put the lines the panel shows into
  your voice mod's config and restart. Your link updates itself overnight; until then the switch says so.
- **Keep your machine's status private.** Under Configuration, Display, Edge MOTD "Auto, without host status" shows
  players "Server Offline" instead of "Node Offline" when your node is down.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.25.6

### Features
- **Real player IP turns itself on.** Install a PROXY protocol plugin or mod (or set Paper's
  proxy-protocol) and restart. Route-only keeps its switch for now. `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.25.5

### Features
- **Voice chat for everyone.** Install Simple Voice Chat or Plasmo Voice, start the server once,
  then turn on Voice chat under Routes; no port to open. Not on route-only locations.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.24.2

### Features
- **Share your modpacks.** Invite other users to all or chosen packs with create, edit and delete
  rights; they publish through your Modrinth token, and Activity shows who changed what.
- **Player and data traffic have their own overage switch.** Without data overage, beam and custom
  tabs are slowed down at 100 % of the data allowance until the month resets, never stopped.
- **Custom tabs have their own sidebar** with search and links that survive a reload, and a map
  tab can render the whole map with one button.

### Breaking
- **Custom tab traffic now counts as data traffic.** You get a warning at 90 % of the allowance.

### Security
- Nothing.

### Fixes
- **A CPU pin smaller than the CPU limit is refused** with an explanation, because the limit could
  never be reached. Servers already running are not changed.
- **The server header shows loader and version,** and gateway addresses explain the copy on hover.

## 2026.10.24

### Features
- **Your own time zone and clock.** Account, Time & date sets the zone the panel shows times in
  (it starts as your browser's) and 12- or 24-hour; a server can set its own under Configuration.
- **Console timestamps in your server's zone,** from its next start, and new scheduled tasks run in
  it; older tasks keep UTC. On your own machine this needs the current node. `node`
- **Switch mods and plugins off** under Content without uninstalling them. It takes effect at the
  next restart.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A version update or move that would lock players out with Real player IP on is refused** with
  an explanation, instead of going through.
- **The mod config editor (beta) no longer saves one file's text into the next one opened,** and
  Update all leaves paused or switched-off mods alone.
- **Pages fade in from placeholders instead of flashing,** gateway addresses copy with one click,
  and Start counts down after a stop or kill.
- **The BlueMap web map renders only after its download is accepted** (`accept-download: true`
  in BlueMap's core config); the earlier note left that out.

## 2026.10.23.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **NODE_ID is no longer needed.** You can delete the line from your node's compose file; leaving
  it changes nothing. A new machine shows up under the name you gave it in the panel. `node`

## 2026.10.23.6

### Features
- **A live web map in your panel in two steps.** Install squaremap or BlueMap from the Content
  tab, then add a proxied tab with the new map preset. No port has to be opened.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.23.4

### Features
- **You can pause updates for single mods.** Update all leaves them alone and says so, and a
  rollback now asks first and shows which version you go back to.
- **The sidebar will show how many players are on each server** that uses the gateway, counted
  where they connect. The numbers appear once our gateway update is rolled out.
- **Pinned servers show the load of each of their CPU cores** while no other server shares them.
  Needs the current node, which updates itself. `node`

### Breaking
- **Roll back all is gone from the Content tab.** It moved every mod to its previous build,
  including mods the last update never touched; roll back single mods instead.

### Security
- Nothing.

### Fixes
- **Mod icons and Modrinth category icons show again,** and search fields no longer type over
  their icon. The sidebar lists your own servers and your invitations as two sections.
- **CPU no longer reads above 100%.** Needs the current node, which updates itself. `node`

## 2026.10.23.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Updating a mod now brings the dependencies its new build needs,** for a single mod and for
  Update all. An installed mod built for another loader or Minecraft version is replaced when needed.

## 2026.10.23.2

### Features
- **Paying by SEPA Direct Debit activates your plan right away.** It used to wait until the debit
  cleared. If the debit fails, the plan ends and later purchases on that account are card only.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Server status no longer jumps back and forth on a restart or a restore.** A restart showed
  starting, restarting, starting; a restore flipped between restarting and stopping. `node`

## 2026.10.23

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Traffic per region is no longer counted twice after a quiet month.** A region unused for 30 days
  while another stayed busy could have its earlier traffic added again. Fixed on our side, nothing to update.

## 2026.10.22

### Features
- **Your node is ready for voice chat.** BYON nodes update by themselves; the voice chat switch for
  Simple Voice Chat and Plasmo Voice comes in a later release. `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.21.2

### Features
- **New servers pass the real player IP by default.** A new Paper 1.19+, Velocity, Waterfall or BungeeCord
  server with a domain on our gateway is set up for it and switched on; existing servers are unchanged. `node`

### Breaking
- **While a server passes the real player IP,** installing software that cannot take it, switching to a
  sub-server not set up for it, or linking it to a proxy is refused. Turn the switch off first.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.21

### Features
- **Your server can see each player's real IP.** Set it up for the PROXY protocol, then turn on
  "Pass the real player IP" for the server or route; the docs list the setting per software.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.20

### Features
- **Servers read Starting until players can join.** A started server stays Starting until it answers,
  not just until it launches. On your own node it arrives with the node update. `node`
- **Routes come first in the connection row:** a globe button with the route count, or "Add route" when
  there is none. The row no longer pulses.

### Breaking
- **Power requests during a transition are refused.** Start, stop and restart answer 409 while a server is
  starting, stopping or restarting, and 429 within 3 s of the last one. Force kill always works.

### Security
- **Built with Go 1.26.10,** which fixes a certificate-verification flaw in Go's TLS stack
  (GO-2026-6809). Your node picks it up with its normal update. `node`

### Fixes
- **A transfer no longer copies a server that is starting.** It stops the server first, and a transfer or a
  sub-server copy waits while the server is starting, restarting or stopping.
- **The console shows every line.** Repeated lines are no longer folded into one row with a count.
- **The console no longer drops after five minutes.** It reconnects on its own within a second.
- **No more doubled power actions.** Start, Stop and Restart stay locked for 5 s after an action finishes.

## 2026.10.19.5

### Features
- **Content tab filters by what players need.** "Server only" shows mods your players do not need,
  "Client + Server" mods they must install too; every mod carries that tag.
- **Modpack builder gets modrinth.com's Client / Server filter** and environment tags on results.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.19.4

### Features
- **Mods install their required dependencies.** The Content tab shows what else gets installed and
  installs it first, matching your server's loader and Minecraft version.
- **Environment filter like modrinth.com.** Client and Server toggles, and every result shows where
  it runs.
- **Wrong builds are marked.** The installed list flags a mod built for another loader or Minecraft
  version and offers to swap it to the matching build.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Mods install the build for your server's exact Minecraft version.** NeoForge servers showed
  "Declare now" and got builds for other versions; existing servers are corrected automatically.
- **Switching a server to another loader now offers to clear the old mods,** and a failed search
  shows an error instead of "No projects match".

## 2026.10.19.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Switching a server to NeoForge no longer keeps starting Forge.** Players joining with NeoForge
  were told the server had none. Update your node, then reinstall the loader once. `node`

## 2026.10.19.2

### Features
- The Content tab can filter mods by where they run: Server shows mods players do not need, Client
  shows mods players must install too.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.17.5

### Features
- The Content tab now treats Technic and uploaded server packs as modpacks too, and asks before you
  remove a mod that ships with the pack.
- Updating or rolling back a mod that players need on their own client now says so before it runs.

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
- Stopping a server no longer shows it as online again for a few seconds before it is stopped. `node`
- The NeoForge version list no longer puts betas and alphas first, and names Minecraft 26.x builds
  26.x instead of "1.26". This is a server-side fix, nothing to update on your side.

## 2026.10.17.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Transferring a server to another of your nodes now asks for confirmation first, and the node list
  shows node names instead of ids. The dialog also shows where the server is right now.

## 2026.10.17

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Moving a server between your own node and one of ours works again; it failed partway and the
  server stayed where it was. Nothing to do on your side.

## 2026.10.16.3

### Features
- **Velocity, Waterfall and BungeeCord can now be installed directly from Setup** on a proxy server.
  On your own node, update the node first. `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Paper, Velocity and Waterfall downloads are now checked against the checksum PaperMC publishes, so a
  broken download fails the install instead of starting. `node`
- BungeeCord and Waterfall proxies now stop cleanly, and backing up a running proxy no longer takes
  three extra minutes. `node`
- Proving a custom domain now allows five missed verification windows instead of two before the
  domain is blocked. Nothing to do on your side.

## 2026.10.16.2

### Features
- **Extra traffic and backup storage now show their price before you turn them on,** and ask you to
  confirm what you agree to.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Metered billing now bills exactly what you agreed to.** Usage from before you turned it on is not
  charged, and backup storage is billed once per billing period. Nothing to do on your side.
- Backup storage is now counted the same way the panel shows it, so you are not billed while the
  panel shows you inside your allowance.

## 2026.10.16

### Features
- **RAM, CPU and storage can now be set with a slider** when creating a server and in Edit Resources,
  next to the exact field.
- **Server memory now shows what Minecraft actually uses** (the Java heap) next to the whole process,
  with an explanation of both. Before, it read close to full on almost every server.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The console's stats bar no longer breaks when a server's disk is nearly full.

## 2026.10.15.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Payment links in the panel and in billing emails now work;** they led to a missing page. The
  emails now also say how long backups are kept after a suspension. Nothing to do on your side.
- Purchases and cancellations now reach your account reliably; heavy traffic on the store could
  delay them. Nothing to do on your side.

## 2026.10.15.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Reset pairing or deleting your node now disconnects it within 15 seconds.** Before, it could
  keep receiving commands until it reconnected on its own. Nothing to do on your side.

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
- Your node no longer becomes unreachable from the panel for commands and file access after a
  short re-login on its side; it used to stay that way until it reconnected. Nothing to do on your side.

## 2026.10.14.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The deploy file in the panel now caps each container's log at 30 MB instead of keeping every
  line. Nothing changes on your machine until you deploy the new file.

## 2026.10.14.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Stop and kill no longer wait behind long backups or installs** on your node, and a start sent
  before a stop no longer brings the server back up afterwards. `node`

## 2026.10.14.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A node whose clock is off no longer shows as offline**; its log now says to set up NTP on the
  machine. `node`
- Start or stop requests made while your node was offline no longer replay when it returns if you
  changed your mind meanwhile. `node`

## 2026.10.14.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Your node no longer stops taking commands for good** after a short outage while it started,
  and leftovers of work interrupted by a node update no longer fill your server's disk. `node`
- Old server runtime images are removed, so a node's disk no longer fills a little with every
  update. `node`

## 2026.10.14.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Your Minecraft server now starts even while our console service is unreachable**; the console
  catches up once it is back. A server gets this when its container is next recreated.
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
  and live charts pause in background tabs.

## 2026.10.14

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A log spam while the console service is unreachable no longer freezes your Minecraft
  server.** A server gets this when its container is next recreated, not on a plain restart.
- The last lines a crashing server printed now always reach the console.

## 2026.10.13.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **The console no longer freezes the browser when a server spams its log.** New lines are drawn
  in batches, and a repeated message shows once with a count instead of filling the view.

## 2026.10.13.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Backup download links last five minutes** instead of an hour.

### Fixes
- **Editing a backup schedule no longer pushes its next run back**, unless you changed when it runs.
- A restore waits for a running backup of the same server to finish, once your node runs this
  release. `node`

## 2026.10.13.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A backup waits until your server confirms its world is saved** before archiving it; on a large
  modpack world a backup could otherwise hold half-written regions. `node`
- **A restore waits while your server is being installed or updated**, so the two can no longer
  write the same files.

## 2026.10.13.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **SFTP and Beam are read-only while your server is being moved**; a file written during a move
  could be lost.
- A finished setup or reinstall shows your server as starting instead of stopped, once your node
  runs this release. `node`

## 2026.10.13.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A failed install puts your server back on the sub-server and loader it had before**, instead of
  showing the ones that failed to install.
- **File edits in the panel wait while your server is being moved**; one saved during a move could
  be lost.
- **Deleting the active sub-server shows the server as not set up**, once your node runs this
  release. `node`

## 2026.10.13.2

### Features
- **"stop" in the console or in game now stops your server** instead of restarting it. Start
  brings it back. Your node picks this up by itself within 15 minutes. `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Changing RAM, JVM flags or the sub-server saves your world first**; it used to stop the server
  after 15 seconds, which a large modpack world may not finish saving in. `node`
- **Setup, reinstall and deletes now wait while your server is being moved or restored**, so the
  two can no longer write the same files at once.

## 2026.10.13

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Signing out also ends your open console and live views** in that browser session.

### Fixes
- **Beam shows a folder that no longer exists as missing** instead of empty, once your node runs
  this release. `node`

## 2026.10.12.3

### Features
- **The panel keeps you signed in for 30 days after your last visit** (at most 90 days after you
  typed your password), instead of signing you out every day.

### Breaking
- Nothing.

### Security
- **Signing out ends that session on our side too**, so a copied login stops working with it.

### Fixes
- **When your session ends, the panel goes to the login page by itself** in every open tab,
  instead of hanging until you reload.
- **Our maintenance restarts no longer sign you out** or show the setup page.

## 2026.10.12.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Mods identified from their jar show the mod's name and link** instead of the version name; ones
  identified earlier are corrected the next time you open the mod list.
- **"Run now" on a backup no longer moves its schedule**: the next planned backup still runs on time.
- **An address typed with a dot at the end is accepted**; the dot is dropped.

## 2026.10.12

### Features
- **Rolling a machine's overlay key no longer disconnects anyone.** Redeploy with
  `docker compose -f byon-node.yml up -d --no-deps warp node`; your node moves its link onto the new
  key by itself, once it runs this release with automatic link updates on (the kit's default). `node`

### Breaking
- Nothing.

### Security
- **A rolled overlay or link key keeps working for one more hour**, so a restart before you redeploy
  does not take your machine or address offline. Revoking a key still stops it at once.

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
- **File names with spaces, '+' or accents can be created, renamed and uploaded in the file manager**,
  and files sort by number (world2 before world10). BYON nodes pick this up with their next update.
- **Opening a folder that does not exist shows an error** instead of an empty folder.

## 2026.10.11.4

### Features
- **The console shows whether it is live**: Live, Reconnecting or Disconnected with a Reconnect button,
  and after a dropped connection it fills in the lines it missed.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **"Update all" on the Content tab no longer risks breaking a modpack**: it keeps releases on releases,
  skips updates whose required mods are missing, stays on the server's own loader and Minecraft version,
  and asks for confirmation with the list of skipped mods. It now checks hundreds of mods in a handful of
  requests instead of running into the rate limit.

## 2026.10.11.3

### Features
- **Backups show every kept run** with count, total size, last and next run, and say when a scheduled run
  was skipped and why.
- **Your server's memory chart shows container memory and Java heap together**, live and in history.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A stopped server no longer shows old live values**, and CPU % stays right after a live CPU change.
  BYON nodes pick up the CPU part with their next update.
- **The network-policy warning clears once the rules apply again** instead of staying after one failure.

## 2026.10.11

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A Minecraft server that hangs or crashes inside a running container no longer keeps showing its last
  player count**; it reads 0 after three failed pings. BYON nodes pick this up with their next update.

## 2026.10.10.9

### Features
- **spark can use its precise async profiler** on your Minecraft servers. A server picks this up when its
  container is next recreated (for example after a resource change or reinstall), not on a plain restart.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.10.8

### Features
- **Custom tabs that show a web map (e.g. BlueMap) load much faster**: map tiles travel compressed and the
  browser keeps them for a few minutes. Nothing to update on your machine.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.10.7

### Features
- **Player actions are greyed out for members without Manage players**, with the reason on hover.
- **Mod installs survive a page reload**: running installs show up in the progress widget again.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Input borders are visible**: text fields are easier to see and react on hover, also in High contrast mode.

## 2026.10.10.6

### Features
- **Profile split into General, Account and Security**: your Minecraft name and High contrast no longer ask
  for your password. The Minecraft name is marked unverified until account linking arrives.
- **The Players tab explains itself**: a short note says actions run as Minecraft commands.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Player actions Minecraft refuses now show an error** ("That player does not exist") instead of
  reporting success, and other failures show the real reason.

## 2026.10.10.5

### Features
- **Readable panel**: text and muted labels meet WCAG AA contrast now, and a High contrast switch in your
  profile raises everything further.
- **The Audit tab reads like sentences**; click an entry for all details and page through with the arrow keys.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.10.4

### Features
- **Mod installs show their progress and result** without reloading and keep running when you switch
  pages; failures say why.
- **The Setup tab shows the full settings of the active sub-server** read-only, with Edit to change them;
  clicking another sub-server previews it.
- **The file editor colours values and more file types** instead of plain grey.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Configuration shows every property** under fixed category headings with a jump list, instead of
  collapsed groups.

## 2026.10.10.3

### Features
- **New power controls**: one main button that fits the state (Start or Stop), Restart beside it and Force
  kill in a menu. The clicked button shows the progress ("Stopping... 12s") until the server got there.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Power actions show their effect at once** instead of after a few seconds, and after Force kill nothing
  else is clickable until the server is really off.

## 2026.10.09.15

### Features
- **Your node can update itself**: deploy the stack again from the panel to get Watchtower, which keeps the
  node and warp current; the node then updates the link each night without disconnecting anyone. `node`
- **Memory guard**: near its memory limit a server saves its world and you are told, and an out-of-memory
  kill is named in the panel. Update your node to get it. `node`
- **Players shows whether the whitelist is on** and turns it on or off, plus an "All players" list.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **An invited member sees the server at once** instead of only after reloading the page.
- **Route-only kits**: Watchtower updates the link at 04:00, which disconnects players once; they can
  rejoin within seconds.
- **No more "PORT_RANGE not set" notice** for nodes that simply use the default range. `node`

## 2026.10.09.14

### Features
- **The RAM headroom on top of a server's RAM is configurable** per node and per server in the panel,
  for large modpacks that need more than the default 512 MB outside the Java heap. Update your node. `node`
- **More text files open in the file browser**: .snbt, .zs, .mcmeta, .lang, .csv and .bat.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.09.13

### Features
- **The console keeps 5000 lines and loads older ones as you scroll up.** The text no longer slides
  while you read further up. Nothing to do on your machine.
- **Setup uploads the chosen file at once**, with progress, and compressed logs (.log.gz) open
  read-only in the file browser.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Large modded servers were killed without a log line.** The heap filled the whole booking; above
  2 GB it now keeps a reserve. Update your node, then restart the server once. `node`
- **CPU limit, pinning and disk changes apply without a restart** once your node is updated; until then
  every resource save restarts a running server. `node`
- **Long files scroll in the file browser again**, and the setup's Java advice follows the selected tab.

## 2026.10.09.12

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A new email address in the profile waits for its confirmation link.** It used to replace the old
  one at once, and a typo locked the account out at its next sign-in.

### Fixes
- **Player heads load again.** They came straight from cravatar.eu, which is down; Core now fetches
  and keeps them, with a second service behind the first.
- **Profile > Security asks for the current password first** and marks each field that needs
  attention, jumping to the first one, instead of one banner over the form.
- **Signing in no longer depends on capitals in the username**: "Bob" reaches the account "bob".

## 2026.10.09.11

### Features
- **An uploaded server pack picks its own Java.** Setup reads the Minecraft version from the pack's
  manifest.json or variables.txt; when it names none, a warning asks you to check.
- **After installing from the Setup tab you land in the console**, where the install log runs.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **The console no longer jumps to the bottom while you read further up**; a button takes you back.
- **Routes created during setup show in the server header at once, all of them side by side**;
  it said "No gateway route configured" until a reload.
- **Setup's install-method buttons no longer overflow**, and the Configuration search bar no longer
  lets rows show above it while scrolling.

## 2026.10.09.10

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **The node file from the panel deploys again on current Docker Compose.** It stopped with
  "network dylaris_net was found but has incorrect label"; take a fresh file from the panel. `node`

## 2026.10.09.9

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Traffic usage can no longer be counted twice after a brief internal error.** Nothing to do
  on your side.
- **Two backup jobs of one server no longer run at the same time**, which could leave a world
  archive inconsistent; the second waits for the first. Update your node. `node`

## 2026.10.09.8

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Uploading file after file can no longer go past a server's disk limit** on your node; each
  finished upload now counts right away. Update your node. `node`

### Fixes
- Nothing.

## 2026.10.09.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Parallel SFTP uploads can no longer go past a server's disk limit** on your node by opening
  many files at once. Update your node. `node`

### Fixes
- Nothing.

## 2026.10.09.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Copying, unpacking and installing files now stops at each server's disk limit** on your node,
  not only at its free space. Update your node. `node`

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
- **A backup restore whose result was lost is now marked failed after six hours** instead of
  showing "queued" forever, as long as your node is online. Nothing to update on your side.

## 2026.10.09.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A member copying or unpacking files can no longer fill your node's disk** for every server
  on it. Update your node. `node`

### Fixes
- Nothing.

## 2026.10.09.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Beam no longer hands out your node's local backups to members who may only read files.**
  Download backups from the server's Backups page. Update your node. `node`

### Fixes
- Nothing.

## 2026.10.09.2

### Features
- **You can install a CurseForge modpack by uploading its "Server Pack" zip in server setup;**
  the mod loader it needs is installed for it. On your own node, update it first. `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.09

### Features
- Nothing.

### Breaking
- **Uploads through the API (`POST /api/files/upload`) need `server_uuid` in the query string.**
  The panel already sends it; only your own scripts may need the change.

### Security
- **Your node's internal server config and its local backups can no longer be read through file
  access or by a plugin,** and a plugin can no longer stall your node. Update your node. `node`
- **Your node is built with Go 1.26.9,** fixing published flaws in HTTP/2 and TLS. `node`

### Fixes
- Nothing.

## 2026.10.08.7

### Features
- Nothing.

### Breaking
- **Your own backup storage can be removed once no schedule uses it and its backups are deleted.**
  Before, removing it moved those backups onto our storage, billed and no longer restorable.

### Security
- Nothing.

### Fixes
- **Backups from your node end after two minutes when the storage stops responding,** and a node
  restarted mid-backup takes new commands right away. Update your node to get it. `node`
- **"Default storage" on a backup schedule is saved again;** it used to keep the old storage.

## 2026.10.08.6

### Features
- Nothing.

### Breaking
- **Restoring a backup now waits for a running server move to finish,** and a second restore of
  the same server is refused while the first runs. Nothing to do on your side.

### Security
- Nothing.

### Fixes
- **Backup restores on your node are sturdier:** a download that stops sending ends instead of
  hanging. Update your node to get it. `node`

## 2026.10.08.4

### Features
- Nothing.

### Breaking
- **Moving a server to one of your nodes now checks that node's server limit,** just like creating
  a server there. If the node is full, stop or delete a server there first. Nothing to update.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.10.07.2

### Features
- Nothing.

### Breaking
- **Only you, as the server's owner, can link it to a proxy now.** People you invited can still
  unlink it. Nothing to do on your side.

### Security
- **Someone you invited could have used a proxy link to give themselves more rights** on your
  server than you granted. Fixed on our side.

### Fixes
- Nothing.

## 2026.10.06.9

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **If you use the Beam app on Linux, update it to 0.9.11.** A page shown inside the panel could
  use the app's file functions with your session.

### Fixes
- Nothing.

## 2026.10.06.8

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A file move in Beam or SFTP can no longer be used to overwrite your node's server settings,**
  and opening a named pipe no longer hangs a download. On your own node, update the node agent. `node`
- **Removing someone's access to a proxy now also ends their Beam access to the servers behind it.**
  This needs nothing from you.

### Fixes
- Nothing.

## 2026.10.06.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Installing Forge or NeoForge runs with the same network limits as your server,** and a
  file planted in your server can no longer stall a backup. On your own node, update the
  node agent. `node`

### Fixes
- Nothing.

## 2026.10.06.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **The node agent checks more of what it is asked to do,** so a file planted in your server
  or a malformed command cannot stall it or reach beyond your server's folder. On your own
  node, update the node agent. `node`

### Fixes
- Nothing.

## 2026.10.05.8

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A member of your server can no longer change their own access.** Doing so removed the
  restrictions you had set on them. Fixed on our side; nothing to do.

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
- **Deleting a sub-server that is not running no longer kills your running server.** Players
  were dropped and the world lost everything since its last save. On your own node, update
  the node agent. `node`

## 2026.10.05.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Changing a server's resources no longer starts it if it was stopped after a move.** On your
  own node, update the node agent. `node`

### Fixes
- **A resource change no longer saves a generic start command for your server.** A Forge or
  NeoForge server later rebuilt from it crash-looped. `node`

## 2026.10.05.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Your two-factor secret is now stored encrypted on our side.** Nothing changes for you, and
  your authenticator app keeps working.

### Fixes
- Nothing.

## 2026.10.05.2

### Features
- Nothing.

### Breaking
- **Moving a server onto your own node needs that node updated to 2026.10.05.2.** Older nodes
  are refused before the server is stopped. `node`

### Security
- **A moved server runs with the settings shown in the panel,** not with whatever the old node
  had saved for it. `node`

### Fixes
- Nothing.

## 2026.10.05

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Copying a folder in the file browser can no longer reach files outside the destination.** On
  your own node, update the node agent. `node`

### Fixes
- **Folders and files you create in the file browser are writable by your server,** which could
  not use them before. `node`
- **Forge, NeoForge and Technic installs work again.** `node`

## 2026.10.04.12

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Plugins that load native libraries work again,** such as SQLite for WorldGuard or CoreProtect.
  Save the server's settings once to apply it; on your own node, update the node agent. `node`

## 2026.10.04.11

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **The file browser scrolls again.** A folder taller than the window was cut off with no way to
  reach the files below; nothing to update on your side.

## 2026.10.04.10

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **An uploaded server no longer fails every start with "AccessDeniedException".** The installed
  files are now handed to the server. On your own node, update the node agent. `node`

## 2026.10.04.9

### Features
- **Uploading a server now asks for its server software and version,** prefilled from your
  archive, and installs it over your files; worlds, plugins and configs stay. `node`

### Breaking
- **On your own node this needs the node agent updated.** Until then the panel refuses the
  install with a message; keeping your upload's own jar still works.

### Security
- Nothing.

### Fixes
- **An uploaded server that never started now starts.** A Paper upload keeps its jar under
  versions/, so nothing could be launched; choose Paper and its version and it runs.

## 2026.10.04.8

### Features
- Nothing.

### Breaking
- **Moving a server between your nodes needs both nodes updated.** An older node is refused with
  a message instead of stopping the server first. Update the node agent on both machines.

### Security
- Nothing.

### Fixes
- **Moving a server between your nodes works again.** Moves failed after the server had been
  stopped; it now arrives, and nothing is left behind on the old node.

## 2026.10.04.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A file upload or save that did not reach your server is no longer shown as successful.** For
  example when the server's disk limit is full, you now see the error. Nothing to update on your side.

## 2026.10.04.6

### Features
- Nothing.

### Breaking
- **Saving a file in the panel's editor is limited to 40 MB.** Upload bigger files instead.

### Security
- Nothing.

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
- **A mistyped password when creating an API or SSH key no longer signs you out.** You see the
  error and can try again.

## 2026.10.04.4

### Features
- **You get a mail when your account's address or password changes.** It goes to your previous
  address, so you hear about a change you did not make.

### Breaking
- **With two-factor authentication on, changing your email or password asks for a code.**

### Security
- Nothing.

### Fixes
- **A wrong password or code in your profile settings no longer signs you out.** You see the error.

## 2026.10.04.3

### Features
- **Sign out everywhere.** Your profile's Security tab can end every other session of your
  account. Turning two-factor authentication on or off does the same.

### Breaking
- Nothing.

### Security
- **Two-factor sign-in is harder to attack.** Wrong codes are now limited per account, and a
  backup code works exactly once. Nothing to update on your side.

### Fixes
- Nothing.

## 2026.10.04.2

### Features
- Nothing.

### Breaking
- **Your own backup bucket must be reachable at a public address.** A bucket on a private network
  address, such as MinIO on your LAN, is refused; use your provider's public endpoint.

### Security
- **Connecting your own backup bucket can no longer be used to reach our internal network.** This
  was a fix on our side.

### Fixes
- Nothing.

## 2026.10.04

### Features
- Nothing.

### Breaking
- **Keep the TXT record on your own domains published.** We now check it daily, and a domain
  without it for 7 days loses its routes. The panel shows the record and warns when it is missing.

### Security
- **A domain you buy can no longer stay routed to its previous holder on our gateway.** This was
  a fix on our side.

### Fixes
- Nothing.

## 2026.10.03.9

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A payment made while your account was being checked is no longer missed.** It could end
  in a suspension despite the payment. Nothing to update on your side.
- **A suspended account can no longer create servers, addresses or nodes.** Settling the
  payment lifts this along with the suspension.

## 2026.10.03.8

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Beam 0.9.10 hardens the desktop app.** Its window only lets the app's own page use it,
  grants no camera or microphone access, and stores your sign-in encrypted. Update Beam.

### Fixes
- **A slow download no longer freezes your console, file list and tabs.** BYON nodes need
  the update. `node`

## 2026.10.03.7

### Features
- Nothing.

### Breaking
- **BYON: a node older than 2026.10.03.6 can no longer reach our servers.** Update your node
  if you have not yet.

### Security
- **Your node's access to our Redis is narrowed further.** Nothing to do beyond the update.

### Fixes
- Nothing.

## 2026.10.03.6

### Features
- Nothing.

### Breaking
- **BYON: update your node.** The next release needs this node version to find our
  servers. `node`

### Security
- **Your node stops listing keys on our Redis.** The next release takes the ability away;
  this one makes the node independent of it. `node`

### Fixes
- **A stopped server now shows its disk usage,** and a server held for a full disk is
  released once space is freed. `node`

## 2026.10.03.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Credentials on a customer's machine or inside a game server could reveal other
  customers' link tokens.** Fixed on our side; nothing to update or redeploy.

### Fixes
- Nothing.

## 2026.10.03

### Features
- Nothing.

### Breaking
- **Proving a custom domain is yours now takes a TXT record.** The panel shows it when you add
  the route; the CNAME still brings your players. Verified domains stay verified.

### Security
- **Another account could hold your domain on our gateway** if it pointed at us before you
  added it. That needs your TXT record now. This was a fix on our side.

### Fixes
- Nothing.

## 2026.10.02.6

### Features
- Nothing.

### Breaking
- **Game servers can no longer reach private networks or the cloud metadata service;** the
  internet stays open. A server's runtime is one of the offered Java versions. `node`

### Security
- **Game servers run with fewer privileges and limits on processes and scratch space.**
  BYON nodes need the update. `node`

### Fixes
- Nothing.

## 2026.10.02.5

### Features
- Nothing.

### Breaking
- **Rotating a tab's share link also moves the tab to a new address.**

### Security
- **A tab's page could crash a node agent or cut everyone on a node off with oversized
  messages.** BYON nodes need the update. `node`
- **Rotating a share link now shuts out everyone who had the old one.** Fixed on our side;
  nothing to do.

### Fixes
- Nothing.

## 2026.10.02.4

### Features
- Nothing.

### Breaking
- **A server is now stopped when its setup begins,** not only at the end. BYON nodes need the
  update. `node`

### Security
- **Installs no longer follow links planted inside a server,** and unpacking stops before the
  disk fills. BYON nodes need the update. `node`

### Fixes
- Nothing.

## 2026.10.02.3

### Features
- Nothing.

### Breaking
- **Saving or uploading into a linked folder inside a server is refused;** reading still works.
  BYON nodes need the update. `node`

### Security
- **A plugin could make the node overwrite its own files through a link.** Fixed; BYON nodes
  need the update. `node`
- **Removing someone's access now also ends their open Beam session.** BYON nodes need the
  update. `node`

### Fixes
- Nothing.

## 2026.10.02

### Features
- Nothing.

### Breaking
- **A backup job's sub-server cannot be changed once it has backups;** create a new job instead.

### Security
- **A file in a server's folder could freeze backups on a node.** Fixed; BYON nodes need the
  update. `node`

### Fixes
- **Restoring a backup after changing its job's sub-server could replace the wrong folder.**
  A restore now goes where the backup was taken. Fixed on our side; nothing to do.
- **A failed restore no longer leaves your server stopped,** and a stopped server stays stopped
  after a restore. BYON nodes need the update. `node`

## 2026.10.01.9

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Another customer's node could change the port shown for your server or make your node
  look offline.** Fixed on our side; nothing to do.

### Fixes
- **Large downloads from the file manager could arrive corrupted on a slow connection.** They now
  arrive whole, or fail visibly. Fixed on our side; nothing to do.

## 2026.10.01.8

### Features
- Nothing.

### Breaking
- **You will need to sign in once more after this update.**

### Security
- **A page shown in a server's custom tab could tamper with the panel session** of people
  viewing it. The session cookie can no longer be set from those pages.

### Fixes
- Nothing.

## 2026.10.01.7

### Features
- Nothing.

### Breaking
- **A backup job runs once at a time.** Triggering it while it runs is refused instead of
  starting a second copy.

### Security
- **Resetting your password by mail now revokes your API keys,** so a key someone else made
  while they had your account stops working.
- **Console and backup actions taken with an API key now appear in your server's audit log.**

### Fixes
- Nothing.

## 2026.10.01.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Password reset links now work exactly once,** and email verification links expire after
  seven days.

### Fixes
- **Adding someone to a ticket again no longer sends them another notification.**

## 2026.10.01.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Live updates about your modpacks now go to you only.** Other accounts used to receive
  their ids and when they changed.

### Fixes
- Nothing.

## 2026.10.01.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A member you let add members can no longer pass access on to your child servers,** or
  replace another member's access unless you also let them remove members.
- **Changing your email address now cancels any password-reset link** still waiting in the
  old mailbox.

### Fixes
- Nothing.

## 2026.10.01.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Someone whose access to a server is removed stops seeing its console and stats** within
  five minutes, and a live-stream link no longer opens anything else.
- **A node can no longer write statistics for servers it does not host.**

### Fixes
- **Console commands to a stopped server are refused** instead of running on its next start.
- **The console no longer drops lines when it reconnects.**

## 2026.10.01.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Uploads to a stopped server now count against its disk limit.** A stopped server used
  to accept any amount and could fill your node. `node`

### Fixes
- **A server moved to another node keeps its disk limit.** `node`
- **The storage-limit message on uploads is in English.**

## 2026.10.01

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Changing a server's resources no longer starts it when it was stopped.** `node`
- **Deleting a server while it installs no longer leaves it running on your node.** `node`
- **Start, stop and kill now wait while a server is being installed or restored,** instead
  of being undone by it, and a stop can no longer be reversed a few seconds later.

## 2026.09.30.5

### Features
- **Installing a server from the library now works on your node.** `node`

### Breaking
- Nothing.

### Security
- **Update your node.** A member with settings rights on one of your servers could have
  a file from anywhere on your node copied into that server. It is closed on our side,
  and the updated node refuses it on its own as well. `node`

### Fixes
- Nothing.

## 2026.09.30.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A server holds up to 25 scheduled tasks, repeating at most once a minute,** so one
  server's schedule can no longer delay anyone else's. Nothing for you to update.

## 2026.09.30.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A scheduled restart no longer starts a server you stopped on purpose.** The run is shown
  as "skipped" instead. Nothing for you to update.
- **Schedules always run in UTC,** as the panel says. Nothing for you to update.

## 2026.09.30.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Installing a modpack, an upload or a backup stays inside your server's own
  directory,** finishing today's file-access hardening. Update your node to get it. `node`

### Fixes
- Nothing.

## 2026.09.30

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A server can no longer reach files outside its own directory,** through the
  panel file manager, SFTP, the Beam app or a backup. Update your node to get it. `node`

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
- **Panel dialogs work from the keyboard and a screen reader.** Focus stays in the open
  dialog, and Escape closes any dialog a click beside it already closed. Nothing for you to
  update.

## 2026.09.29.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **A new email address has to be confirmed.** When you change it in your profile we now
  send a link to the new address, and you confirm it before your next sign-in. An address
  already used by another account is refused. Nothing for you to update.

### Fixes
- Nothing.

## 2026.09.29.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Notifications about a deleted server or ticket now disappear with it.** They used to
  stay in your inbox pointing at something that was gone. This was fixed on our side;
  there is nothing for you to update.

## 2026.09.28.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Removing someone's file access now takes effect at once.** It used to apply to new
  file-manager connections only, so someone you had just removed could keep working for
  up to half an hour. The same now applies the moment an account is suspended. Update
  your node to get it.

### Fixes
- Nothing.

## 2026.09.28.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Update your node.** A file-transfer ticket said what the holder was allowed to do,
  and on your own machine that part of the ticket could be edited. Someone you had given
  read-only access to your files could have given themselves write and delete. Updating
  the node closes it; nothing else you run is affected.

### Fixes
- Nothing.

## 2026.09.24.7

### Features
- Nothing.

### Breaking
- Revoking a node enroll token that is not yours, or no longer exists, now comes back as an
  error instead of reporting success. Nothing to update on your machine.

### Security
- Nothing.

### Fixes
- A backup schedule pointing at storage it cannot use is refused when you save it, instead
  of being accepted and then failing every time it runs. Nothing to update on your machine.

## 2026.09.24.5

### Features
- Nothing.

### Breaking
- If you drive RCON or player actions through the API, a refused command now comes back
  with an error status instead of 200. The reason is in the same field as before. Nothing
  to update on your machine.

### Security
- Backups are now on the record: whoever triggers, restores or deletes one shows up in
  that server's activity log. Restoring replaces your world, so it belongs there. Nothing
  to update on your machine.

### Fixes
- A sub-server you had just created could be refused with "no sub-server named ..." for a
  few minutes. Nothing to update on your machine.

## 2026.09.24.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- A custom tab now names the site it is showing, in a line above the page. Anyone you give
  "Server admin" to can point a tab anywhere, and until now the page filled your panel
  with nothing saying where it came from. Nothing to update on your machine.

### Fixes
- Nothing.

## 2026.09.24.3

### Features
- Nothing.

### Breaking
- If a script of yours creates addresses by sending a plain hostname, that shortcut is
  gone. Pick a name from the list instead, or bring your own domain and prove it with the
  TXT record your panel shows you. Nothing to update on your machine.

### Security
- Anyone you give access to a server is now recorded in that server's activity log when
  they change files, run commands, or edit backups, schedules, addresses or tabs. Before
  this, only power actions and invitations were listed. Nothing to update on your machine.

### Fixes
- Nothing.

## 2026.09.24.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **The record of an account removal is actually written now.** Yesterday's change wrote a
  row the database refused. Nothing to change on your side.

### Fixes
- Nothing.

## 2026.09.24

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Removing an account now leaves a record of which account it was and who removed it.**
  Nothing to change on your side.

### Fixes
- Nothing.

## 2026.09.21.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Platform staff now have to re-enter their own password** before setting your password,
  removing your second factor or changing your address. Nothing to change on your side.

### Fixes
- Nothing.

## 2026.09.21.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Your two-factor code now works exactly once.** A code someone else saw or intercepted
  could be used again for about a minute and a half. Nothing to change on your side.

### Fixes
- Nothing.

## 2026.09.21.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **If your platform is set to beam-only file access, SFTP is now genuinely off.** It was
  refusing to show you credentials while still accepting logins. `node`

### Fixes
- Nothing.

## 2026.09.21.3

### Features
- Nothing.

### Breaking
- **A scheduled task now needs the matching right.** Somebody you let manage the schedule can
  no longer restart your server or send it commands unless you gave them those rights as
  well. Nothing to change on your side.

### Security
- **Your server can only be attached to a proxy on your own account.** A link across two
  accounts let the other account's proxy reach your server directly. Nothing to change on
  your side.

### Fixes
- **When a server fails to install, you are now told why.** It used to go quiet and look like
  a server that was simply switched off. `node`
- **The member list shows what each person can really do** instead of reporting everyone as
  having no permissions at all.

## 2026.09.21.2

### Features
- Nothing.

### Breaking
- **If you invite people to a server through the API, the invite must now say what they may
  do.** An invite that said nothing used to hand over almost everything.

### Security
- **A page you publish from a tab no longer reveals your server's internal name** or whether
  it is currently running.

### Fixes
- **The limit on sub-servers applies when you copy one,** not only when you create one, and it
  is no longer skipped while the server is stopped.
- **An upload that contains no file now says so** instead of reporting success.

## 2026.09.21

### Features
- **Support is told the moment you open a ticket,** and writing on a ticket that was already
  closed opens it again instead of leaving your message sitting on a closed thread.

### Breaking
- Nothing.

### Security
- **An account suspended for non-payment stays stopped.** Reinstalling used to bring a
  server back up while the account was cut off.

### Fixes
- **Your subscription details and the billing switches load again.** The panel could not
  reach the store for either, so the page said the store was unreachable and the switches
  for traffic and backup billing could only fail.
- **Someone who answers your ticket now hears your next reply.** Answers used to reach only
  the people on the ticket from the start, so a follow-up could go unnoticed.

## 2026.09.20.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **The address of the machine behind your server is no longer shown to everyone you invite.**
  You still see it for your own machine and wherever you need it to connect.

### Fixes
- **The SFTP line above the upload box no longer loads forever.** It says the host, or that
  SFTP is switched off here.

## 2026.09.20.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Deleting a backup schedule or a server now really deletes its backup files.** They used
  to stay in storage after the panel stopped listing them.

## 2026.09.20

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A modpack you built in the panel can now be installed on your machine.** Update your
  node; before, the install ended with the download being refused. `node`

## 2026.09.19.4

### Features
- **Install Technic Platform modpacks** when you set up a server. Update your node to use
  it; until then the panel says your node is too old. `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Forge 1.12 to 1.16 servers now start** after you update your node; before, the setup
  ended with "no runnable server found". `node`

## 2026.09.19.3

### Features
- **Reset and re-admit your own machine** under My infrastructure, instead of removing
  and adding it. Update the node: it now logs the key fingerprint you enter there. `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A suspended machine now receives the stop before its tunnel is closed,** so its
  servers actually stop instead of running on.
- **Your deploy file remembers whether it is for Linux or Windows,** and says so in its
  header.

## 2026.09.19.2

### Features
- **Add the other product to the subscription you have.** Holding one of bring-your-own-node
  and route-only, add the other in your store account, charged pro rata. Neither is sold twice.

### Breaking
- Nothing.

### Security
- **Removing a machine disconnects it from our network at once.** Before, it stayed
  connected until you switched it off yourself.

### Fixes
- **A trial or grant running out no longer suspends a subscription you pay for,** and a
  failed payment retry no longer restarts the grace period.
- **A maintenance window on our side no longer takes your link offline.**
- **Your route-only file now allows every server that link routes to,** where before a
  second server on another machine was refused with nothing shown.
- **If a product ends, you still see what you hold under it and can remove it.** Revoking a
  link now says that its addresses go with it; rolling a key says to redeploy within 24 hours.

## 2026.09.19

### Features
- **The route-only kit is one container, with no VPN.** Your link talks to us over HTTPS
  with its key and holds nothing that opens your network or ours. It needs no extra privileges.

### Breaking
- **Redeploy your route-only link with the new file.** The old two-container kit (warp and
  link) no longer connects. Download the file under Protected Addresses; your key stays.

### Security
- **Revoking a link key cuts the link off within half a minute.** Only we can mark its
  tunnel valid now, and we stop once the key is revoked or a suspension takes effect.

### Fixes
- Nothing.

## 2026.09.16.4

### Features
- Nothing.

### Breaking
- **Solder and Technic launcher support are gone.** Solder Keys and Solder Clients have left
  your account menu. Modrinth modpacks install exactly as before. Nothing on your side
  to update.

### Security
- Nothing.

### Fixes
- **My infrastructure no longer warns you about a missing link once your machines are
  set up.** The general example file runs no link and says so; it now gives way to a
  pointer at each machine's own file, which contains one. Nothing on your side to
  update.

## 2026.09.16.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Removing your machine together with its servers now takes their addresses with
  it.** Before, the address kept answering and sent players to a server that was gone.
  Nothing on your side to update.

## 2026.09.16.2

### Features
- **You can see whether your link is connected,** for a protected address and for your
  own machine. A machine that is online while its link is not cannot be joined, and the
  panel now says so and what to do about it.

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
- **Update your node when What's New says it is behind.** It carries a fix for an
  advisory in the library it serves its own connections with. `node`

### Fixes
- **If you added your own machine since 12 September, take its file again and redeploy
  it.** The file was missing the link, so nobody could join your servers.
- **If your server runs on another machine than the tunnel,** the file now allows that
  address by itself when all your addresses point at it.

## 2026.09.14.2

### Features
- **Backups of your servers can reach about 600 GiB, within your backup storage allowance.**
  BYON: update your node to get it; it also stops staging the archive to disk. `node`

### Breaking
- **BYON: update your node to keep backups working.** An older node's backups and restores
  now fail with "this node must be updated"; your servers keep running meanwhile. `node`

### Security
- Nothing.

### Fixes
- **Large backups on slow connections no longer fail on an expired upload link, or when the
  upload runs past six hours.** BYON: after updating your node. `node`

## 2026.09.13

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Staff tools no longer reach the servers on your own machine.** Opening or changing them,
  or rolling your node keys, now needs your invite; nothing to update on your side.

### Fixes
- **Only you can transfer your servers.** People you invite with settings rights could move
  them to another machine; nothing to update on your side.

## 2026.09.12.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **People you invite now see exactly the servers they can open.** Account-wide invites
  and proxy access were missing from their list; nothing to update on your side.

## 2026.09.12

### Features
- **Stopping or updating your link no longer kicks anyone.** It keeps the players
  already on your servers until the last one leaves, takes no new ones meanwhile, and
  only then shuts down.
- **BYON on Docker Desktop now gets the link beside the node,** like every other
  machine. Choose "Update this machine" and redeploy to move to it. `node`

### Breaking
- **BYON: redeploy the current file before you update your node.** The node no longer
  starts the link itself, so a machine updated without it keeps running and nobody can
  reach your servers. `node`
- **Add one line to your deploy file before you update your link,** or it will not
  start: `LINK_DRAIN_TIMEOUT: "6h"` in the link's environment. Redeploying the current
  file from the panel does it for you.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.11.2

### Features
- **BYON: the Link now runs beside your node.** New machines get it; for an existing
  one choose "Update this machine" and redeploy (players reconnect once). `node`
- **Route-only: your link can start while our API is unreachable** after you
  redeploy with the current file; nothing is required.

### Breaking
- Nothing. A machine you do not update keeps working as before.

### Security
- **BYON: your node now logs in with a key that never leaves your machine.** It is
  registered automatically the first time the updated node connects. `node`

### Fixes
- **BYON: a deploy file from the panel could leave your node unable to reach us.** If a
  machine never came online after you deployed one, deploy the current file.

## 2026.09.10

### Features
- **Your servers are now shielded from each other.** A server accepts its proxy
  and the platform's own management traffic, and refuses connections from any
  other server - so one server being compromised no longer means the rest are
  reachable from it.

### Breaking
- Nothing. Proxy networks are unaffected: BungeeCord and Velocity route
  everything through the proxy, and plugins that share a database or Redis keep
  working. Machines you host yourself are left exactly as they were.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.09.9

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Signing in inside the Beam app no longer sends you straight back to the
  sign-in form.** Nothing to update on your side - the fix is in the panel the
  app shows you.
- **A Beam file operation that cannot start now tells you why**, instead of
  saying "not logged in" while you are signed in. It also tries again by itself
  rather than staying stuck until you restart the app.
- **The Beam app no longer offers you a download of itself** on a server's
  Files page.

## 2026.09.09.7

### Features
- **A running backup shows how much it has archived so far**, updated every few
  seconds while it works. `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Backups taken while your server is running are consistent again.** The
  server is asked to pause and flush its world before the files are read, and to
  resume afterwards. Until now a backup held only what happened to be on disk at
  that moment, so restoring one could put players back where they last saved
  rather than where they were. `node`
- **The backups page no longer flickers while a backup runs**, and a failed
  backup now shows its reason in full instead of hiding it in a tooltip.

## 2026.09.09.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Restarting your node no longer disconnects the players on it.** Until now a
  restart rebuilt the tunnel component alongside it every time, which took
  everyone off your servers for 10 to 30 seconds and interrupted any file
  transfer in progress. It is now left alone unless it actually needs replacing.
  `node`

## 2026.09.09.5

### Features
- **Your node's region and tags now always come from your node.** What you set
  in `NODE_REGION` and `NODE_TAGS` on your own machine is what we use, and
  nothing on our side can override it any more. Nothing for you to change or
  update.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.09.4

### Features
- **A node of yours that gets locked out is now put back from our side, in about
  a minute.** We used to send you a one-time token to paste into your node's
  configuration and restart it. Your node now keeps trying on its own and we let
  it back in - nothing changes on your machine.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.09.3

### Features
- **Support is where you expect it.** When we have the ticket system running,
  the Support entry now always appears in the menu. It could previously be
  missing while tickets were fully working, and the only way in was a link from
  a notification.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.09.2

### Features
- **Servers running on your own machine are no longer listed in our operator
  screens.** They were only ever visible to our own staff, and now they are not
  sent there at all. Nothing changes about how you run them, and inviting us to
  a server still works if you want help with one.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.09

### Features
- **Confirmation and password-reset emails look different.** They now arrive as
  a formatted message with a button, and still carry a plain-text copy for
  readers and clients that prefer one. Nothing changes about what the links do.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.08.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- **Your own hardware is yours.** A node you brought yourself can no longer be
  chosen as the destination for somebody else's server, and it is no longer
  offered as one.

### Fixes
- **A node that could not reconnect stays fixable.** In rare cases a node ended
  up holding a different credential than we did and was refused on every
  attempt. That is fixed on our side; if your node has been offline and
  reconnecting in a loop, tell us and we will re-pair it.

## 2026.09.07.14

### Features
- **Import a backup into a server.** Under Setup, choose Backup and upload an
  archive you downloaded from your backups. Archives made from 2026.09.07
  onwards also bring back your loader, versions and mod list; older ones restore
  the files and leave those to you. BYON: update your node before using this.
  `node`

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.07.11

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Restoring a backup now puts your mod list back as well.** Previously only
  the files were rolled back, so the Mods tab could show a mod that was no
  longer installed, or miss one that was running. Backups made from now on carry
  the list; older ones do not, and restoring one leaves your list as it is.
  `node`

## 2026.09.07.10

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Backups that failed to upload now go through.** If your server backups were
  failing with a storage error, the target was reachable all along and the
  upload was refused before it started. Nothing on your side to change, and no
  archive was lost - the runs that failed simply never wrote one.

## 2026.09.07.8

### Features
- **Your modpacks now live at your own Solder address.** Pick a handle under
  Account, Solder Keys and the page shows the URL to enter on your Technic
  profile. Only your packs are listed there, and your pack names only have to be
  unique to you: somebody else having a `skyfactory` no longer stops you.

### Breaking
- **If you already linked a Solder using the shared address, enter your own URL
  on the Technic Platform again.** The old shared address no longer serves
  packs; opening it tells you where yours is.
- **The handle is chosen once and cannot be changed later.** Technic stores it
  inside every linked modpack, so a change would stop installed copies from
  updating.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.07.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Solder Keys and Solder Clients are now in the account menu**, under your
  name at the top right. They were reachable only by typing the address.

## 2026.09.07.6

### Features
- **You can link your modpacks to the Technic Platform.** Copy the API key from
  your Technic profile under Edit Profile, Solder Configuration, add it under
  Account, Solder Keys, then enter the Solder URL on Technic and click Link
  Solder. The URL is your panel address followed by `/solder/api/`.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.07.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Linking a modpack to the Technic Platform could fail with "invalid Solder
  URL" even when everything was set up correctly.** The address worked only with
  a trailing slash, and key verification was missing a field the platform may
  read. Both are fixed; if you entered the URL before and it was refused, try it
  again.

## 2026.09.07.4

### Features
- Nothing.

### Breaking
- **Included backup storage now comes with your node, not with your route-only
  location.** A route-only location carries traffic to a server you run
  yourself, so it never had anything of yours to back up here. If you hold one
  of each, the storage included with your subscription is what your node
  includes rather than twice that. What you already have stored is untouched,
  and what you can book on top is unchanged.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.07.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Backups to a bucket you connected yourself are no longer refused for being
  over an allowance.** That allowance covers what we store for you, and once you
  point backups at your own storage it no longer applies. Nothing on your side
  needs changing.
- **The storage figure on your usage screen now matches what the backup guard
  actually enforces.** It could show you comfortably inside your allowance while
  a backup was being refused for exceeding it.

## 2026.09.07.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A refused backup now explains itself.** If your backup storage allowance is
  used up, or set to nothing at all, the message says which of the two it is and
  what to do about it. It used to read "0 / 0 GB used - delete old backups",
  which was neither.

## 2026.09.07

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **Your own backup storage could refuse every upload with a checksum error.**
  If you pointed backups at an S3-compatible bucket, some providers rejected the
  write with a "BadDigest" message even though the credentials and the bucket
  were right. Nothing on your side needs changing; try the storage test again.
- **The folder you set on your own backup storage was ignored.** Archives went
  to the top of the bucket instead, even though the panel showed the folder you
  typed. New archives now go where you asked; anything already written stays at
  the top of the bucket and is no longer listed.

## 2026.09.06.3

### Features
- You can now replace the key of a machine, or of a protected address, from the
  panel. Nothing else changes: the same address, the same servers, the same
  name. Edit that one line in your compose file and deploy again when it suits
  you - what you are running now keeps running until you do.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A compose file copied in the last few days names an image that does not
  exist.** The address changed and the snippet was one segment out, so a fresh
  deploy could not pull warp, link or the node agent. Copy the snippet again
  from the panel; nothing else about your setup is affected.

## 2026.09.06.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- **A server you created before the address change kept starting from the old
  address.** It worked only because a copy was still on your machine; once that
  copy was cleaned up the server would have refused to start. Restarting a
  server now moves it to the new address on its own. Nothing for you to
  edit. `node`

## 2026.09.06

### Features
- Nothing.

### Breaking
- **The images you pull have a new address.** Anything you copied earlier that
  says `ghcr.io/bartis-dev/dylaris-gateway-link` or `-warp` becomes
  `ghcr.io/dylaris-dev/gateway-link` and `ghcr.io/dylaris-dev/gateway-warp`.
  Edit that one line in your compose file and pull again. Fresh snippets from
  the panel already carry the new address.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.04.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The store link screens now say what linking actually moves. Connecting a
  different panel account brings the subscription across, not your servers,
  protected addresses or your own nodes, which stay with the account that
  created them. `panel`

## 2026.09.03.15

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- If your node goes offline while a backup is being restored, the panel now says
  the restore is paused and why, instead of showing it as still running. Nothing
  is lost: it picks up on its own once your node is back. Nothing for you to
  update - this is on our side.

## 2026.09.02.19

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.02.18

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing you need to do. Your machines are now tracked separately from ours, so
  taking your own node or router offline no longer registers as a fault on our
  side - and nothing about how yours are monitored or reachable has changed.

## 2026.09.02.17

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing you need to do. We now measure how many players stay connected when a
  routing server restarts, and how often the tunnel from your machine drops and
  comes back - so a problem on your route is something we can see rather than
  something you have to report.

## 2026.09.02.13

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Closing an account now also removes the machines you registered with it, so
  nothing of ours keeps talking to hardware that is no longer part of your
  account.

### Fixes
- Nothing.

## 2026.09.02.12

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Servers are no longer placed or moved onto hardware belonging to a different
  customer. If you run your own node, only your own servers can land on it.

### Fixes
- Nothing.

## 2026.09.02.11

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Two fixes to how tickets and the public demo server handle other people's
  data. Nothing you run is involved and no action is needed.

### Fixes
- Nothing.

## 2026.09.02.10

### Features
- Files you uploaded yourself now show up on the Content tab, where they can be
  matched against Modrinth. Matched ones become normal entries and get update
  checks like anything you installed from the panel.
- A file that cannot be matched says why, and can be deleted from there. This is
  how you clear the duplicate jars left behind by mod updates before this week:
  they are recognised as a second copy of something already installed.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The same check reported "nothing out of place" when it had failed to look at
  all. It now says so.

## 2026.09.02.9

### Features
- You can roll a mod or plugin back to an earlier build. We keep the three most
  recent builds your server actually ran, and going back replaces the file the
  same careful way an update does.
- An "Update all" button updates every installed mod in one run and tells you
  afterwards what was updated, what was already current and what did not work.
  There is a matching way back for the whole set.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.02.8

### Features
- The build list of a mod now shows which build your server actually has, and
  whether an install is still running or failed.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Updating a mod or plugin left the old file next to the new one, so your server
  loaded both builds of it. Updating now replaces the file. The old build is
  only removed once the new one has downloaded and been verified, so a failed
  update leaves your server running what it had. `node`
- A mod that failed to install was still listed as installed. It now says so,
  with the reason. `node`

## 2026.09.02.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The Content tab of a server said "No mods installed" when it had failed to
  load the list, and every mod in the search results looked uninstalled with
  it. It now says the list could not be loaded and offers to try again.

## 2026.09.02.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The panel for your own domains no longer disappears when it cannot load, and
  a TXT check that did not find the record is no longer shown in green. If we
  cannot look up the record you need to add, the page says so instead of
  leaving it out of the instruction.
- Opening a custom tab while a request failed said the tab had been deleted. It
  now says the tab could not be loaded and offers to try again.

## 2026.09.02.5

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The Content tab now scrolls in three separate panes, so the category list and
  the search results stay put while you scroll the other one. The players list
  behaves the same way.
- Custom tabs showed their page in a small frame instead of filling the tab.

## 2026.09.02.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The full description of a mod now shows the pictures, tables and links it is
  written with, instead of a block of raw markup, and there is a button that
  opens the mod's own page. Nothing to update on your side.

## 2026.09.02.3

### Features
- Nothing.

### Breaking
- People you invited to your servers now get the same file permissions over SFTP
  and in the desktop client that they already had in the panel. Somebody whose
  role allows editing but not deleting can no longer delete files through those
  two. Check your invites if you relied on the old behaviour. `node`

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.01.14

### Features
- Nothing.

### Breaking
- Holding more addresses or nodes than your plan includes now actually stops
  your service once the 72-hour notice has passed, route-only included. You get
  an email when the clock starts, and removing the excess before the deadline
  ends it. Nothing to update on your side.
- The same notice now applies per product. If one part of your plan ends while
  another continues, what the ended part covered is no longer left running
  indefinitely.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.01.10

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Machines that customers run could reach further into our coordination service
  than they needed to. Their access is now scoped to their own machine. Nothing
  suggests this was used, and nothing you run needs changing.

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
- Your data traffic is shown even in a month where you have transferred nothing,
  instead of the panel disappearing.
- If your access was given to you rather than bought, the traffic billing switch
  now says so instead of reporting a missing subscription. Nothing is charged
  and nothing is stopped in that case.

## 2026.09.01.8

### Features
- Your traffic is now shown as two separate panels, player traffic and data
  traffic, with a breakdown of how much came from your own node and how much
  from your protected addresses.
- The switch for being billed past your included traffic now sits next to those
  numbers, under My Infrastructure.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Adding your first machine failed with "Node limit reached (1)" even though you
  had none. It works now, and nothing you did caused it.
- Data traffic with no configured allowance was not shown at all. It is now.

## 2026.09.01.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Buying BYON or route-only after being given it by hand now simply starts your
  subscription, and it runs as a normal subscription from then on.
- Setting up a node from inside the Beam app has been withdrawn. Use the deploy
  snippet on My Infrastructure, which is unchanged.
- Beam's settings button stays where you put it when you resize the window.
  Dragging it to the right edge of a small window used to leave it in the middle
  of a large one.

## 2026.09.01.6

### Features
- You can remove one of your own machines now, which is what frees its slot when
  you want to set it up somewhere else. You are asked twice, and shown every
  server and world that would go with it.
- Setting up a bring-your-own node has a Windows (Docker Desktop) option, the
  same as protected addresses already did.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- At your machine limit the panel only offered to sell you another location,
  even when what you wanted was to move the machine you already have.
- The deploy snippet no longer takes over the whole page.

## 2026.09.01.5

### Features
- If one of your machines stops answering, you now see it on every page instead
  of having to open My Infrastructure. A short restart does not trigger it.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.09.01.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing that affects you: this release fixes an admin screen on our side.

## 2026.09.01.3

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Beam 0.9.5 could hang on a blank white window. Update to 0.9.6, which fixes
  it; nothing on your machines is affected.
- Beam felt slow to load a page after signing in. It was writing to disk far
  more often than it needed to.

## 2026.09.01.2

### Features
- Setting a node up on the computer you are sitting at has moved out of Beam's
  settings and onto My Infrastructure, beside your other machines.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Beam asked you to sign in again every time you opened it. It kept your session
  in memory only, so closing the app threw it away.
- Beam's settings button could disappear for the rest of a session, and it
  started in the bottom left corner underneath the sidebar. It now sits in the
  bottom right and comes back on its own.

## 2026.09.01

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- If you run more than one node on a single machine, they could manage each
  other's servers - one starting up would restart the other's, players and all.
  Each node now only touches what it created. Update your node to get this. `node`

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
- Beam's settings now list your panels, with Dylaris always at the top so it
  cannot be lost. Panels you add can be named, edited and removed, and saving
  under a name you already used replaces that entry.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.08.31.17

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Your own servers could be missing from your server list while they were running
  perfectly well. Nothing was wrong with the servers and none of them were lost;
  the list was hiding them. No action needed on your side.
- Beam no longer shows a button offering to download Beam.

## 2026.08.31.15

### Features
- The panel now shows your subscription: how much of your traffic and backup
  allowance is used, and whether going over bills you or stops you. Both
  switches can be turned on and off from there.
- Beam can hold several panels and switch between them without signing in again,
  and its own settings now open from a small button you can drag along the bottom
  of the window. Update the app to get it.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.08.31.12

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Signing in to the Beam desktop app no longer sends you back to the login
  screen. Update the app to get the fix.
- When Beam cannot reach the panel it now keeps retrying and comes back on its
  own, and its settings are reachable from that screen.

## 2026.08.31.9

### Features
- The Beam desktop app can now be downloaded straight from the navigation bar,
  instead of only from a server's Files page.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A node that had lost contact could keep re-registering instead of reconnecting,
  and stayed offline while doing so. Fixed on our side; nothing to update on
  yours.
- The panel no longer squeezes itself below a usable width on a narrow window.

## 2026.08.31.8

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Navigation entries could disappear into the "More" menu at window sizes where
  they fit, and only a page reload brought them back. Nothing to update on your
  side.

## 2026.08.31.7

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- After yesterday's privilege change, a server that crashed could be restarted
  into the same failure and stay down instead of recovering on its own. It now
  recovers automatically. `node`

## 2026.08.31.6

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Your server now runs with fewer privileges inside its container. Plugins and
  mods still work exactly as before; they can simply no longer reach anything
  outside your own server files.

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
- Opening a single server, modpack or ticket showed "not found". Every one of
  those pages works again; nothing on your side needed changing.

## 2026.08.31.4

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The Beam desktop app refused every save and upload. It works again; update the
  app is not needed, the fix is on our side.

## 2026.08.31.2

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The panel was briefly unreachable after yesterday's release, showing a
  placeholder page instead. It is back; nothing on your side needed changing.
- Custom tabs such as a map viewer would not open from the panel. They load
  again.

## 2026.08.31

### Features
- Nothing.

### Breaking
- Backups we hold for you are now kept for one week after a suspension instead
  of three months. During that week you can still see and download them, and
  your server files are untouched. Backups in a bucket you connected yourself
  are never deleted by us, at any point.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.08.30.5

### Features
- Backups now come with 50 GB of storage per subscription, and metered storage is
  there if you need more: off until you turn it on, stopping at a ceiling shown
  before you agree, and we tell you if that ceiling ever changes.
- Your panel shows this month's traffic under My infrastructure, one bar per
  allowance, and your account page shows how much more you may book on each.
  Player traffic and file transfers are separate, and you are warned at 80% and 90%.
- You can connect an S3 bucket of your own for backups, under Account, Backup
  storage. What lands there is not counted against your allowance and never
  billed, and we never delete from it - not on suspension, not ever.
- Changing your Java version or JVM flags no longer reinstalls the server. Your
  files stay exactly as they are and the change applies straight away.
- Setting up a server remembers which modpack you installed and puts it back when
  you edit it. Changing a version or a modpack asks what to clear first and ticks
  the usual answers for you; your world is never on that list.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A domain you add while setting a server up now appears straight away. It used
  to look like the name was already taken until you reloaded the page.
- The menu bar no longer loses entries when the window is made narrower, and its
  overflow menu opens properly.

## 2026.08.30.4

### Features
- Nothing.

### Breaking
- If you have agreed to be billed for extra traffic, there is now a ceiling on
  how much may be bought in a region. Past it your servers stop rather than
  keep billing. Nothing changes until your provider sets one, and nothing on
  your side needs updating.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.08.30

### Features
- Nothing.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- On "My infrastructure", the compose file you copy now gets a column wide
  enough to show its longest line, and the two columns stack instead of
  shrinking when your window is narrow. Nothing for you to update.

## 2026.08.29.14

### Features
- Nothing.

### Breaking
- Traffic through a protected address now counts against your included traffic.
  It was not being counted at all, so your usage figure will start moving where
  it previously stayed flat. Nothing on your side changes and there is nothing
  for you to update.

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.08.29.11

### Features
- Nothing.

### Breaking
- Your link now reaches us over the internet only, never through the tunnel it
  uses for everything else. It was doing both, and the tunnel route made your
  players share one connection with your own uploads and drop whenever that
  connection restarted.
- If you run your own node, this now holds no matter how it is configured. The
  setting that used to decide it is on your machine, so it no longer gets a
  vote. `node`

### Security
- Nothing.

### Fixes
- Nothing.

## 2026.08.29.10

### Features
- The file you run on your machine is now shown permanently next to the form,
  for both your own node and your protected addresses. You no longer have to
  open a fold-out to get it back when you rebuild the machine.
- When you pick an address, the panel now says what the region choice decides
  for your players, and that you can point a domain you own at us instead.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- A protected address could disappear after maintenance on our side and never
  come back. Addresses are now stored durably and restored on their own; you do
  not need to create them again.
- Revoking a link kit now reliably removes the addresses that ran through it.

## 2026.08.29.6

### Features
- Your protected addresses can be edited. Change the local address or port in
  place instead of deleting the address and creating it again.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Changing an address you already have no longer counts against your address
  allowance. Fixed on our side.

## 2026.08.29.5

### Features
- Your machine now reaches our edges directly instead of through the tunnel.
  Your players no longer share that tunnel with your own uploads, and they are
  no longer dropped when it restarts. Copy your deploy file from the panel again
  to get it. `node`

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
- A tunnel that cannot be set up now says so instead of retrying quietly. If
  your warp log repeated "no leader endpoint", that was this. Fixed on our side.

## 2026.08.29.2

### Features
- Your deploy file now marks every setting as "keep" or "EDIT", and says how to
  create and start it.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- Creating an address could fail with "You have used all -1 addresses" even on a
  plan that allows them. Fixed on our side; try again.

## 2026.08.29

### Features
- The deploy file for a BYON node or a route-only link now comes with the steps
  to create and start it, for Linux and for Windows.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- The deploy file could carry the wrong address for our API, so the tunnel never
  came up. Copy it from the panel again if yours did not connect. Fixed on our
  side.

## 2026.08.28

### Features
- Your node now reports which build it is running, so the panel can tell you
  when an update is waiting. `node`
- Updates are announced on our Discord. Pick the **BYON** or **Route-Only**
  role under Channels & Roles, or ignore it - the panel tells you the same.

### Breaking
- Nothing.

### Security
- Nothing.

### Fixes
- If your node goes offline mid-install, the panel now says so instead of
  showing a spinner. Nothing is lost; it resumes when the node reconnects.
  `node`
- Node allowances now count correctly. Two kinds of pending node identity were
  counted separately, so an account could exceed its plan and then be warned
  for it. Fixed on our side.
- An address allowance of zero now means zero. It was read as "no setting" and
  fell back to unlimited. Addresses on your own domain stay unlimited and
  uncounted. Fixed on our side.
