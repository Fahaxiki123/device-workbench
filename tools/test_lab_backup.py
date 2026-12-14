#!/usr/bin/env python3
"""Opt-in PG16 integration: isolated local clusters and actual gateway binary (Linux)."""
import argparse
from contextlib import ExitStack
from hashlib import sha256
from datetime import datetime, timedelta
import getpass
import json
import os
import re
from pathlib import Path
import secrets
import select
import shutil
import socket
import subprocess
import sys
import tempfile
import time
from urllib.error import HTTPError
from urllib.parse import urlsplit
from urllib.request import ProxyHandler, Request, build_opener


def unused_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def operator_checklist(app, origin, http):
    name = "lab-operator-checklist.md"
    source = Path(__file__).resolve().parents[1] / "docs" / name
    packaged = app.parent / name
    if (app.parent / "build.json").is_file():
        assert packaged.read_bytes() == source.read_bytes(), "bundle checklist drift"
    guide = source.read_text(encoding="utf-8")
    with http.open(origin + "/", timeout=5) as response:
        markup = response.read().decode("utf-8")
    for label in ("创建空表", "预览字段", "验证并保存模板", "读取此终端的映射",
                  "保存入库映射", "启动所选仿真采集", "手动送出一帧", "查看趋势",
                  "导出 CSV", "提交模拟指令", "不返回回执"):
        assert label in guide and label in markup, label
    assert "起始 (UTC，含)" in markup and "截止 (UTC，不含)" in markup
    assert 'id="compare-editor"' in markup and "各数据源独立取快照" in markup
    if shutil.which("node"):
        scripts = re.findall(r"<script>(.*?)</script>", markup, re.DOTALL)
        assert scripts
        subprocess.run(["node", "--check", "-"], input="\n".join(scripts), text=True, check=True, capture_output=True)
    formats = {"V2": ("v2", "TCP"), "旧版": ("legacy", "UDP")}
    orders = {"大端": "big", "小端": "little"}
    fixtures = []
    for row in re.findall(r"^\| ([0-9]+ .*?) \|$", guide, re.MULTILINE):
        address, layout, endian, head, tail, command, words, word, kind, reading = row.split(" | ")
        fmt, transport = formats[layout]
        frame, = re.findall(rf"\*\*{address}（{transport}）\*\*：`([A-F0-9]+)`", guide)
        fixtures.append((int(address), fmt, orders[endian], head, tail,
                         int(command), int(words), frame, int(word) - 1, kind, float(reading)))
    assert [(x[0], x[-1]) for x in fixtures] == [(303, 25.5), (404, 17)]
    return fixtures


def verify_operator_receipts(q):
    route = "/api/lab/simulated-control"
    view = q(route)
    assert view["device"] == 101 and view["binding"] == "101-indicator"
    for value, scenario, state in ((True, "normal", "applied"), (False, "missing", "unknown")):
        request = {"device": 101, "binding": view["binding"], "token": view["token"],
                   "on": value, "scenario": scenario}
        sent = q(route, request, 202)
        assert sent["state"] == "pending" and "observed" not in sent
        deadline = time.monotonic() + 4
        while True:
            view = q(route)
            if view["state"] == state:
                break
            assert view["state"] == "pending" and time.monotonic() < deadline, view
            time.sleep(.05)
        assert view["sequence"] == sent["sequence"] and view["requested"] is value
        if value:
            assert view["observed"] is True
        else:
            assert "observed" not in view


