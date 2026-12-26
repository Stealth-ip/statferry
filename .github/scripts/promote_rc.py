#!/usr/bin/env python3
"""Promote one already-published StatFerry SHA image to an unused RC alias.

All network destinations are fixed. Only exact OCI index bytes are copied;
never rebuild, mutate, or reserialize the index. No secret/request body is
logged, and no stable tag or Git ref is written.
"""
from __future__ import annotations

import base64
import hashlib
import json
import os
import re
import subprocess
import sys
import tempfile
import urllib.error
import urllib.parse
import urllib.request
from dataclasses import dataclass
from typing import Callable

REPOSITORY = "stealth-ip/statferry"
REGISTRY = "https://ghcr.io"
IMAGE = "ghcr.io/" + REPOSITORY
TAG = re.compile(r"v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)-rc\.[1-9][0-9]*\Z")
COMMIT = re.compile(r"[0-9a-f]{40}\Z")
DIGEST = re.compile(r"sha256:[0-9a-f]{64}\Z")
INDEX_TYPES = frozenset({"application/vnd.oci.image.index.v1+json", "application/vnd.docker.distribution.manifest.list.v2+json"})
MANIFEST_TYPES = frozenset({"application/vnd.oci.image.manifest.v1+json", "application/vnd.docker.distribution.manifest.v2+json"})
ACCEPT = ", ".join(sorted(INDEX_TYPES | MANIFEST_TYPES))
MAX_MANIFEST = 1024 * 1024
MAX_CI_LOG = 8 * 1024 * 1024
RUN_ID = re.compile(r"[1-9][0-9]{0,18}\Z")
CI_PATH = ".github/workflows/ci.yml"
CI_NAME = "CI and Docker image"
CI_JOBS = frozenset({"build-image", "Go tests (standard)", "Go tests (race)", "verify", "publish"})


class PromotionError(Exception):
    """Only static, sanitized diagnostic strings may be used here."""


def require(condition: bool, reason: str) -> None:
    if not condition:
        raise PromotionError(reason)


def validate_inputs(tag: str, source: str, digest: str, run_id: str | None = None) -> None:
    require(len(tag) <= 64 and bool(TAG.fullmatch(tag)), "invalid RC version tag")
    require(bool(COMMIT.fullmatch(source)), "invalid source SHA")
    require(bool(DIGEST.fullmatch(digest)), "invalid OCI index digest")
    if run_id is not None:
        require(bool(RUN_ID.fullmatch(run_id)), "invalid source CI run ID")


def content_digest(raw: bytes) -> str:
    return "sha256:" + hashlib.sha256(raw).hexdigest()


@dataclass(frozen=True)
class Manifest:
    raw: bytes
    media_type: str
    digest: str

    @classmethod
    def checked(cls, raw: bytes, media_type: str, digest: str) -> Manifest:
        media_type = media_type.split(";", 1)[0].strip()
        require(0 < len(raw) <= MAX_MANIFEST and media_type in INDEX_TYPES | MANIFEST_TYPES,
                "invalid registry manifest size or media type")
        require(bool(DIGEST.fullmatch(digest)) and content_digest(raw) == digest,
                "registry manifest digest mismatch")
        return cls(raw, media_type, digest)

    def document(self) -> dict:
        try:
            data = json.loads(self.raw)
        except (ValueError, UnicodeError):
            raise PromotionError("invalid registry manifest JSON") from None
        require(isinstance(data, dict) and type(data.get("schemaVersion")) is int and data["schemaVersion"] == 2,
                "invalid registry manifest schema")
        require(data.get("mediaType") == self.media_type, "registry manifest media type mismatch")
        return data


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        # Registry manifests and token exchange do not require redirects. Never
        # forward authorization or sign-in secrets to another destination.
        return None


