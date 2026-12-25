"""Explicit network experiment. Fixed, public hostnames and a synthetic local listener."""
import ctypes as ct
from ctypes import wintypes as wt
import ipaddress
import json
from pathlib import Path
import socket
import ssl
import subprocess
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent))
from probe import token


def internet_client():
    # TokenCapabilities (30), counted SID_AND_ATTRIBUTES array.
    class Group(ct.Structure):
        _fields_ = [("sid", wt.LPVOID), ("attributes", wt.DWORD)]

    class Groups(ct.Structure):
        _fields_ = [("count", wt.DWORD), ("items", Group * 64)]

    api = ct.WinDLL("advapi32", use_last_error=True)
    kernel = ct.WinDLL("kernel32", use_last_error=True)
    handle = wt.HANDLE()
    if not api.OpenProcessToken(wt.HANDLE(-1), 8, ct.byref(handle)):
        raise ct.WinError(ct.get_last_error())
    try:
        buf, size = Groups(), wt.DWORD()
        if not api.GetTokenInformation(handle, 30, ct.byref(buf), ct.sizeof(buf), ct.byref(size)):
            raise ct.WinError(ct.get_last_error())
        target = wt.LPVOID()
        if not api.ConvertStringSidToSidW("S-1-15-3-1", ct.byref(target)):
            raise ct.WinError(ct.get_last_error())
        try:
            return any(g.attributes & 4 and api.EqualSid(wt.LPVOID(g.sid), target)
                       for g in buf.items[:buf.count])
        finally:
            kernel.LocalFree(target)
    finally:
        kernel.CloseHandle(handle)


def dns():
    # Query a public A record through the Windows DNS service, bypassing its cache.
    api = ct.WinDLL("dnsapi")
    records = wt.LPVOID()
    code = api.DnsQuery_W("www.python.org", 1, 8 | 64, None, ct.byref(records), None)
    if records:
        api.DnsRecordListFree(records, 1)
    return "ok" if code == 0 else f"dns:{code}"


def failure(error):
    if isinstance(error, TimeoutError):
        return "timeout"
    code = getattr(error, "winerror", None) or error.errno
    if code in (5, 10013):
        return "denied"
    return f"{type(error).__name__}:{code}"


def https(address):
    # Keep DNS out of the connection test. Require certificate and hostname checks.
    stage = "connect"
    try:
        with socket.create_connection((address, 443), timeout=5) as raw:
            stage = "tls"
            with ssl.create_default_context().wrap_socket(raw, server_hostname="github.com") as tls:
                stage = "http"
                tls.sendall(b"HEAD / HTTP/1.1\r\nHost: github.com\r\nConnection: close\r\n\r\n")
                status = tls.makefile("rb").readline(256).split()
                if len(status) < 2 or not status[0].startswith(b"HTTP/"):
                    return "http:invalid"
                return "ok" if status[1][:1] in (b"2", b"3") else f"http:{int(status[1])}"
    except OSError as error:
        return stage + ":" + failure(error)


def measure(address, port):
    sid = token()
    report = {"token": sid, "internet": sid != "host" and internet_client()}
    report["https"] = https(address)
    report["dns"] = dns()
    try:
        socket.getaddrinfo("www.python.org", 443, socket.AF_INET, socket.SOCK_STREAM)
        report["resolver"] = "ok"
    except OSError as error:
        report["resolver"] = failure(error)
    try:
        with socket.create_connection(("127.0.0.1", port), timeout=4) as sock:
            report["loopback"] = "ok" if sock.makefile("rb").readline(8) == b"qwork\n" else "invalid"
    except OSError as error:
        report["loopback"] = failure(error)
    return report


if __name__ == "__main__":
    ip, port, group = sys.argv[1:4]
    if group not in ("A", "B", "C") or not ipaddress.IPv4Address(ip).is_global:
        raise ValueError("invalid network fixture")
    result = measure(ip, int(port))
    if len(sys.argv) == 5:
        print(json.dumps(result))
    else:
        child = subprocess.check_output([sys.executable, "-I", "-B", __file__, ip, port, group, "child"],
                                        timeout=45)
        Path(group + ".json").write_text(json.dumps({"parent": result, "child": json.loads(child)}),
                                         encoding="utf-8")
