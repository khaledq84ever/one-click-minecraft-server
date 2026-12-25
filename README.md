# One Click Minecraft Server

Run the official Minecraft Java server on your own PC. One program, nothing to
install first: it downloads the server from Mojang and a private copy of Java.

## [⬇ Download for Windows: OneClickMinecraftServer.exe](https://github.com/khaledq84ever/one-click-minecraft-server/releases/latest/download/OneClickMinecraftServer.exe)

Double-click the file to start your server. [All downloads](https://github.com/khaledq84ever/one-click-minecraft-server/releases/latest)

**Status: in development.** It runs a real server on Windows and Linux, finds your
public IP, and tests from the internet whether friends can reach it. It does **not**
yet open your router or firewall for you. The plan is in [PROMPT.md](PROMPT.md), and
what has been tested is in [TESTING.md](TESTING.md).

## Use it on Windows

1. Download `OneClickMinecraftServer.exe` from the
   [latest release](https://github.com/khaledq84ever/one-click-minecraft-server/releases/latest)
   (Windows 10 or 11). PCs with an ARM processor use the `-arm64` file.
2. Double-click it. Windows may show "Windows protected your PC", because the program
   is not signed. If the file came from this page, choose **More info**, then **Run
   anyway**. You can compare it with `SHA256SUMS.txt` first
   (`certutil -hashfile OneClickMinecraftServer.exe SHA256`). Keep your antivirus on.
3. Type `y` if you accept the [Minecraft EULA](https://aka.ms/MinecraftEULA).
4. If Windows asks whether Java may use the network, tick both boxes and choose **Allow**.
5. When "SERVER IS RUNNING" appears, let yourself in by typing
   `whitelist add YOUR_NAME`, then join `localhost` in Minecraft.

To stop, type `stop`, press Ctrl+C, or close the window. All of them save the world.

If your Windows user name has non-English letters, everything is kept in
`C:\OneClickMinecraft`, because Java cannot run from such a folder.

## Use it on Linux

With [Go](https://go.dev/dl/) 1.25 or newer:

```bash
go build -o one-click-minecraft-server .
./one-click-minecraft-server
```

It asks once about the EULA. The whitelist is on by default in Minecraft 26.4.1, so
type `whitelist add YOUR_NAME` before you join.

Type `stop` or press Ctrl+C to save and close.

| Command | What it does |
|---|---|
| `start` | Download what is needed and run the server (default) |
| `stop` | Save and stop, from another window |
| `status` | Show whether it is running, and how many players are on |
| `doctor` | Find your public IP and explain the connection. Changes nothing. Add `--hide-ip` before sharing the output |

Options: `--port`, `--ram` (MB), `--dir`, `--accept-eula`, `--no-external-test`.

Everything is kept in `OneClickMinecraft` in your home folder. Your world is in
`OneClickMinecraft/server/world`. Later starts keep the same Minecraft version.

## Your public IP

To find it, the tool asks ipify.org, amazonaws.com and icanhazip.com, which see your
address as any website does. While the server runs it checks again every 5 minutes and
tells you if the address changed. On a home network it also asks your router (UPnP,
read only) for its internet address, which can show that your provider shares one IP
between customers (CGNAT). In that case friends cannot join at that IP.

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
scripts/build.sh                          # Windows programs into dist/
```

GitHub runs the first two on Windows and Linux for every push.

There are no dependencies besides the Go standard library.

Not affiliated with Mojang or Microsoft. The Minecraft server is not included here;
it is downloaded from Mojang.
