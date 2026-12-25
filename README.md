# One Click Minecraft Server

Run the official Minecraft Java server on your own PC. One program, nothing to
install first: it downloads the server from Mojang and a private copy of Java.

**Status: step 1 of 7.** It downloads, starts, saves and stops a real server.
It does **not** yet find your public IP, open your router or firewall, or test the
server from the internet. The full plan is in [PROMPT.md](PROMPT.md), and what has
been tested is in [TESTING.md](TESTING.md).

## Use it

There are no ready-made downloads yet. With [Go](https://go.dev/dl/) 1.25 or newer:

```bash
go build -o one-click-minecraft-server .
./one-click-minecraft-server
```

It asks once if you accept the [Minecraft EULA](https://aka.ms/MinecraftEULA).
When "SERVER IS RUNNING" appears, join `localhost` in Minecraft.

The whitelist is on by default in Minecraft 26.4.1, so let yourself in first by
typing this in the server window: `whitelist add YOUR_NAME`

Type `stop` or press Ctrl+C to save and close.

| Command | What it does |
|---|---|
| `start` | Download what is needed and run the server (default) |
| `stop` | Save and stop, from another window |
| `status` | Show whether it is running, and how many players are on |

Options: `--port`, `--ram` (MB), `--dir`, `--accept-eula`.

Everything is kept in `OneClickMinecraft` in your home folder. Your world is in
`OneClickMinecraft/server/world`. Later starts keep the same Minecraft version.

## Develop

```bash
go test ./...                              # offline, a few seconds
scripts/realtest.sh BINARY WORKDIR [PORT]  # real download and boot, about a minute
```

There are no dependencies besides the Go standard library.

Not affiliated with Mojang or Microsoft. The Minecraft server is not included here;
it is downloaded from Mojang.
