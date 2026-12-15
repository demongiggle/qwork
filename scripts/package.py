"""Package only the distribution files, even in a reused local dist directory."""
from pathlib import Path
import sys
import zipfile


def files(platform):
    binary = "bin/qwork.exe" if platform == "windows" else "bin/qwork"
    return [binary, "run.sh", "run.bat", "qwork.toml.example", "README-DIST.txt"]


if __name__ == "__main__":
    root, version, arch = sys.argv[1:]
    for platform in ("linux", "windows"):
        target = f"{platform}-{arch}"
        folder = Path(root) / f"qwork-{target}"
        with zipfile.ZipFile(Path(root) / f"qwork-{version}-{target}.zip", "w",
                             zipfile.ZIP_DEFLATED) as archive:
            for name in files(platform):
                archive.write(folder / name, f"{folder.name}/{name}")
