#!/usr/bin/env python3
"""Convert independent cumulative WAN observations to exact bucket deltas."""
import argparse
from bisect import bisect_left
import json
from pathlib import Path

DIRECTIONS = ("rx_bytes", "tx_bytes")


def read_rows(path, fields):
    rows = json.loads(path.read_text())
    if not isinstance(rows, list) or not rows:
        raise ValueError("expected a nonempty array")
    for row in rows:
        if not isinstance(row, dict) or set(row) != fields:
            raise ValueError(f"expected row fields: {', '.join(sorted(fields))}")
    return rows


def read_samples(path):
    samples = read_rows(path, {"at", "epoch", *DIRECTIONS})
    for row in samples:
        if type(row["at"]) is not int:
            raise ValueError("sample timestamps must be integer Unix seconds")
        epoch = row["epoch"]
        if epoch is not None and (not isinstance(epoch, str) or not epoch.strip()):
            raise ValueError("epoch must be a nonempty string or null")
        if any(row[key] is not None and (type(row[key]) is not int or row[key] < 0) for key in DIRECTIONS):
            raise ValueError("counter values must be nonnegative integers or null")
    samples.sort(key=lambda row: row["at"])
    if any(left["at"] == right["at"] for left, right in zip(samples, samples[1:])):
        raise ValueError("duplicate sample timestamp")
    return samples


def read_windows(path):
    rows = read_rows(path, {"start", "end"})
    windows = [(row["start"], row["end"]) for row in rows]
    if any(type(start) is not int or type(end) is not int or start >= end for start, end in windows):
        raise ValueError("bucket boundaries must be increasing integer Unix seconds")
    windows.sort()
    if any(end > following_start for (_, end), (following_start, _) in zip(windows, windows[1:])):
        raise ValueError("bucket windows overlap")
    return windows


def counter_delta(rows, direction):
    values = [row[direction] for row in rows]
    if None in values or any(left > right for left, right in zip(values, values[1:])):
        return None
    return values[-1] - values[0]


def normalize(samples, windows):
    timestamps = [row["at"] for row in samples]
    buckets = []
    for start, end in windows:
        bucket = {"start": start, "end": end, "rx_bytes": None, "tx_bytes": None}
        first = bisect_left(timestamps, start)
        last = bisect_left(timestamps, end)
        if last < len(samples) and timestamps[first] == start and timestamps[last] == end:
            rows = samples[first:last + 1]
            epoch = rows[0]["epoch"]
            if epoch is not None and all(row["epoch"] == epoch for row in rows):
                for direction in DIRECTIONS:
                    bucket[direction] = counter_delta(rows, direction)
        buckets.append(bucket)
    return buckets


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("samples", type=Path)
    parser.add_argument("windows", type=Path)
    args = parser.parse_args()
    try:
        buckets = normalize(read_samples(args.samples), read_windows(args.windows))
    except (OSError, ValueError) as error:
        parser.error(str(error))
    print(json.dumps(buckets, indent=2))


if __name__ == "__main__":
    main()
