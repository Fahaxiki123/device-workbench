#!/usr/bin/env python3
"""Back up synthetic DeviceWorkbench PostgreSQL and restore to a fresh local lab."""
import argparse
from hashlib import sha256
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess
import sys
import tempfile

SCHEMAS = ("workbench", "workbench_deploy", "workbench_lab", "workbench_lab_data")
FORMAT = "deviceworkbench-loopback-pg16-v1"
ARCHIVE = "lab.pgdump"
MANIFEST = "backup.json"
MARKER = "SELECT marker FROM workbench_lab.owner"
EMPTY = """SELECT NOT EXISTS (
    SELECT 1 FROM pg_namespace
    WHERE nspname NOT IN ('public','information_schema') AND left(nspname,3)<>'pg_'
    UNION ALL SELECT 1 FROM pg_class c JOIN pg_namespace n ON c.relnamespace=n.oid
    WHERE n.nspname='public'
    UNION ALL SELECT 1 FROM pg_extension WHERE extname<>'plpgsql'
    UNION ALL SELECT 1 FROM pg_proc p JOIN pg_namespace n ON p.pronamespace=n.oid
    WHERE n.nspname='public'
    UNION ALL SELECT 1 FROM pg_type t JOIN pg_namespace n ON t.typnamespace=n.oid
    WHERE n.nspname='public')"""
EXPECTED_MARKER = "deviceworkbench-loopback-only-v1"


class Lab:
    def __init__(self, pg_bin, port, user, password):
        if not 1 <= port <= 65535 or not re.fullmatch(r"[a-zA-Z_][a-zA-Z0-9_-]{0,62}", user):
            raise ValueError("use a valid explicit port and dedicated database username")
        if not password:
            raise ValueError("set the database password in the current session environment")
        if not pg_bin.is_dir():
            raise ValueError("PostgreSQL 16 binary directory not found")
        self.bin = pg_bin.resolve()
        self.args = ["--host=127.0.0.1", f"--port={port}", f"--username={user}",
                     "--dbname=dw_lab", "--no-password"]
        # Do not inherit settings that can send a loopback connection elsewhere,
        # or forward credentials unrelated to this dedicated database account.
        keep = {"PATH", "SYSTEMROOT", "WINDIR", "TMP", "TEMP", "TMPDIR", "LD_LIBRARY_PATH"}
        self.env = {k: v for k, v in os.environ.items() if k.upper() in keep}
        self.env.update(PGPASSWORD=password, PGSSLMODE="disable", PGCONNECT_TIMEOUT="5",
                        PGAPPNAME="deviceworkbench-lab-backup", PGCLIENTENCODING="UTF8")

    def call(self, program, *args, connect=True):
        path = self.bin / (program + (".exe" if os.name == "nt" else ""))
        result = subprocess.run([str(path), *(self.args if connect else ()), *args],
                                env=self.env, capture_output=True, check=False)
        if result.returncode != 0:
            raise ValueError(f"{program} failed ({result.returncode}); operation not accepted")
        return result.stdout.decode("utf-8", errors="strict").strip()

    def sql(self, query):
        return self.call("psql", "-XAt", "--set=ON_ERROR_STOP=1", "--command", query)

    def check_version(self):
        for executable in ("psql", "pg_dump", "pg_restore"):
            if not re.search(r"\(PostgreSQL\) 16(?:\.|\b)", self.call(executable, "--version", connect=False)):
                raise ValueError("use PostgreSQL 16 client tools")
        if self.sql("SHOW server_version_num")[:2] != "16":
            raise ValueError("only PostgreSQL 16 lab databases are accepted")

    def verify_lab(self):
        if self.sql(MARKER) != EXPECTED_MARKER:
            raise ValueError("database is not a DeviceWorkbench synthetic lab")
        if self.sql("SELECT count(*) FROM pg_namespace WHERE nspname IN "
                    "('workbench','workbench_deploy','workbench_lab','workbench_lab_data')") != "4":
            raise ValueError("lab schema is incomplete")


def fingerprint(path):
    with path.open("rb") as src:
        digest = sha256()
        size = 0
        for block in iter(lambda: src.read(1 << 20), b""):
            size += len(block)
            digest.update(block)
    return {"sha256": digest.hexdigest(), "bytes": size}


def backup(lab, path):
    lab.check_version()
    lab.verify_lab()
    path.mkdir(mode=0o700)
    try:
        archive = path / ARCHIVE
        with open(archive, "xb", opener=_private_open):
            pass
        lab.call("pg_dump", "--format=custom", "--no-owner", "--no-privileges", "--lock-wait-timeout=5s",
                 *(f"--schema={name}" for name in SCHEMAS), "--file", str(archive))
        with archive.open("r+b") as f:
            os.fsync(f.fileno())
        data = {"format": FORMAT, "content": fingerprint(archive)}
        if data["content"]["bytes"] <= 0:
            raise ValueError("empty backup archive")
        with open(path / (MANIFEST + ".part"), "xb", opener=_private_open) as f:
            f.write((json.dumps(data, sort_keys=True) + "\n").encode("ascii"))
            f.flush()
            os.fsync(f.fileno())
        (path / (MANIFEST + ".part")).rename(path / MANIFEST)
    except BaseException:
        shutil.rmtree(path)
        raise


