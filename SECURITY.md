# Security policy

The latest release is supported.

Please report vulnerabilities privately through [GitHub's advisory form](https://github.com/mamadinit/openinit/security/advisories/new), not in a public issue. If the form is not available to you, open an issue that only asks for a private contact, without details.

Useful to include: the version, the system, and the steps to reproduce.

We are especially interested in:

- traffic or DNS queries that leave outside the VPN although they should not
- a local user, a config file or a VPN server gaining privileges through `openinitd`
- access to stored configs, keys or passwords by other users

Known limits are described in [docs/architecture.md](docs/architecture.md#limits-of-the-kill-switch) and the [README](README.md#good-to-know).
