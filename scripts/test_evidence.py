"""Mutations must break independent retained-evidence assertions."""

import copy
import json
import unittest
from pathlib import Path

from verify_retained import validate_failures, validate_publications

ROOT = Path(__file__).resolve().parents[1]


class EvidenceMutations(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.manifest = json.loads((ROOT / "data/manifest.json").read_text())
        cls.publications = json.loads((ROOT / "evidence/full-reconciliation.json").read_text())
        cls.failures = json.loads((ROOT / "evidence/failure-qualification.json").read_text())

    def mutate_publication(self, mutation):
        value = copy.deepcopy(self.publications)
        mutation(value)
        with self.assertRaises((AssertionError, KeyError, ValueError)):
            validate_publications(value, self.manifest)

    def mutate_failure(self, key, mutation):
        value = copy.deepcopy(self.failures)
        mutation(next(item for item in value["checks"] if item["case"] == key))
        with self.assertRaises((AssertionError, KeyError, ValueError)):
            validate_failures(value)

    def test_unchanged_reports_pass(self):
        validate_publications(self.publications, self.manifest)
        validate_failures(self.failures)

    def test_row_count_cannot_substitute_for_digest(self):
        self.mutate_publication(
            lambda r: r["hours"][0]["database_roundtrip"].update(raw_sha256="0" * 64)
        )

    def test_wrong_view_sum(self):
        self.mutate_publication(lambda r: r["hours"][0]["receipt"].update(views="0"))

    def test_wrong_compressed_identity(self):
        self.mutate_publication(
            lambda r: r["hours"][0]["receipt"].update(compressed_sha256="0" * 64)
        )

    def test_reassigned_source_hour(self):
        self.mutate_publication(
            lambda r: r["hours"][0].update(interval_end_utc="2026-11-28T01:00:00Z")
        )

    def test_missing_query_repetition(self):
        self.mutate_publication(
            lambda r: r["query_cases"][0]["measurements"]["pageviews"]["query_log"].pop()
        )

    def test_duplicate_logged_query(self):
        self.mutate_publication(
            lambda r: r["query_cases"][0]["measurements"]["pageviews"]["query_log"][0].update(
                query_id="unrelated"
            )
        )

    def test_generic_failure_is_not_lost_success_response(self):
        self.mutate_failure(
            "lost_publish_response", lambda r: r["network"][0].update(origin_status=503)
        )

    def test_duplicate_publication(self):
        self.mutate_failure(
            "single_actual_publication_network_lost_publish_response",
            lambda r: r.update(successful_replace_queries=2),
        )

    def test_mixed_reader_hash(self):
        self.mutate_failure(
            "atomic_equal_row_count_correction",
            lambda r: r["samples"][0].update(raw_sha256="0" * 64),
        )

    def test_reader_count_matches_but_values_do_not(self):
        self.mutate_failure(
            "atomic_equal_row_count_correction", lambda r: r["samples"][0].update(views="0")
        )

    def test_startup_gc_not_observed(self):
        self.mutate_failure(
            "process_kill_after_ack",
            lambda r: r["server_startup_gc"].update(orphan_stage_after_serve_startup=1),
        )

    def test_missing_terminal_ack(self):
        self.mutate_failure(
            "process_kill_after_publish", lambda r: r["audit"][-1].update(to="retryable")
        )


if __name__ == "__main__":
    unittest.main()
