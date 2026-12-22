# Camp · SharedWorkerPool

[Issue #1](https://github.com/anaregdesign/camp/issues/1) · Namespace decision and SharedWorkerPool contract · 2026-12-22

A service can run on its own or inside Carabiner. Both deployments use the same product logic. Adding a Namespace changes the registered data destinations while the background execution limits stay fixed.

**Agreed scope.** Camp provides independent Go libraries. Products retain standalone commands. All Namespaces in a process share background resources. Prefer events to periodic work. The caller authorizes end users and chooses the Namespace. Each Product derives `<product>.<namespace>`. Start with empty storage and remove compatibility-only code.

**Package.** Camp provides one Go package, `workerpool`. Camp owns resource limits and scheduling. Each Product implements its own Namespace in its own repository. The sections below separate pool behavior from product integration examples. The naming decision and fresh initialization are fixed. The [public API](../README.md) lists the default budgets. The NS identifiers preserve the earlier design references.

## 1. Ownership and lifecycle

### CAMP-01 · Dependencies

Keep Camp independent of Carabiner, Hitch and every Product. Use the Go standard library for the first package. The SharedWorkerPool accepts opaque scheduling keys and callbacks. A synthetic caller with no storage, Product or Namespace must be able to schedule work. It does not parse a Namespace, generate a Keyspace or maintain a Product registry. A remote SDK can stay independent of the scheduler. Product-specific code converts a storage event into runnable work. Camp never opens storage or decides whether delivery is complete.

- **Accept** · Build each standalone command with `GOWORK=off` and its released dependencies. Use the same product operations when hosted.
- **Reject** · A standalone command depends on Carabiner or a sibling Product, a library starts a background service on import, or a dependency cycle appears.

### CAMP-02 · One owner in each process

The Host creates the SharedWorkerPool when it runs background work. A standalone Host registers its own Product. Carabiner registers every selected Product on the same instance. The creator starts, drains and closes the instance. Borrowers register work and report errors. No service discovery or separate Camp process is required.

| Deployment | Owns the SharedWorkerPool | Runs |
| --- | --- | --- |
| `whistle` | Standalone Host | RPC and delivery |
| `flashlight` and `flashlight-project` | Only the projection process | RPC and projection in separate processes |
| `searchlight` and `searchlight-maintain` | Only the maintenance process | RPC and maintenance in separate processes |
| Carabiner `serve` | None | RPC only |
| Carabiner `worker` | One per Replica | Selected background work without an RPC listener |
| Carabiner `all` | One per Replica | RPC and selected background work |

Each worker-enabled process has its own budgets. Two Replicas with eight Worker slots each have at most sixteen slots together. Foreground RPC admission stays separate. External routing can move callers between Replicas without moving data.

- **Accept** · With Carabiner absent, run each Product against Hitch, process a change, restart and resume from durable progress. Compare with the same input under Carabiner.
- **Reject** · Requiring a sibling service to start, closing a borrowed pool, or running standalone, hosted or one-shot work twice for the same target in one process.

### CAMP-03 · Bound each invocation

The caller registers a Task with a unique opaque identifier, an ordered scheduling path and a callback. Compare path components exactly and keep their boundaries. Camp never splits a user string on punctuation or assumes particular path levels. An ungrouped Task is valid. A registration stores metadata. Only the Host can start a pool, after admission checks on the registered set. It creates no dedicated Worker or Stream. Reject duplicate identities and insufficient capacity before starting. The Product discovers existing work on startup.

The current `RunWorkers` loops can wait until shutdown. Wrapping these loops in a semaphore would let the first few idle targets occupy all slots. Instead each Product exposes a bounded Step. A Step returns remaining work, an optional next check, a Retry floor and any terminal error. More work and a future check can coexist. The caller owns its durable decisions and uncertain results. Camp provides no cross-process lock or exactly-once delivery guarantee.

| Event | Required state change |
| --- | --- |
| Wake before dispatch | Mark pending. Enqueue the Task at most once. |
| Dispatch | Atomically claim an eligible Task, reserve its capacity, assign a fresh Run ID and consume the pending bit and any check already due. Preserve future checks. |
| Wake during a Step | Set the pending bit for a later Step, even during completion. |
| Matching completion | Release capacity after all charged work ends. Keep pending if a Wake raced with completion or the Step reports more work. Retain the earliest outstanding check. |
| Cancellation or late completion | Cancellation requests a stop. Only the current Run ID can release its own capacity, exactly once. |
| Terminal error | Enter Drain before notifying the Host. A blocked notification cannot delay that transition. |

- **Accept** · A Step finishes, the next Step starts and a late completion from the first arrives. The second still owns its slot.
- **Reject** · A duplicate registration, a Wake for an unknown Task, overlapping Steps for the same Task on one Replica, or losing a Wake during completion.

### CAMP-04 · Readiness and shutdown

Open dependencies before admitting work. On partial failure release acquired resources in reverse order. Preserve any durable state already created. The Host decides readiness. With background work enabled, the Host reports Ready only if it observes the same live pool activation and all required registrations before and after storage checks under one deadline. Idle is healthy. For RPC-only Whistle use its storage check. This preserves the distinction between storage availability and delivery progress.

On Drain, become unready, stop admission and new claims, cancel active work and join it before closing borrowed resources. Repeated close is safe. If shutdown expires, fail the process without reporting a clean exit or reusing a live slot.

- **Accept** · A healthy idle pool passes the check. Drain during the check changes the answer to false.
- **Reject** · Returning Ready after a terminal error, activating half a configuration, or freeing a client while a Step can use it.

### CAMP-05 · Quiesce

[Issue #5](https://github.com/anaregdesign/camp/issues/5) adds a choice to the immediate cancellation in CAMP-04. Under the same lock as admission, `Quiesce` closes the `Quiescing` signal once, makes the pool unready and stops admission. Reject registration and Wake with `ErrStopped`. No check, retry, pending Task or ungranted `WithWorker` request may start after that point. Wake anyone waiting for that upgrade. A grant made before the barrier counts as admitted even if its callback has yet to run. While open, normal Wakes still respect the Retry floor.

- **Accept** · A waiting Stream gives up its ungranted request when Quiesce starts. An admitted Worker can finish with its original context and reservation.
- **Reject** · A queued upgrade holds up shutdown, a racing Wake admits a Step after Quiesce, or an already admitted operation loses its context just because of Quiesce.

### CAMP-06 · Join and escalation

Quiesce is irreversible and idempotent, including before `Run`. Before startup it closes `Started` and `Done`, and `Run` returns `ErrStopped`. Otherwise `Done` closes after the last admitted Step returns and all reservations are returned. A terminal error still fails `Run` during Quiesce. Drain, a terminal error or parent cancellation requests immediate cancellation even during Quiesce. Repeating Quiesce never undoes cancellation. No operation forces a callback to return. The Host must bound its wait, escalate when required and keep borrowed resources alive until Join. The Product owns any transfer of an Assignment after Join.

- **Accept** · Two Steps are running at Quiesce. One returns, the Host calls Drain and the other observes cancellation. Join occurs only when that last Step returns.
- **Reject** · Reporting Join on cancellation alone or transferring an Assignment while an admitted Step can still use it.

### CAMP-07 · Aggregate Receiver admission

[Issue #9](https://github.com/anaregdesign/camp/issues/9) generalizes the slot in [Issue #7](https://github.com/anaregdesign/camp/issues/7). **CAMP-MULTI-01**. A Receiver declares exactly one slot, positive Bytes and zero Workers, Streams and Controls. Reject negative costs. For all registered Tasks, keep the Receiver count within `Limits.Receivers` and the sum of Receiver reservations plus the largest ordinary Task's Bytes within `Limits.Bytes`. Use zero for an empty maximum. Check remaining capacity before adding each cost. Reject the offending registration without changing the roster, reservations or pending work. Prior successful registrations remain. Valid complete rosters fit in every registration order.

- **Accept** · Two slots, one Worker and ten Bytes allow two three-Byte Receivers with one four-Byte Worker Task. Another four-Byte ordinary Task may also register. Charge both ordinary costs if they run simultaneously.
- **Reject** · A five-Byte ordinary Task with those two Receivers, a third Receiver, an idle Worker charge or a sum above the signed 64-bit Byte limit.

**CAMP-MULTI-03**. The Host sets the shared count before registration. `DefaultLimits()` supplies two slots. An explicit zero disables Receivers. One slot admits one workload, two allow two independent workloads. Do not register a disabled workload. Keep destinations opaque to Camp. For a given workload and fixed delivery window, one or 1,000 destinations use the same Task and cost. The Product owns transport, routing and settlement.

### CAMP-08 · Receiver lifecycle

**CAMP-MULTI-02**. Each Receiver may call `WithWorker` for synchronous bounded processing under the shared Worker budget. Retain its own Receiver and Byte reservations through this Upgrade. Return the Worker before blocking for another event. Different Receivers may run at the same time. Repeated Wakes for one Task coalesce. Each Upgrade competes on the normal rotation. Progress assumes cooperative callbacks, prompt release of Workers, eventual scheduling and progress of external operations. Stop a long read on `Quiescing` and honor cancellation. Wait for each callback to return before releasing its reservations. No automatic restart occurs during shutdown. The caller bounds time and physical connections.

- **Accept** · Two waiting Receivers and ordinary work share one Worker. All three process events. Quiesce followed by Drain and Join returns every reservation.
- **Reject** · Starting a Receiver per destination, overlapping invocations of one Task, or bypassing the Worker budget during an Upgrade.

## 2. SharedWorkerPool

### NS-12 · Resource limits

| Limit | Scope in one worker-enabled Replica |
| --- | --- |
| `W` | Concurrent executing Steps including child work. Run children inline when no extra slot is available. |
| `S` | Concurrent ordinary background Streams, including blocked readers and reconnects. |
| `R` | Concurrent aggregate Receivers. All windows share `B`. |
| `C` | Concurrent control operations. Keep capacity for ACK and recovery independent of idle reads. |
| `Q` | Number of buffered Wake notifications in the Queue. Keep one pending bit per registration when full. |
| `B` | Reserved and retained encoded delivery bytes. Charge duplicates and queued and active data until released. |

Use positive limits except that `R` may be zero. Reserve all resources needed for a particular operation together or roll back every partial reservation. Ensure that smaller arrivals cannot indefinitely prevent a waiting larger request from obtaining capacity. During one scheduling decision, protect the maximum outstanding request per resource among earlier blocked Tasks. Allow later Tasks to use the remaining capacity. This lookahead changes no live reservations. Already admitted Streams can still finish their synchronous work. Ensure a legal maximum single delivery fits, including any window that must be replayed. Reserve credit before receiving data. Never hold a Worker while waiting for an idle Stream or a retry time. Limit connections and share them for the same endpoint, role and credentials. Share timers, monitoring and control loops. The Host and Products enforce connection and transport limits. Camp accounts for the reservations they submit. Configure a separate cap on registered metadata. The byte budget covers delivery data only. Measure total memory independently.

- **Accept** · Keep `W=8` and `S=4` while increasing from one to ten Namespaces at fixed endpoints and credentials. Measure all six limits, connections, resident goroutines and timers during idle, saturation and cancellation. Metadata and durable progress may grow.
- **Reject** · A new resident loop or connection for every Namespace, a hidden child pool per registration, an oversized delivery that can never run, or a parent waiting for a child slot when `W=1`.

### NS-13 · Wake, fairness and timing

Use event-driven Wake calls first. A Product can issue a Wake on a Hitch event or after a local commit. The caller supplies the next required check and Retry floor for each Task. Pending work is due now. Otherwise use the next check, if any. In both cases wait until the Retry floor for this operation. The check becomes due at equality with its Deadline. Keep independent Tasks for recovery that must run while a different operation backs off. Defer no earlier check just because a later Wake arrives.

For Fairness, rotate eligible children at each level of the scheduling path, including Tasks at the leaves. Carabiner can organize work by Namespace and Product. A standalone command can use fewer levels. Only the caller assigns meaning to them. After a bounded Step, put unfinished work behind waiting peers. During a running Step, a Wake only sets the pending bit. Preserve the round-robin position across overflow. Include pending registrations outside the Queue in the next selection. A Task delayed by backoff cannot block eligible peers. Fairness assumes finite registrations, eventual capacity and terminating Steps. Coalesce hints only. Never discard a message or an ACK obligation.

- **Accept** · With `W=S=Q=1`, A runs while B wakes, then A wakes twice. With both eligible and no other work, B runs next and A runs once more. If A cannot retry before time 10, a Wake at 9 cannot start it early. A due check at 10 returning its next check at 20 does not run again at 10.
- **Reject** · Always choosing the busiest Namespace, dropping a Wake when the Queue is full, or delaying the recovery Deadline on each hint.

### NS-14 · Delivery and recovery belong to Products

Recovery and delivery decisions belong to the Product. Each Hitch receive Stream covers one Keyspace, Topic, Group and Partition. When targets outnumber Stream slots, disconnected targets cannot all receive immediate notifications. Rotate bounded receive opportunities. Use `Inspect` on a fair, rate-limited schedule for uncovered targets, takeover and missed events. It indicates possible work. It confers no ownership. Track oldest wait, last inspection, backlog, timeouts and capacity. Avoid full Document polling.

Each Product checks assignment and history before processing. It supplies its own Hitch client. The SharedWorkerPool tracks capacity and times alongside scheduling keys and callbacks. Keep a stable Consumer per assignment across Worker changes. Closing a Stream leaves the Lease in force. Reopening cannot extend an outstanding delivery window. The Product must be able to reacquire enough credit for a previously issued window. At expiry or takeover, reject stale ACKs and resume at durable progress. Reconcile an unknown outcome before treating a commit as successful or failed. Never advance progress on a hint or blindly repeat a write.

- **Accept** · With one Stream, recover work written by another Replica to a disconnected target. An empty frame requires no ACK. Recover an interrupted operation from durable state.
- **Reject** · Treating a missing notification as completion, waiting indefinitely on the first idle target or acknowledging after reassignment.

## 3. Product integration

Each product repository implements the naming decision. Camp has no Namespace API. The host and products share the following acceptance examples. Storage layouts, wire changes and initialization procedures still need implementation review.

[carabiner #3](https://github.com/anaregdesign/carabiner/issues/3) · [flashlight #145](https://github.com/anaregdesign/flashlight/issues/145) · [whistle #47](https://github.com/anaregdesign/whistle/issues/47) · [searchlight #20](https://github.com/anaregdesign/searchlight/issues/20) · [flint #72](https://github.com/anaregdesign/flint/issues/72)

### NS-01 · Product ownership

| Repository | Owns | Example for Namespace `flint` |
| --- | --- | --- |
| Flashlight | Namespace → Collection → Document | `flashlight.flint` |
| Searchlight | Namespace → Index → Document | `searchlight.flint` |
| Whistle | Namespace → Topic and Subscription | `whistle.flint` |
| Carabiner | Host configuration and checks for conflicting storage declarations | One process can open all three destinations |
| Camp | Scheduling by caller-supplied opaque keys | The scheduler need not know any of the above names |

- **Accept** · A caller uses `flint` in all three Products. A second Searchlight Index in `flint` uses the same Searchlight Keyspace.
- **Reject** · A Product silently opens another Product's data or an unregistered `preview` route falls back to `flint`.

### NS-02 · Same naming tests in each repository

A Binding consists of a Product and a Namespace. Each Product builds its Registry at startup and declares its exact Keyspaces through its public hosting interface. Use the same resolver standalone and under Carabiner. The Host checks each Declaration for conflicting owners before opening storage. Multiple references from the same owner are legal.

Use `<product>.<namespace>`. The Product fixes the first component. The Namespace must match `^[a-z][a-z0-9-]*$` in ASCII. Count the whole name including the single dot. Reject anything over 64 bytes. No trimming, truncation, case conversion or parsing of hyphens. Hitch treats the result as one opaque name. This convention leaves the general Hitch grammar unchanged.

| Product literal | Maximum Namespace bytes | Accept at 64 bytes | Reject at 65 bytes |
| --- | --- | --- | --- |
| `flashlight` | 53 | `a` repeated 53 times | `a` repeated 54 times |
| `searchlight` | 52 | `a` repeated 52 times | `a` repeated 53 times |
| `whistle` | 56 | `a` repeated 56 times | `a` repeated 57 times |

| Example input | Expected result |
| --- | --- |
| Searchlight with `flint` | `searchlight.flint` |
| Same Product with `flint-prod` | `searchlight.flint-prod`, one Namespace |
| Two callers using `flint` for the same Product in one cluster | Same destination, even with different identities |
| Empty input, `a.b`, `Main`, `item_v2`, `searchlight.flint` or `prod.shop.searchlight.main` as Namespace | Reject before storage access |
| Unknown Product or another Product's literal supplied as its own | Reject the configuration |
| Two owners claiming one destination | Reject before serving. A Worker can reference its own configured destination |

Check each Product against its row and compare standalone and hosted results. An Index such as `item_v2` retains its own grammar. On one cluster callers needing independent data must choose different Namespaces. Separate clusters can reuse the same names.

### NS-03 · Data selection and authorization

The RPC route selects the Product. The caller supplies the Namespace explicitly and enforces end-user Authorization before calling. The Product checks service Grants and resolves the Namespace in its Registry. A verified identity authenticates a caller and never selects a storage destination. Do not add per-Namespace user roles, certificates or access lists.

Remove Environment and Application from configuration, scheduling and routing. Retire `CARABINER_ENVIRONMENT`, `CARABINER_APPLICATIONS` and the `APP_<name>_` routing prefix from the host. Protect the service endpoint behind the caller's authorization layer in every deployment.

- **Accept** · The same service credentials can select two configured Namespaces. An external denial never reaches product storage.
- **Reject** · Missing or unknown Namespace, caller-supplied raw Keyspace, or a Cursor or Receipt from another Binding or history. Even the same caller cannot move progress between them.

### NS-04 · Startup and scale

Within a Product, share bounded connections for identical service credentials, endpoint and role. Require a Hitch Grant for each exact destination on every Store and a matching Grant on any applicable Gateway. Whistle uses direct access. Validate the complete messaging policy before activation. Current Hitch fixes that policy at bootstrap and permits 64 Topics across a cluster, including private redrive and internal event Topics. Handle discovery and load balancing outside Camp.

- **Accept** · Two Replicas agree on the same destinations. They reuse one set of durable records. A valid 64-Topic configuration fits.
- **Reject** · A 65th Topic, a Worker without a registered destination or an inconsistent policy. Adding an RPC Replica must not multiply Topics.

### NS-05 · Flashlight

Replace the public Database selector with Namespace. Keep Collections, local secondary lookup structures and change progress inside it. The Product projects delivered changes and confirms all preceding work in a contiguous sequence of delivered changes before submitting `AckCompleted`. A Group selects progress only. Preserve existing assignment and delivery limits within the shared budgets.

- **Accept** · Two Namespaces store different values under the same Collection and Document identifier. Each read returns its own value.
- **Reject** · A confirmation from the first advances the second or an uncertain projection is acknowledged.

### NS-06 · Searchlight

Today each Index requires an exclusive Keyspace. The proposal selects one Index by Namespace and name. All reads, writes and metadata lookups select the same history. Each query searches one Index.

- **Accept** · The same Index name appears in Namespaces `flint`, `preview` and `blog` and produces three independent result sets.
- **Reject** · Duplicate names within one Namespace, cross-Index results or relying on a caller-supplied physical name.

### NS-07 · Searchlight storage proposal

Current control keys include `00 01` for the Manifest and `01 10` for the first Head. Removing duplicate checks alone would collide. Searchlight needs an Index-specific prefix for all Index reads, writes, checks, publication keys and every Index Scan, including initialization, empty-range checks and cleanup. Scope the cache, observations and Cursor by Binding and history.

The compact option uses a four-byte Handle. Resolve it through an immutable mapping to the Index identity and full Epoch when opening storage. Reserve management space and a valid exclusive upper bound. Never reuse a Handle within the same Keyspace or derive one by truncating a hash. Allocate a new one on rebuild and reject exhaustion. A normal write can change a Head without changing the Epoch. Keep the existing block identity inside each value. This proposal replaces the earlier requirement to recover the entire Epoch from the prefix alone. Searchlight owns the encoding choice.

- **Accept** · Initialize `ab` after `a`, clean up `a` and verify every result for `ab`. Ordinary reads and writes need no extra lookup to resolve the prefix.
- **Reject** · Reading a sibling range, admitting an old Epoch after a rebuild, or reusing a retired Handle.

### NS-08 · Searchlight maintenance

Where notifications are enabled, share one maintenance Topic, one Partition and one Group per Binding. Attach a versioned target identity to the first changed Head in the final Apply. Use a replay Topic with time and byte limits. Do not enable `retain_until_ack` for these hints. No visible change means no notification. Validate every event against the current history. Collapse repeated hints for one target only. After a gap, recheck all affected Indexes in that Binding. Inspect abandoned work on the existing recovery schedule. Preserve Stage observations across Worker changes within the process.

- **Accept** · For targets A, B, A, process two distinct targets. Submit one ACK after all events are valid, both targets succeed and the assignment is still valid.
- **Reject** · No ACK for an empty range, failure of B, a stale Epoch or an expired assignment. Stop and report an invalid range. Do not reset the Group automatically. Size future deliveries to fit the current 30-second Hitch deadline including transport.

### NS-09 · Whistle

Each Namespace holds its Topics, Subscriptions and private redrive Topics. Subscription names are unique across that Namespace, including different source Topics. Preserve `manifest.Namespace` as Whistle's internal history identity. A pending pull or delayed retry releases the Worker. Persist settlement before a Hitch ACK. Ownership changes in Hitch alone do not cancel an active product delivery.

- **Accept** · Repeat a Topic name and Subscription name in a different Namespace. A valid Receipt can be reconciled by another Replica using the same durable history.
- **Reject** · Two Subscriptions of the same name within a Namespace, reusing a Receipt across histories, or exposing a private redrive Topic for ordinary publication.

### NS-10 · Fresh initialization

Assume empty storage. During design, each prototype is disposable. Preserving every experimental interface would make each new design depend on earlier experiments. This is a breaking change. Delete obsolete API and SDK entry points, configuration branches, storage readers, compatibility modes and their fixtures. All processes use the new format. There is no data to migrate. Do not build import, fallback or dual-write paths.

Provision the exact Grants and messaging policy before initialization. Each Product initializes its own empty destinations. Verify the configured ownership and format on every subsequent open. Searchlight initializes multiple Indexes within one Namespace. A second Index must leave its siblings untouched. A restart must preserve each Tombstone and prevent deleted Documents from reappearing. Restarting a Replica must never repeat destructive initialization.

- **Accept** · Initialize `flint` once, write to each Product and replace a Replica. Verify the same data, progress and pending work through the new Replica.
- **Reject** · Opening the wrong destination, overwriting populated storage during initialization or losing one Index when adding another.

### NS-11 · Flint

Configure one Namespace for each issuer deployment. The initializer, server and Worker use the same value. With `flint` the Products resolve `flashlight.flint` and `whistle.flint`. Provision both from empty storage. Remove the Database selector and its compatibility code. Preserve distinct service credentials. Keep accounts, pending Outbox records, delivery history and sender IDs across restarts of this new deployment.

- **Accept** · Create an account, submit a publication, replace a Replica and verify the account and `LookupPublish` for the same Topic and sender's `Message.id` within the live seven-day window.
- **Reject** · Discarding pending deliveries, assigning a new sender ID to bypass uncertainty or retrying when the remaining window cannot fit the full four-second RPC budget strictly inside it.

## 4. Review decisions and verification

**Still open** · Product-specific Go API signatures, maximum disconnected wait, RPC field encoding, Searchlight storage format and provisioning commands. The four-byte experiment used a single fixed prefix in memory. It does not establish production latency or throughput. Agree on acceptable regressions before measuring.

| Scope | Evidence today | Required before adoption |
| --- | --- | --- |
| CAMP-07 · CAMP-MULTI-01 | `Scheduler.registration_order`, `Scheduler.accepted_safe`, `Scheduler.coexist_iff`. | `TestMultiReceiverOracle` checks all six orders and each prefix. `TestReceiverRegistration` and `TestReceiverOverflow` reject malformed costs and overflow without partial state. |
| CAMP-08 · CAMP-MULTI-02 | `Scheduler.bounded`, `Scheduler.one_run` and `Scheduler.join_exact` cover individual resource and callback transitions. | `TestReceiverRotation` and `TestReceiverCancellation` exercise concurrent progress, cancellation and shutdown under the race detector. Fair scheduling and callback cooperation remain assumptions. |
| CAMP-07 · CAMP-MULTI-03 | `Scheduler.destination_independent` projects fixed costs. | `TestReceiverScale` compares 1 and 1,000 opaque destinations under explicit budgets. CI rejects external module dependencies. Physical transport resources remain the caller's responsibility. |
| CAMP-05 and CAMP-06 | `Scheduler.barrier_trace` and `Scheduler.join_exact` cover admission and Join. The finite oracle compares `TestShutdownOracle` with `formal/Shutdown.lean`. | Exercise upgrade races and escalation under the race detector. No bound on callback duration is proven. |
| CAMP-01 to CAMP-04 | Existing standalone commands build without Carabiner. The [scheduler checks](../README.md#verification) cover the local lifecycle. Product integration needs independent tests. | Test isolated builds and startup, partial failure, cancellation, readiness, shutdown and late completion. |
| NS-02 | A separate two-field Lean review checks `encode_exact`, `no_collision` and `exact_bytes` for the grammar above. No product implementation is covered. | Compare every product implementation against the same valid and invalid examples. |
| NS-08 | The model checks the nonempty, all-valid, all-completed ACK predicate given trusted flags. | Verify histories, timing, durable effects, ownership changes and lost replies against Hitch. |
| NS-12 | The model bounds Worker and Stream occupancy assuming atomic admission and matching releases. | Measure all real resources. Include cancellation, hidden readers and process memory. |
| NS-13 and NS-14 | Fairness and eventual progress are unverified. | Exercise queue overflow, retry timing, mixed workloads, failure, recovery and ownership transfer. |
| NS-01, NS-03 to NS-07, NS-09 to NS-11 | New behavior is unverified. | Compare standalone and hosted behavior, isolation and fresh initialization on real storage. |

Model scheduling and lifecycle transitions in Lean. Test examples, boundaries, rejection and reachable states. Compare the same traces against Go. Then exercise faults, restarts and competing Replicas. For Searchlight compare old and proposed layouts on the same cluster shape and data, including concurrent maintenance, hot and cold reads, skewed Indexes, throughput, p95 and p99 latency, allocations and actual storage calls. Measure initialization separately.

## 5. Existing contracts

The following links pin the reviewed `main` revisions. They describe current behavior and provide comparison points for the integration examples.

| Repository | Issue | Source at review | Relevant requirements |
| --- | --- | --- | --- |
| Carabiner | [#1](https://github.com/anaregdesign/carabiner/issues/1) | [Host contract · `162e7a4`](https://github.com/anaregdesign/carabiner/blob/162e7a4e5353ddaf58213ab6a03d9b3354090f8d/docs/contract.md) | CAMP-01 to CAMP-04 |
| Hitch | [#88](https://github.com/anaregdesign/hitch/issues/88) | [Keyspace isolation · `d65b2d2`](https://github.com/anaregdesign/hitch/blob/d65b2d2150a40c388d53829fa782d5f25e1f298a/docs/specification.md#keyspaces) | NS-02 to NS-04 |
| Hitch | [#129](https://github.com/anaregdesign/hitch/issues/129) | [Stream and Lease semantics · `d65b2d2`](https://github.com/anaregdesign/hitch/blob/d65b2d2150a40c388d53829fa782d5f25e1f298a/docs/design/messaging.md) | NS-08, NS-12 to NS-14 |
| Flashlight | [#143](https://github.com/anaregdesign/flashlight/issues/143) | [Projection · `cba955d`](https://github.com/anaregdesign/flashlight/blob/cba955d68be9975fc8834e18fd24fe4e3e984ec9/docs/hosting.md) | NS-05, NS-14 |
| Searchlight | [#18](https://github.com/anaregdesign/searchlight/issues/18) | [Maintenance · `fb15602`](https://github.com/anaregdesign/searchlight/blob/fb15602659ee5ab0393c873bdc907a0f0e35b3aa/docs/maintenance.md) | NS-06 to NS-08 |
| Searchlight | [#4](https://github.com/anaregdesign/searchlight/issues/4) | [Benchmark method · `fb15602`](https://github.com/anaregdesign/searchlight/blob/fb15602659ee5ab0393c873bdc907a0f0e35b3aa/docs/benchmarks.md) | NS-07, NS-10 |
| Whistle | [#45](https://github.com/anaregdesign/whistle/issues/45) | [Delivery and readiness · `6812ecb`](https://github.com/anaregdesign/whistle/blob/6812ecbf55f9d98b26d1d957965098bf93ceeb89/docs/hosting.md) | NS-09, NS-14 |
| Flint | [#70](https://github.com/anaregdesign/flint/issues/70) | [Released deployment · `1081fca`](https://github.com/anaregdesign/flint/blob/1081fca6f778cdb4b6b52500d6925cc937b80efd/docs/operations.md) | NS-10 and NS-11 |

See the [Searchlight storage layout](https://github.com/anaregdesign/searchlight/blob/fb15602659ee5ab0393c873bdc907a0f0e35b3aa/docs/storage.md#sl-12--key-layout-and-partitioning) for the key examples in NS-07.

## 6. Glossary

G-054 was retired when NS-10 changed to fresh initialization. The terms below cover Camp and the product examples. Regular plurals and sentence case have the same meaning. Code literals keep their original spelling. The last column points to a representative use.

| ID | Term | Meaning | Used in |
| --- | --- | --- | --- |
| G-001 | Camp | Shared Go libraries used in the calling process. | CAMP-01 |
| G-002 | SharedWorkerPool | One process-local scheduler and its limits for background work. The package is `workerpool`. | CAMP-02 |
| G-003 | Host | Code that opens resources, starts work and owns shutdown. A standalone command can be the Host. | CAMP-02 |
| G-004 | Carabiner | The Host that can run multiple Products together. | CAMP-01 |
| G-005 | Product | Whistle, Searchlight or Flashlight in this adoption plan. | NS-01 |
| G-006 | Whistle | The Product that publishes messages and manages delivery. | NS-09 |
| G-007 | Searchlight | The Product that stores and searches text. | NS-06 |
| G-008 | Flashlight | The Product that stores Documents and projects changes. | NS-05 |
| G-009 | Flint | A caller that uses Flashlight and Whistle. | NS-11 |
| G-010 | Hitch | The storage and event service used by the Products. | CAMP-01 |
| G-011 | Replica | One running process with its own limits and access to shared durable state. | CAMP-02 |
| G-012 | Worker | An executor of one bounded product operation at a time. | NS-12 |
| G-013 | Task | A registered unit of scheduling with a stable identity and a callback. | CAMP-03 |
| G-014 | Step | One bounded invocation of a Task. It ends before waiting for future work. | CAMP-03 |
| G-015 | Run ID | An identity unique to one admitted Step, used to reject late completions. | CAMP-03 |
| G-016 | Wake | A request to recheck work. Repeated requests may collapse into one pending bit. | NS-13 |
| G-017 | Retry floor | Earliest time the Product permits another attempt at the same work. | NS-13 |
| G-018 | Deadline | Time at which a scheduled check is due. A lease expiring at that time is already invalid. | NS-13 |
| G-019 | Drain | Irreversible stop of new admission before cancellation and shutdown. | CAMP-04 |
| G-020 | Ready | A Host can accept its configured role after all required checks pass. | CAMP-04 |
| G-021 | Stream | One background receive channel including its reader and any reconnect attempt. | NS-12 |
| G-022 | Queue | Bounded list of Tasks waiting for a Step. Overflow leaves pending state on each affected registration. | NS-12 |
| G-023 | Environment | Retired deployment selector in legacy configuration only. | NS-03 |
| G-024 | Application | Retired caller grouping in legacy configuration only. | NS-03 |
| G-025 | Namespace | The only caller-selected grouping of resources within a Product on one cluster. | NS-01 |
| G-026 | Binding | Ordered pair of Product and Namespace. Selects one storage destination. | NS-02 |
| G-027 | Keyspace | An exact, case-sensitive Hitch storage name. Separators have no routing semantics in Hitch. | NS-02 |
| G-028 | Registry | Immutable startup mapping from accepted Bindings to their destinations. | NS-02 |
| G-029 | Grant | Existing permission for a service identity to access a resource or perform an operation. | NS-03 |
| G-030 | RPC | A remote procedure call to a Product. | NS-03 |
| G-031 | SDK | A client library that exposes product or storage operations. | CAMP-01 |
| G-032 | Database | The existing Flashlight boundary for Collections. | NS-05 |
| G-033 | Collection | A named set of Flashlight Documents. | NS-05 |
| G-034 | Document | An individually identified stored record or its searchable representation. | NS-05 |
| G-035 | Index | A named Searchlight search target with its own history. | NS-06 |
| G-036 | Epoch | A never-reused identity of one initialized Index history. Ordinary writes leave it unchanged. | NS-07 |
| G-037 | Handle | Candidate compact storage identifier allocated once per Index history within a Keyspace. | NS-07 |
| G-038 | Manifest | Persistent description of the storage format, identity and configuration. | NS-07 |
| G-039 | Head | Record selecting visible Searchlight data for one Partition. | NS-07 |
| G-040 | Stage | Record tracking construction or reclamation of Searchlight data. | NS-08 |
| G-041 | Topic | Named event log identified by Keyspace and Topic name. | NS-09 |
| G-042 | Subscription | Whistle delivery configuration with one source Topic. | NS-09 |
| G-043 | Group | Unit of durable consumption progress for a Topic, tracked by Partition. | NS-08 |
| G-044 | Partition | One numbered subdivision of an Index or a Topic, local to its owner. | NS-08 |
| G-045 | Consumer | Identity used by a Product to receive work for a Group. | NS-14 |
| G-046 | Lease | Time-limited permission to act under a particular assignment. | NS-14 |
| G-047 | ACK | Acknowledgment of completed delivery. Only the Product can decide when to submit it. | NS-08 |
| G-048 | Receipt | Whistle proof of one delivery attempt, separate from a Hitch acknowledgment token. | NS-09 |
| G-049 | Cursor | Continuation value for one query or listing, valid only in its original scope and history. | NS-03 |
| G-050 | Apply | Atomic Hitch operation confined to one Keyspace, including checks, mutations and attached publications. | NS-08 |
| G-051 | Scan | Hitch range read with a lower bound included and an upper bound excluded. | NS-07 |
| G-052 | Outbox | Durable record of an intended external effect saved with the source change. | NS-11 |
| G-053 | Unknown outcome | An operation may have committed but confirmation was lost. It cannot be treated as failure or success. | NS-14 |
| G-055 | Fairness | Continuously eligible work gets a turn under finite load, available capacity and terminating Steps. | NS-13 |
| G-056 | Limit | Inclusive upper bound. A reservation that would exceed it cannot start. | NS-12 |
| G-057 | Scheduling path | Ordered list of opaque keys supplied by a caller to organize Tasks for fair selection. Empty means no grouping. | CAMP-03 |
| G-058 | Slot | One unit of a counted resource, held until its actual use ends. | NS-12 |
| G-059 | Pending | A saved indication that work needs another look. Multiple Wakes can set the same bit. | CAMP-03 |
| G-060 | Capacity | Remaining space under the applicable Limits after reservations and active use. | NS-12 |
| G-061 | Registration | A Task declaration admitted to a pool with its identifier and callback. | CAMP-03 |
| G-062 | Activation | The particular running lifetime checked before and after a readiness probe. | CAMP-04 |
| G-063 | Commit | The point where the storage system durably decides an operation. | NS-14 |
| G-064 | Recovery | Reconciliation or resumption from durable state following missed work, disconnection or failure. | NS-14 |
| G-065 | Declaration | A Product's claim of ownership over one physical destination. References from the same owner do not create new claims. | NS-02 |
| G-066 | Byte | Eight bits. The plural is bytes. All accepted naming characters occupy one Byte each. | NS-02 |
| G-067 | Terminal error | An error that requires the Host to stop the affected process. | CAMP-04 |
| G-068 | Standalone | A Product launched without Carabiner or a sibling Product. External storage is still required. | CAMP-02 |
| G-069 | Hosted | A Product assembled by Carabiner through the Product's public interfaces. | CAMP-01 |
| G-070 | Accept | The observed result required for the positive or boundary case. | CAMP-01 |
| G-071 | Reject | A forbidden outcome or an input that must be refused before the stated effect. | CAMP-01 |
| G-072 | Eligible | Pending or due, within the retry rules, and able to reserve all needed capacity. | NS-13 |
| G-073 | Admission | The point where a Task receives permission to start one Step after reserving capacity. | CAMP-03 |
| G-074 | Callback | Caller-provided function that performs the Step and returns its scheduling result. | CAMP-03 |
| G-075 | Authorization | Decision by the caller about which end-user operations may reach a Product. | NS-03 |
| G-076 | Tombstone | Retained identity and version of a deleted Document. | NS-10 |
| G-077 | Reservation | An allocation against a shared resource limit that cannot be charged to a second Task. | NS-12 |
| G-078 | Timer | Clock-based signal to recheck work at an indicated time. | NS-12 |
| G-079 | Backoff | Product-directed delay before the next retry. | NS-13 |
| G-080 | Cache | Locally reusable, verified data for one history. | NS-07 |
| G-081 | Prefix | Leading key bytes that separate the records of an Index history. | NS-07 |
| G-082 | Delivery window | Set of outstanding ranges covered by a consumer's receive credit. | NS-14 |
| G-083 | Credit | Space or count reserved to accept data before opening a receive opportunity. | NS-12 |
| G-084 | Assignment | Current right of a Consumer to process a particular Partition of a Group. | NS-14 |
| G-085 | Store | Hitch server responsible for data and storage permission checks. | NS-04 |
| G-086 | Gateway | Optional Hitch intermediary that also checks client permissions. | NS-04 |
| G-087 | Cluster | Set of Hitch servers sharing storage and messaging configuration. | NS-04 |
| G-088 | Bootstrap | Creation of the cluster with its initial messaging policy. | NS-04 |
| G-089 | Redrive Topic | Private Topic reserved for resubmitting deliveries of one Subscription. | NS-09 |
| G-090 | Goroutine | Concurrent Go execution context, including one blocked on a read or timer. | NS-12 |
| G-091 | Foreground | Client-initiated operation subject to the Product's own request limits. | CAMP-02 |
| G-092 | Hint | Trigger to inspect durable work. A hint alone cannot establish completion. | NS-13 |
| G-093 | Bounded | Subject to an explicit finite resource or work limit. | CAMP-03 |
| G-094 | Opaque | Accepted as supplied without inferring product meaning or privileges. | CAMP-03 |
| G-095 | Durable | Preserved independently of a process restart. | CAMP-04 |
| G-096 | Projection | Flashlight work that reflects stored changes in derived data. | CAMP-02 |
| G-097 | Maintenance | Searchlight work to combine runs and recover or reclaim obsolete storage. | CAMP-02 |
| G-098 | Round-robin | Rotating selection in which eligible peers get a turn before the same peer repeats. | NS-13 |
| G-099 | Quiesce | Irreversible end of admission that allows admitted Steps to finish. The public method is `Quiesce`. | CAMP-05 |
| G-100 | Join | Observed completion of all admitted Steps after admission ends, signalled by `Done`. | CAMP-06 |
| G-101 | Escalation | Immediate cancellation request during Quiesce, including a subsequent Drain. | CAMP-06 |
| G-102 | Upgrade | A Stream, Receiver or Control Step's request for one Worker slot through `WithWorker`. | CAMP-05 |
| G-103 | Receiver | One long-lived callback per aggregate workload. It multiplexes destinations and reserves its own slot. | CAMP-07 |
| G-104 | Receiver reservation | One aggregate slot and its positive Byte window. Registration checks coexistence and Step execution charges actual use. | CAMP-MULTI-01 |
