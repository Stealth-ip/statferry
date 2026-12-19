# StatFerry repository instructions

- Check the working tree before editing. Preserve existing edits and the
  repository license. Push or publish only when explicitly requested.
- Use English for repository documentation. Read the relevant roadmap,
  architecture, and ADR before changing project scope or design.
- Keep the bridge read-only toward RouterOS. Use a fixed allowlist of typed
  telemetry queries. Controller messages may affect emulator session state only.
- Use fixtures and explicitly designated lab targets. Keep production routers,
  controllers, and sites outside development and testing.
- Use synthetic identities, documentation IP ranges, and reserved domains in
  public examples. Keep credentials, adoption state, captures, private network
  identifiers, and local configuration out of Git.
- Pin and review upstream code, assets, and dependency licenses before reuse.
  Record material design changes in an ADR.
- Record hardware and software versions with test results. Scope compatibility
  claims to the combinations and features demonstrated by those tests.
- During the documentation phase, keep changes to planning and documentation.
  The planned implementation is Go with Docker targets for Linux amd64 and arm64.
