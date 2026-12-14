#!/usr/bin/env python3
"""Inspect only tracked blobs of the exact DeviceWorkbench release candidate."""
import json
from pathlib import Path, PurePosixPath
import re
import subprocess

ROOT = Path(__file__).resolve().parents[1]
TOP = {".gitignore", "README.md", "go.mod", "go.sum"}
DIRS = {
    "cmd": {".go"}, "control": {".go"}, "docs": {".md"}, "lab": {".go"},
    "mapping": {".go"}, "protocol": {".go"}, "storage": {".go", ".sql", ".md"},
    "tools": {".py", ".cjs"},
}
PATH = re.compile(r"[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)*\Z")
CONCERNS = re.compile(
    r"-----BEGIN (?:[A-Z]+ )*PRIVATE KEY-----|"
    r"\b(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,}|AKIA[A-Z0-9]{16})\b"
)
MD_LINKS = re.compile(r"\]\(([^)]+)\)")


def git(*args):
    return subprocess.check_output(["git", *args], cwd=ROOT)


def inspect():
    if Path(git("rev-parse", "--show-toplevel").decode().strip()).resolve() != ROOT:
        raise ValueError("release check must run from DeviceWorkbench")
    commit = git("rev-parse", "HEAD").decode().strip()
    if git("status", "--porcelain=v1", "--untracked-files=all"):
        raise ValueError("refusing a dirty checkout")
    tree = git("rev-parse", commit + "^{tree}").decode().strip()
    inventory = git("ls-tree", "-lr", "-z", commit).split(b"\0")
    sources = {}
    for item in filter(None, inventory):
        meta, raw_path = item.decode("utf-8").split("\t", 1)
        mode, kind, digest, size = meta.split()
        path = PurePosixPath(raw_path)
        if (
            mode not in {"100644", "100755"} or kind != "blob" or not PATH.fullmatch(raw_path)
            or any(p in {"..", "."} or p.startswith(".") for p in path.parts) and raw_path != ".gitignore"
            or not (raw_path in TOP or (len(path.parts) > 1 and path.suffix in DIRS.get(path.parts[0], ())))
            or int(size) > 512 * 1024
        ):
            raise ValueError(f"path not allowed in release source: {raw_path}")
        data = git("cat-file", "blob", digest)
        text = data.decode("utf-8")
        if b"\0" in data or CONCERNS.search(text):
            raise ValueError(f"unexpected content in {raw_path}; review before publishing")
        sources[raw_path] = text
    required = TOP | {"docs/lab-install.md", "docs/lab-features.md", "docs/protocol.md",
                      "docs/lab-operator-checklist.md", "cmd/device-workbench/main.go"}
    if not required <= sources.keys():
        raise ValueError("required documentation or executable source is missing")
    for name, text in sources.items():
        if not name.endswith(".md"):
            continue
        for link in MD_LINKS.findall(text):
            rel = link.split("#", 1)[0]
            if not rel or rel.startswith("https://"):
                continue
            target = (PurePosixPath(name).parent / rel).as_posix()
            if target not in sources:
                raise ValueError(f"missing tracked documentation link in {name}: {rel}")
    return {"commit": commit, "tree": tree, "trackedTextFiles": len(sources),
            "runtimeVerified": False, "uploaded": False}


if __name__ == "__main__":
    try:
        print(json.dumps(inspect(), sort_keys=True))
    except (ValueError, subprocess.CalledProcessError) as error:
        raise SystemExit("release source check refused: " + str(error))
