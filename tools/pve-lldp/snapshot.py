#!/usr/bin/env python3
"""Write one StatFerry gauge from lldpd's local, receive-only neighbor table."""
import argparse
import json
import os
from pathlib import Path
import re
import resource
import subprocess
import tempfile
import time


METRIC = "statferry_lldp_neighbor_snapshot_unixtime_seconds"
IFACE = re.compile(r"[A-Za-z0-9][A-Za-z0-9_.-]{0,14}")
MAC = re.compile(r"[0-9a-f]{2}(?::[0-9a-f]{2}){5}")
TTL = re.compile(r"[0-9]{1,5}")
MAX_JSON = 256 * 1024
TAP = re.compile(r"tap[0-9]+i[0-9]+")
VETH = re.compile(r"(?:veth[0-9]+i[0-9]+|fwpr[0-9]+p[0-9]+)")


def unicast(mac):
    return MAC.fullmatch(mac) and mac != "00:00:00:00:00:00" and not int(mac[:2], 16) & 1


def verify_bridge_members(net_root, bridge, interface, rows):
    parent = net_root / bridge
    # PVE's API network list can reflect pending configuration. Compare live
    # sysfs membership to kernel link types, not only the configured NIC name.
    paths = {}
    for entry in (parent / "brif").iterdir():
        if len(paths) >= 1024 or not IFACE.fullmatch(entry.name):
            raise ValueError("unsupported live bridge member inventory")
        paths[entry.name] = entry
    if interface not in paths or not isinstance(rows, list) or len(rows) != len(paths):
        raise ValueError("unstable live bridge membership")
    seen = set()
    parent_path = parent.resolve(strict=True)
    for row in rows:
        name = row["ifname"]
        if name not in paths or name in seen or row.get("master") != bridge:
            raise ValueError("unstable live bridge membership")
        seen.add(name)
        member = net_root / name
        if (paths[name].resolve(strict=True) != (member / "brport").resolve(strict=True) or
                (member / "master").resolve(strict=True) != parent_path):
            raise ValueError("unverified live bridge member")
        info = row.get("linkinfo", {})
        kind = info.get("info_kind")
        device = (member / "device").exists()
        if name == interface and device and kind is None:
            continue
        # Allow only PVE-shaped guest names with corroborated kernel types.
        # An unrecognized virtual interface is not assumed to be a guest.
        guest_tap = (TAP.fullmatch(name) and kind == "tun" and
                     info.get("info_data", {}).get("type") == "tap")
        guest_veth = VETH.fullmatch(name) and kind == "veth"
        if name == interface or device or not (guest_tap or guest_veth):
            raise ValueError("multiple or unknown physical bridge members")


def host_binding(bridge, interface):
    net_root = Path("/sys/class/net")
    parent = net_root / bridge
    link = net_root / interface
    if not ((parent / "bridge").is_dir() and (link / "device").exists()
            and (link / "master").resolve(strict=True) == parent.resolve(strict=True)
            and (parent / "brif" / interface).exists()
            and (link / "carrier").read_text().strip() == "1"):
        raise ValueError("unverified local bridge member")
    rows = json.loads(read_command(["/usr/sbin/ip", "-j", "-d", "link", "show", "master", bridge], 1),
                      object_pairs_hook=unique_keys)
    verify_bridge_members(net_root, bridge, interface, rows)
    bridge_mac, own_mac = ((x / "address").read_text().strip().lower() for x in (parent, link))
    if not unicast(bridge_mac) or not unicast(own_mac):
        raise ValueError("invalid local MAC")
    return bridge_mac, own_mac


def file_limit():
    # The fixed CLI may never write more than this much, before we parse it.
    resource.setrlimit(resource.RLIMIT_FSIZE, (MAX_JSON + 1, MAX_JSON + 1))


def read_command(args, deadline):
    with tempfile.TemporaryFile() as report:
        subprocess.run(args, stdin=subprocess.DEVNULL, stdout=report,
                       stderr=subprocess.DEVNULL, timeout=deadline, check=True,
                       preexec_fn=file_limit)
        report.seek(0)
        raw = report.read(MAX_JSON + 1)
    if len(raw) > MAX_JSON:
        raise ValueError("oversized local command output")
    return raw


