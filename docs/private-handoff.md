# Standalone client candidate and private handoff

Client uses JobDB's portable Go API directly from `github.com/colony-2/jobdb/pkg/jobdb`.
The old Client contract import path is removed. The JobDB dependency in
`go.mod` pins the landed tagged chapter-append contract. Resolving the
JobDB module is intentional; the SDK and outbound packages must not compile
the HTTP server, runtime implementations, CLI or database-driver packages.
Use `go list -m all` to record selected module versions and `go list -deps`
on the remote-only consumer to check that boundary. A driver module can be
selected without any of its packages appearing in the consumer's build graph.
The interoperability fixture composes the combined command through JobDB's
`NewServerRootCmd` and Client's `RegisterRemoteAdmin`; it is not an SDK dependency.

```go
runtime, err := remote.New(endpoint, httpClient)
if err != nil {
    return err
}
builder := workflow.NewEngineBuilder().WithRuntime(runtime)
```

`cli.RegisterRemoteAdmin` accepts an existing Cobra root and augments its
`project` group. JobDB owns authority and the embedded server CLI.
Use `AppendChapter` with `ChapterInterlude` and an explicit anchor to write
interludes, and `TaskContext.StartInterludes` for live task subscriptions.
`PutChapter`, numbered reads and replay retain their numbered-only behavior.
Explicit HTTP interlude reads use `/comments` and return either audience with
whole-job read authority. Task subscriptions use the current lease credential,
skip `human-only` entries, and stop locally; they do not register or revoke a
read grant. Pair this Client with the pinned JobDB Server for task delivery.
The old job-level comment write endpoint is not used.

Advance the subscription cursor using the unfiltered pages, even when a page
contains only `human-only` entries. Start live follow after the pinned startup
watermark, not after the last item delivered to the task.

`scripts/generate-http.sh` reads the runtime OpenAPI specification from the
exact JobDB Go module pin for both outbound bindings and project routes. No
local spec copy or import rewriting is needed.

Run `bash scripts/check-chapter-contract.sh --checkout RECEIPT_DIRECTORY` before
review, then repeat with the merged Client pseudo-version instead of `--checkout`
alongside `scripts/check-consumer.sh --normal`. The separate combined-command
fixture verifies the exact JobDB pin without including server packages in the
remote-only consumer graph.
The private v4 identity descriptor retains field numbers and presence from the
source projection but has a distinct package and descriptor path. It is not
an on-disk record codec. The oracle in `pkg/jobdb/historycodec/testdata` was
captured using the unsplit `ExecutionIdentity` on the full catch and recorded
policy fixtures, not using the stand-alone implementation.

## Reviewed exact revision

Run `scripts/private-handoff.sh FULL_SHA NEW_PRIVATE_ARTIFACT_DIR` **after** the
managed review produces a commit. Use the pinned CI toolchain and a compiler
for race tests, and `protoc` 36.2 (set `PROTOC_INCLUDE` for a split install). This creates a named ref only inside a disposable clone, runs
readonly standalone checks on the detached revision, checks regeneration,
and tests a fresh remote-only consumer pinned to the generated Client proxy
entry. JobDB still resolves normally. Once the exact Client revision resolves
normally as well, run `scripts/check-consumer.sh --normal CLIENT_VERSION RECEIPT_DIRECTORY`.
No remote ref, release tag or publisher is used. Share artifacts privately only
with JobDB and Root. No client change lands without separate authorization.

`go mod download -json all` can add checksums to `go.sum` even when run only to
collect evidence. For a full download receipt, copy `go.mod` and `go.sum` to a
temporary directory and run the command there with `GOWORK=off` so the reviewed
checkout stays unchanged.

JobDB: clone `client.bundle` at `private-handoff`, compare full commit/tree to
`revisions.txt` and confirm clean status. Run
`GOWORK=off go run -mod=readonly ./internal/moduleproxy . FULL_SHA REGENERATED_PROXY`
from that checkout. Compare the pseudo-version, artifact hashes and
`Sum`/`GoModSum` to the supplied receipt (rerun `scripts/check-consumer.sh`
with the regenerated proxy). The version is the untagged initial module's
canonical `v0.0.0` pseudo-version derived from the commit, not a release tag.
A changed commit requires a fresh receipt. Neither local graph evidence nor
module sums alone attest real-handler parity or future tagged provenance.

## Test transfer

`test-transfer.tsv` records baseline test names, selectors and destinations.
The contract tests removed from Client are present at the JobDB baseline under
`pkg/jobdb` and `pkg/jobdb/clientpayload`. The guarded-completion tests stay in
JobDB's SQLite suite. Backend-free SDK, replay and scripted outbound tests stay
in Client, including its outbound configuration decoding checks. Run Client
suites with `scripts/check-standalone.sh` (normal, integration tag and race).
The historical “port to bridge suite” entries identify baseline selectors, not
split results: keep server-only tests in JobDB and move tests that combine the
two modules to the external paired harness. Standalone tests do not qualify
the real-handler matrix.

