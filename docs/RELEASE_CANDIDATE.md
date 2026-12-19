# Release candidate

The first public candidate has not been selected. Earlier internal artifacts
and results are not release images for this repository or evidence for
the current controller build.

Record the following together for the candidate that is actually tested:

- Source revision, OCI index digest, both platform manifests and the
  architecture used for each runtime check.
- RouterOS model and version, controller versions, site isolation, and
  fixture versus live observations.
- Fresh adoption, advancing telemetry and reuse of the same identities on
  restart, plus verified upgrade and rollback.
- Optional feature results (Flex layout, PoE, SFP, WAN SLA, ISP label, clients)
  and the checks that remain missing or partial.

See [testing](TESTING.md) for the procedure and the
[public release checklist](PUBLIC_RELEASE.md) before tagging.