def read_lldpd(interface):
    return read_command(
        ["/usr/sbin/lldpcli", "-f", "json0", "show", "neighbors", "ports",
         interface, "details", "hidden"], 2)


def unique_keys(pairs):
    out = {}
    for key, value in pairs:
        if key in out:
            raise ValueError("duplicate JSON key")
        out[key] = value
    return out


def only(items):
    if not isinstance(items, list) or len(items) != 1 or not isinstance(items[0], dict):
        raise ValueError("missing or ambiguous local LLDP row")
    return items[0]


def label(value, allow_empty=False):
    if not isinstance(value, str) or len(value) > 128 or (not value and not allow_empty):
        raise ValueError("invalid LLDP label length")
    if any(not " " <= c <= "~" for c in value):
        raise ValueError("invalid LLDP label character")
    return '"' + value.replace("\\", "\\\\").replace('"', '\\"') + '"'


def render(raw, bridge, bridge_mac, interface, own_mac, sampled_at):
    # json0 uses arrays at every level (including id, port/descr and ttl).
    # Its "age" is the last-change age; do not use it as a wire timestamp.
    document = json.loads(raw, object_pairs_hook=unique_keys)
    peer = only(only(document["lldp"])["interface"])
    if peer.get("name") != interface or peer.get("via") != "LLDP":
        raise ValueError("unexpected local interface or neighbor protocol")
    chassis = only(only(peer["chassis"])["id"])
    port = only(peer["port"])
    port_identity = only(port["id"])
    mac = chassis["value"].lower()
    if chassis["type"] != "mac" or not unicast(mac) or mac in (bridge_mac, own_mac):
        raise ValueError("invalid remote chassis identity")
    port_id = port_identity["value"]
    subtype = port_identity["type"]
    if subtype == "mac":
        if not unicast(port_id.lower()):
            raise ValueError("invalid remote port id")
    elif subtype not in ("ifname", "local", "ifalias", "port-component"):
        raise ValueError("unsupported remote port id type")
    ttl = only(port["ttl"])["value"]
    if not TTL.fullmatch(ttl) or not 0 < int(ttl) <= 65535:
        raise ValueError("invalid TTL")
    desc = only(port["descr"])["value"] if "descr" in port else ""
    fields = {
        "schema": "1", "bridge": bridge, "bridge_mac": bridge_mac, "ifname": interface,
        "chassis_subtype": "mac", "chassis_id": mac, "port_subtype": subtype,
        "port_id": port_id, "port_description": desc, "ttl_seconds": ttl,
    }
    labels = ",".join(key + "=" + label(value, key == "port_description") for key, value in fields.items())
    return f"# TYPE {METRIC} gauge\n{METRIC}{{{labels}}} {sampled_at}\n"


def write_snapshot(path, contents):
    # node_exporter ignores the temporary file and sees only full replacements.
    fd, temporary = tempfile.mkstemp(dir=path.parent, prefix=".statferry-lldp-")
    try:
        with os.fdopen(fd, "w", encoding="ascii") as handle:
            handle.write(contents)
            handle.flush()
            os.fchmod(handle.fileno(), 0o644)
        os.replace(temporary, path)
    finally:
        if os.path.exists(temporary):
            os.unlink(temporary)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--bridge", required=True)
    parser.add_argument("--interface", required=True)
    parser.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()
    if not (IFACE.fullmatch(args.bridge) and IFACE.fullmatch(args.interface)
            and args.bridge != args.interface and args.output.is_absolute()
            and args.output.name == "statferry-lldp.prom"):
        parser.error("require exact bridge/interface names and absolute path to statferry-lldp.prom")
    contents = ""
    try:
        binding = host_binding(args.bridge, args.interface)
        sampled_at = int(time.time())
        raw = read_lldpd(args.interface)
        if host_binding(args.bridge, args.interface) == binding:
            contents = render(raw, args.bridge, binding[0], args.interface, binding[1], sampled_at)
    except (AttributeError, KeyError, OSError, RecursionError, TypeError, ValueError, subprocess.SubprocessError):
        # Publish an empty replacement, not a previous snapshot and not a
        # description or identifier in the service journal.
        pass
    write_snapshot(args.output, contents)


if __name__ == "__main__":
    main()
