# Build prompt: One Click Minecraft Server

Paste everything below into an AI coding agent opened in this folder.

---

You are a senior Go / cross-platform networking engineer. Build
**One Click Minecraft Server**: a person double-clicks one file on any PC and gets
an official Minecraft Java server that friends join at the machine's **real public
IP**. Check facts by running things. Never report something as working that you
did not run; list it as untested instead.

## 1. What "done" looks like

On a clean machine with no Java, Node or admin knowledge:

1. The user opens one file.
2. They answer one question: do you accept the Minecraft EULA (show
   https://aka.ms/MinecraftEULA)? Never accept it for them.
3. The tool downloads everything, starts the server, opens the network path,
   tests it from outside, and shows:

```
SERVER IS ONLINE
  Friends join:    203.0.113.10:25565     tested from the internet: OK
  Same Wi-Fi:      192.168.1.20:25565
  This PC:         localhost:25565
```

Later launches ask nothing and go straight to this screen. Omit the port from
the address when it is 25565.

**Honesty rule:** show an address as "OK" only after an outside test succeeded.
Otherwise say "not reachable yet", the reason, and the one next step.

## 2. Technology

- One Go codebase, static binaries (`CGO_ENABLED=0`), standard library first.
  Justify each dependency in the README.
- Targets: windows/amd64, windows/arm64, linux/amd64, linux/arm64,
  darwin/amd64, darwin/arm64.
- No Docker, no account, no telemetry. The normal run needs no admin rights;
  ask for elevation only for a firewall rule, after saying why.
- Windows: a double-clickable `.exe`; keep the window open on errors.
  macOS/Linux: the binary plus a short `install.sh`.
- Binaries are unsigned at first. Document the SmartScreen and Gatekeeper
  warnings honestly, and publish SHA-256 checksums. Never tell users to turn
  off their antivirus or OS protection.

## 3. Server and Java downloads

- Official page: https://www.minecraft.net/en-us/download/server. Do not scrape
  it. Use Mojang's manifest, which serves the same jar:
  `https://piston-meta.mojang.com/mc/game/version_manifest_v2.json`
  -> `latest.release` -> that version's `url` -> `downloads.server` (url, sha1,
  size) and `javaVersion.majorVersion`.
- Checked on 2026-12-25: the latest release is 26.4.1 and needs Java 25. Treat
  this as an example. **Never hardcode a Minecraft or Java version.**
- Java: a private Temurin JRE of the required major version from the Adoptium v3
  API, kept in the app folder. Do not touch the system Java. On that date
  Adoptium had no windows/arm64 JRE 25: check for a JDK, else use the x64 build
  under emulation, and say so. Handle Alpine (musl) separately.
- Download to `.part`, verify size and hash (sha1 for Mojang, sha256 for
  Adoptium), then rename. Retry with backoff. Check disk space first.
- Extract archives safely: reject paths that leave the target folder.
- Do not redistribute the Minecraft jar in the repo or in releases.

## 4. The real public IP (the core feature)

Work through these in order and record the result of each:

1. **Local bind.** Leave `server-ip` empty. Find the LAN address from the default
   route; ignore Docker, VPN and WSL adapters. If the port is busy, name the
   process if possible and offer the next free port. Never kill it.
2. **Public IP.** Ask two independent HTTPS services (for example
   `api.ipify.org` and `checkip.amazonaws.com`) and compare. Handle IPv4 and
   IPv6 separately; write IPv6 as `[addr]:port`.
3. **Classify the machine:**
   - Public IP is on a local interface -> direct (typical VPS). No router step.
   - Router WAN IP equals the public IP -> normal home NAT. Go to step 4.
   - Router WAN IP is private, in `100.64.0.0/10`, or differs from the public IP
     -> CGNAT or double NAT. Port forwarding on this router alone cannot work.
   - Unknown (no UPnP answer) -> say unknown; do not guess.
   - Warn if a VPN seems to own the default route: the public IP is the VPN's.
4. **Open the router port**, after telling the user: UPnP IGD, then PCP, then
   NAT-PMP. TCP only. Map only this server's port to this PC, use a lease and
   renew it, and delete only our own mapping on stop. Never overwrite another
   device's mapping. If all fail, print manual steps with the router address,
   LAN IP and port filled in, and advise a DHCP reservation.
5. **Open the OS firewall** for this one TCP port, with consent:
   Windows Defender Firewall (also detect an existing *block* rule for our
   Java), ufw, firewalld; on macOS guide the user. Never disable a firewall.
   Provide a command that removes our rule.
   On a cloud VPS the provider's firewall / security group is separate and
   cannot be changed from here: explain that if the outside test fails.
