# Windows AppContainer experiment for QWork

This is an isolated feasibility test for [#16](https://github.com/demongiggle/qwork/issues/16)
with one IPv4 loopback check related to [#18](https://github.com/demongiggle/qwork/issues/18).
It never launches QWork or reads its configuration. It accepts only a trusted,
relocatable Python directory and fixed test options. Use a disposable Windows
x64 test machine, a normal user account and a local NTFS temporary directory.
No administrator privileges should be necessary.

## Run the Windows package

Extract the ZIP. Drag a clean QWork `bin\python-dist` folder containing
`python.exe` onto `run-poc.cmd` to run both basic tests. Alternatively, from
PowerShell in the extracted directory, run one of the following commands.

```powershell
.\run-poc.cmd "C:\qwork\bin\python-dist"
.\run-poc.cmd "C:\qwork\bin\python-dist" office
```

The second command requires NumPy, pandas, openpyxl and Matplotlib already
installed in that runtime. It writes and reads a sample XLSX, checks the data,
and renders a labeled pie chart to PDF with Agg. No packages are installed.
Only supply a self-contained trusted runtime without private data, links or
junctions. Each run copies the entire directory into a fresh temporary tree.
Do not pass a user profile, system Python, a virtual environment or QWork's
installation root. A runtime containing private files would expose them to
the Python test. The source tree and its ACLs are left unchanged.

To build from the repository root using Go 1.25 on Windows, use

```powershell
go build -o qwork-appcontainer.exe ./experiments/appcontainer
.\qwork-appcontainer.exe -classic -python .\bin\python-dist -office
.\qwork-appcontainer.exe -python .\bin\python-dist -office
```

## What the results mean

The launcher creates a disposable profile with no network capabilities and an
explicit environment. It grants the profile access to the staged data, starts
`cmd.exe` suspended, assigns a kill-on-close job, checks the AppContainer SID,
and resumes the shell. The shell runs a fixed Python probe which starts a second
Python process. Both report their token SID and access results. Each invocation
has a 120-second process timeout. A normal exit attempts to remove the test tree
and profile. Cleanup errors fail the run. Forced termination can leave a
`qwork-test-*` temporary directory or a `QWork.Test.*` profile behind.

| Synthetic resource or operation | Standard | LPAC (default) |
| --- | --- | --- |
| Session workspace and temporary directory | Read/write | Read/write |
| Staged runtime and tools | Read only | Read only |
| Private config, key and other session | Denied | Denied |
| File readable by ALL APPLICATION PACKAGES | Read only | Denied |
| TCP to host 127.0.0.1 listener | Denied | Denied |

Standard mode deliberately expects one out-of-session read. Its PASS means
the control behaved as expected. LPAC opts out of the broad grant through
`PROC_THREAD_ATTRIBUTE_ALL_APPLICATION_PACKAGES_POLICY`. Both modes require
explicit access denial. Missing files, missing results, timeouts, and refused
connections fail validation. The host checks its own listener before and after
the probe. No external network traffic is required.

A passing run checks only these fixtures and the selected interpreter. It does
not establish confinement of all Windows resources. Further testing must cover
other ACLs (including ALL RESTRICTED APPLICATION PACKAGES), profile storage,
reparse points, named pipes, inherited handles, UDP, DNS, IPv6, remote networks
and multiple Windows builds. Do not enable this for untrusted commands.

## Portable checks

```sh
go test ./experiments/appcontainer/internal/check
python3 -B experiments/appcontainer/test_probe.py
```

The Python test is an unrestricted positive control on synthetic data. It
requires the four office dependencies and loopback. Both processes must be able
to reach the listener and open every fixture, including ones that should be
inaccessible inside AppContainer. Only a Windows run tests actual isolation.

## Optional Windows network comparison

Run `qwork-appcontainer.exe -python .\bin\python-dist -network-comparison`
on a disposable machine with a trusted standalone interpreter. This separate
mode contacts public services. It runs the fixed script as the host first
(C), then in standard AppContainer with no capabilities (A) and with
`internetClient` (B). A and B use the same disposable profile. Both Python
processes report their actual AppContainer identity and capability.

All groups use the same public IPv4 address resolved by the launcher for
a certificate-verified HTTPS HEAD request to github.com. The script also
checks a Windows DNS API lookup of www.python.org bypassing the resolver
cache, a normal system lookup and a synthetic IPv4 loopback listener on
one random port. A successful resolver lookup does not demonstrate direct
UDP access. No proxy credentials or user files are sent.

The comparison checks the host controls, B HTTPS availability and explicit
connect denial in A. It reports the DNS and loopback observations separately.
A timeout is inconclusive. The experiment does not change firewall rules
or loopback exemptions and cannot certify isolation on other Windows builds.
