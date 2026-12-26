import copy
import json
import unittest
import urllib.error
from unittest.mock import MagicMock, patch

from promote_rc import (
    CI_JOBS, CI_NAME, CI_PATH, IMAGE, GitHubCI, Manifest, PromotionError, Registry,
    content_digest, descriptors, promote, verify_successful_ci,
)

INDEX = "application/vnd.oci.image.index.v1+json"
MANIFEST = "application/vnd.oci.image.manifest.v1+json"
SOURCE = "a" * 40
TAG = "v0.2.0-rc.1"
SOURCE_REF = "sha-" + SOURCE


def manifest(document, media):
    # Intentionally use whitespace/newline that normalization would alter.
    raw = json.dumps({"schemaVersion": 2, "mediaType": media, **document}, indent=2).encode() + b"\n"
    return Manifest.checked(raw, media, content_digest(raw))


def image(sample):
    return manifest({"config": {"digest": "sha256:" + sample * 64},
                     "layers": [{"digest": "sha256:" + sample * 64}]}, MANIFEST)


def desc(m, os_name, arch, attestation_target=None):
    out = {"mediaType": m.media_type, "digest": m.digest, "size": len(m.raw),
           "platform": {"os": os_name, "architecture": arch}}
    if attestation_target is not None:
        out["annotations"] = {"vnd.docker.reference.type": "attestation-manifest",
                              "vnd.docker.reference.digest": attestation_target}
    return out


class FakeRegistry:
    def __init__(self):
        self.amd = image("a")
        self.arm = image("b")
        self.attestation = image("c")
        self.attestation_arm = image("d")
        self.index = manifest({"manifests": [desc(self.amd, "linux", "amd64"),
                                              desc(self.arm, "linux", "arm64"),
                                              desc(self.attestation, "unknown", "unknown", self.amd.digest),
                                              desc(self.attestation_arm, "unknown", "unknown", self.arm.digest)]}, INDEX)
        self.stable = manifest({"manifests": [desc(self.amd, "linux", "amd64"),
                                               desc(self.arm, "linux", "arm64")]}, INDEX)
        self.refs = {SOURCE_REF: self.index, self.index.digest: self.index,
                     self.amd.digest: self.amd, self.arm.digest: self.arm,
                     self.attestation.digest: self.attestation, self.attestation_arm.digest: self.attestation_arm,
                     "latest": self.stable, "v0.1.0": self.stable}
        self.writes = []

    def get(self, ref, optional=False):
        if ref in self.refs:
            return self.refs[ref]
        if optional:
            return None
        raise PromotionError("fixture missing ref")

    def put_rc(self, tag, index):
        self.writes.append((tag, index.raw))
        self.refs[tag] = index


