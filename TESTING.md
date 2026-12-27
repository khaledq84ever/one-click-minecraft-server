# What has been tested

| Date | Machine | Check | Result |
|---|---|---|---|
| 2026-12-25 | Linux x64 server | `go test ./...` (fake Java and fake download hosts) | pass |
| 2026-12-25 | Linux x64 server | Real test, Minecraft 26.4.1 + Java 25: official download, boot, status ping, second copy refused, `stop` / Ctrl+C / SIGTERM save, world kept after restart, world kept when the tool is killed | pass |
| 2026-12-25 | Linux x64 server | No EULA answer: nothing downloaded | pass |
| 2026-12-25 | GitHub's Windows machine (x64, administrator) | Official download, boot, `stop`, world kept after restart, world saved when the program is killed | pass |
| 2026-12-25 | GitHub's Windows machine, Windows Terminal | Opened as by double-click: an error stays on screen, Ctrl+C saves and the window waits, closing with X saves the world | pass |
| 2026-12-25 | GitHub's Windows machine | Java in a folder with Arabic letters does not start, so `C:\OneClickMinecraft` is chosen instead (the choice is tested, not a full run there) | pass |
| 2026-12-25 | Cross-compile | Windows, macOS and Linux, x64 and ARM64 | compiles only |
| - | Windows home PC | SmartScreen, the firewall question, a normal (not administrator) user, large worlds when closing with X | untested |
| - | Alpine, macOS on Intel | Running it | untested |
| - | Any | Joining with a real Minecraft client | untested |
| 2026-12-25 | Linux x64 server with its own public IPv4 and IPv6 | `doctor` and the start screen show the real addresses, type "direct" | pass |
| 2026-12-25 | Fake router | UPnP address query: public, CGNAT, no link, errors, reply pointing to another host | pass |
| - | Home network | `doctor` with a real router, CGNAT, double NAT, VPN, WSL | untested |
| 2026-12-25 | Linux x64 server with its own public IPv4 and IPv6 | Test from the internet with the real services: running server OK on IPv4 and IPv6, closed port not reachable | pass |
| 2026-12-25 | Fake status services | Old cached answers, wrong PC clock, one or both services down, another server answering, IPv6 failure | pass |
| 2026-12-25 | miniupnpd (used in many home routers) with a simulated internet | Opening by UPnP, PCP and NAT-PMP: a friend outside can connect, and cannot after closing; another device's port is not touched | pass |
| 2026-12-25 | Fake router | Refused, conflict, only permanent, wrong answers, port opened by hand | pass |
| 2026-12-25 | GitHub's Windows machine, as administrator | Windows Firewall: rule added and removed, a block for this Java switched off, another program's rule untouched, also through the "run as administrator" start | pass |
| - | Windows home PC | The permission question (UAC) for a normal user | untested |
| - | Home network | A real home router | untested |
| 2026-12-27 | GitHub's machines: Windows x64 and ARM64, Linux x64 and ARM64, macOS ARM64 | Official server: download, boot, player name put on the whitelist, backup while running, restore, world kept after restart and after the tool is killed, Minecraft starts again after Java is killed | pass |
| 2026-12-27 | GitHub's Windows ARM64 machine, classic console window | Opened as by double-click: an error stays on screen, Ctrl+C and X save the world | pass |
| 2026-12-27 | Fake Java, fake download hosts | Crash that ends "normally", giving up after repeated crashes, no restart after a stop in the game, daily backup, damaged backup changes nothing, update question (yes, no, no answer, offline), internet coming back | pass |
| - | Any | Updating a real world to a newer Minecraft | untested |
| - | Any | Backup of a world of several GB while people play | untested |
