"""Opt-in test of the real Mac lid switch, with the laptop left open throughout."""

import fcntl
import json
import os
import select
import subprocess
import sys
import tempfile
import time
from contextlib import contextmanager
from pathlib import Path

if sys.platform != "darwin" or os.getenv("OPEN_COMPUTER_USE_TEST_LID_SLEEP") != "1":
    sys.exit("Requires an open Mac laptop and OPEN_COMPUTER_USE_TEST_LID_SLEEP=1")

binary = sys.argv[1] if len(sys.argv) > 1 else ".build/debug/OpenComputerUse"
members = Path.home() / "Library/Application Support/OpenComputerUse/Power/lid.members"


def held():
    if not members.exists():
        return False
    with members.open("r+") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            return True
        return False


def await_release():
    deadline = time.monotonic() + 6
    while held() and time.monotonic() < deadline:
        time.sleep(0.05)
    assert not held(), "lid guard still holds its lease"


@contextmanager
def client(*args):
    with tempfile.TemporaryDirectory() as folder:
        config = Path(folder) / "config.json"
        config.write_text('{"power":{"keepAwake":true,"preventLidSleep":true}}')
        env = dict(os.environ, OPEN_COMPUTER_USE_CONFIG_FILE=str(config),
                   OPEN_COMPUTER_USE_DISABLE_APP_AGENT_PROXY="1", OPEN_COMPUTER_USE_VISUAL_CURSOR="0")
        for key in ("OPEN_COMPUTER_USE_KEEP_AWAKE", "OPEN_COMPUTER_USE_PREVENT_LID_SLEEP"):
            env.pop(key, None)
        with subprocess.Popen([binary, *args], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                              stderr=subprocess.PIPE, text=True, env=env) as proc:
            try:
                if args[0] == "mcp":
                    proc.stdin.write('{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}\n')
                    proc.stdin.flush()
                assert select.select([proc.stdout], [], [], 10)[0], "client startup timed out"
                line = proc.stdout.readline()
                if not line:
                    raise RuntimeError(proc.stderr.read())
                if args[0] == "mcp":
                    assert "result" in json.loads(line), line
                else:
                    assert "lid protection" in line, line
                assert held()
                yield proc
            finally:
                if proc.poll() is None:
                    proc.terminate()
                proc.wait(timeout=8)
                assert select.select([proc.stderr], [], [], 6)[0], "guard cleanup timed out"
                errors = proc.stderr.read()
                assert not errors, errors


assert not held(), "close existing OCU lid sessions before the test"
with client("keep-awake", "--prevent-lid-sleep", "--seconds", "30") as first:
    with client("mcp") as second:
        first.kill()
        first.wait(timeout=5)
        assert select.select([first.stderr], [], [], 6)[0] and not first.stderr.read()
        assert held(), "surviving MCP lost its lease"
    # The MCP client has now terminated via SIGTERM. Both guards must exit.
await_release()
print("passed overlapping CLI + MCP, SIGKILL and SIGTERM cleanup")

with client("mcp") as server:
    server.stdin.close()
    assert server.wait(timeout=8) == 0
await_release()
print("passed configured MCP EOF cleanup")

with client("keep-awake", "--seconds", "2", "--prevent-lid-sleep") as timed:
    assert timed.wait(timeout=10) == 0
await_release()
print("passed timeout cleanup")

# Keep a second owner until the client's recovery handler has run, so a
# crash test cannot strand the shared bit if the handler regresses.
with client("mcp") as survivor:
    with client("keep-awake", "--prevent-lid-sleep", "--seconds", "30") as owner:
        pid = subprocess.check_output(["pgrep", "-P", str(owner.pid), "-f",
                                       f".*--internal-lid-sleep-guard {owner.pid}$"], text=True).strip()
        os.kill(int(pid), 9)
        assert select.select([owner.stderr], [], [], 5)[0], "no secondary recovery"
        assert "guard stopped unexpectedly" in owner.stderr.readline()
        assert held()
    survivor.stdin.close()
    assert survivor.wait(timeout=8) == 0
await_release()
print("passed guard crash with surviving holder")