class PromotionTests(unittest.TestCase):
    def setUp(self):
        self.r = FakeRegistry()
        self.verify = MagicMock()

    def run_promotion(self, tag=TAG, source=SOURCE, digest=None):
        return promote(self.r, tag, source, digest or self.r.index.digest, self.verify)

    def test_exact_bytes_and_stable_tags_untouched(self):
        old_stable = self.r.refs["v0.1.0"]
        result = self.run_promotion()
        self.assertEqual(result, {"amd64": self.r.amd.digest, "arm64": self.r.arm.digest})
        self.verify.assert_called_once_with(result, SOURCE)
        self.assertEqual(self.r.writes, [(TAG, self.r.index.raw)])
        self.assertEqual(self.r.refs[TAG], self.r.index)
        self.assertEqual(self.r.refs["latest"], old_stable)
        self.assertEqual(self.r.refs["v0.1.0"], old_stable)
        self.assertNotIn("v0.2.0", self.r.refs)

    def test_idempotent_same_index_no_write(self):
        self.r.refs[TAG] = self.r.index
        self.run_promotion()
        self.assertEqual(self.r.writes, [])

    def test_refuse_existing_different_index(self):
        self.r.refs[TAG] = self.r.stable
        with self.assertRaisesRegex(PromotionError, "different index"):
            self.run_promotion()
        self.assertEqual(self.r.writes, [])
        self.verify.assert_not_called()

    def test_reject_non_rc_and_invalid_input(self):
        for tag in ("latest", "v0.2.0", "v0.2.0-rc.0", "v00.2.0-rc.1", "v1.2.3-rc.01", "v1.2.3-rc.1/evil", "v1.2.3-rc.1\n"):
            with self.subTest(tag=tag), self.assertRaises(PromotionError):
                self.run_promotion(tag=tag)
        for source in ("a" * 39, "A" * 40, "main", "a" * 40 + "\n"):
            with self.subTest(source=source), self.assertRaises(PromotionError):
                self.run_promotion(source=source)
        for digest in ("sha256:" + "a" * 63, "sha256:" + "A" * 64, "latest"):
            with self.subTest(digest=digest), self.assertRaises(PromotionError):
                self.run_promotion(digest=digest)
        self.assertEqual(self.r.writes, [])
        self.verify.assert_not_called()

    def test_reject_source_digest_or_immutable_mismatch(self):
        with self.assertRaisesRegex(PromotionError, "SHA tag digest mismatch"):
            self.run_promotion(digest=self.r.stable.digest)
        self.r.refs[self.r.index.digest] = self.r.stable
        with self.assertRaisesRegex(PromotionError, "immutable index differs"):
            self.run_promotion()
        self.assertEqual(self.r.writes, [])

    def test_reject_missing_extra_and_duplicate_platform(self):
        variants = [
            [desc(self.r.amd, "linux", "amd64"), desc(self.r.attestation, "unknown", "unknown")],
            [desc(self.r.amd, "linux", "amd64"), desc(self.r.arm, "linux", "arm64"), desc(self.r.attestation, "linux", "arm")],
            [desc(self.r.amd, "linux", "amd64"), desc(self.r.arm, "linux", "amd64")],
            [desc(self.r.amd, "linux", "amd64"), desc(self.r.amd, "linux", "arm64")],
        ]
        for entries in variants:
            with self.subTest(entries=entries), self.assertRaises(PromotionError):
                descriptors(manifest({"manifests": entries}, INDEX), self.r)
        self.assertEqual(self.r.writes, [])

    def test_reject_provenance_missing_or_wrong_reference(self):
        platforms = [desc(self.r.amd, "linux", "amd64"), desc(self.r.arm, "linux", "arm64")]
        for attachments in ([], [desc(self.r.attestation, "unknown", "unknown")],
                            [desc(self.r.attestation, "unknown", "unknown", "sha256:" + "0" * 64)]):
            with self.assertRaises(PromotionError):
                descriptors(manifest({"manifests": platforms + attachments}, INDEX), self.r)

    def test_reject_descriptor_size_and_content_digest(self):
        d = desc(self.r.amd, "linux", "amd64")
        d["size"] += 1
        with self.assertRaisesRegex(PromotionError, "descriptor mismatch"):
            descriptors(manifest({"manifests": [d, desc(self.r.arm, "linux", "arm64")]}, INDEX), self.r)
        with self.assertRaisesRegex(PromotionError, "digest mismatch"):
            Manifest.checked(self.r.index.raw + b"x", INDEX, self.r.index.digest)

    def test_recheck_changed_target_after_platform_verification(self):
        self.verify.side_effect = lambda *_: self.r.refs.update({TAG: self.r.stable})
        with self.assertRaisesRegex(PromotionError, "different index"):
            self.run_promotion()
        self.assertEqual(self.r.writes, [])

    def test_recheck_stable_or_source_change_before_write(self):
        self.verify.side_effect = lambda *_: self.r.refs.update({"latest": self.r.index})
        with self.assertRaisesRegex(PromotionError, "stable or latest tag changed"):
            self.run_promotion()
        self.assertEqual(self.r.writes, [])
        self.r.refs["latest"] = self.r.stable
        self.verify.side_effect = lambda *_: self.r.refs.update({SOURCE_REF: self.r.stable})
        with self.assertRaisesRegex(PromotionError, "SHA tag changed"):
            self.run_promotion()
        self.assertEqual(self.r.writes, [])

    def test_post_write_wrong_digest_or_stable_change(self):
        original = self.r.put_rc
        def wrong_tag(tag, index):
            original(tag, index)
            self.r.refs[tag] = self.r.stable
        self.r.put_rc = wrong_tag
        with self.assertRaisesRegex(PromotionError, "differs from the verified source"):
            self.run_promotion()
        self.assertEqual(len(self.r.writes), 1)
        self.r.refs.pop(TAG)
        def wrong_stable(tag, index):
            original(tag, index)
            self.r.refs["latest"] = self.r.index
        self.r.put_rc = wrong_stable
        with self.assertRaisesRegex(PromotionError, "stable or latest tag changed"):
            self.run_promotion()
        self.assertEqual(len(self.r.writes), 2)

    @patch("promote_rc.urllib.request.build_opener")
    def test_registry_put_uses_same_raw_bytes_conditional_header_and_rc_guard(self, opener_factory):
        opener = MagicMock()
        opener_factory.return_value = opener
        token_response = MagicMock()
        token_response.__enter__.return_value = token_response
        token_response.read.return_value = b'{"token":"fixtureBearer=="}'
        put_response = MagicMock()
        put_response.__enter__.return_value = put_response
        put_response.status = 201
        put_response.headers = {"Docker-Content-Digest": self.r.index.digest}
        missing = urllib.error.HTTPError("https://ghcr.io/v2/stealth-ip/statferry/manifests/" + TAG, 404, "fixture", None, None)
        opener.open.side_effect = [token_response, missing, put_response]
        reg = Registry("fixture-actor", "fixture-workflow-token")
        reg.put_rc(TAG, self.r.index)
        req = opener.open.call_args.args[0]
        self.assertEqual(req.get_method(), "PUT")
        self.assertEqual(req.data, self.r.index.raw)
        self.assertEqual(req.get_header("If-none-match"), "*")
        self.assertEqual(req.get_header("Content-type"), INDEX)
        self.assertEqual(req.get_header("Authorization"), "Bearer fixtureBearer==")
        self.assertTrue(req.full_url.endswith("/manifests/" + TAG))
        with self.assertRaises(PromotionError):
            reg.put_rc("latest", self.r.index)
        self.assertEqual(opener.open.call_count, 3)


