# Reporting security problems

Use [GitHub’s private reporting form](https://github.com/MaxTheTurtle0/whatsapp-mcp/security/advisories/new) or contact the maintainer privately. Include the revision, expected behaviour and a minimal synthetic example. Never post credentials, callback URLs, QR images, database files or message logs in an issue.

The managed agent API and the operator listener have separate trust boundaries. Keep the operator interface private and the store accessible only to its owner. Treat every agent with read permission as a recipient of any permitted chat data. Do not run agents that follow arbitrary instructions from contacts. See the [operations guide](docs/operations.md) for containment and credential rotation.
