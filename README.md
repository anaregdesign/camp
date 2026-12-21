# Camp

Shared Go libraries for the anaregdesign ecosystem.

**Design review** · [SharedWorkerPool specification](docs/specification.md) · [Issue #1](https://github.com/anaregdesign/camp/issues/1)

The first proposed package, `workerpool`, lets a process share a fixed amount of background work across independent tasks. The same product code can run in a standalone command or in Carabiner.

Camp schedules work using opaque identifiers. Each product owns its Namespace implementation, storage operations and delivery decisions. Callers authorize their users and choose a Namespace. Each product derives one Hitch Keyspace per Namespace, for example `whistle.flint`. See the [naming decision](docs/specification.md#ns-02--same-naming-tests-in-each-repository).

The target assumes fresh storage and one format. No Go package has been released.
