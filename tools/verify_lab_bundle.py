#!/usr/bin/env python3
"""Read a trusted-source lab ZIP without extracting or running its contents."""
import argparse
from hashlib import sha256
import json
import os
from pathlib import Path
import re
import stat
import sys
from zipfile import BadZipFile, ZIP_DEFLATED, ZipFile

TARGETS = {"linux-amd64": "device-workbench", "windows-amd64": "device-workbench.exe"}
SUPPORT = ("docs/lab-install.md", "docs/protocol.md", "docs/lab-operator-checklist.md", "tools/lab_backup.py")
MAX_ARCHIVE = 32 << 20
MAX_BINARY = 48 << 20
MAX_TEXT = 256 << 10


def _json_object(pairs):
    result = {}
    for k, v in pairs:
        if k in result:
            raise ValueError("duplicate build manifest field")
        result[k] = v
    return result


def _read_member(bundle, info, size, expected, header=None):
    if info.file_size != size:
        raise ValueError("member length differs from build manifest")
    h = sha256()
    n = 0
    with bundle.open(info) as entry:
        if header:
            prefix = entry.read(len(header))
            if prefix != header:
                raise ValueError("executable header does not match target")
            h.update(prefix)
            n += len(prefix)
        for block in iter(lambda: entry.read(64 << 10), b""):
            n += len(block)
            if n > size:
                raise ValueError("member exceeds declared size")
            h.update(block)
    if n != size or h.hexdigest() != expected:
        raise ValueError("member SHA-256 mismatch")


def verify(path, digest, target, *, commit=None, tree=None):
    if not isinstance(digest,str) or not re.fullmatch(r"[a-fA-F0-9]{64}",digest):
        raise ValueError("supply the expected ZIP SHA-256 from a trusted source")
    if target not in TARGETS:
        raise ValueError("unsupported lab bundle target")
    for value in (commit,tree):
        if value is not None and not re.fullmatch(r"[a-f0-9]{40}",value):
            raise ValueError("invalid expected source identity")
    executable = TARGETS[target]
    payload = {executable,*(Path(name).name for name in SUPPORT)}
    before = path.lstat()
    if not stat.S_ISREG(before.st_mode):
        raise ValueError("ZIP must be an ordinary file")
    with path.open("rb") as source:
        opened=os.fstat(source.fileno())
        if not stat.S_ISREG(opened.st_mode) or not os.path.samestat(before,opened):
            raise ValueError("ZIP changed while opening")
        h = sha256()
        n = 0
        for block in iter(lambda: source.read(64 << 10), b""):
            n += len(block)
            if n > MAX_ARCHIVE:
                raise ValueError("ZIP exceeds lab size limit")
            h.update(block)
        if h.hexdigest() != digest.lower():
            raise ValueError("ZIP SHA-256 does not match the expected checksum")
        source.seek(0)
        with ZipFile(source) as bundle:
            rows = bundle.infolist()
            if len(rows) != len(payload) + 1 or {r.filename for r in rows} != payload | {"build.json"}:
                raise ValueError("ZIP member inventory does not match the lab bundle")
            for r in rows:
                cap = MAX_BINARY if r.filename == executable else MAX_TEXT
                mode = r.external_attr >> 16
                want = 0o755 if r.filename == executable else 0o644
                if (r.filename != r.orig_filename or r.create_system != 3 or mode != (stat.S_IFREG | want)
                        or r.compress_type != ZIP_DEFLATED or r.flag_bits & 1 or not 0 < r.file_size <= cap):
                    raise ValueError("ZIP member type, mode or size is not expected")
            raw = bundle.read("build.json")
            manifest = json.loads(raw, object_pairs_hook=_json_object)
            if not isinstance(manifest,dict) or set(manifest) != {"build","commit","tree","go","target","files"}:
                raise ValueError("invalid build manifest")
            if manifest["build"] != "local-simulation-only" or manifest["target"] != target:
                raise ValueError("lab build scope or target differs")
            for key, expected in (("commit",commit),("tree",tree)):
                value = manifest[key]
                if not isinstance(value,str) or not re.fullmatch(r"[a-f0-9]{40}",value) or expected and value != expected:
                    raise ValueError("build source identity differs")
            if not isinstance(manifest["go"],str) or not re.fullmatch(r"go[0-9]+\.[0-9]+\.[0-9]+",manifest["go"]):
                raise ValueError("invalid declared Go version")
            members = manifest["files"]
            if not isinstance(members,dict) or set(members) != payload:
                raise ValueError("build manifest does not account for every member")
            for name in sorted(payload):
                e = members[name]
                if (not isinstance(e,dict) or set(e) != {"size","sha256"} or type(e["size"]) is not int
                        or not isinstance(e["sha256"],str) or not re.fullmatch(r"[a-f0-9]{64}",e["sha256"])):
                    raise ValueError("invalid build manifest member record")
                header = None
                if name == executable:
                    header = b"\x7fELF\x02" if target == "linux-amd64" else b"MZ"
                _read_member(bundle,bundle.getinfo(name),e["size"],e["sha256"],header)
        final=os.fstat(source.fileno())
        if (final.st_size,final.st_mtime_ns,final.st_ctime_ns)!=(opened.st_size,opened.st_mtime_ns,opened.st_ctime_ns):
            raise ValueError("ZIP changed during verification")
    return {"sha256":digest.lower(),"target":target,"commit":manifest["commit"],
            "tree":manifest["tree"],"members":len(payload)+1,"runtimeVerified":False}


def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("archive",type=Path)
    parser.add_argument("--expected-sha256",required=True)
    parser.add_argument("--target",choices=sorted(TARGETS),required=True)
    parser.add_argument("--commit")
    parser.add_argument("--tree")
    args=parser.parse_args()
    try:
        out=verify(args.archive,args.expected_sha256,args.target,commit=args.commit,tree=args.tree)
    except (BadZipFile,OSError,ValueError,RuntimeError) as e:
        message=str(e) if type(e) is ValueError else "could not read a valid lab ZIP"
        parser.exit(2,message+"\n")
    print(json.dumps(out,sort_keys=True))


if __name__ == "__main__":
    sys.exit(main())
