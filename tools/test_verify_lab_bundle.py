"""Use actual freshly built bundles for offline package verification."""
import argparse
from hashlib import sha256
import json
from pathlib import Path
import tempfile
from zipfile import ZipFile

from verify_lab_bundle import TARGETS, verify


def check(directory):
    expected = {}
    for line in (directory / "SHA256SUMS").read_text().splitlines():
        digest, filename = line.split(None,1)
        expected[filename.strip()] = digest
    summaries = {}
    for target in TARGETS:
        file = f"device-workbench-lab-{target}.zip"
        report=verify(directory/file,expected[file],target)
        summaries[target]=report
        assert report["runtimeVerified"] is False and report["members"]==6
    assert len({r["commit"] for r in summaries.values()})==1
    assert len({r["tree"] for r in summaries.values()})==1
    name="device-workbench-lab-linux-amd64.zip"
    archive=directory/name

    def refuses(path, digest, target, message, **options):
        try:
            verify(path,digest,target,**options)
        except ValueError as err:
            assert message in str(err), str(err)
        else:
            raise AssertionError("Unexpected pass: "+message)

    refuses(archive,"0"*64,"linux-amd64","ZIP SHA-256")
    refuses(archive,expected[name],"windows-amd64","member inventory")
    refuses(archive,expected[name],"linux-amd64","source identity",commit="0"*40)
    with ZipFile(archive) as z:
        before=[(i,z.read(i)) for i in z.infolist()]
    with tempfile.TemporaryDirectory(prefix="dw-package-fixtures-") as temp:
        path=Path(temp)/"not-a-release.zip"
        fixtures={"extra member":"member inventory","changed text":"member SHA-256",
                  "duplicate manifest field":"duplicate build manifest field"}
        for shape, error in fixtures.items():
            with ZipFile(path,"w") as z:
                for i,data in before:
                    if shape=="changed text" and i.filename=="protocol.md":
                        data=bytes((data[0]^1,))+data[1:]
                    if shape=="duplicate manifest field" and i.filename=="build.json":
                        data=data.replace(b"{",b'{"build":"test",',1)
                    z.writestr(i,data)
                if shape=="extra member":
                    z.writestr("notes.txt","Only a disposable test fixture")
            # A new outer hash does not make a structurally invalid bundle valid.
            refuses(path,sha256(path.read_bytes()).hexdigest(),"linux-amd64",error)
    print(json.dumps(summaries,sort_keys=True))


if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("directory",type=Path)
    check(p.parse_args().directory)
