# 0005. Generated queries with sqlc

- Status: Accepted
- Date: 2026-12-12
- Deciders: the maintainer

## Context

Each package that owns tables has its own queries ([ADR 0003](0003-module-architecture.md) §4). Written by hand in Go, each
one is a string, a list of positional arguments and a scan into variables, all kept in step by eye. Nothing checks a query
against the schema until a test runs it.

- The queries use what Postgres has: writes inside `WITH`, `ON CONFLICT … WHERE`, `FOR UPDATE SKIP LOCKED`, JSONB.
- A function takes the connection or transaction from its caller and never begins one.
- Tools are pinned and run by `make`, without a global install.

How to write a query is in [development.md](../development.md#writing-a-query), when SQL may be written by hand in
[code-standard.md](../code-standard.md#sql).

## Options

- **By hand**, with less code for the scans: queries stay unchecked until a test runs them.
- **An ORM or a query builder** (GORM, ent, bun): the statements are built in Go, out of sight of a review and of the test
  that checks who owns a table. The Postgres features above need raw SQL again, and each adds a large dependency to the binary.
- **sqlc**. Chosen: queries are plain SQL in a file, checked against the migrations when the code is generated, without a
  database. The SQL that runs is the SQL in the file, and the binary gains no dependency.

## Decision

- **The migrations are the schema.** There is no second schema file.
- **Generated code stays inside its package**: in `internal/<package>/internal/queries`, which Go lets nobody else import.
  The package wraps it in its own functions and types, so generated types never appear in what a package exports. Generated
  into the package itself they would: sqlc always exports them, and its `New` clashes with the module's.
- **Each call takes the connection**, so the generated code fits the rule that the caller owns the transaction.
- **IDs stay `int64` in generated code**, and the wrapper converts them with `db.ID64` and `db.FromDB`. IDs, counters and XP
  share a column type, so an override would have to be listed per column, and a missed one would be the wrong type unnoticed.
- **Generated files are committed.** CI fails when they are stale.
- **sqlc runs through `go run` at a pinned version, without cgo.** With cgo it is faster, but every contributor would need a
  C compiler. As a tool in `go.mod` it would bring about a hundred modules into the bot's module graph, and as a container it
  would make Docker a need for linting.
- **All SQL of a package that owns tables goes through sqlc**, except where sqlc can't run it, such as the lock around
  migrations, schemas made for tests, and queries whose shape is known only at run time. Tests set up and read rows with
  plain SQL, independent of the code under test.

## Consequences

- A change of the schema that breaks a query fails at `make generate`, before any test.
- What is left by hand per query is a small wrapper with the conversions and the error's context.
- A result that breaks off midway gives no rows at all, only the error.
- A package that starts to own tables needs an entry in `sqlc.yaml`; a test fails until it has one.
