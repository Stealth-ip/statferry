#!/usr/bin/env python3
"""Build the embedded IPv4 snapshot from a checksum-pinned IPtoASN TSV gzip."""

import argparse
import gzip
import hashlib
import io
import ipaddress
from pathlib import Path
import struct
import unicodedata


def snapshot(source):
    ranges = io.BytesIO()
    operators = {}
    previous_end = -1
    for line in source:
        first, last, as_number, _, description = line.rstrip("\n").split("\t")
        start = int(ipaddress.IPv4Address(first))
        end = int(ipaddress.IPv4Address(last))
        asn = int(as_number)
        if not previous_end < start <= end or not 0 <= asn <= 0xFFFFFFFF:
            raise ValueError("upstream contains invalid or overlapping IPv4 ranges")
        previous_end = end
        if not asn:
            continue
        if not description.strip() or any(unicodedata.category(c) == "Cc" for c in description):
            raise ValueError("upstream contains an invalid AS description")
        index = operators.setdefault((asn, description), len(operators))
        ranges.write(struct.pack(">III", start, end, index))
    if not operators:
        raise ValueError("upstream has no routed IPv4 ranges")

    data = io.BytesIO()
    data.write(struct.pack(">4sII", b"ASN1", ranges.tell() // 12, len(operators)))
    data.write(ranges.getbuffer())
    for asn, description in operators:
        encoded = description.encode("utf-8")
        data.write(struct.pack(">IH", asn, len(encoded)))
        data.write(encoded)
    return data.getvalue()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("upstream", type=Path)
    parser.add_argument("sha256", help="expected SHA-256 of the original upstream gzip")
    parser.add_argument(
        "--output",
        type=Path,
        default=Path(__file__).resolve().parents[1] / "internal/iptoasn/ipv4.asn.gz",
    )
    args = parser.parse_args()
    compressed = args.upstream.read_bytes()
    if hashlib.sha256(compressed).hexdigest() != args.sha256.lower():
        parser.error("upstream SHA-256 mismatch")
    with io.TextIOWrapper(gzip.GzipFile(fileobj=io.BytesIO(compressed)), encoding="utf-8") as source:
        data = snapshot(source)
    # Omit the original filename and timestamp for deterministic output.
    with args.output.open("wb") as output:
        with gzip.GzipFile(filename="", fileobj=output, mode="wb", compresslevel=9, mtime=0) as stream:
            stream.write(data)


if __name__ == "__main__":
    main()