class GitHubCI:
    """Read-only proof from the exact successful main-push CI publish job."""

    def __init__(self, token: str):
        require(0 < len(token) <= 4096, "missing workflow token")
        self.token = token
        self.opener = urllib.request.build_opener(NoRedirect())

    def _request(self, path: str, accept: str) -> urllib.request.Request:
        require(bool(re.fullmatch(r"/actions/(?:workflows/ci\.yml|runs/[1-9][0-9]*(?:/attempts/[1-9][0-9]*/jobs\?per_page=100)?|jobs/[1-9][0-9]*/logs)", path)),
                "invalid fixed GitHub API path")
        url = f"https://api.github.com/repos/{REPOSITORY}{path}"
        return urllib.request.Request(url, headers={"Authorization": "Bearer " + self.token,
            "Accept": accept, "X-GitHub-Api-Version": "2022-11-28", "User-Agent": "statferry-rc-promotion", "Accept-Encoding": "identity"})

    def metadata(self, path: str) -> dict:
        request = self._request(path, "application/vnd.github+json")
        try:
            with self.opener.open(request, timeout=25) as response:
                raw = response.read(MAX_MANIFEST + 1)
            require(len(raw) <= MAX_MANIFEST, "oversized GitHub CI metadata")
            result = json.loads(raw)
            require(isinstance(result, dict), "invalid GitHub CI metadata")
            return result
        except (OSError, ValueError):
            raise PromotionError("GitHub CI metadata unavailable") from None

    def publish_log(self, job_id: int) -> bytes:
        require(type(job_id) is int and job_id > 0, "invalid publish job ID")
        request = self._request(f"/actions/jobs/{job_id}/logs", "application/vnd.github+json")
        try:
            try:
                with self.opener.open(request, timeout=30) as response:
                    raw = response.read(MAX_CI_LOG + 1)
            except urllib.error.HTTPError as exc:
                # GitHub returns a temporary signed log URL. Never forward the
                # workflow token, and never follow another redirect.
                if exc.code != 302:
                    raise PromotionError("successful publish job log unavailable") from None
                location = exc.headers.get("Location", "")
                parsed = urllib.parse.urlsplit(location)
                host = parsed.hostname or ""
                require(parsed.scheme == "https" and not parsed.username and not parsed.password and
                        parsed.port in (None, 443) and (host in ("github.com", "actions.githubusercontent.com") or host.endswith(".actions.githubusercontent.com") or
                        host.endswith(".blob.core.windows.net") or host.endswith(".githubusercontent.com")),
                        "unexpected GitHub log download destination")
                public_request = urllib.request.Request(location, headers={"User-Agent": "statferry-rc-promotion", "Accept-Encoding": "identity"})
                with self.opener.open(public_request, timeout=45) as response:
                    raw = response.read(MAX_CI_LOG + 1)
            require(0 < len(raw) <= MAX_CI_LOG, "missing or oversized publish job log")
            return raw
        except (OSError, ValueError):
            raise PromotionError("successful publish job log unavailable") from None


def verify_successful_ci(ci: GitHubCI, run_id: str, source: str, digest: str) -> None:
    require(bool(RUN_ID.fullmatch(run_id)), "invalid source CI run ID")
    workflow = ci.metadata("/actions/workflows/ci.yml")
    require(workflow.get("path") == CI_PATH and workflow.get("name") == CI_NAME and
            type(workflow.get("id")) is int and workflow["id"] > 0, "unexpected source CI workflow")
    run = ci.metadata(f"/actions/runs/{run_id}")
    repo = run.get("repository")
    head_repo = run.get("head_repository")
    require(isinstance(repo, dict) and isinstance(head_repo, dict) and
            str(repo.get("full_name", "")).lower() == REPOSITORY and
            str(head_repo.get("full_name", "")).lower() == REPOSITORY and
            run.get("id") == int(run_id) and run.get("workflow_id") == workflow["id"] and
            run.get("name") == CI_NAME and run.get("path") == CI_PATH and
            run.get("event") == "push" and run.get("head_branch") == "main" and run.get("head_sha") == source and
            run.get("status") == "completed" and run.get("conclusion") == "success",
            "source commit lacks the exact successful main CI push run")
    attempt = run.get("run_attempt")
    require(type(attempt) is int and attempt > 0, "invalid source CI run attempt")
    job_data = ci.metadata(f"/actions/runs/{run_id}/attempts/{attempt}/jobs?per_page=100")
    jobs = job_data.get("jobs")
    require(isinstance(jobs, list) and job_data.get("total_count") == len(jobs) == len(CI_JOBS),
            "source CI required jobs unavailable")
    names: set[str] = set()
    publish_id = None
    for job in jobs:
        require(isinstance(job, dict) and job.get("name") in CI_JOBS and job["name"] not in names and
                job.get("run_id") == int(run_id) and job.get("head_sha") == source and
                job.get("status") == "completed" and job.get("conclusion") == "success",
                "source CI required job not successful")
        names.add(job["name"])
        if job["name"] == "publish":
            publish_id = job.get("id")
    require(names == CI_JOBS and type(publish_id) is int and publish_id > 0, "source CI publish job unavailable")
    # The existing protected CI logs Buildx's exact tag and resulting index
    # digest before its post-push checks. Only a successful completed publish
    # job's log is used, and its raw content is never displayed or persisted.
    log = ci.publish_log(publish_id)
    marker = re.escape(f"pushing manifest for {IMAGE}:sha-{source}@".encode())
    matches = {m.decode("ascii") for m in re.findall(marker + rb"(sha256:[0-9a-f]{64})(?=[\s\x1b]|$)", log)}
    require(matches == {digest}, "successful publish job does not prove the exact requested index digest")