| Owner and selection | Expected outcome |
|---|---|
| Client: fake worker and lease, deterministic replay, scripted HTTP, CLI, configuration and history tests | Preserve worker retry/cache/wait, error/sentinel identity and wire behavior; registry adds commands without replacing existing `project`; unchanged compact/full fixture reads and v4 identity vectors match. Keep private key visibility local to the client. |
| JobDB paired: `TestExecutionPreCompactHistoryRejected/(toy[123]\|sqlite[123]\|remote[123])` | All nine real-runtime leased writes reject versions 1–3 with `unsupported execution version`, leave just the original chapter, and invoke no consumer callback. Client reader tests do not satisfy this gate. |
| JobDB paired: `TestConfigurationContextsAreCachedAndInvocationBound/(toy\|sqlite)/(embedded\|http)/job=(true\|false)`, `TestNamedCellConfigurationHTTP`, `TestScopedConfigurationCellConformance`, real configuration CLI/HTTP and secret provider tests | Use public SDK and actual toy/SQLite. No eager store read; exactly one read and stable snapshot when accessed; preserve tenant isolation, late-context denial, no replay read or durable configuration value, named and scoped transport semantics. |
| JobDB paired: compact/full and recorded policy replay, `TestCatchHistoryStorageWriterCompatibility`, `TestTypedExecutionStorageAndReconstruction`, storage portions of `TestExecutionSnapshotOpaqueBytesAndIdentity`, resource waits, frontier/live and interrupted replay | Actual paired replay matches recorded disposition, policy and result without rerunning callbacks or mutating history. SQLite/actual HTTP writer matches immutable pre-feature `storage-sqlite.json`; run relocated toy-backed generator into scratch; link both modules with frozen vectors. |
| JobDB paired: `TestCommentsV2SDKDrainsLostInitialRegistrationReceipt`, `TestCommentsV2SDKRecoversAfterRenewalOutage`, `TestCommentsV2CloseFencesUnacknowledgedReplacement` | Fault-proxy real handler. No lost page, unacknowledged replacement drains, stale replay remains denied, parent chapter lease works. Capture invocation metadata from existing HTTP traffic, never a public test hook. |
| JobDB paired: `TestCommentsV2SplitIngressAcrossProcesses`, `TestCommentsV2AbandonedWorkerAcrossProcesses`, real startup/live/paging, task delegation, retry, and persistence cases | Separate server processes sharing SQLite and separate worker pinned to exact client; public API and pipe readiness only. Prove traffic crossed replicas before worker loss; preserve authorized historical and numbered reads, filtering and exact bytes; expiry/revocation and stale replay do not extend authority. |
| JobDB paired: `TestRemoteRuntimeLeaseAndMetadataRoundTrip`, `TestRemoteRuntimeChapterAndArtifactRoundTrip`, long poll cancellation, retained reads, ingress and suite migration | Run complete tests on candidate/bridge, with exact build identities, no required skips; keep the published-module fixture and old storage checks under their server hooks. |

JobDB builds pinned peers in separate modules/processes. Run full coverage on
the candidate pair and configuration (named/scoped), compact/full and recorded
policy replay parity against unsplit `fe80300f` in **both** directions. The old
Comments V2 write route is intentionally retired; historical tests that require
that route are not supported-wire parity gates. Do not restore it or count it as
a pass. Test retained reads and invocation behavior with the landed interlude
append path. Keep three distinct legacy checks:

1. Candidate client → real toy HTTP `v0.0.98` (`47b4a9518ae2037781480f9c6cdf55a658cf8914`): submit and receive a matching lease using metadata-filtered poll. Both unsplit same-version controls (`v0.0.98` and `fe80300f`) pass that sequence.
2. Old client → candidate server: observe HTTP 200 with the current job handle and no `goalId`, and `server response missing required goalId` in the old client. Rejection and transport errors fail this gate. Do not restore the field or require populated-lease or submit-dependent round trip success in this direction.
3. `TestRetainedReadBaselineCompatibility` remains a separate `v0.0.94` (`f885723cc03ce9c8b52365390dca9601109d2c7e`) JobDB hook. Preserve typed denials, authorized chapter/artifact reads and streaming; current job detail succeeds, old job detail fails on retired fields, current constructor rejects format 11 without conversion, files stay unchanged, and the baseline reader reopens them.

JobDB independently validates the bundle and shares the external paired
matrix with Client. Client reviews outbound failures and owns client fixes. Each maintainer attests their
publication hold before Root authorizes any exact release plan. Merge, tagging,
publication and legacy removal are not part of this handoff.
