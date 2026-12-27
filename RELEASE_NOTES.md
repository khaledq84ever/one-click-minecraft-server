Run the official Minecraft Java server on your own PC. On Windows, download
`OneClickMinecraftServer.exe` and double-click it. For Linux and macOS see the README.

**New in 0.6.0**

- Backs up the world every day while it runs. Type `backup` for one now; `restore` brings one back.
- Offers new Minecraft versions at the start, and backs up the world before updating.
- Starts again after a crash, and no longer reports some crashes as a normal stop.
- Asks for your player name, so you can join your own server right away.
- Finds your address and opens the port also when the internet comes back later.
- First files for Linux and macOS.

**What it does**

- Downloads the server from Mojang and a private copy of Java. Nothing to install.
- Finds your public IP and tests from the internet whether friends can reach it.
  This sends your address to mcstatus.io and mcsrvstat.us (`--no-external-test` turns it off).
- Saves the world when you type `stop`, press Ctrl+C or close the window.

**Good to know**

- Windows may show "Windows protected your PC", because the program is not signed.
  Compare the file with `SHA256SUMS.txt`, then choose More info, Run anyway.
- The whitelist is on. Type `whitelist add FRIEND_NAME` for each friend.
- If you agree, it opens the port in your router and in Windows Firewall. Some routers
  do not allow this; the screen then says what to do by hand.
- Tested on GitHub's Windows, Linux and macOS machines, not yet on a home PC with a home
  router. The `-macos-x64` file has never been run.