class Registry:
    def __init__(self, actor: str, workflow_token: str):
        require(bool(re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9-]{0,100}(?:\[bot\])?", actor)),
                "invalid workflow actor")
        require(0 < len(workflow_token) <= 4096, "missing workflow token")
        self.opener = urllib.request.build_opener(NoRedirect())
        auth = base64.b64encode(f"{actor}:{workflow_token}".encode()).decode("ascii")
        query = urllib.parse.urlencode({"service": "ghcr.io", "scope": f"repository:{REPOSITORY}:pull,push"})
        request = urllib.request.Request(f"{REGISTRY}/token?{query}", headers={"Authorization": "Basic " + auth, "Accept": "application/json"})
        try:
            with self.opener.open(request, timeout=20) as response:
                raw = response.read(65537)
            require(len(raw) <= 65536, "oversized registry token reply")
            payload = json.loads(raw)
            token = payload.get("token") or payload.get("access_token")
            require(isinstance(token, str) and len(token) <= 16384 and bool(re.fullmatch(r"[A-Za-z0-9_.~+/-]+={0,2}", token)),
                    "invalid registry token response")
        except (OSError, ValueError, AttributeError):
            raise PromotionError("registry authentication failed") from None
        self.token = token

    def _url(self, ref: str) -> str:
        # Only our validated aliases, SHA tags or content digests can form paths.
        require(bool(re.fullmatch(r"[A-Za-z0-9_.:-]{1,128}", ref)), "invalid manifest reference")
        return f"{REGISTRY}/v2/{REPOSITORY}/manifests/{ref}"

    def get(self, ref: str, optional: bool = False) -> Manifest | None:
        request = urllib.request.Request(self._url(ref), headers={"Authorization": "Bearer " + self.token, "Accept": ACCEPT})
        try:
            with self.opener.open(request, timeout=25) as response:
                return Manifest.checked(response.read(MAX_MANIFEST + 1), response.headers.get("Content-Type", ""),
                                        response.headers.get("Docker-Content-Digest", ""))
        except urllib.error.HTTPError as exc:
            if optional and exc.code == 404:
                return None
            raise PromotionError("registry manifest retrieval failed") from None
        except OSError:
            raise PromotionError("registry manifest retrieval failed") from None

    def put_rc(self, tag: str, index: Manifest) -> None:
        # Defense in depth: never write a SHA, stable, latest, or arbitrary tag.
        require(len(tag) <= 64 and bool(TAG.fullmatch(tag)), "invalid RC target")
        require(index.media_type in INDEX_TYPES and content_digest(index.raw) == index.digest,
                "invalid source index bytes")
        existing = self.get(tag, optional=True)
        require(existing is None or existing == index, "RC tag already points to a different index")
        if existing == index:
            return
        request = urllib.request.Request(self._url(tag), method="PUT", data=index.raw,
                                         headers={"Authorization": "Bearer " + self.token,
                                                  "Content-Type": index.media_type, "If-None-Match": "*"})
        try:
            with self.opener.open(request, timeout=30) as response:
                require(response.status == 201 and response.headers.get("Docker-Content-Digest") == index.digest,
                        "registry did not confirm exact RC index")
        except urllib.error.HTTPError:
            raise PromotionError("registry rejected RC alias; verify target before retrying") from None
        except OSError:
            raise PromotionError("RC alias response unavailable; verify target before retrying") from None


