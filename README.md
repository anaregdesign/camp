# Camp

Shared Go libraries for the anaregdesign ecosystem.

**Design review** · [SharedWorkerPool specification](docs/specification.md) · [Issue #1](https://github.com/anaregdesign/camp/issues/1)

The first proposed package, `workerpool`, lets a process share a fixed amount of background work across independent tasks. The same product code can run in a standalone command or in Carabiner.

Camp schedules work using opaque identifiers. Each product owns its Namespace implementation, storage operations and delivery decisions. Applications authorize their users.

No Go package has been released.
