# Domainry Query SDK

Deployment-neutral query contracts and Object SQL compilation for Domainry.

The SDK owns:

- typed Object SQL schemas, parameters, projections, ordering, and result columns;
- source discovery and cardinality validation;
- bounded list parameters and `IN` expressions;
- governed text `CONCAT` expressions for literal substring matching;
- restricted correlated `EXISTS` validation;
- reserved subject-parameter rules shared by query authors and Runtime.

It does not open databases, execute SQL, resolve identity, or apply row-level
security. Domainry Runtime owns physical execution and injects authorized,
per-source query scopes before executing a compiled plan.

Run `go test ./...` before publishing an immutable SDK version.