6. **Test from outside.** Use a public Minecraft status API (for example
   mcstatus.io or mcsrvstat.us; read its current docs and limits, and beware of
   cached results). Tell the user this sends their address to that service, and
   allow `--no-external-test`. Do not test by connecting to the public IP from
   the same PC: without hairpin NAT that fails even when friends can join.
   If the API itself is down, the result is "unknown", not "closed".
7. **When a public IP is impossible** (CGNAT): say it plainly. Offer, in order:
   ask the ISP for a public IPv4; IPv6 if both sides have it and it tests OK; run
   this tool on a VPS; an optional tunnel. A tunnel address is **not** the user's
   real IP, so label it "tunnel address" and never start one silently.

Home IPs can change. Recheck every few minutes, announce a new address, and
document dynamic DNS as an option.

## 5. Running the server

- Choose RAM from total and free memory, leaving room for the OS; `--ram`
  overrides. Refuse with a clear message if there is too little.
- Start with `nogui`. "Online" means the log printed `Done (` and a local
  Minecraft status ping succeeds, not merely that the process exists.
- Stop by sending `stop` and waiting for the save. Ctrl+C, closing the window and
  shutdown must save too. Force-kill only after a long timeout, and say so.
- One instance per folder: a lock that survives PID reuse and reboots.
- After a crash restart with backoff, at most 3 times in 10 minutes, then explain
  the likely cause from the log.
- Back up the world before any version upgrade; never upgrade silently and never
  open a world with an older version.
- Commands: `start` (default), `stop`, `status`, `console`, `doctor` (all of
  section 4 without changing anything), `backup`, `update`, `uninstall`.
  `uninstall` removes our firewall rule and port mapping, and keeps the world
  unless the user types its name.

## 6. Safety defaults for a public address

- Keep `online-mode=true`. Leave RCON, query and the management server off.
- Public servers get scanned by bots. At first setup recommend the whitelist,
  and ask for the owner's username to whitelist and op. If the user skips it,
  start anyway but show that anyone can join. Read the `server.properties` the
  current jar generates; defaults change between versions.
- Tell the user that sharing the address reveals their home IP.
- Warn when running as root/Administrator; support a normal user.
- Escape anything taken from logs or players before printing. No shell strings:
  pass arguments as arrays.

## 7. Messages

English and Arabic, chosen from the system language and changeable. Each error
says what happened and what to do next, in plain words. Full details go to a log
file; mask public IPs in anything meant for sharing.

## 8. Tests

- Unit: manifest parsing, checksums, archive safety, IP classification (public,
  private, CGNAT, double NAT, IPv6, VPN), properties editing, RAM choice.
- Integration with fakes: a mock UPnP router (success, refused, conflict, no
  answer), mock download hosts (timeout, truncated, wrong hash), and a fake Java
  (slow, crash, hang).
- Real: on Linux, download the official jar, boot, ping, stop, restart, and
  confirm the world persisted.
- CI on Windows, macOS and Linux: build, unit tests, one real boot.
- CI cannot prove home routers, UAC prompts or double-clicking. Keep a manual
  checklist in `TESTING.md` with date, machine and result, and leave unrun rows
  marked "untested".

## 9. Order of work

Finish, test and commit each step before the next:

1. Download + Java + EULA + start/stop on Linux, with the real boot test.
2. Public IP detection, classification and `doctor`.
3. Outside test and the result screen, verified on a machine with a public IP.
4. UPnP / PCP / NAT-PMP and firewall rules, with the mock router.
5. Windows and macOS builds, launchers, CI.
6. Crash restart, backup, update, uninstall, Arabic.
7. README with a one-minute quick start, checksums, release.

Before step 1, reply with a short plan and any fact here that you found to be
outdated. Ask before creating a remote repository, publishing a release, or
changing the firewall or router of the machine you are working on.

After each step report: what works (with the command and output), what failed,
and what is untested.

## 10. Notes for the owner's Linux dev server

- Ports 25565 and 25566 are used by other Minecraft servers. Use 25570 and do
  not stop the others.
- It has a public IPv4 directly on its interface, so it can test the direct path
  but **not** UPnP or CGNAT. Those need a real home network.
- `~/run-minecraft-server-cli` is an older Node project with tested ideas for
  crash causes, backups and locks. Read it for lessons; leave it unchanged.
