---
id: ADR-003
title: "MongoDB Single-Node Replica Set Behind Domain Store Interfaces"
status: accepted
date: 2026-11-28
superseded_by: null
issues: [ACL-156, ACL-15, ACL-17, ACL-21]
scope: [internal/domain, internal/store/mongostore, internal/store/storetest, internal/store/mongotest, internal/config, cmd/agenda]
---

# ADR-003: MongoDB Single-Node Replica Set Behind Domain Store Interfaces

## Context
The project started on SQLite (Phase 1, ACL-1; `ca75edb`, ACL-12: opened SQLite with pragmas, embedded migrations and a backup command) and moved to MongoDB in Phase 1.5 (card ACL-15). The platform switch of ACL-17 is `39cda45`, and `298244b` removed the SQLite store, `migrate` and `backup`. The decision is recorded here because the pieces that make it work are spread over the code and a few bullets of `AGENTS.md`, and a maintainer who breaks one of them gets a failure far from the cause (an orphan row, a refused start, a lost update).

## Options Considered
1. **SQLite (the starting point):** zero operations and one file, but it was replaced in Phase 1.5; the git history above is the record of that move.
2. **PostgreSQL:** relational integrity and transactions out of the box, at the price of another server to run beside the app on the single production VM. Not built; named here only as the alternative a future switch would most likely target.
3. **MongoDB with an ODM:** an ODM would put a second schema (struct tags and its own query language) between the code and the database. Rejected.
4. **MongoDB, official driver only, behind `internal/domain` interfaces (chosen).**

## Decision
Use MongoDB as a single-node replica set, reached only through the interfaces of `internal/domain`.

- **Dependency rule.** Business code (`internal/accounts`, `internal/approvals`, `internal/events`, `internal/web`) imports `internal/domain` and never a driver or `internal/store/mongostore`. Only `cmd/agenda` imports the backend and wires it in (`openStore` in `cmd/agenda/main.go`). `domain.Store` has the repositories, `WithTx` and `Close`; `internal/domain/repo.go` documents the contract of each repository.
- **One implementation, one contract suite.** `internal/store/mongostore` is the only implementation. `internal/store/storetest` is the contract suite any backend must pass (`mongostore`'s `TestStore` runs it), and `internal/store/mongotest` (`mongotest.New(t)`) gives each test an isolated database on `MONGO_TEST_URI`.
- **Driver and no ODM.** `go.mongodb.org/mongo-driver/v2` (pure Go), so the binary stays CGO-free and `deploy/Containerfile` cross-compiles it for arm64. Each collection has a document struct (`docs.go`), a validator and its indexes (`schema.go`); there is no ODM and no query builder.
- **A replica set even with one node: transactions.** MongoDB transactions need a replica set. `mongostore.Open` runs `hello` and refuses a server without a `setName` (`requireReplicaSet`). `deploy/compose.dev.yml` starts `mongod --replSet rs0` and initiates the set in its healthcheck.
- **`directConnection=true` and `mongodb://` only.** `config` refuses a `MONGO_URI` that does not start with `mongodb://` or that does not carry `directConnection=true` exactly once (`hasDirectConnection`). The driver refuses `directConnection` with `mongodb+srv://`, and the single node is addressed directly, without replica-set discovery.
- **Majority concerns.** The client and every transaction use majority read and write concern (`Open`, `WithTx`).
- **Filters from typed values only.** Filters and updates are built in Go from typed values, never from user-supplied JSON, and no key is ever built from user data. A user string inside an aggregation expression is quoted with `$literal`, because a string that starts with `$` is a field path in an expression (`collectives.go`, the name search; `users.go`, the pipeline update of the password hash). `AGENTS.md` adds the rule: if a later change builds a key from data, it must first add a guard that rejects keys starting with `$`.
- **Opaque IDs and millisecond times.** IDs are opaque strings; only the store parses or builds them. Times are UTC `time.Time` and MongoDB keeps milliseconds, so tests compare with `Truncate(time.Millisecond)`.
- **Strict validators at every start.** `EnsureSchema` runs on every start (`cmd/agenda/main.go`). It creates a missing collection with a `$jsonSchema` validator (`additionalProperties: false`, validation level `strict`, action `error`), runs `collMod` on an existing one to replace its validator, then creates the indexes; it is safe when several processes start at once. Two consequences:
  - the database user needs a role that allows `collMod` and index creation (`dbAdmin` on the application database, besides `readWrite`);
  - an older binary run against a newer database replaces the newer validator with its own, older one, which then rejects documents that carry fields it does not know. A rollback is therefore the previous image plus the dump taken before the upgrade (ADR-006), never the previous image alone.
- **Operation timeout.** The client is opened with a 10 s timeout (`operationTimeout`), applied to a call whose context has no deadline. In driver v2.10.0 `WithTransaction` uses the client timeout instead of its 120 s default as its retry budget (`mongo/session.go`), so the retry loop of `WithTx` ends after 10 s too. The function given to `WithTx` may therefore run more than once and must have no side effects outside the store (the interface comment in `internal/domain/repo.go` says so).
- **Collectives are serialized through the store.** An operation that depends on a collective's state (a join decision, a role change, a rename, a join request, a change of the blocks, an event's creation, edit or deletion) runs in `Store.WithTx`, reads the collective there and writes it back with `Collectives.Update`. `Update` always writes and increments `rev` (`$inc: {rev: 1}`), so two such transactions on one collective conflict and one retries. The generic `Update` methods of `Collectives` and `Memberships` are called only inside `WithTx`, after a read in that same transaction. The same `rev` mechanism protects reference-checked writes against concurrent deletes (ADR-001).

