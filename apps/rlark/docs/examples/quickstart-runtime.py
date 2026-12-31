"""Prepare a private Quick Start directory without deleting existing files."""

import os
from pathlib import Path
import sys


def prepare(directory):
    root = Path(directory).expanduser()
    if not root.is_absolute() or root.is_symlink() or root.resolve() in (Path("/"), Path.home().resolve()):
        raise SystemExit("Use an absolute, dedicated RLARK_RUNTIME_DIR without a symlink.")
    root.mkdir(mode=0o700, parents=True, exist_ok=True)
    if root.stat().st_uid != os.getuid() or root.stat().st_mode & 0o022:
        raise SystemExit("RLARK_RUNTIME_DIR must be owned by you and writable only by you.")
    marker = root / ".rlark-quickstart"
    identity = f"rlark-quickstart-v1 {root.resolve()}\n"
    if any(root.iterdir()):
        if marker.is_symlink() or not marker.is_file() or marker.read_text() != identity:
            raise SystemExit("Unrecognized RLARK_RUNTIME_DIR. Choose a new empty directory.")
        if any(path.is_symlink() for path in root.iterdir()):
            raise SystemExit("Remove symlinks from the Quick Start directory before rerunning.")
    else:
        with marker.open("x") as handle:
            handle.write(identity)
    print(root.resolve())


if __name__ == "__main__":
    prepare(sys.argv[1])