class FakeCI:
    def __init__(self, source, digest):
        self.run_id = "52004046690"
        self.workflow_id = 17
        self.attempt = 1
        self.workflow = {"id": self.workflow_id, "name": CI_NAME, "path": CI_PATH}
        self.run = {"id": int(self.run_id), "workflow_id": self.workflow_id, "name": CI_NAME, "path": CI_PATH,
                    "event": "push", "head_branch": "main", "head_sha": source, "status": "completed",
                    "conclusion": "success", "run_attempt": self.attempt,
                    "repository": {"full_name": "Stealth-ip/statferry"}, "head_repository": {"full_name": "Stealth-ip/statferry"}}
        self.jobs = [{"name": name, "run_id": int(self.run_id), "head_sha": source, "status": "completed",
                      "conclusion": "success", "id": i + 101} for i, name in enumerate(sorted(CI_JOBS))]
        self.publish_id = next(j["id"] for j in self.jobs if j["name"] == "publish")
        self.log = (f"fixture private content must never be returned\n"
                    f"2026-12-26T20:37:08Z #32 pushing manifest for {IMAGE}:sha-{source}@{digest}\n"
                    f"2026-12-26T20:37:10Z #32 pushing manifest for {IMAGE}:sha-{source}@{digest} 2.3s done\n").encode()
        self.log_reads = []

    def metadata(self, path):
        if path == "/actions/workflows/ci.yml":
            return copy.deepcopy(self.workflow)
        if path == f"/actions/runs/{self.run_id}":
            return copy.deepcopy(self.run)
        if path == f"/actions/runs/{self.run_id}/attempts/{self.attempt}/jobs?per_page=100":
            return {"total_count": len(self.jobs), "jobs": copy.deepcopy(self.jobs)}
        raise AssertionError("unexpected metadata request")

    def publish_log(self, job_id):
        self.log_reads.append(job_id)
        if job_id != self.publish_id:
            raise AssertionError("wrong publish job")
        return self.log