## Consequences
- **Positive:** the backend is a replaceable detail: the business code and its tests do not mention MongoDB; the contract is executable (`storetest`); transactions give atomic multi-document flows (signup, approvals, versioned event edits) without a second system.
- **Cost of switching databases:** implement the `internal/domain` interfaces in a new package, make `internal/store/storetest` pass, and wire it in `cmd/agenda`. Nothing else imports the old backend. The serialization rule must be rebuilt there with that database's own mechanism.
- **No data migrations and no schema version yet.** The validators are the schema and `EnsureSchema` pushes the newest one; there is no migration runner and no stored version number. Changing the shape of existing data needs a one-off step that does not exist yet, and a validator change cannot be undone by running an older image.
- **Operational:** a stand-alone `mongod` is refused at start, the replica set must be initiated once, the database user needs `dbAdmin` as well as `readWrite`, and a MongoDB outage fails requests within about 10 seconds instead of hanging them.
- **Negative:** one more server to run next to the app; transactions retry under write conflict, which is negligible at this scale (see ADR-001).

## Verification & Links
- **Code / Contracts:** `internal/domain/repo.go`, `internal/store/mongostore/store.go`, `internal/store/mongostore/schema.go`, `internal/store/mongostore/docs.go`, `internal/store/mongostore/collectives.go`, `internal/store/mongostore/users.go`, `internal/config/config.go`, `cmd/agenda/main.go`, `deploy/compose.dev.yml`, `deploy/Containerfile`
- **Tests:** `internal/store/storetest/` (the contract suite, including `tx.go`), `internal/store/mongostore/store_test.go` (`TestStore`, `TestRequireReplicaSet`, `TestEnsureSchemaIsIdempotent`, `TestEnsureSchemaUpdatesTheValidatorOfAnExistingCollection`), `internal/store/mongotest/`, `internal/config/config_test.go`
- **Tracker:** `ACL-156`; history: `ACL-1` (Phase 1, SQLite), `ACL-15` (Phase 1.5, MongoDB), `ACL-17` (platform switch, `39cda45`), `ACL-21` (ADR-001)
- **Related:** ADR-001 (reference write-locking), ADR-006 (backup and rollback)
