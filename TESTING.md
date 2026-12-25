# What has been tested

| Date | Machine | Check | Result |
|---|---|---|---|
| 2026-12-25 | Linux x64 server | `go test ./...` (fake Java and fake download hosts) | pass |
| 2026-12-25 | Linux x64 server | `scripts/realtest.sh`, Minecraft 26.4.1 + Java 25: official download, boot, status ping, second copy refused, `stop` / Ctrl+C / SIGTERM save, world kept after restart, world kept when the tool is killed | pass |
| 2026-12-25 | Linux x64 server | No EULA answer: nothing downloaded | pass |
| 2026-12-25 | Cross-compile | Windows, macOS and Linux, x64 and ARM64 | compiles only |
| - | Windows | Running it, closing the window, file lock, memory and disk checks | untested |
| - | macOS | Running it | untested |
| - | Linux ARM64, Alpine | Running it | untested |
| - | Any | Joining with a real Minecraft client | untested |
| - | Home network | Public IP, router, firewall | not built yet |
