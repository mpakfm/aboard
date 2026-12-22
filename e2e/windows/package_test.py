"""Check the exact Windows release candidate without executing it."""
import hashlib
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import zipfile


def check(source, work):
    pack = Path("pulsar/client/pack-windows.py")
    archive = "aboard-windows-amd64.zip"
    payload = {"aboard.exe", "install-windows.ps1", "LICENSE", "BUILD.txt", "START-HERE.md", "SHA256SUMS"}

    def run(folder, dest, success):
        result = subprocess.run([sys.executable, pack, folder, dest], capture_output=True)
        if (result.returncode == 0) != success:
            raise RuntimeError(f"unexpected packaging result for {dest.name}: {result.stderr!r}")

    run(source, work / "one", True)
    run(source, work / "two", True)
    blob = work / "one" / archive
    digest = hashlib.sha256(blob.read_bytes()).hexdigest()
    assert (work / "two" / archive).read_bytes() == blob.read_bytes()
    assert (work / "one" / (archive + ".sha256")).read_text() == f"{digest}  {archive}\n"
    with zipfile.ZipFile(blob) as z:
        assert len(z.infolist()) == len(payload) and set(z.namelist()) == payload
        assert z.testzip() is None
        for name in payload:
            assert z.read(name) == (source / name).read_bytes()
    run(source, work / "one", False)
    assert hashlib.sha256(blob.read_bytes()).hexdigest() == digest
    bad = work / "bad"
    shutil.copytree(source, bad)
    extra = bad / "unrelated.txt"
    extra.write_text("must not be published")
    run(bad, work / "extra", False)
    extra.unlink()
    for name in sorted(payload):
        with (bad / name).open("ab") as f:
            f.write(b"changed")
        run(bad, work / ("tampered-" + name), False)
        shutil.copyfile(source / name, bad / name)
    # A consistent manifest from the wrong checkout must not pass.
    build = bad / "BUILD.txt"
    metadata = build.read_bytes()
    build.write_bytes(metadata.replace(b"mpakfm/aboard ", b"mpakfm/aboard 0", 1))
    sums = bad / "SHA256SUMS"
    sums.write_bytes(sums.read_bytes().replace(hashlib.sha256(metadata).hexdigest().encode(),
                                               hashlib.sha256(build.read_bytes()).hexdigest().encode()))
    run(bad, work / "stale", False)
    build.write_bytes(metadata + b"unexpected extra data\n")
    sums.write_bytes((source / "SHA256SUMS").read_bytes().replace(hashlib.sha256(metadata).hexdigest().encode(),
                                                              hashlib.sha256(build.read_bytes()).hexdigest().encode()))
    run(bad, work / "extra-metadata", False)


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as temp:
        check(Path(sys.argv[1]), Path(temp))
    print("Windows package contents, checksums, reproducibility and rejection tests passed")