class SuccessfulCITests(unittest.TestCase):
    def setUp(self):
        self.digest = "sha256:" + "1" * 64
        self.ci = FakeCI(SOURCE, self.digest)

    def verify(self):
        verify_successful_ci(self.ci, self.ci.run_id, SOURCE, self.digest)

    def test_successful_exact_run_and_publish_digest(self):
        self.verify()
        self.assertEqual(self.ci.log_reads, [self.ci.publish_id])

    def test_reject_wrong_run_before_log(self):
        for key, value in (("event", "workflow_dispatch"), ("head_branch", "feature"),
                           ("head_sha", "b" * 40), ("workflow_id", 99), ("path", ".github/workflows/other.yml"),
                           ("conclusion", "failure"), ("status", "in_progress"),
                           ("head_repository", {"full_name": "fork/statferry"})):
            with self.subTest(key=key):
                self.ci = FakeCI(SOURCE, self.digest)
                self.ci.run[key] = value
                with self.assertRaises(PromotionError):
                    self.verify()
                self.assertEqual(self.ci.log_reads, [])

    def test_reject_wrong_workflow_or_unsuccessful_jobs_before_log(self):
        self.ci.workflow["path"] = ".github/workflows/wrong.yml"
        with self.assertRaises(PromotionError):
            self.verify()
        self.assertEqual(self.ci.log_reads, [])
        for mode in ("missing", "failed", "duplicate", "wrong-source"):
            self.ci = FakeCI(SOURCE, self.digest)
            if mode == "missing": self.ci.jobs.pop()
            elif mode == "failed": self.ci.jobs[-1]["conclusion"] = "failure"
            elif mode == "duplicate": self.ci.jobs[-1]["name"] = self.ci.jobs[0]["name"]
            else: self.ci.jobs[-1]["head_sha"] = "b" * 40
            with self.subTest(mode=mode), self.assertRaises(PromotionError):
                self.verify()
            self.assertEqual(self.ci.log_reads, [])

    def test_reject_missing_different_or_ambiguous_publish_digest(self):
        other = "sha256:" + "2" * 64
        for log in (b"fixture private log content", self.ci.log.replace(self.digest.encode(), other.encode()),
                    self.ci.log + f"pushing manifest for {IMAGE}:sha-{SOURCE}@{other} complete\n".encode()):
            self.ci = FakeCI(SOURCE, self.digest)
            self.ci.log = log
            with self.assertRaises(PromotionError) as exc:
                self.verify()
            self.assertNotIn("fixture private", str(exc.exception))

    @patch("promote_rc.urllib.request.build_opener")
    def test_download_redirect_strips_workflow_token(self, opener_factory):
        opener = MagicMock()
        opener_factory.return_value = opener
        location = "https://productionresultssa0.blob.core.windows.net/action-logs/fixture?signature=private-marker"
        redirect = urllib.error.HTTPError("https://api.github.com/fixture", 302, "fixture", {"Location": location}, None)
        response = MagicMock()
        response.__enter__.return_value, response.read.return_value = response, b"fixture log"
        opener.open.side_effect = [redirect, response]
        ci = GitHubCI("private-workflow-token")
        self.assertEqual(ci.publish_log(123), b"fixture log")
        first, second = [c.args[0] for c in opener.open.call_args_list]
        self.assertEqual(first.get_header("Authorization"), "Bearer private-workflow-token")
        self.assertIsNone(second.get_header("Authorization"))
        self.assertEqual(second.full_url, location)

    @patch("promote_rc.urllib.request.build_opener")
    def test_reject_untrusted_signed_log_redirect(self, opener_factory):
        opener = MagicMock()
        opener_factory.return_value = opener
        opener.open.side_effect = urllib.error.HTTPError("https://api.github.com/fixture", 302, "fixture", {"Location": "https://untrusted.invalid/private-marker"}, None)
        with self.assertRaises(PromotionError) as exc:
            GitHubCI("private-workflow-token").publish_log(123)
        self.assertNotIn("private-marker", str(exc.exception))
        self.assertEqual(opener.open.call_count, 1)


if __name__ == "__main__":
    unittest.main()
