# Security

Please report a security problem privately, not in a public issue:

- on GitHub: this repository's **Security** tab, **Report a vulnerability** (GitHub's private vulnerability
  reporting), or
- by email: hello@hachi.im

Say what you found, the version (the release, or `j-inbox --version` in the container) and the steps that show it.
We answer as soon as we can, fix it in the private repository, and publish the fix here with the next release.
Please give us time to fix it before you talk about it publicly.

This covers the code in this repository: the inbox's connector, `protocol/`, `bridged/` (hachi-bridged) and the
files that build and install the inbox. A problem in an upstream mautrix module is best reported to its project too
(`bridged/NOTICE.md` lists them).
