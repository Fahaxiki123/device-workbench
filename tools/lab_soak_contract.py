"""Bounded integration sample for two disposable synthetic listeners.

This helper takes the test harness's same-origin request function (the CLI
does not accept a host). It exercises only ordinary synthetic telemetry.
"""
import csv
from datetime import datetime, timedelta, timezone
from io import StringIO
import json
import math
import struct
import time

PAIRS = 32
INTERVAL = .55


def crc16(data):
    state = 0xFFFF
    for octet in data:
        state ^= octet
        for _ in range(8):
            state = (state >> 1) ^ (0xA001 if state & 1 else 0)
    return state


def tcp_sample(value):
    tcp = struct.pack(">2sHHHHifI", b"\x81\xf1", 26, 303, 42, 0, -15, value, 1)
    return (tcp + struct.pack(">H", crc16(tcp)) + b"\xe1\x81").hex()


def samples_for(index):
    # Independent Python serialisation of the two committed QA templates.
    # Each sample carries a distinguishable value so cardinality alone
    # cannot hide duplicates or the wrong field.
    udp = struct.pack("<2sHHII", b"\x42\xa0", 404, 91, 17+index, 0)
    return {303: tcp_sample(25.5+index),
            404: (udp + struct.pack("<H", crc16(udp)) + b"\xc0\x5a").hex()}


def latency_ms(values):
    ordered = sorted(values)
    return {"p50": round(1000*ordered[math.ceil(.50*len(ordered))-1], 2),
            "p95": round(1000*ordered[math.ceil(.95*len(ordered))-1], 2),
            "max": round(1000*ordered[-1], 2)}


def run_soak(q, table):
    # Called only by a smoke test that starts its own IPv4 loopback Go
    # gateway and temporary SCRAM PostgreSQL. No network target is accepted.
    root = "/api/lab/wire-ingress"
    query = "/api/lab/datasets/query"
    times = {"submit": [], "pair_persistence": [], "query": [], "export": []}
    statuses = {303: root+"?transport=tcp", 404: root+"?transport=udp"}
    current = {}
    for device in statuses:
        assert q(statuses[device]) == {"active": False}
        q(root+"/start", {"address":device}, 201)
        state = q(statuses[device])
        assert state["active"] and state["address"] == device and state["persisted"] == 0
        current[device] = state["instance"]
    start = time.monotonic()
    begin = datetime.now(timezone.utc)
    end = begin+timedelta(minutes=3)
    owner_filter = {"dataset":table,"from":begin.isoformat(),"to":end.isoformat()}
    assert q(query, {"filter":owner_filter})["total"] == 0
    frozen = None
    frozen_rows = None
    next_round = start
    next_submit = {device: start for device in statuses}
    for idx in range(PAIRS):
        time.sleep(max(0,next_round-time.monotonic()))
        round_at = time.monotonic()
        next_round = round_at+INTERVAL
        packets = samples_for(idx)
        for device in statuses:
            # Enforce spacing on each listener even if OS scheduling delayed an earlier send.
            time.sleep(max(0, next_submit[device] - time.monotonic()))
            t = time.monotonic()
            result = q(root+"/sample", {"address":device,"instance":current[device],"hex":packets[device]}, 202)
            finished = time.monotonic()
            next_submit[device] = finished + INTERVAL
            times["submit"].append(finished-t)
            assert result == {"state":"sent","persistence":"unconfirmed"}
        limit = time.monotonic()+4
        while True:
            states = [q(url) for url in statuses.values()]
            assert all(s["rejected"] == 0 and s["failed"] == 0 and s.get("unserved",0) == 0
                       and s["persisted"] <= idx+1 for s in states), states
            if all(s["persisted"] == idx+1 for s in states):
                break
            assert time.monotonic()<limit, states
            time.sleep(.02)
        times["pair_persistence"].append(time.monotonic()-round_at)
        if idx%4==3:
            t=time.monotonic()
            page=q(query,{"filter":owner_filter,"limit":5})
            times["query"].append(time.monotonic()-t)
            assert page["total"]==2*(idx+1) and page["rows"]
            if idx==7:
                frozen=page["snapshot"]
                frozen_rows=page["total"]
    elapsed=time.monotonic()-start
    assert frozen_rows==16
    t=time.monotonic()
    old=q("/api/lab/datasets/export",{"snapshot":frozen},raw=True).decode("utf-8-sig")
    times["export"].append(time.monotonic()-t)
    frozen_csv=list(csv.reader(StringIO(old)))[1:]
    assert len(frozen_csv)==frozen_rows
    assert {(int(r[0]),float(r[-1])) for r in frozen_csv}=={
        (device,base+i) for device,base in ((303,25.5),(404,17)) for i in range(8)
    }
    for device, base in ((303,25.5),(404,17)):
        requested={**owner_filter,"device":device}
        page=q(query,{"filter":requested,"limit":7})
        snap=page["snapshot"]
        rows=[]
        while True:
            assert page["total"]==PAIRS
            rows.extend(page["rows"])
            if not page.get("next"):
                break
            page=q(query,{"cursor":page["next"],"limit":7})
        expected=[base+i for i in reversed(range(PAIRS))]
        assert [r["values"][0] for r in rows]==expected
        assert {r["device"] for r in rows}=={device}
        summary=q("/api/lab/datasets/summary",{"snapshot":snap,"column":"reading"})
        assert summary["total"]=={"rows":PAIRS,"samples":PAIRS,"mean":sum(expected)/PAIRS,
                                  "minimum":base,"maximum":base+PAIRS-1}
        trend=q("/api/lab/datasets/trend",{"snapshot":snap,"column":"reading"})
        assert sum(p["samples"] for p in trend["points"])==PAIRS
        t=time.monotonic()
        text=q("/api/lab/datasets/export",{"snapshot":snap},raw=True).decode("utf-8-sig")
        times["export"].append(time.monotonic()-t)
        parsed=list(csv.reader(StringIO(text)))
        assert len(parsed)==PAIRS+1
        assert [float(row[-1]) for row in parsed[1:]]==expected
        assert {int(row[0]) for row in parsed[1:]}=={device}
        assert q(root+"/stop",{"address":device,"instance":current[device]})=={"active":False}
    report={"test":"two_loopback_synthetic_inputs","frames_per_input":PAIRS,
            "persisted":2*PAIRS,"elapsed_seconds":round(elapsed,2),"query_checks":len(times["query"]),
            "latency_ms":{k:latency_ms(v) for k,v in times.items()}}
    print(json.dumps(report,sort_keys=True))
    return report