def _private_open(path, flags):
    return os.open(path, flags, 0o600)


def _ordinary_open(path):
    # Keep verification on the exact ordinary file opened. Never use mutable
    # manifest paths to choose a file, or parse/restore symlink targets.
    before = path.lstat()
    if not stat.S_ISREG(before.st_mode):
        raise ValueError("backup entries must be ordinary files")
    flags = os.O_RDONLY | getattr(os, "O_BINARY", 0) | getattr(os, "O_NOFOLLOW", 0)
    flags |= getattr(os, "O_NONBLOCK", 0)
    fd = os.open(path, flags)
    try:
        after = os.fstat(fd)
        if not stat.S_ISREG(after.st_mode) or not os.path.samestat(before, after):
            raise ValueError("backup entry changed while opening")
        return os.fdopen(fd,"rb")
    except BaseException:
        os.close(fd)
        raise


def _manifest(source):
    if not stat.S_ISDIR(source.lstat().st_mode) or source.is_symlink():
        raise ValueError("backup directory must not be a symbolic link")
    with _ordinary_open(source / MANIFEST) as f:
        raw = f.read(4097)
    if len(raw) > 4096:
        raise ValueError("oversized backup manifest")
    def unique(pairs):
        result = {}
        for key, value in pairs:
            if key in result:
                raise ValueError("duplicate backup manifest field")
            result[key] = value
        return result
    manifest = json.loads(raw, object_pairs_hook=unique)
    if not isinstance(manifest, dict) or set(manifest) != {"format", "content"} or manifest["format"] != FORMAT:
        raise ValueError("unsupported backup manifest")
    data = manifest["content"]
    if (not isinstance(data, dict) or set(data) != {"sha256", "bytes"} or type(data["bytes"]) is not int
        or data["bytes"] < 5 or not isinstance(data["sha256"], str)
        or not re.fullmatch(r"[a-f0-9]{64}", data["sha256"])):
        raise ValueError("invalid backup size or checksum metadata")
    return data


def verify_archive(source, output=None):
    """Check manifest and payload without a database or archive execution."""
    expected = _manifest(source)
    with _ordinary_open(source / ARCHIVE) as f:
        if os.fstat(f.fileno()).st_size != expected["bytes"]:
            raise ValueError("backup size or SHA-256 mismatch")
        head = f.read(5)
        if head != b"PGDMP":
            raise ValueError("backup does not have the PostgreSQL custom archive header")
        digest = sha256(head)
        size = len(head)
        if output is not None:
            output.write(head)
        while size < expected["bytes"]:
            block = f.read(min(1 << 20, expected["bytes"] - size))
            if not block:
                break
            size += len(block)
            digest.update(block)
            if output is not None:
                output.write(block)
        if size != expected["bytes"] or f.read(1) or digest.hexdigest() != expected["sha256"]:
            raise ValueError("backup size or SHA-256 mismatch")
    return {"format":FORMAT,"content":expected,"restoreVerified":False}


def restore(lab, source):
    # Check and copy simultaneously. pg_restore sees the verified private
    # snapshot, even if the original backup directory changes later.
    with tempfile.TemporaryDirectory(prefix="dw-lab-restore-") as temporary:
        archive = Path(temporary) / ARCHIVE
        with open(archive, "xb", opener=_private_open) as outgoing:
            verify_archive(source, outgoing)
        lab.check_version()
        if lab.sql(EMPTY) != "t":
            raise ValueError("restore requires a newly created empty dw_lab; refusing overwrite")
        lab.call("pg_restore", "--single-transaction", "--exit-on-error", "--no-owner",
                 "--no-privileges", str(archive))
        # If post-check fails/fails to connect, never promote this instance.
        lab.verify_lab()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--pg-bin", type=Path)
    parser.add_argument("--port", type=int)
    parser.add_argument("--user")
    parser.add_argument("operation", choices=("backup", "restore", "verify"))
    parser.add_argument("directory", type=Path)
    args = parser.parse_args()
    try:
        if args.operation == "verify":
            if any(value is not None for value in (args.pg_bin,args.port,args.user)):
                raise ValueError("offline verification does not use database connection options")
            print(json.dumps(verify_archive(args.directory.absolute()),sort_keys=True))
            return 0
        if any(value is None for value in (args.pg_bin,args.port,args.user)):
            raise ValueError("backup and restore require --pg-bin, --port and --user")
        password = os.environ.get("DW_LAB_BACKUP_PASSWORD","")
        lab = Lab(args.pg_bin, args.port, args.user, password)
        if args.operation == "backup":
            backup(lab, args.directory.absolute())
        else:
            restore(lab, args.directory.absolute())
    except (OSError, ValueError) as e:
        print(str(e) if isinstance(e, ValueError) and not isinstance(e, json.JSONDecodeError)
              else "backup directory or operation failed", file=sys.stderr)
        return 1
    print(f"synthetic lab {args.operation} complete")
    return 0


if __name__ == "__main__":
    sys.exit(main())
