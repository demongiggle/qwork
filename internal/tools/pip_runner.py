"""Runs only in the disposable installer sandbox, with no network access."""
import json
import os
import shutil
import sys
import time
from pathlib import Path
from urllib.parse import urldefrag

if os.name == "nt":
    # Inherit the staging ACL so the AppContainer can use pip's temp files.
    mkdir = os.mkdir
    os.mkdir = lambda path, mode=0o777, **kw: mkdir(
        path, 0o777 if mode == 0o700 else mode, **kw
    )

from pip._internal.cli.main import main
from pip._internal.network.session import LocalFSAdapter, PipSession

sequence = 0

def fetch(self, request, **kwargs):
    global sequence
    if request.method != "GET":
        raise ValueError("Only PyPI downloads are supported")
    address = urldefrag(request.url).url
    sequence += 1
    path = Path.cwd() / f"response-{sequence}"
    os.write(1, ("\nQWORK_PYPI " + address + "\n").encode())
    while not path.exists():
        time.sleep(0.025)
    local = request.copy()
    local.url = path.as_uri()
    response = LocalFSAdapter().send(local)
    response.url = request.url
    response.request = request
    if address.startswith("https://pypi.org/simple/"):
        response.headers["Content-Type"] = "application/vnd.pypi.simple.v1+json"
    return response

PipSession.send = fetch
target = Path.cwd() / "installed"
shared = Path(sys.executable).resolve().parent
if os.name != "nt":
    shared = shared.parent
shared /= "qwork-packages"
if shared.is_dir():
    shutil.copytree(shared, target, copy_function=shutil.copyfile)
    sys.path.append(str(target))

requirements = json.loads(Path("packages.json").read_text())
status = main(["--isolated", "--disable-pip-version-check", "--no-cache-dir",
               "install", "--index-url", "https://pypi.org/simple/",
               "--no-build-isolation", "--upgrade", "--target", str(target),
               "--progress-bar", "off", *requirements])
if status:
    sys.exit(status)
for path in Path.cwd().glob("response-*"):
    path.unlink()