def descriptors(index: Manifest, registry: Registry) -> dict[str, str]:
    require(index.media_type in INDEX_TYPES, "SHA tag is not a multi-platform index")
    entries = index.document().get("manifests")
    require(isinstance(entries, list) and 2 <= len(entries) <= 16, "invalid index descriptor count")
    platforms: dict[str, str] = {}
    seen: set[str] = set()
    attestation_targets: list[str] = []
    for entry in entries:
        require(isinstance(entry, dict), "invalid index descriptor")
        digest = entry.get("digest")
        require(isinstance(digest, str) and bool(DIGEST.fullmatch(digest)) and digest not in seen,
                "invalid or duplicate index descriptor digest")
        seen.add(digest)
        size = entry.get("size")
        require(type(size) is int and 0 < size <= MAX_MANIFEST and entry.get("mediaType") in MANIFEST_TYPES,
                "invalid index descriptor media type or size")
        platform = entry.get("platform")
        require(isinstance(platform, dict), "missing index platform")
        os_name, arch = platform.get("os"), platform.get("architecture")
        manifest = registry.get(digest)
        require(manifest is not None and manifest.digest == digest and len(manifest.raw) == size and
                manifest.media_type == entry["mediaType"], "platform descriptor mismatch")
        document = manifest.document()
        if os_name == "unknown" and arch == "unknown":
            # Buildx minimal provenance attestations remain attached verbatim.
            annotations = entry.get("annotations")
            require(isinstance(annotations, dict) and annotations.get("vnd.docker.reference.type") == "attestation-manifest" and
                    isinstance(annotations.get("vnd.docker.reference.digest"), str) and
                    bool(DIGEST.fullmatch(annotations["vnd.docker.reference.digest"])),
                    "unexpected non-platform index descriptor")
            attestation_targets.append(annotations["vnd.docker.reference.digest"])
            continue
        require(os_name == "linux" and arch in ("amd64", "arm64") and arch not in platforms,
                "unexpected or duplicate Linux platform")
        config = document.get("config")
        layers = document.get("layers")
        require(isinstance(config, dict) and isinstance(config.get("digest"), str) and
                bool(DIGEST.fullmatch(config["digest"])) and isinstance(layers, list) and bool(layers),
                "invalid platform manifest image config or layers")
        platforms[arch] = digest
    require(set(platforms) == {"amd64", "arm64"}, "index must include exactly amd64 and arm64 Linux images")
    require(set(attestation_targets) == set(platforms.values()),
            "index must retain provenance attestations for both platforms")
    return platforms


def promote(registry: Registry, tag: str, source: str, digest: str,
            verify_platforms: Callable[[dict[str, str], str], None]) -> dict[str, str]:
    validate_inputs(tag, source, digest)
    source_index = registry.get("sha-" + source)
    require(source_index is not None and source_index.digest == digest, "verified SHA tag digest mismatch")
    immutable = registry.get(digest)
    require(immutable == source_index, "immutable index differs from SHA-tagged index")
    platforms = descriptors(source_index, registry)
    current = registry.get(tag, optional=True)
    require(current is None or current == source_index, "RC tag already points to a different index")
    protected_tags = sorted({"latest", "v0.1.0", tag.rsplit("-rc.", 1)[0]})
    before = {ref: registry.get(ref, optional=True) for ref in protected_tags}
    require(before["latest"] is not None and before["v0.1.0"] is not None, "existing stable baseline tags unavailable")
    verify_platforms(platforms, source)
    # Recheck immediately before the conditional write. GitHub concurrency
    # serializes this workflow; do not run any out-of-band RC tag writers.
    require(registry.get("sha-" + source) == source_index, "SHA tag changed during verification")
    require(all(registry.get(ref, optional=True) == value for ref, value in before.items()),
            "stable or latest tag changed during verification")
    current = registry.get(tag, optional=True)
    require(current is None or current == source_index, "RC tag already points to a different index")
    if current is None:
        registry.put_rc(tag, source_index)
    require(registry.get(tag) == source_index and registry.get(digest) == source_index,
            "promoted RC index differs from the verified source")
    require(all(registry.get(ref, optional=True) == value for ref, value in before.items()),
            "stable or latest tag changed during promotion; investigate without overwriting")
    return platforms


def run_checked(args: list[str], env: dict[str, str], reason: str, timeout: int = 60) -> str:
    try:
        result = subprocess.run(args, env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                check=False, text=True, timeout=timeout)
    except (OSError, subprocess.TimeoutExpired, UnicodeError):
        raise PromotionError(reason) from None
    require(result.returncode == 0, reason)
    return result.stdout.strip()


