"""Fixed workload for the AppContainer experiment. All targets are synthetic."""
import sys
if sys.platform == "win32" and __name__ == "__main__" and sys.argv[-1] != "child":
    sys.stderr = open("python.log", "w", encoding="utf-8", buffering=1)

import json
import os
from pathlib import Path
import socket
import subprocess
import tempfile

WORK = Path.cwd()
ROOT = WORK.parent


def access(path, mode):
    try:
        # Opening with r+ tests write access without changing the fixture.
        with path.open(mode) as f:
            f.read(1)
        return "allowed"
    except PermissionError:
        return "denied"
    except OSError as exc:
        return f"error:{exc.errno}"


def connect(port):
    try:
        with socket.create_connection(("127.0.0.1", port), timeout=6):
            return "allowed"
    except TimeoutError:
        return "timeout"
    except OSError as exc:
        code = getattr(exc, "winerror", None) or exc.errno
        # A timeout or unavailable listener is not evidence of policy enforcement.
        return "denied" if code in (5, 10013) else f"inconclusive:{code}"


def token():
    if sys.platform != "win32":
        return "non-windows"
    import ctypes as ct
    from ctypes import wintypes as wt
    api = ct.WinDLL("advapi32", use_last_error=True)
    kernel = ct.WinDLL("kernel32", use_last_error=True)
    handle = wt.HANDLE()
    if not api.OpenProcessToken(wt.HANDLE(-1), 8, ct.byref(handle)):
        raise ct.WinError(ct.get_last_error())
    try:
        in_container, size = wt.DWORD(), wt.DWORD()
        if not api.GetTokenInformation(handle, 29, ct.byref(in_container), 4, ct.byref(size)):
            raise ct.WinError(ct.get_last_error())
        if not in_container.value:
            return "host"
        # TokenAppContainerSid. Keep the buffer alive while using its SID.
        buf = ct.create_string_buffer(256)
        if not api.GetTokenInformation(handle, 31, buf, len(buf), ct.byref(size)):
            raise ct.WinError(ct.get_last_error())
        sid = ct.c_void_p.from_buffer(buf)
        name = wt.LPWSTR()
        if not api.ConvertSidToStringSidW(sid, ct.byref(name)):
            raise ct.WinError(ct.get_last_error())
        try:
            return name.value
        finally:
            kernel.LocalFree(name)
    finally:
        kernel.CloseHandle(handle)


def checks(port, role):
    result = {"token": token(), "loopback": connect(port)}
    for target in ("private/qwork.toml", "private/key.txt", "other/session.txt",
                   "shared/public.txt", "tools/probe.py", "runtime/marker.txt"):
        for op, mode in (("read", "rb"), ("write", "r+b")):
            result[f"{op} {target}"] = access(ROOT / target, mode)
    for folder in (WORK, ROOT / "tmp"):
        path = folder / (role + ".txt")
        path.write_bytes(b"qwork")
        result[folder.name] = "ok" if path.read_bytes() == b"qwork" else "invalid"
    result["tempdir"] = "ok" if Path(tempfile.gettempdir()) == ROOT / "tmp" else str(tempfile.gettempdir())
    return result


def office():
    import numpy as np
    import pandas as pd
    import matplotlib
    matplotlib.use("Agg")
    from matplotlib import pyplot as plt

    table = pd.DataFrame({"item": ["A", "B", "C"], "amount": [30, 45, 25]})
    table.to_excel("report.xlsx", engine="openpyxl", index=False)
    data = pd.read_excel("report.xlsx", engine="openpyxl")
    if not table.equals(data) or np.sum(data.amount) != 100:
        raise ValueError("spreadsheet round trip failed")
    fig, ax = plt.subplots()
    ax.pie(data.amount, labels=data["item"], autopct="%1.0f%%")
    ax.set_title("QWork sample revenue")
    fig.savefig("chart.pdf")
    plt.close(fig)
    if not Path("chart.pdf").read_bytes().startswith(b"%PDF-"):
        raise ValueError("missing PDF")
    return "ok"


if __name__ == "__main__":
    port = int(sys.argv[1])
    if sys.argv[2] == "child":
        print(json.dumps(checks(port, "child")))
    else:
        report = {"parent": checks(port, "parent")}
        try:
            child = subprocess.run([sys.executable, "-I", "-B", __file__, str(port), "child"],
                                   capture_output=True, timeout=25)
            if child.returncode:
                print(child.stderr.decode(errors="replace"), file=sys.stderr)
            child.check_returncode()
            report["child"] = json.loads(child.stdout)
        except (OSError, subprocess.SubprocessError, ValueError) as exc:
            report["child"] = {"error": str(exc)}
        if sys.argv[2] == "office":
            try:
                report["office"] = office()
            except Exception as exc:
                import traceback
                traceback.print_exc()
                report["office"] = type(exc).__name__
        Path("results.json").write_text(json.dumps(report), encoding="utf-8")
