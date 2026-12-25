"""Verify the complete release directory before publication."""
import hashlib
from pathlib import Path
import subprocess
import sys
import zipfile

from package import files


def require(condition, message):
    if not condition:
        raise SystemExit(message)


root, version = Path(sys.argv[1]), sys.argv[2]
expected = {}
for platform in ("linux", "windows"):
    for arch in ("amd64", "arm64"):
        prefix = f"qwork-{platform}-{arch}"
        exe = root / (prefix + (".exe" if platform == "windows" else ""))
        package = root / f"qwork-{version}-{platform}-{arch}.zip"
        info = subprocess.check_output(["go", "version", "-m", exe], text=True)
        settings = {line.strip().split("\t")[-1] for line in info.splitlines()}
        require({f"GOOS={platform}", f"GOARCH={arch}"} <= settings, f"wrong target in {exe}")
        binary = exe.read_bytes()
        require(b"qwork-release:" + version.encode() + b"\0" in binary, f"wrong version in {exe}")
        with zipfile.ZipFile(package) as archive:
            names = files(platform)
            require(sorted(archive.namelist()) == sorted(f"{prefix}/{n}" for n in names),
                    f"unexpected layout in {package}")
            for name in names:
                entry = archive.getinfo(f"{prefix}/{name}")
                data = archive.read(entry)
                if name == "run.sh" or name == "bin/qwork":
                    require((entry.external_attr >> 16) & 0o111 == 0o111, f"permissions: {entry.filename}")
                if name in ("run.sh", "run.bat"):
                    require(data and data in binary, f"missing embedded launcher {name} in {exe}")
                if name == "README-DIST.txt":
                    require(data.startswith(f"qwork {version} portable package ({platform}-{arch})\n".encode()),
                            f"invalid README in {package}")
                else:
                    require(data == (binary if name == names[0] else Path(name).read_bytes()),
                            f"content mismatch in {entry.filename}")
        for path in (package, exe):
            expected[path.name] = hashlib.sha256(path.read_bytes()).hexdigest()

require({p.name for p in root.iterdir()} == set(expected) | {"SHA256SUMS"}, "unexpected artifacts")
require(sorted((root / "SHA256SUMS").read_text().splitlines()) ==
        sorted(f"{digest}  {name}" for name, digest in expected.items()), "invalid SHA256SUMS")
