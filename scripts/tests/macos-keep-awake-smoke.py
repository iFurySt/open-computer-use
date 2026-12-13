"""Check real power assertions in the direct CLI without locking or sleeping the Mac."""

import json
import os
import select
import subprocess
import sys
import tempfile
from pathlib import Path
from contextlib import contextmanager

BINARY = sys.argv[1] if len(sys.argv) > 1 else ".build/debug/OpenComputerUse"


def check_assertion(pid, expected):
    output = subprocess.check_output(["pmset", "-g", "assertions"], text=True, timeout=10)
    rows = [line for line in output.splitlines() if f"pid {pid}(" in line and "Open Computer Use keep-awake" in line]
    assert len(rows) == int(expected), (pid, expected, rows)
    if expected:
        assert "PreventUserIdleSystemSleep" in rows[0], rows


@contextmanager
def launch(*args, config=None, override=None):
    env = dict(os.environ, OPEN_COMPUTER_USE_DISABLE_APP_AGENT_PROXY="1", OPEN_COMPUTER_USE_VISUAL_CURSOR="0")
    env.pop("OPEN_COMPUTER_USE_KEEP_AWAKE", None)
    env.pop("OPEN_COMPUTER_USE_PREVENT_LID_SLEEP", None)
    if config is not None:
        env["OPEN_COMPUTER_USE_CONFIG_FILE"] = str(config)
    if override is not None:
        env["OPEN_COMPUTER_USE_KEEP_AWAKE"] = override
    with subprocess.Popen([BINARY, *args], env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True) as proc:
        try:
            yield proc
        finally:
            if proc.poll() is None:
                proc.kill()
            proc.wait(timeout=5)
    check_assertion(proc.pid, False)


def read_line(proc):
    assert select.select([proc.stdout], [], [], 10)[0], "no response from CLI"
    return proc.stdout.readline()


for args in [("--seconds", "10"), ()]:
    with launch("keep-awake", *args) as proc:
        assert "Preventing idle system sleep" in read_line(proc)
        check_assertion(proc.pid, True)
        if args:
            assert proc.wait(timeout=12) == 0
        else:
            proc.terminate()
            proc.wait(timeout=5)
    print("passed", args or "SIGTERM")

def check_mcp(config, override, expected):
    with launch("mcp", config=config, override=override) as proc:
        proc.stdin.write('{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}\n')
        proc.stdin.flush()
        response = json.loads(read_line(proc))
        assert response["id"] == 1 and "result" in response, response
        check_assertion(proc.pid, expected)
        proc.stdin.close()
        assert proc.wait(timeout=5) == 0
        assert not proc.stdout.read(), "unexpected MCP output"
    print("passed MCP EOF, override =", override, "enabled =", expected)


with tempfile.TemporaryDirectory() as directory:
    config = Path(directory) / "config.json"
    check_mcp(config, None, False)
    check_mcp(config, "1", True)
    config.write_text('{"power":{"keepAwake":true}}')
    check_mcp(config, None, True)
    check_mcp(config, "0", False)
