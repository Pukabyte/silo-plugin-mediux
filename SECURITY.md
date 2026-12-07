# Security policy

Use GitHub's private vulnerability reporting on the repository Security tab to report vulnerabilities. Do not include API tokens or private Silo configuration in public issues.

The latest release is supported. Version 0.1.6 was built with dependencies and a Go toolchain affected by published advisories; upgrade to 0.1.7 or later when available.

CI runs the pinned `govulncheck` tool against the published modules before release. The plugin reads public REST metadata from `api.mediux.io` without credentials and public artwork from `img.mediux.io`. Credentials remain in Silo's encrypted plugin configuration and are never placed in image URLs.
