# Reporting security problems

Use private vulnerability reporting on GitHub if available, or contact the maintainer privately. Include the revision, expected behaviour and a minimal synthetic example. Never post credentials, callback URLs, QR images, database files or message logs in an issue.

The managed agent API and the operator listener have separate trust boundaries. Keep the operator interface private and the store accessible only to its owner. Treat every agent with read permission as a recipient of any permitted chat data. Do not run agents that follow arbitrary instructions from contacts. See the [operations guide](docs/operations.md) for containment and credential rotation.
