#!/usr/bin/env bash
# Real test: official download, boot, ping, stop, restart, world persistence.
# Usage: [EXPECT_PUBLIC=1] scripts/realtest.sh BINARY WORKDIR [PORT]
# EXPECT_PUBLIC=1 sends this machine's address to the status services and needs an "OK".
# An existing WORKDIR is reused, which skips the downloads.
set -euo pipefail
BIN=$1 DIR=$2 PORT=${3:-25570}
mkdir -p "$DIR"; PID=
trap '[ -z "$PID" ] || kill -TERM $PID 2>/dev/null || true' EXIT
TESTFLAG=--no-external-test
boot() { # $1 = log; server commands are written to fd 3
  rm -f "$DIR/in"; mkfifo "$DIR/in"
  "$BIN" start --dir "$DIR/data" --port "$PORT" --ram 1024 --accept-eula $TESTFLAG <"$DIR/in" >"$1" 2>&1 &
  PID=$!; exec 3>"$DIR/in"
  for _ in $(seq 900); do
    grep -q 'SERVER IS RUNNING' "$1" && return
    kill -0 $PID 2>/dev/null || { cat "$1"; echo "FAIL: exited early"; exit 1; }
    sleep 0.2
  done
  tail -30 "$1"; echo "FAIL: no boot in 3 minutes"; exit 1
}
finish() { local rc=0; wait $PID || rc=$?; PID=; exec 3>&-; [ $rc = 0 ] || { tail -20 "$1"; echo "FAIL: exit $rc"; exit 1; }; grep 'world is saved' "$1"; }
expect() { for _ in $(seq 50); do grep -q "$2" "$1" && { echo "ok: $3"; return; }; sleep 0.2; done; tail -20 "$1"; echo "FAIL: $3"; exit 1; }
MARK=m$RANDOM
SECONDS=0; boot "$DIR/1.log"; echo "ok: first boot (${SECONDS}s)"
"$BIN" status --dir "$DIR/data" | tee "$DIR/status"; grep -q '^RUNNING' "$DIR/status"
if "$BIN" start --dir "$DIR/data" </dev/null >"$DIR/second" 2>&1; then echo "FAIL: second copy started"; exit 1; fi
expect "$DIR/second" 'already running' 'second copy refused'
echo "scoreboard objectives add $MARK dummy" >&3
expect "$DIR/1.log" "Created new objective.*$MARK" 'world changed'
"$BIN" stop --dir "$DIR/data"; finish "$DIR/1.log"
SECONDS=0; boot "$DIR/2.log"; echo "ok: second boot (${SECONDS}s)"
if grep -q Downloading "$DIR/2.log"; then echo "FAIL: downloaded again"; exit 1; fi
echo "scoreboard objectives list" >&3
expect "$DIR/2.log" "objective(s).*$MARK" 'world change survived the restart'
kill -INT $PID; finish "$DIR/2.log"
if [ "$(uname)" = Linux ]; then # if the tool itself is killed, Minecraft must still save and close
  boot "$DIR/3.log"; echo "scoreboard objectives add k$MARK dummy" >&3
  expect "$DIR/3.log" "Created new objective.*k$MARK" 'world changed again'
  kill -KILL $PID; wait $PID 2>/dev/null || true; PID=; exec 3>&-
  for _ in $(seq 100); do pgrep -f "^$DIR/data/java/" >/dev/null || break; sleep 0.2; done
  if pgrep -f "^$DIR/data/java/" >/dev/null; then echo "FAIL: Java left running"; exit 1; fi
  echo "ok: no Java left running"
  boot "$DIR/4.log"; echo "scoreboard objectives list" >&3
  expect "$DIR/4.log" "objective(s).*k$MARK" 'tool killed: Minecraft had saved the change'
  kill -TERM $PID; finish "$DIR/4.log"
fi
if [ "${EXPECT_PUBLIC:-}" = 1 ]; then
  TESTFLAG=; boot "$DIR/5.log"
  for _ in $(seq 400); do grep -q 'Friends join:.*tested from the internet: OK' "$DIR/5.log" && break; sleep 0.2; done
  expect "$DIR/5.log" 'Friends join:.*tested from the internet: OK' 'reachable from the internet'
  "$BIN" stop --dir "$DIR/data"; finish "$DIR/5.log"
fi
"$BIN" status --dir "$DIR/data"
echo PASS
