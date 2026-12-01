#!/usr/bin/env python3
"""Real GTK password observations on a private Xvfb/D-Bus desktop; fake secrets only."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
import time
import tempfile

SECRET = "ocu-password-probe"
PUBLIC = "ocu-public-probe"


def fixture(version):
    import gi
    gi.require_version("Gtk", version + ".0")
    from gi.repository import Gtk, GLib, Gdk
    GLib.set_prgname("ocu-password-gtk" + version)
    if version == "3":
        win = Gtk.Window(title="OCU password probe")
        box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL)
        win.add(box)
        password = Gtk.Entry()
        password.set_visibility(False)
        ordinary = Gtk.Entry()
        for child in (password, ordinary):
            box.pack_start(child, False, False, 0)
        password.set_text(SECRET)
        ordinary.set_text(PUBLIC)
        win.show_all()
        window_handle = win.get_window()
        window_handle.focus(Gdk.CURRENT_TIME)
        password.grab_focus()
        password.select_region(0, -1)
        Gtk.main()
    else:
        app = Gtk.Application(application_id="dev.opencomputeruse.PasswordProbe")
        def activate(app):
            win = Gtk.ApplicationWindow(application=app, title="OCU password probe")
            box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL)
            win.set_child(box)
            password = Gtk.PasswordEntry()
            ordinary = Gtk.Entry()
            password.set_text(SECRET)
            ordinary.set_text(PUBLIC)
            box.append(password)
            box.append(ordinary)
            win.present()
            password.grab_focus()
            password.select_region(0, -1)
        app.connect("activate", activate)
        app.run([])


def main(args):
    for version in ("3", "4"):
        process = subprocess.Popen([sys.executable, __file__, "--fixture", version])
        try:
            deadline = time.monotonic() + 20
            while True:
                # The password entry is focused with its whole text selected, so the value, the selection and the
                # focus summary would each carry the secret if any of them leaked.
                response = subprocess.run([args.native, "call", "get_app_state", "--args",
                    json.dumps({"app": str(process.pid), "include_screenshot": False, "text_limit": "max"})],
                    capture_output=True, text=True, timeout=40)
                if response.returncode == 0 and PUBLIC in response.stdout:
                    break
                if time.monotonic() >= deadline:
                    raise AssertionError(response.stderr + response.stdout)
                time.sleep(.1)
            assert "password text" in response.stdout, "password field missing"
            assert SECRET not in response.stdout, "password entered the snapshot"
            print("GTK%s native snapshot: ordinary text present, password field listed, its value, selection and focus withheld" % version)
        finally:
            process.terminate()
            try:
                process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                process.kill(); process.wait()


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--fixture", choices=("3", "4"))
    parser.add_argument("--native")
    args = parser.parse_args()
    if args.fixture:
        fixture(args.fixture)
    elif not args.native:
        parser.error("--native is required")
    else:
        with tempfile.TemporaryDirectory(prefix="ocu-password-runtime-") as directory:
            os.environ.setdefault("XDG_RUNTIME_DIR", directory)
            main(args)
