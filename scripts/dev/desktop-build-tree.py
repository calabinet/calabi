#!/usr/bin/env python3
"""Copy the current desktop build inputs into a private, writable source tree."""
import argparse
import os
import re
import shutil
import subprocess
from pathlib import Path


def prepare(root, destination):
    root = root.resolve()
    destination = destination.resolve()
    if destination == root or (root in destination.parents and root / "dist" not in destination.parents):
        raise ValueError("desktop build tree must be outside the source checkout or under its ignored dist directory")
    if destination.exists():
        raise ValueError("desktop build tree already exists")

    # Keep the workspace's module graph, including modules not imported directly
    # by the desktop daemon. Cargo also resolves resources relative to this tree.
    modules = re.findall(r"(?m)^\s*(?:use\s+)?(\./[^\s)]+)\s*(?://[^\n]*)?$",
                         (root / "go.work").read_text(encoding="utf-8"))
    inputs = {"go.work", "go.work.sum", "VERSION", "apps/client-desktop",
              "tools/win-remote-agent", "tools/rdp-p0",
              "tools/win-virtual-display/driver", "tools/win-virtual-display/include",
              "tools/win-virtual-display/probe", "tools/win-virtual-display/scripts",
              "scripts/gen-desktop-icons.ps1", "scripts/gen-desktop-icons.sh",
              "scripts/updatekit", "scripts/gen-source-icon"}
    for module in modules:
        path = Path(module)
        if path.is_absolute() or ".." in path.parts:
            raise ValueError(f"workspace module is outside the source checkout: {module}")
        inputs.add(path.as_posix())
    if (root / ".git").exists():
        # Read working-tree bytes (including new, non-ignored source files),
        # never the index or HEAD. A second session may already have edits.
        files = subprocess.check_output(["git", "-C", str(root), "ls-files", "-z",
                                         "--cached", "--others", "--exclude-standard",
                                         "--", *sorted(inputs)])
        names = {Path(name.decode("utf-8")) for name in files.split(b"\0") if name}
        names.add(Path("go.work.sum"))
    else:
        # Source archives also support the desktop build scripts without Git.
        names = set()
        for name in inputs:
            path = root / name
            if path.is_dir():
                for directory, dirs, files in os.walk(path):
                    dirs[:] = [name for name in dirs if name not in
                               {"node_modules", "target", ".git", "__pycache__"}]
                    names.update((Path(directory) / file).relative_to(root) for file in files)
            else:
                names.add(Path(name))

    destination.mkdir(parents=True)
    for name in sorted(names):
        source = root / name
        if not source.is_file():
            continue
        target = destination / name
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(source, target)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, required=True)
    parser.add_argument("--destination", type=Path, required=True)
    args = parser.parse_args()
    prepare(args.root, args.destination)