def main(pg, shared, app, *, soak=False, prior=None):
    backup_script = Path(__file__).with_name("lab_backup.py").resolve()
    if (app.parent / "build.json").is_file():
        packaged = app.parent / "lab_backup.py"
        assert packaged.read_bytes() == backup_script.read_bytes()
        backup_script = packaged
    def offline(path, expected=None, *, options=()):
        env = {k:v for k,v in os.environ.items() if not k.upper().startswith(("PG","DW_LAB"))}
        r = subprocess.run([sys.executable,backup_script,*options,"verify",path],
                           env=env,capture_output=True,text=True,timeout=15)
        if expected:
            assert r.returncode==1 and not r.stdout and expected in r.stderr,(r.returncode,r.stderr)
            return
        assert r.returncode==0 and not r.stderr,(r.returncode,r.stderr)
        data=json.loads(r.stdout)
        assert data["restoreVerified"] is False and set(data)=={"content","format","restoreVerified"}
        return data
    role = getpass.getuser()
    http = build_opener(ProxyHandler({}))

    with ExitStack() as cleanup:
        root = Path(cleanup.enter_context(tempfile.TemporaryDirectory(prefix="dw-backup-qa-")))
        passwords = {name: secrets.token_hex(16) for name in ("source", "target", "fresh", "layout_restore")}
        keys = {name: secrets.token_hex(32) for name in ("source", "target", "fresh", "layout_restore")}
        envs = {name: {**{k: v for k, v in os.environ.items() if not k.upper().startswith("PG")},
                       "PGPASSWORD": p, "DW_LAB_BACKUP_PASSWORD": p}
                for name, p in passwords.items()}

        def cluster(name):
            data = root / name
            alias = root / (name + ".password")
            alias.touch(mode=0o600)
            alias.write_text(passwords[name] + "\n", encoding="ascii")
            port = unused_port()
            subprocess.run([pg / "initdb", "-L", shared, "-D", data, "--no-locale", "-E", "UTF8",
                            "--auth-host=scram-sha-256", "--auth-local=peer", f"--pwfile={alias}"],
                           check=True, capture_output=True)
            cleanup.callback(subprocess.run, [pg / "pg_ctl", "-D", data, "-m", "fast", "stop"],
                             capture_output=True)
            subprocess.run([pg / "pg_ctl", "-D", data, "-l", root / (name + ".log"), "-w", "-o",
                            f"-h 127.0.0.1 -c unix_socket_directories='' -p {port}", "start"],
                           check=True, capture_output=True)
            sql(name, port, "CREATE DATABASE dw_lab", db="postgres")
            return port

        def sql(name, port, statement, db="dw_lab"):
            return subprocess.run([pg / "psql", "-XAt", "-h", "127.0.0.1", "-p", str(port), "-U", role,
                                   "-d", db, "-v", "ON_ERROR_STOP=1", "-c", statement], env=envs[name],
                                  check=True, capture_output=True, text=True).stdout.strip()

        def stop(process):
            if process.poll() is None:
                process.terminate()
                process.wait(timeout=10)
            process.stdout.close()
            process.stderr.close()

        reader_password = secrets.token_hex(24)

        def reader_config(port):
            return f"host=127.0.0.1 port={port} user=dw_qa_view dbname=dw_lab sslmode=disable password={reader_password}"

        def preflight(name, port, *, password=None, endpoint="127.0.0.1", operator_key=None,
                      expected=None, extras=()):
            secret = passwords[name] if password is None else password
            dsn = f"host={endpoint} port={port} user={role} dbname=dw_lab sslmode=disable password={secret}"
            sample_key = keys[name] if operator_key is None else operator_key
            config = {**envs[name], "DW_LAB_POSTGRES":dsn,"DW_LAB_OPERATOR_KEY":sample_key,
                      "DW_LAB_VIEWERS":"","DW_LAB_READ_POSTGRES":""}
            r = subprocess.run([app,"-postgres-lab","-edit-lab-profiles","-check-lab-config",*extras],
                               env=config,capture_output=True,text=True,timeout=7)
            outputs = r.stdout + r.stderr
            assert dsn not in outputs and secret not in outputs and sample_key not in outputs
            if expected is not None:
                assert r.returncode != 0 and not r.stdout and expected in r.stderr, (r.returncode,r.stderr)
            else:
                assert r.returncode == 0 and not r.stderr, (r.returncode,r.stderr)
                report = json.loads(r.stdout)
                assert report == {"database":"reachable","postgresMajor":16,
                                  "setup":report["setup"],"runtimeVerified":False}
                return report["setup"]

        def launch(name, port, wire=False, readers=None, binary=None):
            cfg = f"host=127.0.0.1 port={port} user={role} dbname=dw_lab sslmode=disable password={passwords[name]}"
            args = [app if binary is None else binary, "-postgres-lab", "-edit-lab-profiles"]
            if wire:
                args.extend(["-synthetic-udp-address", "404", "-synthetic-tcp-address", "303"])
            proc = subprocess.Popen(args,
                                    env={**envs[name], "DW_LAB_POSTGRES": cfg, "DW_LAB_OPERATOR_KEY": keys[name],
                                         "DW_LAB_VIEWERS": json.dumps(readers) if readers else "",
                                         "DW_LAB_READ_POSTGRES": reader_config(port) if readers else ""},
                                    stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
            cleanup.callback(stop, proc)
            assert select.select([proc.stdout], [], [], 10)[0], "gateway startup timed out"
            origin = proc.stdout.readline().strip()
            assert urlsplit(origin).hostname == "127.0.0.1", "gateway did not start on loopback"
            return proc, origin

        def request(origin, name, endpoint, value=None, expected=200, *, auth=True, request_origin=None, raw=False, bearer=None):
            data = None if value is None else json.dumps(value).encode()
            headers = {"Origin": request_origin or origin, "Content-Type": "application/json"}
            if auth:
                headers["Authorization"] = "Bearer " + (bearer if bearer is not None else keys[name])
            try:
                response = http.open(Request(origin + endpoint, data=data, headers=headers), timeout=5)
            except HTTPError as error:
                if error.code != expected:
                    raise
                response = error
            with response:
                body = response.read()
                assert response.status == expected
                return body if raw else json.loads(body) if body else None

        def tool(name, port, operation, output, failure=None):
            r = subprocess.run([sys.executable, backup_script, "--pg-bin", pg, "--port", str(port),
                                "--user", role, operation, output], env=envs[name],
                               capture_output=True, text=True, timeout=30)
            if failure is None:
                assert r.returncode == 0, r.stderr
            else:
                assert r.returncode == 1 and failure in r.stderr, (r.returncode, r.stderr)

        def wait_health(origin, name, predicate):
            deadline = time.monotonic() + 10
            while True:
                headers = {"Authorization": "Bearer " + keys[name]}
                try:
                    response = http.open(Request(origin+"/api/lab/health", headers=headers), timeout=4)
                except HTTPError as error:
                    response = error
                with response:
                    status, body = response.status, json.loads(response.read())
                    assert response.headers["Cache-Control"] == "no-store"
                assert set(body) == {"database","ingest","readers","readerScopes","verifiedScopes","custom"}
                if predicate(status, body):
                    return body
                assert time.monotonic() < deadline, (status, body)
                time.sleep(.08)

        source, target = cluster("source"), cluster("target")
        assert preflight("source",source) == "empty_not_initialized"
        assert sql("source",source,"SELECT to_regnamespace('workbench_lab') IS NULL") == "t"
        preflight("source",source,password="incorrect-secret",expected="cannot connect")
        preflight("source",source,endpoint="localhost",expected="IPv4 loopback")
        preflight("source",source,operator_key="invalid-secret",expected="64 hexadecimal")
        preflight("source",source,extras=("-synthetic-tcp-address","303"),expected="does not accept")
        sql("target",target,"CREATE TABLE public.preflight_fixture (n integer); INSERT INTO public.preflight_fixture VALUES (41)")
        preflight("target",target,expected="nonempty database")
        assert sql("target",target,"SELECT n FROM public.preflight_fixture") == "41"
        assert sql("target",target,"SELECT to_regnamespace('workbench_lab') IS NULL") == "t"
        sql("target",target,"DROP TABLE public.preflight_fixture")
        proc, url = launch("source", source, binary=prior)
        preflight("source",source,expected="another DeviceWorkbench instance")
        request(url, "source", "/api/lab/wire-templates",
                {"layout": "legacy", "order": "little", "head": "42A0", "tail": "C05A",
                 "address": 404, "command": 91, "words": 2, "hex": "42A094015B001100000000000000ED34C05A",
                 "fields": [{"id": "count", "word": 0, "kind": "u32", "label": "计数"}]}, 201)
        new_frame = "81F1001A012F002A0000FFFFFFF141CC000000000001142FE181"
        request(url, "source", "/api/lab/wire-templates",
                {"layout": "v2", "order": "big", "head": "81F1", "tail": "E181",
                 "address": 303, "command": 42, "words": 3, "hex": new_frame,
                 "fields": [{"id": "temperature", "word": 1, "kind": "f32", "label": "温度"}]}, 201)
        dataset = {"key": "restore_logs", "label": "恢复试验", "columns": [{"key": "temp", "label": "温度", "kind": "number"}]}
        request(url, "source", "/api/lab/datasets", dataset, 201)
        request(url, "source", "/api/lab/dataset-columns",
                {"dataset": dataset["key"], "expectedRevision": 1, "action": "add",
                 "column": {"key": "remarks", "label": "备注", "kind": "text"}})
        for device in (101, 202):
            request(url, "source", "/api/lab/dataset-bindings",
                    {"dataset": dataset["key"], "device": device, "fields": [{"column": "temp", "field": "reading"}]},
                    201)
        request(url, "source", "/api/lab/dashboard",
                {"key": "backup_mean", "label": "备份均值", "dataset": dataset["key"], "column": "temp",
                 "device": 101, "minutes": 0, "metric": "mean"})
        request(url, "source", "/api/lab/dashboard",
                {"key": "not_installed", "label": "未装入设备", "dataset": dataset["key"], "column": "temp",
                 "device": 303, "minutes": 0, "metric": "mean"}, 422)
        stop_at = time.monotonic() + 8
        while sql("source", source, "SELECT count(DISTINCT dw_device_id) FROM workbench_lab_data.dataset_1") != "2":
            assert time.monotonic() < stop_at, "both producers did not write"
            time.sleep(.1)
        prior_page = request(url,"source","/api/lab/datasets/query",
                             {"filter":{"dataset":dataset["key"]},"limit":1})
        stop(proc)
        if prior is None:
            assert preflight("source",source) == "recognized_schema"
            sql("source",source,"UPDATE workbench_deploy.schema_migration SET sha256='fixture_wrong_checksum'")
            preflight("source",source,expected="version or checksum")
            migration = Path(__file__).resolve().parents[1]/"storage"/"migrations"/"001_telemetry.sql"
            checksum = sha256(migration.read_bytes()).hexdigest()
            sql("source",source,"UPDATE workbench_deploy.schema_migration SET sha256='" + checksum + "'")
            # Simulate an even older layout schema in the default harness.
            sql("source", source, """ALTER TABLE workbench_lab.dashboard_card
              DROP CONSTRAINT dashboard_device_range,
              ADD CONSTRAINT dashboard_card_device_code_check CHECK (device_code IN (0,101,202))""")
            sql("source", source, "DROP TABLE workbench_lab.dashboard_canvas,workbench_lab.dashboard_layout,workbench_lab.site_grid,workbench_lab.geo_map,workbench_lab.query_preset")
        preflight("source",source,expected="expected tables are missing")
        assert sql("source",source,"SELECT to_regclass('workbench_lab.query_preset') IS NULL") == "t"
        sql("source", source, "CREATE ROLE dw_qa_source_only NOLOGIN")
        sql("source", source, "CREATE SCHEMA dw_qa_outside")
        sql("source", source, "CREATE TABLE dw_qa_outside.note (value text)")

        directory = root / "good"
        tool("source", source, "backup", directory)
        assert set(p.name for p in directory.iterdir()) == {"lab.pgdump", "backup.json"}
        report = offline(directory)
        assert report["content"]==json.loads((directory/"backup.json").read_text())["content"]
        assert report["content"]["bytes"]==(directory/"lab.pgdump").stat().st_size
        offline(directory,"does not use database connection options",options=("--port","5432"))
        mal = root / "manifest_cases"
        mal.mkdir()
        shutil.copyfile(directory/"lab.pgdump",mal/"lab.pgdump")
        good_manifest = json.loads((directory/"backup.json").read_text())
        for body, message in (
            (b" "*4097,"oversized backup manifest"),
            (b'{"format":"first","format":"second"}',"duplicate backup manifest field"),
            (json.dumps({**good_manifest,"extra":1}).encode(),"unsupported backup manifest"),
            (json.dumps({**good_manifest,"content":{**good_manifest["content"],"bytes":True}}).encode(),
             "invalid backup size or checksum metadata"),
        ):
            (mal/"backup.json").write_bytes(body)
            offline(mal,message)
        corrupted = bytearray((directory/"lab.pgdump").read_bytes())
        corrupted[-1] ^= 1
        (mal/"backup.json").write_text(json.dumps(good_manifest))
        (mal/"lab.pgdump").write_bytes(corrupted)
        offline(mal,"SHA-256 mismatch")
        corrupted[0]=ord("Z")
        (mal/"lab.pgdump").write_bytes(corrupted)
        offline(mal,"custom archive header")
        (mal/"lab.pgdump").unlink()
        (mal/"lab.pgdump").symlink_to(directory/"lab.pgdump")
        offline(mal,"ordinary files")
        aliased = root/"linked_backup"
        aliased.symlink_to(directory,target_is_directory=True)
        offline(aliased,"symbolic link")
        assert offline(directory)==report
        tool("source", source, "backup", directory, "backup directory or operation failed")
        damaged = root / "bad"
        shutil.copytree(directory, damaged)
        with (damaged / "lab.pgdump").open("ab") as f:
            f.write(b"x")
        tool("target", target, "restore", damaged, "SHA-256 mismatch")
        assert sql("target", target, "SELECT to_regclass('workbench_lab.owner') IS NULL") == "t"
        tool("source", source, "restore", directory, "refusing overwrite")

        def state(name, port):
            return sql(name, port, """
              SELECT concat_ws('|',
                (SELECT string_agg(version||':'||sha256, ',' ORDER BY version) FROM workbench_deploy.schema_migration),
                (SELECT jsonb_agg(to_jsonb(d)) FROM workbench_lab.dataset d),
                (SELECT jsonb_agg(to_jsonb(b) ORDER BY device_id) FROM workbench_lab.dataset_binding b),
                (SELECT jsonb_agg(to_jsonb(c)) FROM workbench_lab.dashboard_card c),
                (SELECT jsonb_agg(to_jsonb(r) ORDER BY dw_row_no) FROM workbench_lab_data.dataset_1 r),
                (SELECT jsonb_agg(to_jsonb(w)) FROM workbench_lab.wire_template w),
                (SELECT count(*) FROM workbench.telemetry_event),
                (SELECT count(*) FROM workbench.telemetry_value))""")

        def original_rows(name, port, fence):
            return sql(name,port,f"""SELECT COALESCE(jsonb_agg(to_jsonb(r) ORDER BY dw_row_no),'[]')
                FROM workbench_lab_data.dataset_1 r WHERE dw_row_no<={fence:d}""")

        last_original = int(sql("source",source,"SELECT max(dw_row_no) FROM workbench_lab_data.dataset_1"))
        assert last_original>=2
        snapshot_before = original_rows("source",source,last_original)
        before = state("source", source)
        tool("target", target, "restore", directory)
        assert state("target", target) == before
        assert state("source", source) == before
        assert sql("target", target, "SELECT to_regnamespace('dw_qa_outside') IS NULL AND NOT EXISTS "
                   "(SELECT 1 FROM pg_roles WHERE rolname='dw_qa_source_only')") == "t"
        tool("target", target, "restore", directory, "refusing overwrite")
        proc2, url2 = launch("target", target)
        assert original_rows("target",target,last_original)==snapshot_before
        assert original_rows("source",source,last_original)==snapshot_before
        assert sql("source",source,"SELECT to_regclass('workbench_lab.query_preset') IS NULL")=="t"
        assert sql("target",target,"SELECT to_regclass('workbench_lab.query_preset') IS NOT NULL")=="t"
        request(url2,"target","/api/lab/datasets/export",{"snapshot":prior_page["snapshot"]},409)

        with http.open(url2, timeout=5) as response:
            landing = response.read().decode("utf-8")
        assert 'name="trend"' in landing and "function renderDeviceTrend(" in landing
        assert 'id="wire-ingress-controls"' in landing and 'name="sample"' in landing
        assert landing.count('id="free-canvas"') == 1
        assert all(landing.count(f'data-geometry="{key}"') == 1 for key in ("x", "y", "width", "height"))
        assert 'data-canvas-save disabled' in landing and 'data-canvas-asof hidden' in landing
        guide, = re.findall(r'<nav id="setup-navigation"[^>]*>(.*?)</nav>', landing, re.DOTALL)
        anchors = re.findall(r'href="#([a-z-]+)"', guide)
        assert anchors == ["setup-table","setup-template","setup-listener","setup-bind",
                           "setup-submit","setup-query","setup-receipt","setup-health"]
        assert all(landing.count(f'id="{anchor}"') == 1 for anchor in anchors)
        assert not re.search(r"<(form|button|script|input)\b", guide)
        binder, = re.findall(r'<form id="dataset-binder"[^>]*>(.*?)</form>', landing, re.DOTALL)
        assert not re.search(r'<option value="(?:101|202)"', binder)
        assert re.search(r'<select name="table" required disabled><option value="">', binder)
        assert re.search(r'<select name="device" required disabled><option value="">', binder)
        if shutil.which("node"):
            scripts = re.findall(r"<script>(.*?)</script>", landing, re.DOTALL)
            assert len(scripts) == 2
            for script in scripts:
                subprocess.run(["node", "--check", "-"], input=script, text=True, check=True, capture_output=True)
        templates = request(url2, "target", "/api/lab/wire-templates")
        assert [t["address"] for t in templates] == [303, 404]
        assert all(t["revision"] == 1 and "hex" not in t for t in templates)
        start_route, stop_route = "/api/lab/wire-ingress/start", "/api/lab/wire-ingress/stop"
        route = "/api/lab/wire-ingress"
        assert request(url2, "target", route) == {"active": False}
        request(url2, "target", "/viewer", expected=404, raw=True)
        request(url2, "target", start_route, {"address": 303}, 401, auth=False)
        request(url2, "target", start_route, {"address": 303}, 403, request_origin="http://different.example")
        request(url2, "target", start_route, {"address": 303, "host": "other"}, 400)
        request(url2, "target", start_route, {"address": 101}, 422)
        request(url2, "target", start_route, {"address": 500}, 422)
        for device, transport in [(303, "tcp"), (404, "udp")]:
            started = request(url2, "target", start_route, {"address": device}, 201)
            assert started["address"] == device and started["transport"] == transport
            assert started["endpoint"].split(":")[0] == "127.0.0.1"
            request(url2, "target", start_route, {"address": device}, 409)
        for device, field in [(303, "temperature"), (404, "count")]:
            request(url2, "target", "/api/lab/dataset-bindings",
                    {"dataset": dataset["key"], "device": device, "fields": [{"column": "temp", "field": field}]},
                    201)
        table, = request(url2, "target", "/api/lab/datasets")
        assert table["label"] == "恢复试验" and table["columns"][1]["label"] == "备注"
        view = request(url2, "target", "/api/lab/dashboard")
        value, = view["values"]
        assert value["card"]["label"] == "备份均值" and value["card"]["revision"] == 1
        assert value["state"] == "ready" and value["samples"] >= 1
        assert view["layout"] == {"revision":0,"cards":[{"key":"backup_mean","width":1}]}
        layout_route = "/api/lab/dashboard/layout"
        stale_catalog = {"revision":0,"cards":[{"key":"backup_mean","width":2}]}
        assert sql("target", target, "SELECT count(*) FROM pg_constraint "
                   "WHERE conrelid='workbench_lab.dashboard_card'::regclass AND conname='dashboard_device_range'") == "1"
        for device in (303, 404):
            saved = request(url2, "target", "/api/lab/dashboard",
                            {"key": f"device_{device}", "label": f"终端 {device}", "dataset": dataset["key"],
                             "column": "temp", "device": device, "minutes": 0, "metric": "mean"})
            assert saved["device"] == device and saved["revision"] == 1
        layout_draft = {"revision":0,"cards":[{"key":"device_404","width":2},{"key":"backup_mean","width":1},
                                                         {"key":"device_303","width":1}]}
        for payload,status,options in [
            (layout_draft,401,{"auth":False}),(layout_draft,403,{"request_origin":"http://different.example"}),
            (stale_catalog,409,{}),({**layout_draft,"cards":[{"key":"backup_mean","width":3}]},422,{}),
            ({**layout_draft,"cards":[{"key":"backup_mean","width":1}]*3},422,{}),
            ({**layout_draft,"cards":[*layout_draft["cards"][:2],{"key":"absent","width":1}]},409,{})]:
            request(url2, "target", layout_route, payload, status, **options)
        saved_layout = request(url2, "target", layout_route, layout_draft)
        assert saved_layout == {**layout_draft,"revision":1}
        request(url2, "target", layout_route, layout_draft, 409)
        canvas_route = "/api/lab/dashboard/canvas"
        empty_canvas = request(url2, "target", canvas_route)
        assert (empty_canvas["width"],empty_canvas["height"]) == (100,60)
        assert empty_canvas["layout"] == {"revision":0,"tiles":[]} and empty_canvas["readings"] == []
        tile_a = {"key":"backup_mean","cardRevision":1,"x":3,"y":5,"width":43,"height":17}
        tile_b = {"key":"device_404","cardRevision":1,"x":49,"y":11,"width":48,"height":19}
        canvas_draft = {"revision":0,"tiles":[tile_a,tile_b]}
        for payload,code,opts in [
            (canvas_draft,401,{"auth":False}),
            (canvas_draft,403,{"request_origin":"http://different.example"}),
            ({"revision":0,"tiles":[tile_a,{**tile_b,"x":42}]},422,{}),
            ({"revision":0,"tiles":[tile_a,{**tile_b,"key":"backup_mean"}]},422,{}),
            ({"revision":0,"tiles":[{**tile_a,"width":99}]},422,{}),
            ({"revision":0,"tiles":[{**tile_a,"cardRevision":2}]},409,{}),
            ({"revision":0,"tiles":[{**tile_a,"key":"absent"}]},409,{}),
            ({"revision":0,"tiles":[{**tile_a,"url":"https://example.invalid"}]},400,{})]:
            request(url2,"target",canvas_route,payload,code,**opts)
        assert request(url2,"target",canvas_route)["layout"] == empty_canvas["layout"]
        saved_canvas = request(url2,"target",canvas_route,canvas_draft)
        assert saved_canvas == {**canvas_draft,"revision":1}
        request(url2,"target",canvas_route,canvas_draft,409)
        canvas = request(url2,"target",canvas_route)
        assert canvas["layout"] == saved_canvas
        assert canvas["readings"][0]["state"] == "ready" and canvas["readings"][0]["reading"]["card"]["device"] == 101
        assert canvas["readings"][1]["state"] == "empty" and canvas["readings"][1]["reading"]["value"] is None
        assert request(url2,"target","/api/lab/dashboard")["layout"] == saved_layout
        cards = {v["card"]["key"]: v for v in request(url2, "target", "/api/lab/dashboard")["values"]}
        assert all(cards[f"device_{d}"]["state"] == "empty" and cards[f"device_{d}"]["value"] is None
                   for d in (303, 404))
        grid_route = "/api/lab/site-grid"
        empty_grid = request(url2, "target", grid_route)
        assert (empty_grid["columns"],empty_grid["rows"]) == (12,8)
        assert empty_grid["grid"] == {"revision":0,"points":[]}
        assert {d["device"] for d in empty_grid["devices"]} == {101,202,303,404}
        grid_draft = {"revision":0,"points":[{"device":303,"column":1,"row":8},{"device":404,"column":12,"row":1}]}
        request(url2, "target", grid_route, expected=401, auth=False)
        request(url2, "target", grid_route, grid_draft, expected=403, request_origin="http://other.example")
        for invalid in ([{"device":808,"column":1,"row":1}],
                        [{"device":303,"column":13,"row":1}],
                        [{"device":303,"column":1,"row":0}],
                        [{"device":303,"column":1,"row":1},{"device":404,"column":1,"row":1}],
                        [{"device":303,"column":1,"row":1},{"device":303,"column":1,"row":2}]):
            request(url2, "target", grid_route, {"revision":0,"points":invalid}, 422)
        assert request(url2, "target", grid_route)["grid"] == empty_grid["grid"]
        placed = request(url2, "target", grid_route, grid_draft)
        assert placed == {**grid_draft,"revision":1}
        request(url2, "target", grid_route, {"revision":0,"points":[]}, 409)
        assert request(url2, "target", grid_route)["grid"] == placed
        preset_route = "/api/lab/query-presets"
        q_target = lambda value=None, expected=200, **options: request(url2,"target",preset_route,value,expected,**options)
        preset = {"key":"warm","label":"高温记录","revision":0,"minutes":60,
                  "query":{"dataset":dataset["key"],"device":101,
                           "number":{"column":"temp","operator":"ge","value":0},
                           "sort":{"column":"temp","direction":"desc"}}}
        assert q_target() == []
        q_target(expected=401,auth=False)
        q_target(preset,403,request_origin="http://different.example")
        q_target({**preset,"query":{**preset["query"],"from":"2026-12-11T00:00:00Z"}},400)
        q_target({**preset,"query":{**preset["query"],"snapshot":"expired"}},400)
        q_target({**preset,"query":{**preset["query"],"device":999}},422)
        q_target({**preset,"query":{**preset["query"],"sort":{"column":"remarks","direction":"asc"}}},422)
        q_target({**preset,"minutes":1},422)
        created_preset = q_target(preset)
        assert created_preset == {**preset,"revision":1}
        q_target(preset,409)
        saved_preset = q_target({**created_preset,"label":"本班次高温","minutes":15})
        assert saved_preset == {**created_preset,"revision":2,"label":"本班次高温","minutes":15}
        q_target(created_preset,409)
        assert q_target() == [saved_preset]
        geo_route = "/api/lab/geo-map"
        geo_initial = request(url2, "target", geo_route)
        assert geo_initial["bounds"] == [10000000,45000000,10120000,45080000]
        assert geo_initial["map"] == {"revision":0,"points":[]}
        assert {d["device"] for d in geo_initial["devices"]} >= {101,202}
        geo_points = [{"device":101,"lonE6":10000000,"latE6":45080000},
                      {"device":202,"lonE6":10120000,"latE6":45000000}]
        geo_draft = {"revision":0,"points":geo_points}
        request(url2, "target", geo_route, expected=401, auth=False)
        request(url2, "target", geo_route, geo_draft, 403, request_origin="http://different.example")
        for bad in ([{**geo_points[0],"lonE6":9999999}],
                    [{**geo_points[0],"latE6":45080001}],
                    [{"device":101,"latE6":45080000}],
                    [{**geo_points[0],"device":999}],
                    [geo_points[0],geo_points[0]], None):
            request(url2, "target", geo_route, {"revision":0,"points":bad}, 422)
        assert request(url2, "target", geo_route)["map"] == geo_initial["map"]
        geo_saved = request(url2, "target", geo_route, geo_draft)
        assert geo_saved == {"revision":1,"points":geo_points}
        request(url2, "target", geo_route, geo_draft, 409)
        assert request(url2, "target", grid_route)["grid"] == placed

        sample_route = route+"/sample"
        tcp_path = route+"?transport=tcp"
        udp_path = route+"?transport=udp"
        ingress = request(url2, "target", udp_path)
        tcp = request(url2, "target", tcp_path)
        assert ingress["active"] and ingress["address"] == 404 and ingress["persisted"] == 0
        assert tcp["active"] and tcp["address"] == 303 and tcp["persisted"] == 0
        udp_sample = {"address": 404, "instance": ingress["instance"], "hex": "42A094015B001100000000000000ED34C05A"}
        tcp_sample = {"address": 303, "instance": tcp["instance"], "hex": new_frame}
        request(url2, "target", sample_route, tcp_sample, 401, auth=False)
        request(url2, "target", sample_route, tcp_sample, 403, request_origin="http://different.example")
        request(url2, "target", sample_route, {**tcp_sample, "port": 443}, 400)
        request(url2, "target", sample_route, {**udp_sample, "instance": tcp["instance"]}, 409)
        request(url2, "target", sample_route, {**tcp_sample, "hex": udp_sample["hex"]}, 422)
        for path, sample in [(tcp_path, tcp_sample), (udp_path, udp_sample)]:
            assert request(url2, "target", path)["persisted"] == 0
            posted = request(url2, "target", sample_route, sample, 202)
            assert posted == {"state": "sent", "persistence": "unconfirmed"}
            stop_at = time.monotonic() + 5
            while request(url2, "target", path)["persisted"] != 1:
                assert time.monotonic() < stop_at, "one valid synthetic sample should persist"
                time.sleep(.03)
        assert sql("target", target,
                   "SELECT field_key||':'||numeric_value::text FROM workbench.telemetry_value WHERE profile_key='wire_404'") == "count:17"
        for device, value in [(303, 25.5), (404, 17)]:
            page = request(url2, "target", "/api/lab/datasets/query",
                           {"filter": {"dataset": dataset["key"], "device": device}, "limit": 2})
            assert page["total"] == 1 and page["rows"][0]["values"] == [value, None], page
            start = datetime.fromisoformat(page["rows"][0]["at"].replace("Z", "+00:00")).replace(second=0, microsecond=0)
            end = start + timedelta(minutes=2)
            bounded = request(url2, "target", "/api/lab/datasets/query",
                              {"filter": {"dataset": dataset["key"], "device": device,
                                          "from": start.isoformat(), "to": end.isoformat()}, "limit": 1})
            trend = request(url2, "target", "/api/lab/datasets/trend",
                            {"snapshot": bounded["snapshot"], "column": "temp"})
            assert trend["stepMinutes"] == 1
            assert [(p["samples"], p["mean"]) for p in trend["points"]] == [(1, value), (0, None)], trend
        page = request(url2, "target", "/api/lab/datasets/query",
                       {"filter": {"dataset": dataset["key"]}, "limit": 2})
        summary = request(url2, "target", "/api/lab/datasets/summary", {"snapshot": page["snapshot"], "column": "temp"})
        devices = {r["device"]: r for r in summary["devices"]}
        assert list(devices) == [101, 202, 303, 404]
        assert summary["total"]["rows"] == page["total"]
        for device, expected in [(303, 25.5), (404, 17)]:
            assert devices[device]["mean"] == expected and devices[device]["samples"] == 1

        def check_cards(origin):
            board = request(origin, "target", "/api/lab/dashboard")
            assert board["layout"] == saved_layout
            rows = board["values"]
            cards = {x["card"]["key"]: x for x in rows}
            assert len(rows) == 3 and cards["backup_mean"]["card"]["label"] == "备份均值"
            for device, expected in [(303, 25.5), (404, 17)]:
                card = cards[f"device_{device}"]
                assert card["state"] == "ready" and card["samples"] == 1 and card["value"] == expected, card

        check_cards(url2)
        tcp_before = request(url2, "target", tcp_path)
        assert tcp_before["address"] == 303 and len(tcp_before["instance"]) == 36
        request(url2, "target", stop_route, {"address": 404, "instance": tcp_before["instance"]}, 409)
        host, endpoint_port = tcp_before["endpoint"].split(":")
        with socket.create_connection((host, int(endpoint_port)), timeout=1) as connection:
            assert request(url2, "target", stop_route, {"address": 303, "instance": tcp_before["instance"]}) == {"active": False}
            assert connection.recv(1) == b"", "stopping TCP should close an existing connection"
        assert request(url2, "target", tcp_path) == {"active": False}
        assert request(url2, "target", route+"?transport=udp")["address"] == 404
        request(url2, "target", start_route, {"address": 303}, 201)
        tcp_after = request(url2, "target", tcp_path)
        assert tcp_after["instance"] != tcp_before["instance"]
        request(url2, "target", stop_route, {"address": 303, "instance": tcp_before["instance"]}, 409)
        request(url2, "target", sample_route, tcp_sample, 409)
        assert request(url2, "target", tcp_path)["instance"] == tcp_after["instance"]
        udp_now = request(url2, "target", route+"?transport=udp")
        udp_stop = {"address": 404, "instance": udp_now["instance"]}
        request(url2, "target", stop_route, udp_stop, 401, auth=False)
        assert request(url2, "target", route+"?transport=udp")["active"]
        assert request(url2, "target", stop_route, udp_stop) == {"active": False}
        wait_health(url2, "target", lambda code,h: [d["transport"] for d in h["custom"]] == ["tcp"])
        assert request(url2, "target", tcp_path)["active"]
        check_cards(url2)
        stop_at = time.monotonic() + 8
        while state("target", target) == before:
            assert time.monotonic() < stop_at, "restored gateway did not append"
            time.sleep(.1)
        assert state("source", source) == before
        stop(proc2)
        proc3, url3 = launch("target", target)
        check_cards(url3)
        assert request(url3, "target", grid_route)["grid"] == placed
        assert request(url3, "target", geo_route)["map"] == geo_saved
        assert request(url3,"target",preset_route) == [saved_preset]
        assert request(url3, "target", "/api/lab/wire-ingress") == {"active": False}
        stop(proc3)
        layout_copy = root / "layout_copy"
        layout_restore = cluster("layout_restore")
        tool("target", target, "backup", layout_copy)
        tool("layout_restore", layout_restore, "restore", layout_copy)
        layout_proc, layout_url = launch("layout_restore", layout_restore)
        board = request(layout_url, "layout_restore", "/api/lab/dashboard")
        assert board["layout"] == saved_layout and len(board["values"]) == 3
        assert request(layout_url,"layout_restore",canvas_route)["layout"] == saved_canvas
        old_card = next(v["card"] for v in board["values"] if v["card"]["key"] == "backup_mean")
        changed_card = request(layout_url,"layout_restore","/api/lab/dashboard",{**old_card,"device":202})
        assert changed_card["revision"] == 2
        stale_reading = request(layout_url,"layout_restore",canvas_route)["readings"][0]
        assert stale_reading == {"key":"backup_mean","state":"source_changed"}, stale_reading
        request(layout_url,"layout_restore",canvas_route,saved_canvas,409)
        renewed = {**saved_canvas,"tiles":[{**tile_a,"cardRevision":2},tile_b]}
        assert request(layout_url,"layout_restore",canvas_route,renewed) == {**renewed,"revision":2}
        assert request(layout_url,"layout_restore",canvas_route)["readings"][0]["reading"]["card"]["device"] == 202
        assert request(layout_url,"layout_restore",canvas_route,{"revision":2,"tiles":[]}) == {"revision":3,"tiles":[]}
        assert request(layout_url,"layout_restore",canvas_route)["readings"] == []
        checked = request(layout_url, "layout_restore", "/api/lab/dashboard",
                {"key":"additional","label":"追加卡片","dataset":dataset["key"],"column":"temp",
                 "device":101,"minutes":0,"metric":"mean"})
        assert checked["revision"] == 1
        board = request(layout_url, "layout_restore", "/api/lab/dashboard")
        assert board["layout"] == {**saved_layout,"cards":[*saved_layout["cards"],{"key":"additional","width":1}]}
        request(layout_url,"layout_restore",layout_route,saved_layout,409)
        assert request(layout_url, "layout_restore", grid_route)["grid"] == placed
        assert request(layout_url, "layout_restore", geo_route)["map"] == geo_saved
        assert request(layout_url,"layout_restore",preset_route) == [saved_preset]
        assert request(layout_url, "layout_restore", geo_route, {"revision":1,"points":[]}) == {"revision":2,"points":[]}
        assert request(layout_url, "layout_restore", geo_route)["map"] == {"revision":2,"points":[]}
        assert request(layout_url, "layout_restore", grid_route, {"revision":1,"points":[]}) == {"revision":2,"points":[]}
        assert request(layout_url, "layout_restore", grid_route)["grid"] == {"revision":2,"points":[]}
        stop(layout_proc)
        # Operator-facing HTTP walkthrough against an independently empty
        # cluster: no injected data, preloaded app tables or operator SQL.
        fresh = cluster("fresh")
        key = "lab_check"
        reader_keys = {i: secrets.token_hex(32) for i in (303, 404)}
        grants = [{"dataset": key, "device": i, "key": token} for i, token in reader_keys.items()]
        def reader_start_failure(dsn, message):
            env = {**envs["fresh"], "DW_LAB_POSTGRES": f"host=127.0.0.1 port={fresh} user={role} dbname=dw_lab sslmode=disable password={passwords['fresh']}",
                   "DW_LAB_OPERATOR_KEY": keys["fresh"], "DW_LAB_VIEWERS": json.dumps(grants), "DW_LAB_READ_POSTGRES": dsn}
            result = subprocess.run([app, "-postgres-lab", "-edit-lab-profiles"], env=env,
                                    capture_output=True, text=True, timeout=8)
            assert result.returncode != 0 and not result.stdout and message in result.stderr
            assert passwords["fresh"] not in result.stderr and reader_password not in result.stderr

        reader_start_failure("", "must be configured together")
        reader_start_failure(reader_config(target), "same lab endpoint")
        reader_start_failure(reader_config(fresh).replace("user=dw_qa_view", f"user={role}"), "different PostgreSQL role")
        sql("fresh", fresh, f"CREATE ROLE dw_qa_view LOGIN PASSWORD '{reader_password}' CREATEDB")
        reader_start_failure(reader_config(fresh), "excessive privileges")
        sql("fresh", fresh, "ALTER ROLE dw_qa_view NOCREATEDB")
        proc4, blank = launch("fresh", fresh, readers=grants)
        q = lambda endpoint, value=None, expected=200, **opts: request(blank, "fresh", endpoint, value, expected, **opts)
        with http.open(blank+"/viewer", timeout=5) as response:
            markup = response.read().decode("utf-8")
            assert response.headers["Cache-Control"] == "no-store"
        assert 'id="reader-query"' in markup and 'id="wire-ingress-controls"' not in markup
        assert 'id="compare-editor"' not in markup and 'id="geo-map-editor"' not in markup
        assert 'id="event-pair-editor"' not in markup and 'id="setup-navigation"' not in markup
        assert 'id="free-canvas"' not in markup and 'data-canvas-key' not in markup
        assert all(token not in markup for token in reader_keys.values())
        if shutil.which("node"):
            script, = re.findall(r"<script>(.*?)</script>", markup, re.DOTALL)
            subprocess.run(["node","--check","-"], input=script, text=True, check=True, capture_output=True)
        assert q("/api/lab/wire-templates") == []
        assert q("/api/lab/datasets") == []
        wait_health(blank, "fresh", lambda code,h: not h["custom"])
        samples = operator_checklist(app, blank, http)
        q("/api/lab/datasets", {"key": key, "label": "验收读数",
                               "columns": [{"key": "reading", "label": "读数", "kind": "number"}]}, 201)
        start_time = datetime.now().astimezone() - timedelta(minutes=1)
        devices, sample_times = {}, {}
        for address, layout, endian, head, tail, command, words, frame, offset, kind, expected_value in samples:
            config = {"address": address, "layout": layout, "order": endian, "head": head, "tail": tail,
                      "command": command, "words": words, "hex": frame,
                      "fields": [{"id": "one", "label": "读数", "word": offset, "kind": kind}]}
            q("/api/mapping/wire-preview", config)
            q("/api/lab/wire-templates", config, 201)
            q(start_route, {"address": address}, 201)
            transport = "tcp" if layout == "v2" else "udp"
            current = q(route+"?transport="+transport)
            assert current["address"] == address
            unused = {"transport":transport,"address":address,"persisted":0,"rejected":0,"failed":0,"unserved":0,"lastPersistedFrameAt":None}
            wait_health(blank, "fresh", lambda code,h: unused in h["custom"])
            q("/api/lab/dataset-bindings",
              {"dataset": key, "device": address, "fields": [{"column": "reading", "field": "one"}]}, 201)
            sample = {"address": address, "instance": current["instance"], "hex": frame}
            q(sample_route, sample, 202)
            devices[address] = sample
            deadline = time.monotonic() + 5
            while True:
                page = q("/api/lab/datasets/query", {"filter": {"dataset": key, "device": address,
                    "from": start_time.isoformat(), "to": (datetime.now().astimezone()+timedelta(minutes=1)).isoformat()},
                    "limit": 1})
                if page["total"] == 1:
                    break
                assert time.monotonic() < deadline and page["total"] == 0, page
                time.sleep(.03)
            assert page["rows"][0]["values"] == [expected_value]
            sample_times[address] = datetime.fromisoformat(page["rows"][0]["at"])
            trend = q("/api/lab/datasets/trend", {"snapshot": page["snapshot"], "column": "reading"})
            assert [p["mean"] for p in trend["points"] if p["samples"] != 0] == [expected_value]
            text = q("/api/lab/datasets/export", {"snapshot": page["snapshot"]}, raw=True).decode("utf-8-sig")
            rows = text.splitlines()[1:]
            assert len(rows) == 1 and rows[0].startswith(f"{address},"), text
            assert float(rows[0].rsplit(",", 1)[-1]) == expected_value, text
        verify_operator_receipts(q)
        if shutil.which("node"):
            # Input travels on stdin; no test secret appears in argv, checked-in source or output.
            subprocess.run(["node", Path(__file__).with_name("accept_canvas_http.cjs")],
                           input=json.dumps({"origin":blank,"dataset":key,"key":keys["fresh"]}),
                           text=True, check=True, timeout=40)
        def reader(device, endpoint, value=None, expected=200, **opts):
            return q("/api/viewer/"+endpoint, value, expected, bearer=reader_keys[device], **opts)

        q("/api/lab/health", expected=401, auth=False)
        q("/api/lab/health", expected=401, bearer=reader_keys[303])
        q(canvas_route, expected=401, bearer=reader_keys[303])
        q(canvas_route, {"revision":0,"tiles":[]}, expected=401, bearer=reader_keys[303])
        q(grid_route, expected=401, bearer=reader_keys[303])
        q(geo_route, expected=401, bearer=reader_keys[303])
        q(preset_route, expected=401, bearer=reader_keys[303])
        q(geo_route, geo_draft, expected=401, bearer=reader_keys[303])
        q(grid_route, {"revision":0,"points":[]}, expected=401, bearer=reader_keys[303])
        q("/api/lab/health", expected=403, request_origin="http://different.example")
        def all_fresh_ingested(code, h):
            if not (code == 503 and {k:v for k,v in h.items() if k != "custom"} == {
                "database":"reachable", "ingest":"recent_demo_samples", "readers":"unavailable",
                "readerScopes":2, "verifiedScopes":0}):
                return False
            stamps = {}
            assert [{k:v for k,v in row.items() if k!="lastPersistedFrameAt"} for row in h["custom"]] == [
                {"transport":transport,"address":address,"persisted":1,"rejected":0,"failed":0,"unserved":0}
                for transport,address in (("tcp",303),("udp",404))]
            for row in h["custom"]:
                at = row["lastPersistedFrameAt"]
                assert at.endswith("Z")
                stamp = datetime.fromisoformat(at)
                assert abs((stamp - sample_times[row["address"]]).total_seconds()) < .00001
                stamps[row["address"]] = stamp
            return len(stamps) == 2
        wait_health(blank, "fresh", all_fresh_ingested)
        q("/api/viewer/scope", expected=401, auth=False)
        q("/api/viewer/scope", expected=401)  # operator key is a separate audience
        q("/api/history?device=101", expected=401, auth=False)
        q("/api/readings", expected=401, bearer=reader_keys[303])
        q("/api/mapping/profiles", expected=401, bearer=reader_keys[303])
        for device in (303, 404):
            assert reader(device, "scope") == {"dataset": key, "device": device}
            q("/api/lab/wire-templates", expected=401, bearer=reader_keys[device])
            q(stop_route, {"address": device, "instance": devices[device]["instance"]}, 401, bearer=reader_keys[device])
            q("/api/lab/datasets", {"key": "no_write", "label": "blocked", "columns": []}, 401, bearer=reader_keys[device])
        other_key = "other_data"
        q("/api/lab/datasets", {"key": other_key, "label": "其他表",
                               "columns": [{"key": "reading", "label": "读数", "kind": "number"},
                                           {"key": "unmapped", "label": "未上报字段", "kind": "number"}]}, 201)
        base_query = {"filter":{"dataset":key,"device":303}}
        assert q("/api/lab/datasets/query", base_query)["total"] == 1
        reader(303, "query", base_query, 503)  # no owner fallback before DBA grants
        sql("fresh", fresh, """
            GRANT USAGE ON SCHEMA workbench,workbench_lab,workbench_lab_data TO dw_qa_view;
            GRANT SELECT (site_id, address, revision) ON workbench_lab.wire_template TO dw_qa_view;
            GRANT SELECT (site_id, device_id) ON workbench.device TO dw_qa_view;
            GRANT SELECT (site_id, profile_key, revision, definition) ON workbench.profile_revision TO dw_qa_view;
            GRANT SELECT (site_id, dataset_key, dataset_number, definition, schema_revision)
                ON workbench_lab.dataset TO dw_qa_view;
            GRANT SELECT ON workbench_lab_data.dataset_1 TO dw_qa_view
        """)
        wait_health(blank, "fresh", lambda code,h: code == 200 and h["readers"] == "ready" and h["verifiedScopes"] == 2)
        def sql_reader(statement):
            return subprocess.run([pg / "psql", "-XAt", "-h", "127.0.0.1", "-p", str(fresh),
                                   "-U", "dw_qa_view", "-d", "dw_lab", "-v", "ON_ERROR_STOP=1", "-c", statement],
                                  env={**envs["fresh"], "PGPASSWORD":reader_password}, capture_output=True, text=True)
        assert sql_reader("SELECT count(*) FROM workbench_lab_data.dataset_1").stdout.strip() == "2"
        for relation in ("workbench_lab_data.dataset_2", "workbench_lab.dataset_binding"):
            result = sql_reader("SELECT count(*) FROM " + relation)
            assert result.returncode != 0 and "permission denied" in result.stderr
        result = sql_reader("SELECT has_table_privilege(current_user,'workbench_lab_data.dataset_1','UPDATE,INSERT,DELETE,TRUNCATE')")
        assert result.returncode == 0 and result.stdout.strip() == "f"
        compare_route = "/api/lab/datasets/compare"
        pair_route = "/api/lab/datasets/event-pairs"
        interval = {"from": start_time.isoformat(),
                    "to": (datetime.now().astimezone() + timedelta(minutes=1)).isoformat()}

        pair_request = {"device":303,**interval,"left":{"dataset":key,"column":"reading"},
                        "right":{"dataset":other_key,"column":"reading"}}
        assert q(pair_route,pair_request) == {"device":303,"leftRows":1,"rightRows":0,"pairs":[]}
        q(pair_route,pair_request,401,auth=False)
        q(pair_route,pair_request,401,bearer=reader_keys[303])
        q(pair_route,pair_request,403,request_origin="http://other.example")
        q(pair_route,{**pair_request,"device":0},422)
        q(pair_route,{**pair_request,"right":pair_request["left"]},422)
        q(pair_route,{**pair_request,"right":{"dataset":other_key,"column":"absent"}},422)
        def capture(dataset, device, **changes):
            window = {"dataset": dataset, "device": device, **interval, **changes}
            return {"snapshot": q("/api/lab/datasets/query", {"filter": window, "limit": 1})["snapshot"],
                    "column": "reading"}

        left, empty, other_device = capture(key, 303), capture(other_key, 303), capture(other_key, 404)
        fixed = {"a": left, "b": empty}
        q(compare_route, fixed, 401, auth=False)
        q(compare_route, fixed, 401, bearer=reader_keys[303])
        q(compare_route, fixed, 403, request_origin="http://different.example")
        q(compare_route, {"a": left, "b": other_device}, 422)
        q(compare_route, {"a": left, "b": left}, 422)
        q(compare_route, {"a": left, "b": capture(other_key, 0)}, 422)
        q(compare_route, {"a": left, "b": capture(other_key, 303, to=(datetime.now().astimezone()+timedelta(minutes=3)).isoformat())}, 422)
        q(compare_route, {"a": left, "b": {**empty, "snapshot": "invalid"}}, 409)
        q(compare_route, {"a": left, "b": {**empty, "column": "absent"}}, 422)
        compared = q(compare_route, fixed)
        assert compared["device"] == 303
        assert [s["dataset"] for s in compared["sources"]] == [key, other_key]
        ap, bp = (s["trend"]["points"] for s in compared["sources"])
        assert len(ap) == len(bp) and len(ap) >= 2
        assert [(p["from"], p["to"]) for p in ap] == [(p["from"], p["to"]) for p in bp]
        assert [p["mean"] for p in ap if p["samples"]] == [25.5]
        assert all(p["mean"] is None and p["samples"] == 0 and p["rows"] == 0 for p in bp)
        q("/api/lab/dataset-bindings", {"dataset": other_key, "device": 303,
          "fields": [{"column": "reading", "field": "one"}]}, 201)
        def filtered(dataset, device, column, op, **params):
            return {"filter":{"dataset":dataset,"device":device,**interval,
                               "number":{"column":column,"operator":op,**params}},"limit":1}

        def page_filter(value, expected=200):
            return q("/api/lab/datasets/query", value, expected)

        window_25 = filtered(key, 0, "reading", "ge", value=25)
        original_25 = page_filter(window_25)
        assert original_25["total"] == 1 and original_25["rows"][0]["device"] == 303
        lower = page_filter(filtered(key, 0, "reading", "le", value=17))
        assert lower["total"] == 1 and lower["rows"][0]["device"] == 404
        measured_zero = filtered(other_key, 303, "unmapped", "eq", value=0)
        absent_value = filtered(other_key, 303, "unmapped", "missing")
        assert page_filter(measured_zero)["total"] == 0 and page_filter(absent_value)["total"] == 0
        for invalid in (filtered(key, 303, "not_a_column", "ge", value=3),
                        filtered(key, 303, "reading", "missing", value=0),
                        filtered(key, 303, "reading", "ge"),
                        filtered(key, 303, "reading", "unsupported", value=17)):
            page_filter(invalid, 422)
        page_filter(filtered(key, 303, "reading", "ge", value="17"), 400)
        q(compare_route, {"a":{"snapshot":original_25["snapshot"],"column":"reading"},"b":empty}, 422)
        following = {303: 404, 404: 303}
        recorded = {}
        time.sleep(.55)
        q(sample_route, devices[303], 202)
        limit = time.monotonic() + 5
        while q(route+"?transport=tcp")["persisted"] != 2:
            assert time.monotonic() < limit
            time.sleep(.03)
        assert page_filter(measured_zero)["total"] == 0
        missing_page = page_filter(absent_value)
        assert missing_page["total"] == 1 and missing_page["rows"][0]["values"] == [25.5, None]
        fresh_25 = page_filter(window_25)
        assert fresh_25["total"] == 2 and fresh_25["rows"][0]["device"] == 303
        tail = page_filter({"cursor":fresh_25["next"],"limit":1})
        assert tail["total"] == 2 and tail["rows"][0]["device"] == 303
        criteria = {"snapshot":original_25["snapshot"],"column":"reading"}
        stats = q("/api/lab/datasets/summary",criteria)
        assert stats["total"]["rows"] == 1 and stats["total"]["mean"] == 25.5
        chart = q("/api/lab/datasets/trend",criteria)
        assert sum(p["samples"] for p in chart["points"]) == 1
        filtered_csv = q("/api/lab/datasets/export",{"snapshot":criteria["snapshot"]},raw=True).decode("utf-8-sig")
        assert len(filtered_csv.splitlines()) == 2 and filtered_csv.splitlines()[1].startswith("303,")
        def sorted_rows(dataset, direction, *, number=None, q_sorted=q):
            filter_ = {"dataset":dataset,"sort":{"column":"reading","direction":direction}}
            if number:
                filter_["number"] = number
            page = q_sorted("/api/lab/datasets/query", {"filter":filter_,"limit":1})
            snapshot, count = page["snapshot"], page["total"]
            rows = page["rows"][:]
            while page.get("next"):
                page = q_sorted("/api/lab/datasets/query", {"cursor":page["next"],"limit":2})
                assert page["total"] == count and page["snapshot"] == snapshot
                rows.extend(page["rows"])
            assert len(rows) == count
            return snapshot,rows

        asc_stamp, ordered_asc = sorted_rows(key,"asc")
        _, ordered_desc = sorted_rows(key,"desc")
        assert [r["values"][0] for r in ordered_asc] == [17,25.5,25.5]
        assert ordered_desc == ordered_asc[1:]+ordered_asc[:1]
        assert datetime.fromisoformat(ordered_asc[1]["at"]) >= datetime.fromisoformat(ordered_asc[2]["at"])
        csv_sorted = q("/api/lab/datasets/export",{"snapshot":asc_stamp},raw=True).decode("utf-8-sig")
        assert [float(r.rsplit(",",1)[-1]) for r in csv_sorted.splitlines()[1:]] == [17,25.5,25.5]
        _, filtered_sorted = sorted_rows(key,"desc",number={"column":"reading","operator":"le","value":17})
        assert [r["values"][0] for r in filtered_sorted] == [17]
        for column,direction in (("unknown","asc"),("reading","none")):
            q("/api/lab/datasets/query",{"filter":{"dataset":key,"sort":{"column":column,"direction":direction}}},422)
        reader(303,"query",filtered(key,0,"reading","ge",value=25),403)
        reader_sorted = filtered(key,303,"reading","ge",value=25)
        reader_sorted["filter"]["sort"] = {"column":"reading","direction":"desc"}
        scoped = reader(303,"query",reader_sorted)
        assert scoped["total"] == 2 and all(r["device"] == 303 and r["values"] == [25.5] for r in scoped["rows"])
        following_scoped = reader(303,"query",{"cursor":scoped["next"],"limit":1})
        assert following_scoped["snapshot"] == scoped["snapshot"] and following_scoped["rows"][0]["device"] == 303
        csv_scoped = reader(303,"export",{"snapshot":scoped["snapshot"]},raw=True).decode("utf-8-sig")
        assert len(csv_scoped.splitlines()) == 3 and all(line.startswith("303,") for line in csv_scoped.splitlines()[1:])
        reader(404,"export",{"snapshot":scoped["snapshot"]},409)
        reader(404,"query",filtered(key,303,"reading","ge",value=25),403)
        pairs = q(pair_route,pair_request)
        assert pairs["leftRows"]==2 and pairs["rightRows"]==1
        assert [(x["left"],x["right"]) for x in pairs["pairs"]]==[(25.5,25.5)], pairs
        null_side = q(pair_route,{**pair_request,"right":{"dataset":other_key,"column":"unmapped"}})
        assert [(x["left"],x["right"]) for x in null_side["pairs"]]==[(25.5,None)]
        assert q(pair_route,{**pair_request,"device":404})["pairs"]==[]
        assert q(compare_route, fixed) == compared, "old per-source history changed"
        refreshed = q(compare_route, {"a": capture(key, 303), "b": capture(other_key, 303)})
        counts = [sum(p["samples"] for p in s["trend"]["points"]) for s in refreshed["sources"]]
        assert counts == [2, 1]
        assert all(p["mean"] == 25.5 for s in refreshed["sources"] for p in s["trend"]["points"] if p["samples"])
        for device, expected_value in ((303,25.5),(404,17)):
            other = following[device]
            query = {"dataset": key, "device": device, "from": start_time.isoformat(),
                     "to": (datetime.now().astimezone()+timedelta(minutes=1)).isoformat()}
            p = reader(device, "query", {"filter":query, "limit":1})
            recorded[device] = p
            assert p["rows"][0]["device"] == device and p["rows"][0]["values"] == [expected_value]
            summary = reader(device, "summary", {"snapshot":p["snapshot"],"column":"reading"})
            assert [row["device"] for row in summary["devices"]] == [device]
            assert summary["total"]["mean"] == expected_value
            trend = reader(device, "trend", {"snapshot":p["snapshot"],"column":"reading"})
            assert {row["mean"] for row in trend["points"] if row["samples"]} == {expected_value}
            exported = reader(device, "export", {"snapshot":p["snapshot"]}, raw=True).decode("utf-8-sig")
            assert f"\n{device}," in exported and f"\n{other}," not in exported
            reader(device, "query", {"filter":{**query,"device":0}}, 403)
            reader(device, "query", {"filter":{**query,"device":other}}, 403)
            reader(device, "query", {"filter":{**query,"dataset":other_key}}, 403)
            reader(device, "query", {"filter":query}, 403, request_origin="http://different.example")
            for name in ("summary","trend","export"):
                req = {"snapshot":p["snapshot"]}
                if name != "export":
                    req["column"]="reading"
                reader(other,name,req,409)
                q("/api/lab/datasets/"+name,req,409)
        cursor = recorded[303]["next"]
        reader(404,"query",{"cursor":cursor},409)
        second = reader(303,"query",{"cursor":cursor,"limit":1})
        assert second["total"] == 2 and second["rows"][0]["device"] == 303 and "next" not in second
        owner_page = q("/api/lab/datasets/query", {"filter":{"dataset":key,"device":303}})
        reader(303,"export",{"snapshot":owner_page["snapshot"]},409)
        sql("fresh", fresh, "REVOKE SELECT ON workbench_lab_data.dataset_1 FROM dw_qa_view")
        reader(303, "query", base_query, 503)
        assert q("/api/lab/datasets/query", base_query)["total"] == 2
        wait_health(blank, "fresh", lambda code,h: code == 503 and h["database"] == "reachable" and
                    h["ingest"] == "recent_demo_samples" and h["verifiedScopes"] == 0)
        subprocess.run([pg / "pg_ctl", "-D", root/"fresh", "-m", "fast", "stop"], check=True, capture_output=True)
        wait_health(blank, "fresh", lambda code,h: code == 503 and h["database"] == "unavailable" and h["ingest"] == "stopped")
        subprocess.run([pg / "pg_ctl", "-D", root/"fresh", "-l", root/"fresh.log", "-w", "-o",
                        f"-h 127.0.0.1 -c unix_socket_directories='' -p {fresh}", "start"],
                       check=True, capture_output=True)
        wait_health(blank, "fresh", lambda code,h: code == 503 and h["database"] == "reachable" and h["ingest"] == "stopped")
        assert q("/api/lab/datasets/query", base_query)["total"] == 2
        stop(proc4)
        reopened, final_origin = launch("fresh", fresh)
        wait_health(final_origin, "fresh", lambda code,h: code == 200 and h["readers"] == "disabled")
        assert request(final_origin, "fresh", "/api/lab/datasets/query", base_query)["total"] == 2
        if soak:
            from lab_soak_contract import run_soak
            q_final = lambda endpoint, value=None, expected=200, **opts: request(
                final_origin, "fresh", endpoint, value, expected, **opts)
            report = run_soak(q_final, key)
            assert report["persisted"] == 64
        from lab_soak_contract import tcp_sample
        request(final_origin, "fresh", start_route, {"address":303}, 201)
        tcp_now = request(final_origin, "fresh", route+"?transport=tcp")
        request(final_origin, "fresh", sample_route,
                {"address":303,"instance":tcp_now["instance"],"hex":tcp_sample(0)}, 202)
        zero_query = {"filter":{"dataset":other_key,"device":303,
                                "number":{"column":"reading","operator":"eq","value":0}}}
        deadline = time.monotonic()+5
        while True:
            zero = request(final_origin, "fresh", "/api/lab/datasets/query", zero_query)
            if zero["total"] == 1:
                break
            assert zero["total"] == 0 and time.monotonic()<deadline, zero
            time.sleep(.03)
        assert zero["rows"][0]["values"] == [0, None]
        zero_query["filter"]["number"] = {"column":"reading","operator":"missing"}
        assert request(final_origin, "fresh", "/api/lab/datasets/query", zero_query)["total"] == 0
        def sort_final(endpoint,value=None,expected=200,**options):
            return request(final_origin,"fresh",endpoint,value,expected,**options)

        old_sorted = sort_final("/api/lab/datasets/query", {"filter":{"dataset":other_key,
                               "sort":{"column":"reading","direction":"desc"}},"limit":1})
        sort_final(start_route, {"address":404}, 201)
        udp_now = sort_final(route+"?transport=udp")
        sort_final("/api/lab/dataset-bindings", {"dataset":other_key,"device":404,
                   "fields":[{"column":"unmapped","field":"one"}]}, 201)
        sort_final(sample_route, {"address":404,"instance":udp_now["instance"],"hex":udp_sample["hex"]}, 202)
        deadline = time.monotonic()+5
        while sort_final(route+"?transport=udp")["persisted"] != 1:
            assert time.monotonic()<deadline
            time.sleep(.03)
        assert old_sorted["total"] >= 2
        frozen_tail = sort_final("/api/lab/datasets/query", {"cursor":old_sorted["next"],"limit":200})
        assert frozen_tail["total"] == old_sorted["total"] and all(r["device"]==303 for r in frozen_tail["rows"])
        for direction in ("asc","desc"):
            _, with_null = sorted_rows(other_key,direction,q_sorted=sort_final)
            assert with_null[-1]["values"] == [None,17] and with_null[-1]["device"]==404
            assert len(with_null) == old_sorted["total"]+1
        # Create a harmless synthetic decoy in the second table at the exact
        # same stored timestamp as the real zero event, but with a new event ID.
        sql("fresh",fresh,"""
          WITH exact_time AS (
            SELECT e.site_id,e.device_id,e.profile_key,e.revision,d.dw_received_at
              FROM workbench.telemetry_event e JOIN workbench_lab_data.dataset_2 d
              ON (e.site_id,e.device_id,e.event_id)=(d.dw_site_id,d.dw_device_id,d.dw_event_id)
              WHERE d.field_reading=0 LIMIT 1
          ), decoy AS (
            INSERT INTO workbench.telemetry_event(site_id,device_id,event_id,profile_key,revision,received_at)
              SELECT site_id,device_id,gen_random_uuid(),profile_key,revision,dw_received_at FROM exact_time
              RETURNING site_id,device_id,event_id,received_at
          )
          INSERT INTO workbench_lab_data.dataset_2(dw_site_id,dw_device_id,dw_event_id,dw_received_at,field_reading)
            SELECT site_id,device_id,event_id,received_at,999 FROM decoy;
        """)
        broad_pair = {**pair_request,"from":start_time.isoformat(),
                      "to":(datetime.now().astimezone()+timedelta(minutes=1)).isoformat()}
        linked = sort_final(pair_route,broad_pair)
        assert linked["leftRows"]==linked["rightRows"] and len(linked["pairs"])==linked["leftRows"]-1, linked
        assert [p for p in linked["pairs"] if p["left"]==0][0]["right"]==0
        assert all(p["right"]!=999 for p in linked["pairs"])
        # Disposable DB-only cardinality fixture, not a claim about ingesting
        # or serving 20,001 devices. It tests the exact refusal boundary.
        seed = """
            WITH fixture AS (
                SELECT e.site_id,e.device_id,e.profile_key,e.revision
                FROM workbench.telemetry_event e JOIN workbench_lab_data.dataset_2 d
                  ON (e.site_id,e.device_id,e.event_id)=(d.dw_site_id,d.dw_device_id,d.dw_event_id)
                WHERE d.field_reading=0 LIMIT 1
            ), new_rows AS (
                INSERT INTO workbench.telemetry_event(site_id,device_id,event_id,profile_key,revision,received_at)
                SELECT site_id,device_id,gen_random_uuid(),profile_key,revision,'2000-01-01T00:00:00Z'::timestamptz
                  FROM fixture CROSS JOIN generate_series(1,%d)
                RETURNING site_id,device_id,event_id,received_at
            )
            INSERT INTO workbench_lab_data.dataset_2(dw_site_id,dw_device_id,dw_event_id,dw_received_at,field_reading)
            SELECT site_id,device_id,event_id,received_at,1 FROM new_rows;
        """
        limit_query = {"filter":{"dataset":other_key,"from":"1999-12-31T00:00:00Z","to":"2000-01-02T00:00:00Z",
                                 "sort":{"column":"reading","direction":"asc"}},"limit":1}
        sql("fresh",fresh,seed % 20000)
        assert sort_final("/api/lab/datasets/query",limit_query)["total"] == 20000
        sql("fresh",fresh,seed % 1)
        refusal = sort_final("/api/lab/datasets/query",limit_query,422)
        assert "20,000" in refusal["error"] and "snapshot" not in refusal
        over_pairs=sort_final(pair_route,{**pair_request,"from":"2000-01-01T00:00:00Z",
                                         "to":"2000-01-01T01:00:00Z"},422)
        assert "500" in over_pairs["error"] and "pairs" not in over_pairs
        stop(reopened)
        sql("fresh", fresh, "GRANT UPDATE (field_reading) ON workbench_lab_data.dataset_1 TO dw_qa_view")
        reader_start_failure(reader_config(fresh), "excessive privileges")
    if prior is not None:
        with prior.open("rb") as f:
            prior_hash=sha256(f.read()).hexdigest()
        with app.open("rb") as f:
            current_hash=sha256(f.read()).hexdigest()
        print(json.dumps({"test":"two_binary_upgrade_rehearsal","priorSha256":prior_hash,
                          "currentSha256":current_hash,"preservedRows":len(json.loads(snapshot_before)),
                          "databaseChanged":"restored disposable clone only"},sort_keys=True))
    print("PostgreSQL 16: guarded restore, fresh operator flow and two scoped reader workflows passed")


if __name__ == "__main__":
    parser=argparse.ArgumentParser(description=__doc__)
    for name in ("pg_bin","pg_share","gateway"):
        parser.add_argument(name,type=Path)
    parser.add_argument("--soak",action="store_true")
    parser.add_argument("--prior-gateway",type=Path,
                        help="trusted older DeviceWorkbench lab executable from before query presets")
    args=parser.parse_args()
    prior=args.prior_gateway.resolve() if args.prior_gateway else None
    gateway=args.gateway.resolve()
    if prior and (not prior.is_file() or not os.access(prior,os.X_OK) or prior==gateway):
        parser.error("the prior gateway must be a separate trusted executable")
    main(args.pg_bin.resolve(),args.pg_share.resolve(),gateway,soak=args.soak,prior=prior)
