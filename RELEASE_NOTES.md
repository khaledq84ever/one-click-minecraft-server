Run the official Minecraft Java server on your own Windows PC: download
`OneClickMinecraftServer.exe` and double-click it.

- Downloads the server from Mojang and a private copy of Java. Nothing to install.
- Finds your public IP and tests from the internet whether friends can reach it.
  This sends your address to mcstatus.io and mcsrvstat.us (`--no-external-test` turns it off).
- Saves the world when you type `stop`, press Ctrl+C or close the window.

**Good to know**

- Windows may show "Windows protected your PC", because the program is not signed.
  Compare the file with `SHA256SUMS.txt`, then choose More info, Run anyway.
- The whitelist is on. Type `whitelist add YOUR_NAME` before you join.
- If you agree, it opens the port in your router and in Windows Firewall. Some routers
  do not allow this; the screen then says what to do by hand.
- Tested on GitHub's Windows machines, not yet on a home PC. The `-arm64` file has
  never been run.
