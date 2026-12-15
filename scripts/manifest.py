import hashlib
import json
from pathlib import Path
import subprocess
import sys


def describe(path):
    with path.open("rb") as f:
        if f.read(4) != b"\x7fELF":
            sys.exit(f"Not ELF: {path}")
        f.seek(0)
        digest = hashlib.sha256()
        for chunk in iter(lambda: f.read(1024 * 1024), b""):
            digest.update(chunk)
        return {"file": path.name, "size_bytes": f.tell(), "sha256": digest.hexdigest()}


if not sys.argv[1:]:
    sys.exit("Missing architectures")
manifest = {
    "version": Path("VERSION").read_text().strip(),
    "git_sha": subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip(),
    "architectures": {
        arch: [describe(Path(".build") / f"{name}-{arch}")
               for name in ("wellboard", "profile", "wellboard-core")]
        for arch in sys.argv[1:]
    },
}
output = Path("dist/manifest.json")
output.parent.mkdir(exist_ok=True)
output.write_text(json.dumps(manifest, indent=2) + "\n")
