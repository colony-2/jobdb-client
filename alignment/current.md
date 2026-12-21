# JobDB Client: independent review correction

Independent review of `f733a05c8673fddea4f96046c107e55a2d7f288d` found seven
backend-free tests assigned to JobDB in error. Their reference is JobDB
`fe80300f20e5c90d627388bc04d6d203c338d1ef`. Client owns these assertions;
real-handler configuration, replay, and Comments V2 tests stay with JobDB.

## Regression test statements (recorded before editing the tests)

Run the named tests in `./pkg/jobdb/runtime/remote` with `GOWORK=off` and
`-mod=readonly`. The selector must execute all seven top-level tests, not merely return zero.

| Test | Expected result |
| --- | --- |
| `TestGroupedUnknown404DoesNotImplySchema` | Plain text mentioning a missing schema, malformed JSON, and an unknown code never imply `ErrJobSchemaNotFound` on 404. A caller-supplied `ErrExecutionLeaseLost` remains identifiable. |
| `TestConfigurationRemoteNeverCachesAndSanitizesFailures` | Success, 503, then success makes three requests and returns a fresh revision. The 503 returns `ErrConfigurationUnavailable`, no values, and no private response detail. Missing/null values, unknown fields, and duplicate keys return `ErrConfigurationFailed`. |
| `TestDelegationTransportDoesNotReplayOtherFailuresOrFollowRedirects` | For 401, 403, 409, 500, 503, and 307 with an unrelated failure code, send exactly one request and never reach the redirect target. |
| `TestPrimaryGoalLegacyServerNeverReceivesOrdinarySubmit` | Explicit primary-goal selection on a legacy endpoint returns `ErrPrimaryGoalSelectionUnsupported` and sends no POST or PUT. |
| `TestPrimaryGoalOrdinaryLeaseEncodingRejectsSelection` | Ordinary lease submit encoding with explicit primary-goal selection returns `ErrPrimaryGoalSelectionUnsupported`. |
| `TestProjectTransportNeverFallsBackAfterUncertainMutation` | Losing the response after a project submit reaches the endpoint preserves the transport error and sends no retry or tenant fallback. |
| `TestGoalFailureJobIDWireDoesNotReplaceSnapshotJobID` | JSON round-trip preserves the failure marker ID and the recorded source job ID independently. |

## Managed-worktree validation

All seven named tests passed at frozen JobDB `fe80300f`. Before the port, the
same selector reported `no tests to run` in Client; after the port, all seven
passed. On Go 1.26.1 (Linux/arm64) with `GOWORK=off`, `check-standalone.sh`
passed the readonly build and normal, integration-tagged, and race suites
(570 named test and subtest passes each). The checked checkout and generator
graphs show no server module or packages, backend drivers, or replacements.
No production code, API, generated bindings, or dependency manifests changed.

## Delivery boundaries

The previous exact-SHA bundle, proxy proof, and peer observations apply only to
the previous candidate. Regenerate private artifacts once the recipe records the
new SHA. JobDB still owns independent regeneration, the exact-pair matrix,
both-direction feature parity, the v0.0.98 reverse bridge check, and the separate
v0.0.94 retained-read hook. No merge, tag, publication, or legacy removal is authorized.
