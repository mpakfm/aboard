"""Pack only the checked files from this commit. Run from the repository root."""
import hashlib
from pathlib import Path
import subprocess
import sys
import zipfile


def digest(data):
    return hashlib.sha256(data).hexdigest()


def pack(source, output):
    names = ("aboard.exe", "install-windows.ps1", "LICENSE", "BUILD.txt", "START-HERE.md")
    manifest = "SHA256SUMS"
    files = (*names, manifest)
    if source.is_symlink() or {p.name for p in source.iterdir()} != set(files):
        raise SystemExit("Expected only the Windows release files")
    data = {}
    for name in files:
        path = source / name
        if not path.is_file() or path.is_symlink():
            raise SystemExit(f"Expected a regular file: {name}")
        data[name] = path.read_bytes()
    checksums = "".join(f"{digest(data[name])}  {name}\n" for name in names).encode()
    if data[manifest] != checksums:
        raise SystemExit("The Windows package does not match SHA256SUMS")

    version = Path("pulsar/client/VERSION").read_text(encoding="ascii").strip()
    commit = subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip()
    expected = (f"Aboard {version}, mpakfm/aboard {commit}\n"
                "Windows x64 offline team CLI. Based on leonidas1712/aboard v0.1.7.\n")
    if data["BUILD.txt"] != expected.encode():
        raise SystemExit("Wrong version or source commit")
    template = Path("pulsar/client/install-windows.ps1.in").read_bytes()
    script = template.replace(b"@VERSION@", version.encode()).replace(b"@SHA256@", digest(data["aboard.exe"]).encode())
    if data["install-windows.ps1"] != script:
        raise SystemExit("Installer does not pin this executable and version")
    if data["LICENSE"] != Path("LICENSE").read_bytes() or data["START-HERE.md"] != Path("pulsar/windows/install.md").read_bytes():
        raise SystemExit("Wrong license or installation guide")
    tag = "mpakfm-" + version.replace("+mpakfm.", ".")
    guide = data["START-HERE.md"].decode("utf-8")
    if f"aboard {version}" not in guide or f"/download/{tag}/aboard-windows-amd64.zip" not in guide:
        raise SystemExit("Installation guide must name the packaged version and its release ZIP")

    output.mkdir()
    target = output / "aboard-windows-amd64.zip"
    with zipfile.ZipFile(target, "x") as archive:
        for name in files:
            entry = zipfile.ZipInfo(name, (1980, 1, 1, 0, 0, 0))
            entry.create_system = 3
            entry.external_attr = (0o100755 if name == "aboard.exe" else 0o100644) << 16
            archive.writestr(entry, data[name], compress_type=zipfile.ZIP_DEFLATED)
    checksum = f"{digest(target.read_bytes())}  {target.name}\n"
    target.with_suffix(".zip.sha256").write_bytes(checksum.encode("ascii"))
    print(checksum, end="")


if __name__ == "__main__":
    if len(sys.argv) != 3:
        raise SystemExit("Usage: pack-windows.py PACKAGE_DIR NEW_OUTPUT_DIR")
    pack(Path(sys.argv[1]), Path(sys.argv[2]))
