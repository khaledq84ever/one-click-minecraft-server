# One Click Minecraft Server

Run the official Minecraft Java server on your own PC. One program, nothing to
install first: it downloads the server from Mojang and a private copy of Java.

## [⬇ Download for Windows: OneClickMinecraftServer.exe](https://github.com/khaledq84ever/one-click-minecraft-server/releases/latest/download/OneClickMinecraftServer.exe)

Double-click the file to start your server. [All downloads](https://github.com/khaledq84ever/one-click-minecraft-server/releases/latest)

[اقرأ الشرح بالعربية](README.ar.md)

It runs a real server on Windows, Linux and macOS, finds your public IP, opens the
port in your router and in Windows Firewall if you agree, tests from the internet
whether friends can reach it, backs up your world every day, and starts again after a
crash. What has been tested, and what has not, is in [TESTING.md](TESTING.md).

## Use it on Windows

1. Download `OneClickMinecraftServer.exe` from the
   [latest release](https://github.com/khaledq84ever/one-click-minecraft-server/releases/latest)
   (Windows 10 or 11). PCs with an ARM processor use the `-arm64` file.
2. Double-click it. Windows may show "Windows protected your PC", because the program
   is not signed. If the file came from this page, choose **More info**, then **Run
   anyway**. You can compare it with `SHA256SUMS.txt` first
   (`certutil -hashfile OneClickMinecraftServer.exe SHA256`). Keep your antivirus on.
3. Type `y` if you accept the [Minecraft EULA](https://aka.ms/MinecraftEULA).
4. Press Enter if the tool may open the port for your friends. Windows then asks for
   permission to change its firewall; choose **Yes**.
5. Type your Minecraft player name, so the server lets you in.
6. When "SERVER IS RUNNING" appears, join `localhost` in Minecraft. For each friend,
   type `whitelist add FRIEND_NAME`.

To stop, type `stop`, press Ctrl+C, or close the window. All of them save the world.

If your Windows user name has non-English letters, everything is kept in
`C:\OneClickMinecraft`, because Java cannot run from such a folder.

## Use it on Linux or macOS

```bash
f=OneClickMinecraftServer-linux-x64   # or -linux-arm64, -macos-arm64 (M1 and newer), -macos-x64
curl -fLO https://github.com/khaledq84ever/one-click-minecraft-server/releases/latest/download/$f
chmod +x $f
./$f
```

It asks about the EULA, the port and your player name once.

Type `stop` or press Ctrl+C to save and close.

| Command | What it does |
|---|---|
| `start` | Download what is needed and run the server (default) |
| `stop` | Save and stop, from another window |
| `status` | Show whether it is running, and how many players are on |
| `backup` | Copy the world now, also while people play |
| `restore` | Bring a backup back. The world you have now is kept in a folder next to it |
| `update` | Back up the world and install the latest Minecraft |
| `remove-firewall-rule` | Undo the change in Windows Firewall |
| `doctor` | Find your public IP and explain the connection. Changes nothing. Add `--hide-ip` before sharing the output |

Options: `--port`, `--ram` (MB), `--dir`, `--accept-eula`, `--no-external-test`,
`--no-auto-backup`, `--no-update-check`, and `--file NAME` for `restore`.

Everything is kept in `OneClickMinecraft` in your home folder. Your world is in
`OneClickMinecraft/server/world`. 

## Backups, updates and crashes

- **Backups** are zip files in `OneClickMinecraft/backups`. One is made every day while
  the server runs, and the 7 newest of those are kept. Type `backup` in the server
  window to make one yourself; those are never deleted.
- **Updates**: when a newer Minecraft is out, the start asks whether to update. No
  answer within 30 seconds means no. The world is always backed up first, because an
  older Minecraft cannot open an updated world.
- **Crashes**: the server starts again by itself, at most 3 times in 10 minutes. If it
  keeps crashing it stops and names the likely cause, if it knows it.

To remove everything, run `remove-firewall-rule` (Windows), then delete the
`OneClickMinecraft` folder. **Your world and backups are in it**, so copy them first.

## Your public IP

To find it, the tool asks ipify.org, amazonaws.com and icanhazip.com, which see your
address as any website does. While the server runs it checks again every 5 minutes and
tells you if the address changed. On a home network it also asks your router (UPnP,
read only) for its internet address, which can show that your provider shares one IP
between customers (CGNAT). In that case friends cannot join at that IP.

## Opening the port

The tool asks once, and remembers the answer. `--open-port yes` or `--open-port no`
decides for one start; to be asked again, delete `settings.json` in the data folder.

- **Router** (UPnP, PCP or NAT-PMP): only the server's port, only to this PC. It is
  closed again when the server stops, and after a crash within an hour if the router
  supports time limits. A port that belongs to another device is never changed. If
  your router has these functions switched off, the screen says how to do it by hand.
- **Windows Firewall**: one rule, only for this tool's Java and port. It stays until
  you run `OneClickMinecraftServer.exe remove-firewall-rule`. The firewall itself is
  never switched off.
- **Linux**: the tool does not change the firewall. If ufw or firewalld is on, it shows
  the command to type.

It cannot help when your provider shares one IP between customers (CGNAT).

## The test from the internet

When the server is up, two public services try to connect to it as a friend would:
[mcstatus.io](https://mcstatus.io) and [mcsrvstat.us](https://mcsrvstat.us). **This
sends them your public address and port.** Turn it off with `--no-external-test`.

- **OK**: a service reached this server after it started. Old, cached answers are
  not accepted, so a quick restart can make the test take about a minute.
- **NOT REACHABLE yet**: they could not connect. "What to do" gives the next step,
  and the test repeats every 5 minutes until it works.
- **NOT TESTED**: the test is off or the services gave no answer. A failed IPv6 test
  is also shown this way, because not every service can use IPv6.

OK means the server answers. Players still need to be on the whitelist.

Anyone you give the address to knows your home IP. Keep the whitelist on.

## Develop

```bash
go test ./...                             # offline, a few seconds
go test -tags real -run Real -v .         # official server, about a minute (see real_test.go)
scripts/build.sh                          # all programs into dist/
```

GitHub runs the first two on Windows, Linux and macOS for every push.

There are no dependencies besides the Go standard library.

Not affiliated with Mojang or Microsoft. The Minecraft server is not included here;
it is downloaded from Mojang.
