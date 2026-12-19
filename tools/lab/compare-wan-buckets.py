#!/usr/bin/env python3
"""Compare two already normalized WAN byte series without resampling."""
import argparse
import json
from pathlib import Path


def load_series(path, *, allow_empty=False):
    rows = json.loads(path.read_text())
    if not isinstance(rows, list):
        raise ValueError("expected an array of buckets")
    if not rows and not allow_empty:
        raise ValueError("expected a nonempty array of buckets")

    buckets = {}
    for row in rows:
        if not isinstance(row, dict) or set(row) != {"start", "end", "rx_bytes", "tx_bytes"}:
            raise ValueError("each bucket needs start, end, rx_bytes, and tx_bytes")
        start, end = row["start"], row["end"]
        if type(start) is not int or type(end) is not int or start >= end:
            raise ValueError("bucket boundaries must be increasing integer UTC epoch seconds")
        window = start, end
        if window in buckets:
            raise ValueError(f"duplicate bucket [{start}, {end})")
        values = row["rx_bytes"], row["tx_bytes"]
        if any(value is not None and (type(value) is not int or value < 0) for value in values):
            raise ValueError("byte counts must be nonnegative integers or null")
        buckets[window] = values

    windows = sorted(buckets)
    for (_, previous_end), (start, _) in zip(windows, windows[1:]):
        if previous_end > start:
            raise ValueError("bucket windows overlap")
    return buckets


def compare(expected, actual, tolerance):
    issues = []
    for start, end in sorted(expected.keys() | actual.keys()):
        window = start, end
        label = f"[{start}, {end})"
        if window not in actual:
            issues.append(f"{label}: no observed bucket with these boundaries")
            continue
        if window not in expected:
            issues.append(f"{label}: no reference bucket with these boundaries")
            continue
        for direction, reference, observed in zip(("RX", "TX"), expected[window], actual[window]):
            if reference in (None, 0) or observed in (None, 0):
                if reference != observed:
                    issues.append(f"{label} {direction}: expected {reference}, observed {observed}")
            elif abs(reference - observed) > tolerance:
                issues.append(f"{label} {direction}: delta {observed - reference:+d} B exceeds {tolerance} B")
    return issues


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("reference", type=Path)
    parser.add_argument("observed", type=Path)
    parser.add_argument("--tolerance-bytes", type=int, default=0, help="absolute error budget per active direction and bucket")
    options = parser.parse_args()
    if options.tolerance_bytes < 0:
        parser.error("tolerance must be nonnegative")
    series = []
    for label, path in (("reference", options.reference), ("observed", options.observed)):
        try:
            series.append(load_series(path, allow_empty=label == "observed"))
        except (OSError, ValueError) as error:
            parser.error(f"{label}: {error}")

    issues = compare(*series, options.tolerance_bytes)
    if issues:
        print("\n".join(issues))
        return 1
    print(f"Matched {len(series[0])} buckets in both directions.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
