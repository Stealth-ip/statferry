"""Exercise missing and zero WAN observations through the comparator CLI."""

import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


class CompareWANBucketsTest(unittest.TestCase):
    def run_comparison(self, reference, observed, tolerance=0):
        script = Path(__file__).with_name("compare-wan-buckets.py")
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            for filename, series in (("reference.json", reference), ("observed.json", observed)):
                (root / filename).write_text(json.dumps(series))
            return subprocess.run(
                [sys.executable, str(script), "reference.json", "observed.json",
                 "--tolerance-bytes", str(tolerance)],
                cwd=root, capture_output=True, text=True, check=False,
            )

    def test_empty_report_marks_each_reference_window_missing(self):
        reference = [
            {"start": 300, "end": 600, "rx_bytes": 200, "tx_bytes": 100},
            {"start": 600, "end": 900, "rx_bytes": 0, "tx_bytes": None},
        ]
        result = self.run_comparison(reference, [])
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertEqual(result.stdout.splitlines(), [
            "[300, 600): no observed bucket with these boundaries",
            "[600, 900): no observed bucket with these boundaries",
        ])

    def test_zero_and_missing_direction_are_distinct_even_with_tolerance(self):
        reference = [{"start": 300, "end": 600, "rx_bytes": 0, "tx_bytes": None}]
        observed = [{"start": 300, "end": 600, "rx_bytes": None, "tx_bytes": 0}]
        result = self.run_comparison(reference, observed, tolerance=100)
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertEqual(result.stdout.splitlines(), [
            "[300, 600) RX: expected 0, observed None",
            "[300, 600) TX: expected None, observed 0",
        ])
        self.assertEqual(self.run_comparison(reference, reference).returncode, 0)

    def test_empty_reference_and_non_array_observations_are_invalid(self):
        bucket = {"start": 300, "end": 600, "rx_bytes": 0, "tx_bytes": 0}
        for reference, observed, label in (([], [bucket], "reference"), ([bucket], {}, "observed")):
            with self.subTest(label=label):
                result = self.run_comparison(reference, observed)
                self.assertEqual(result.returncode, 2, result.stdout)
                self.assertIn(label + ":", result.stderr)