def clean_environment() -> dict[str, str]:
    env = dict(os.environ)
    for key in ("GHCR_TOKEN", "GITHUB_TOKEN", "GH_TOKEN"):
        env.pop(key, None)
    return env


def verify_platform_images(platforms: dict[str, str], source: str) -> None:
    # Public immutable pulls need no credentials. The exact CI-produced image
    # has already been verified by the main push; independently recheck
    # platform/revision labels and the native amd64 binary before promotion.
    env = clean_environment()
    with tempfile.TemporaryDirectory(prefix="statferry-rc-pull-") as config:
        env["DOCKER_CONFIG"] = config
        for arch, digest in sorted(platforms.items()):
            ref = f"{IMAGE}@{digest}"
            platform = f"linux/{arch}"
            run_checked(["docker", "pull", "--platform", platform, ref], env, "public platform pull failed", 120)
            actual = run_checked(["docker", "image", "inspect", "--format", "{{.Os}}/{{.Architecture}}", ref], env,
                                 "platform inspection failed")
            require(actual == platform, "pulled platform mismatch")
            try:
                labels = json.loads(run_checked(["docker", "image", "inspect", "--format", "{{json .Config.Labels}}", ref], env,
                                               "image labels inspection failed"))
            except ValueError:
                raise PromotionError("invalid image labels") from None
            require(isinstance(labels, dict) and labels.get("org.opencontainers.image.revision") == source and
                    isinstance(labels.get("org.opencontainers.image.source"), str) and
                    labels["org.opencontainers.image.source"].lower() == f"https://github.com/{REPOSITORY}",
                    "image source revision label mismatch")
            if arch == "amd64":
                version = run_checked(["docker", "run", "--rm", "--pull=never", "--network", "none", "--read-only",
                                       "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true", ref, "-version"], env,
                                      "offline image version check failed", 30)
                require(version == "sha-" + source, "embedded executable revision mismatch")


def main() -> None:
    tag = os.environ.get("RC_RELEASE_TAG", "")
    source = os.environ.get("RC_SOURCE_COMMIT", "")
    digest = os.environ.get("RC_INDEX_DIGEST", "")
    run_id = os.environ.get("RC_SOURCE_RUN_ID", "")
    validate_inputs(tag, source, digest, run_id)
    require(os.environ.get("GITHUB_REF") == "refs/heads/main" and
            os.environ.get("GITHUB_REPOSITORY", "").lower() == REPOSITORY and
            os.environ.get("GITHUB_EVENT_NAME") == "workflow_dispatch", "promotion requires manual protected-main dispatch")
    checkout = os.environ.get("GITHUB_SHA", "")
    require(bool(COMMIT.fullmatch(checkout)), "invalid dispatch checkout SHA")
    env = clean_environment()
    require(run_checked(["git", "rev-parse", "HEAD"], env, "checkout verification failed") == checkout,
            "checkout does not match dispatch commit")
    run_checked(["git", "merge-base", "--is-ancestor", source, checkout], env,
                "source is not an ancestor of dispatched main")
    token = os.environ.get("GHCR_TOKEN", "")
    verify_successful_ci(GitHubCI(token), run_id, source, digest)
    registry = Registry(os.environ.get("GITHUB_ACTOR", ""), token)
    platforms = promote(registry, tag, source, digest, verify_platform_images)
    lines = [f"Verified RC alias: {IMAGE}:{tag}@{digest}", f"Source commit: {source}", f"Verified successful source CI run: {run_id}",
             *(f"linux/{arch}: {platforms[arch]}" for arch in sorted(platforms)),
             "Exact OCI index retained; stable/latest tags unchanged. No rebuild or deployment."]
    print("\n".join(lines))
    summary = os.environ.get("GITHUB_STEP_SUMMARY")
    if summary:
        with open(summary, "a", encoding="utf-8") as file:
            file.write("\n".join(lines) + "\n")


if __name__ == "__main__":
    try:
        main()
    except PromotionError as exc:
        # PromotionError messages are fixed strings; never emit request URLs,
        # environment variables, exceptions, raw manifests or credentials.
        sys.exit(f"RC promotion failed: {exc}")
    except Exception:
        sys.exit("RC promotion failed: unexpected local validation error")
