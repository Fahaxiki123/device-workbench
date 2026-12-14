#!/usr/bin/env python3
"""Build offline, source-bound local simulation bundles. Never deploy."""
import argparse
from hashlib import sha256
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess
import tempfile
from zipfile import ZIP_DEFLATED, ZipFile, ZipInfo

from verify_lab_bundle import SUPPORT, TARGETS, verify

ROOT = Path(__file__).resolve().parents[1]
EPOCH = (1980, 1, 1, 0, 0, 0)


def command(*args, env=None):
    return subprocess.run(args, cwd=ROOT, env=env, check=True,
                          capture_output=True, text=True, encoding="utf-8").stdout.strip()


def source_identity():
    if Path(command("git", "rev-parse", "--show-toplevel")).resolve() != ROOT:
        raise ValueError("run from the verified DeviceWorkbench checkout")
    if command("git", "status", "--porcelain=v1", "--untracked-files=all"):
        raise ValueError("refusing to build from a dirty checkout")
    commit = command("git", "rev-parse", "HEAD")
    tree = command("git", "rev-parse", "HEAD^{tree}")
    if not all(re.fullmatch(r"[0-9a-f]{40}", v) for v in (commit, tree)):
        raise ValueError("unsupported source identity")
    return commit, tree


def reserve_destination(value):
    dest = value.resolve()
    if dest == ROOT or ROOT in dest.parents:
        raise ValueError("use a new output directory outside the checkout")
    if dest.exists() or not dest.parent.is_dir():
        raise ValueError("output directory must not exist and its parent must exist")
    return dest


def provenance(path, target, commit, env):
    info = command("go", "version", "-m", str(path), env=env)
    props = {}
    for line in info.splitlines()[1:]:
        parts = line.strip().split("\t")
        if len(parts) == 2 and parts[0] == "build" and "=" in parts[1]:
            key, value = parts[1].split("=", 1)
            props[key] = value
    platform, arch = target.split("-")
    expected = {"GOOS": platform, "GOARCH": arch, "GOAMD64": "v1", "vcs": "git",
                "vcs.modified": "false", "vcs.revision": commit, "CGO_ENABLED": "0"}
    for key, value in expected.items():
        if props.get(key) != value:
            raise ValueError(f"{target} executable failed provenance check for {key}")


def entry(bundle, name, data, mode):
    item = ZipInfo(name, EPOCH)
    item.create_system = 3
    item.external_attr = (stat.S_IFREG | mode) << 16
    item.compress_type = ZIP_DEFLATED
    bundle.writestr(item, data, compresslevel=9)


def package(dest):
    commit, tree = source_identity()
    env = dict(os.environ)
    env.update(GOENV="off", GOFLAGS="", GOPROXY="off", GOTOOLCHAIN="local",
               GOWORK="off", CGO_ENABLED="0", GOAMD64="v1", GOEXPERIMENT="")
    go_version = command("go", "version", env=env).split()[2]
    # The export allowlist is explicit. Never read .env, runtime data, or WAL.
    docs = [(Path(name).name, (ROOT / name).read_bytes(), 0o644) for name in SUPPORT]
    archives = []
    with tempfile.TemporaryDirectory(prefix=".device-workbench-build-", dir=dest.parent) as temp:
        work = Path(temp)
        for target in TARGETS:
            platform, arch = target.split("-")
            e = dict(env, GOOS=platform, GOARCH=arch)
            name = "device-workbench.exe" if platform == "windows" else "device-workbench"
            executable = work / name
            command("go", "build", "-mod=readonly", "-trimpath", "-buildvcs=true",
                    "-o", str(executable), "./cmd/device-workbench", env=e)
            provenance(executable, target, commit, e)
            contents = [(name, executable.read_bytes(), 0o755), *docs]
            manifest = {
                "build": "local-simulation-only", "commit": commit, "tree": tree,
                "go": go_version, "target": target, "files": {
                    n: {"sha256": sha256(data).hexdigest(), "size": len(data)} for n, data, _ in contents
                },
            }
            archive = work / f"device-workbench-lab-{target}.zip"
            with ZipFile(archive, "w") as bundle:
                for n, data, mode in contents:
                    entry(bundle, n, data, mode)
                metadata = (json.dumps(manifest, sort_keys=True, indent=2) + "\n").encode()
                entry(bundle, "build.json", metadata, 0o644)
            digest = sha256(archive.read_bytes()).hexdigest()
            verify(archive,digest,target,commit=commit,tree=tree)
            archives.append((archive.name,digest))
            executable.unlink()
        if source_identity() != (commit, tree):
            raise ValueError("source changed while building")
        # Hold output until both targets and their provenance checks have passed.
        out = work / "complete"
        out.mkdir()
        for filename, _ in archives:
            shutil.move(work / filename, out / filename)
        (out / "SHA256SUMS").write_text("".join(f"{digest}  {filename}\n" for filename, digest in archives),
                                       encoding="ascii", newline="\n")
        # Reserve the destination with mkdir so even a pre-existing empty path
        # is never replaced. Failed publication has no ready manifest.
        dest.mkdir()
        for filename, _ in archives:
            os.link(out / filename, dest / filename)
        os.link(out / "SHA256SUMS", dest / "SHA256SUMS")
    print(f"{commit} {tree}: {dest}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("destination", type=Path, help="new directory outside the source checkout")
    args = parser.parse_args()
    try:
        package(reserve_destination(args.destination))
    except subprocess.CalledProcessError as error:
        # Common cause: offline Go module cache not ready. No deployment or network fallback.
        parser.exit(2, f"build command failed (exit {error.returncode}): {error.stderr.strip()}\n")
    except (OSError, ValueError) as error:
        parser.exit(2, f"bundle refused: {error}\n")


if __name__ == "__main__":
    main()
