"""Transfer a private torrent between two native libtorrent 2.1 sessions."""
import hashlib
import pathlib
import sys
import time
from urllib.parse import urlsplit

import libtorrent as lt

tracker, work = sys.argv[1], pathlib.Path(sys.argv[2])
assert urlsplit(tracker).hostname == "127.0.0.1" and urlsplit(tracker).scheme == "wss"
payload = bytes(range(251)) * 1024
name = "peergo-rtc.bin"
info = {
    "name": name.encode(),
    "length": len(payload),
    "piece length": 16384,
    "pieces": b"".join(hashlib.sha1(payload[i:i+16384]).digest() for i in range(0, len(payload), 16384)),
    "private": 1,
}
metainfo = lt.bencode({"announce": tracker.encode(), "info": info})
def diagnostics(session):
    alerts = session.pop_alerts()
    for alert in alerts:
        if isinstance(alert, lt.tracker_error_alert):
            print(alert.error.message(), flush=True)
    return alerts

sessions = []
handles = []
for role in ("seed", "download"):
    folder = work / role
    folder.mkdir()
    if role == "seed":
        (folder / name).write_bytes(payload)
    settings = {
        "listen_interfaces": "127.0.0.1:0",
        # The loopback fixture uses an ephemeral self-signed certificate.
        "validate_https_trackers": False,
        "enable_dht": False, "enable_lsd": False, "enable_natpmp": False, "enable_upnp": False,
        "dht_bootstrap_nodes": "", "webtorrent_stun_server": "",
        "allow_multiple_connections_per_ip": True,
        "alert_mask": int(lt.alert.category_t.error_notification | lt.alert.category_t.tracker_notification),
    }
    session = lt.session(settings)
    sessions.append(session)
    params = lt.load_torrent_buffer(metainfo)
    params.save_path = str(folder)
    handles.append(session.add_torrent(params))
    if role == "seed":
        deadline = time.monotonic() + 25
        while time.monotonic() < deadline:
            alerts = diagnostics(session)
            if any(isinstance(a, lt.tracker_reply_alert) for a in alerts):
                break
            time.sleep(0.1)

deadline = time.monotonic() + 40
while time.monotonic() < deadline:
    for session in sessions:
        diagnostics(session)
    if handles[1].status().is_seeding:
        assert (work / "download" / name).read_bytes() == payload
        print("verified", len(payload), "bytes with libtorrent", lt.version)
        break
    time.sleep(0.1)
else:
    raise RuntimeError("native WebTorrent transfer timed out")
