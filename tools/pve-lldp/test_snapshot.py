import json
from pathlib import Path
import tempfile
import unittest

import snapshot


# Shape checked against lldpd's upstream test_lldpcli.py json0 fixture.
# Identifiers and contents are synthetic (documentation MAC address range).
BRIDGE_MAC = "00:00:5e:00:53:11"
SELF_MAC = "00:00:5e:00:53:12"
PEER_MAC = "00:00:5e:00:53:22"


def fixture():
    return {"lldp": [{"interface": [{
        "name": "eno1",
        "via": "LLDP",
        "age": "8 days, 04:13:17",
        "chassis": [{"id": [{"type": "mac", "value": PEER_MAC}]}],
        "port": [{
            "id": [{"type": "mac", "value": PEER_MAC.upper()}],
            "descr": [{"value": "Port 3"}],
            "ttl": [{"value": "120"}],
        }],
    }]}]}


class Snapshot(unittest.TestCase):
    def parse(self, doc):
        return snapshot.render(json.dumps(doc), "vmbr0", BRIDGE_MAC, "eno1", SELF_MAC, 1797000000)

    def test_wire_evidence(self):
        got = self.parse(fixture())
        self.assertIn('chassis_id="' + PEER_MAC + '"', got)
        self.assertIn('port_id="' + PEER_MAC.upper() + '"', got)
        self.assertIn('port_description="Port 3",ttl_seconds="120"} 1797000000', got)
        self.assertNotIn("8 days", got)

    def test_no_peer_conflicting_peer_and_failures(self):
        for failure in ("missing", "conflict", "wrong-protocol", "self", "zero", "wrong-type", "control"):
            with self.subTest(failure=failure):
                doc = fixture()
                interfaces = doc["lldp"][0]["interface"]
                peer = interfaces[0]
                if failure == "missing":
                    interfaces.clear()
                elif failure == "conflict":
                    interfaces.append(peer)
                elif failure == "wrong-protocol":
                    peer["via"] = "CDPv2"
                elif failure == "self":
                    peer["chassis"][0]["id"][0]["value"] = SELF_MAC
                elif failure == "zero":
                    peer["port"][0]["ttl"][0]["value"] = "0"
                elif failure == "wrong-type":
                    peer["chassis"][0]["id"][0]["type"] = "local"
                else:
                    peer["port"][0]["descr"][0]["value"] = "Line\nTwo"
                with self.assertRaises(ValueError):
                    self.parse(doc)

    def test_optional_description_and_prometheus_escaping(self):
        doc = fixture()
        port = doc["lldp"][0]["interface"][0]["port"][0]
        port["id"] = [{"type": "local", "value": 'jack"3\\A'}]
        port.pop("descr")
        got = self.parse(doc)
        self.assertIn(r'port_id="jack\"3\\A",port_description=""', got)

    def test_live_members_override_pending_single_port_configuration(self):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            bridge = root / "vmbr0"
            (bridge / "brif").mkdir(parents=True)

            def add(name, physical, info):
                member = root / name
                member.mkdir()
                (member / "brport").mkdir()
                if physical:
                    (member / "device").mkdir()
                (member / "master").symlink_to(bridge)
                (bridge / "brif" / name).symlink_to(member / "brport")
                return {"ifname": name, "master": "vmbr0", "linkinfo": info}

            def remove(name):
                (bridge / "brif" / name).unlink()

            links = [add("eno1", True, {}),
                     add("veth101i0", False, {"info_kind": "veth"}),
                     add("fwpr107p0", False, {"info_kind": "veth"}),
                     add("tap110i0", False, {"info_kind": "tun", "info_data": {"type": "tap"}})]
            snapshot.verify_bridge_members(root, "vmbr0", "eno1", links)
            # The API may already claim bridge_ports=eno1 while the old
            # live configuration still carries a second physical path.
            for name, physical, info in [
                ("eno2", True, {}),
                ("bond0", False, {"info_kind": "bond"}),
                ("eno2.10", False, {"info_kind": "vlan"}),
                ("tap111i0", True, {"info_kind": "tun", "info_data": {"type": "tap"}}),
                ("fwpr111p0", False, {"info_kind": "vlan"}),
                ("unknown0", False, {"info_kind": "veth"}),
            ]:
                with self.subTest(name=name):
                    other = add(name, physical, info)
                    with self.assertRaises(ValueError):
                        snapshot.verify_bridge_members(root, "vmbr0", "eno1", links + [other])
                    with self.assertRaises(ValueError):
                        snapshot.verify_bridge_members(root, "vmbr0", "eno1", links)
                    remove(name)

    def test_atomic_empty_replacement(self):
        with tempfile.TemporaryDirectory() as d:
            path = Path(d) / "statferry-lldp.prom"
            snapshot.write_snapshot(path, self.parse(fixture()))
            old = path.stat().st_ino
            snapshot.write_snapshot(path, "")
            self.assertNotEqual(path.stat().st_ino, old)
            self.assertEqual(path.read_bytes(), b"")
            self.assertEqual(list(Path(d).iterdir()), [path])


if __name__ == "__main__":
    unittest.main()
