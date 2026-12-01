.PHONY: token-issuer-mutants native-read-mutants agenttransport-mutants verify fmt-check proto-check schema-check vet test-race build conformance boundary-lint spec-check fuzz railwork-mutants buyeragent-mutants token-assets-mutants resourceguard-mutants \
	test-privileged \
	messenger-test-adnl messenger-test-openmls messenger-test-roomtest messenger-sandbox messenger-vectors messenger-cross-build \
	messenger-fuzz

verify: fmt-check proto-check schema-check vet test-race build conformance boundary-lint spec-check \
	messenger-test-adnl messenger-test-openmls messenger-test-roomtest messenger-sandbox messenger-vectors

fmt-check:
	@test -z "$$(gofmt -l .)" || { gofmt -l .; exit 1; }

# The committed Guarantor schema must equal what its generator emits.
schema-check:
	GOWORK=off go run ./protocol/cmd/agent-guarantor-schema | cmp - spec/schemas/agent-guarantor-service-v1.json

# The committed generated code must equal what the pinned generator emits,
# and the normative schema in spec/ must compile to the same descriptor as
# the generator input in protocol/ apart from go_package.
proto-check:
	GOWORK=off protocol/scripts/test-native-proto-generated.sh
	GOWORK=off scripts/check-proto-descriptors.sh

vet:
	GOWORK=off go vet ./...

# The Guarantor package's signed-history tests were measured at about 1320 s
# under the race detector, so the timeout leaves them twice that.
test-race:
	GOWORK=off go test -race -count=1 -timeout 60m ./...

build:
	GOWORK=off go build ./...

# The committed Guarantor conformance corpus must equal what the generator
# emits (compared, never rewritten), and an independent verifier must
# reproduce its registries, digests and native authorization vectors.
GUARANTOR_CORPUS := protocol/tests/conformance/agent-guarantor-v1.json
GUARANTOR_SIGNATURE_VECTOR := protocol/pkg/agentguarantor/testdata/agent-guarantor-signature-vector.json

conformance:
	GOWORK=off go run ./protocol/cmd/agent-guarantor-fixtures -signature-vector $(GUARANTOR_SIGNATURE_VECTOR) | cmp - $(GUARANTOR_CORPUS)
	python3 -I protocol/tests/conformance/agent_guarantor_registry_verify.py < $(GUARANTOR_CORPUS)

# gateway/ must not import execution/; protocol/ imports neither; messenger/
# imports protocol/ only; provider/ imports protocol/ and execution/ only;
# nothing imports messenger/ or provider/.
boundary-lint:
	GOWORK=off scripts/check-boundaries.sh

# The closed PredictionMarket V1 release manifest must match its vectors, and
# the independent reproducers must rebuild the Service Actor manifest vector
# and the rail work frame vectors and refuse their negative cases. The
# token-rail Service Actor vectors must keep the digest of the tos fixture they
# copy (byte equality with the fixture itself needs a tos checkout:
# verify-service-actor-token-vector-copy.py --tos-repo DIR), and their
# reproducer must rebuild its negative corpus and refuse every case.
spec-check:
	GOWORK=off go run ./protocol/cmd/agenttransport-vectors | cmp - spec/test-vectors/agent-transport-v1.json
	python3 -I spec/scripts/reproduce-agent-transport-v1.py
	python3 -I spec/scripts/reproduce-messenger-relay-frame-v2.py
	GOWORK=off go run ./protocol/cmd/agenttransport-vectors -corpus credential | cmp - spec/test-vectors/agent-transport-credential-v1.json
	python3 -I spec/scripts/reproduce-agent-transport-credential-v1.py
	python3 spec/scripts/verify-prediction-market-compatibility.py
	python3 -I spec/scripts/reproduce-software-work-manifest-v1-service-actor.py
	python3 -I spec/scripts/reproduce-service-actor-rail-work-frames-v1.py
	python3 -I spec/scripts/verify-service-actor-token-vector-copy.py
	python3 -I spec/scripts/reproduce-service-actor-token-v1.py
	python3 -I spec/scripts/reproduce-service-actor-token-protocol-v1.py

# Red controls for the rail work frame checks: every mutant must be caught by
# its named test, and a mutant that does not apply or build is a script error.
# Opt-in; not part of verify (it builds the package once per mutant).
railwork-mutants:
	GOWORK=off python3 -I protocol/scripts/railwork-mutants.py

# Red controls for the execution resource guard's admission checks, under the
# same rules. Opt-in; not part of verify.
resourceguard-mutants:
	GOWORK=off python3 -I execution/scripts/resourceguard-mutants.py

# Red controls for the MCP buyer agent's security checks, under the same
# rules. Opt-in; not part of verify.
buyeragent-mutants:
	GOWORK=off python3 -I protocol/scripts/buyeragent-mutants.py

# Two-asset isolation controls write receipts outside the checkout.
token-assets-mutants:
	@test -n "$(TOKEN_ASSET_MUTANT_LOG_DIR)" || { echo "set TOKEN_ASSET_MUTANT_LOG_DIR outside the checkout"; exit 2; }
	GOWORK=off python3 -I protocol/scripts/token-assets-mutants.py --log-dir "$(TOKEN_ASSET_MUTANT_LOG_DIR)"

# Bounded native fuzzing of the strict PredictionMarket decoders; the regular
# suite runs the fixed seeds. The budget is an execution count, not a
# duration: a duration-bounded run can end with a spurious "context deadline
# exceeded" failure when the fuzz coordinator observes its deadline before the
# worker context derived from it is canceled. A count-bounded run stops on the
# count with no deadline involved. Keep one million cases for every target.
# Narrowing constructs and verifies signed credential prefixes per case: at
# about 1,700-1,900 cases/s on the four-worker CI runner it needs 9-10 minutes,
# unlike the malformed-input decoders. The per-process ceiling leaves twice
# that time; the workflow allows 25 minutes for all three runs and their builds.
FUZZ_EXECUTIONS ?= 1000000
FUZZ_TIMEOUT ?= 20m
fuzz:
	GOWORK=off go test ./protocol/pkg/predictionmarket -run '^$$' -timeout=$(FUZZ_TIMEOUT) -fuzz '^FuzzPredictionDecoders$$' -fuzztime=$(FUZZ_EXECUTIONS)x
	GOWORK=off go test ./protocol/pkg/agenttransport -run '^$$' -timeout=$(FUZZ_TIMEOUT) -fuzz '^FuzzDecodeCredential$$' -fuzztime=$(FUZZ_EXECUTIONS)x
	GOWORK=off go test ./protocol/pkg/agenttransport -run '^$$' -timeout=$(FUZZ_TIMEOUT) -fuzz '^FuzzNarrowing$$' -fuzztime=$(FUZZ_EXECUTIONS)x

# The executor service's privileged suite: needs passwordless sudo and the
# private containerd. Opt-in; not part of verify.
test-privileged:
	$(MAKE) -C execution test-privileged

# --- messenger/ -----------------------------------------------------------

# The ADNL gateway cannot run under the race detector (tosutils-go's TL
# serializer trips checkptr), so its ADNL and RLDP end-to-end tests skip in
# test-race and run here.
messenger-test-adnl:
	GOWORK=off go test -count=1 -run 'ADNL|RLDP' ./messenger/pkg/probe ./messenger/pkg/publicchannel ./messenger/cmd/tos-reachability

OPENMLS_DRIVER_MANIFEST := messenger/rust/openmls-driver/Cargo.toml

messenger-test-openmls:
	cargo fmt --manifest-path $(OPENMLS_DRIVER_MANIFEST) -- --check
	cargo test --locked --manifest-path $(OPENMLS_DRIVER_MANIFEST)
	cargo build --locked --manifest-path $(OPENMLS_DRIVER_MANIFEST)
	TOS_OPENMLS_DRIVER="$(CURDIR)/messenger/rust/openmls-driver/target/debug/tos-openmls-driver" GOWORK=off go test -count=1 -run OpenMLS ./messenger/pkg/group ./messenger/pkg/eventlog ./messenger/pkg/mlslab
	# The daemon's room tests take the driver through openMLSDriver and skip
	# without it; their names do not say OpenMLS, so they run here in full,
	# where a missing driver fails them.
	TOS_OPENMLS_DRIVER="$(CURDIR)/messenger/rust/openmls-driver/target/debug/tos-openmls-driver" TOS_OPENMLS_DRIVER_REQUIRED=1 GOWORK=off go test -count=1 ./messenger/pkg/daemon

# The room test settings (room_part_bytes, room_handshake_retention_seconds,
# room_authorization_seconds) exist only in a build with the roomtest tag; a
# production build refuses them. This builds and vets that variant and runs
# its tests, the multi-daemon room e2e among them, against the in-tree
# OpenMLS driver; without the driver they fail rather than skip.
messenger-test-roomtest:
	cargo build --locked --manifest-path $(OPENMLS_DRIVER_MANIFEST)
	GOWORK=off go vet -tags roomtest ./messenger/...
	GOWORK=off go build -tags roomtest ./messenger/...
	TOS_OPENMLS_DRIVER="$(CURDIR)/messenger/rust/openmls-driver/target/debug/tos-openmls-driver" GOWORK=off go test -race -tags roomtest -count=1 -run '^TestRoomTest' ./messenger/pkg/daemon

# The attachment scanner sandbox tests skip when bubblewrap, prlimit,
# systemd-run or a user systemd manager is missing. Here they must run: a
# skip fails. The host must allow unprivileged user namespaces for the
# scanner's staged bubblewrap (on Ubuntu with AppArmor:
# kernel.apparmor_restrict_unprivileged_userns=0).
MESSENGER_SANDBOX_TESTS := ^(TestOpenForAgentRequiresPinnedSandboxedScanner|TestScannerResourcesAreCopiedReadOnlyAndVerdictBound|TestScannerCgroupHardLimitsLive|TestScannerSandboxCannotReadUnboundHostFile)$$
messenger-sandbox:
	GOWORK=off scripts/check-messenger-sandbox.sh '$(MESSENGER_SANDBOX_TESTS)'

# Vectors are what a second implementation checks itself against, so a
# change to one has to be deliberate rather than incidental.
messenger-vectors:
	GOWORK=off go test ./messenger/internal/vectors -count=1
	git diff --exit-code messenger/internal/vectors/testdata

# A single-writer journal, a UDP probe, and a binary DHT value all have
# assumptions about word size and endianness that only another architecture
# can disprove.
MESSENGER_CROSS_TARGETS := linux/amd64 linux/arm64 linux/arm linux/riscv64 darwin/arm64
messenger-cross-build:
	GOWORK=off scripts/messenger-cross-build.sh $(MESSENGER_CROSS_TARGETS)

# Native fuzzing of every Fuzz target in these packages. The budget is an
# execution count per target, not a duration (see FUZZ_EXECUTIONS above). Two
# million executions is above what every target reached in the former
# repository's 60-second runs (at most 1.83 million). A target that stalls now
# runs into the CI job timeout and fails, where a duration budget let it pass
# after a handful of executions.
MESSENGER_FUZZ_PACKAGES ?= ./messenger/pkg/identity ./messenger/pkg/directory ./messenger/pkg/envelope \
	./messenger/pkg/probe ./messenger/pkg/fault ./messenger/pkg/attachments ./messenger/pkg/attachmentapi \
	./messenger/pkg/attachmentops ./messenger/pkg/relayframe \
	./messenger/pkg/eventlog
MESSENGER_FUZZ_EXECUTIONS ?= 2000000
messenger-fuzz:
	GOWORK=off scripts/messenger-fuzz.sh $(MESSENGER_FUZZ_EXECUTIONS) $(MESSENGER_FUZZ_PACKAGES)

# Check-removal controls use overlays; no mutated source is written into the checkout.
agenttransport-mutants:
	GOWORK=off python3 -I protocol/scripts/agenttransport-mutants.py

token-issuer-mutants:
	GOWORK=off python3 -I protocol/scripts/token-issuer-mutants.py

native-read-mutants:
	GOWORK=off python3 -I protocol/scripts/native-read-mutants.py

.PHONY: transport-wallet-mutants
transport-wallet-mutants:
	GOWORK=off python3 protocol/scripts/transport-wallet-mutants.py

# Reachability has a separate frozen corpus; the delegation corpus stays fixed.
.PHONY: reachability-vectors-check agenttransport-reachability-mutants
spec-check: reachability-vectors-check
reachability-vectors-check:
	GOWORK=off go run ./protocol/cmd/agenttransport-reachability-vectors | cmp - spec/test-vectors/agent-transport-reachability-v1.json
	python3 -I spec/scripts/reproduce-agent-transport-reachability-v1.py
	python3 -I protocol/scripts/test-reachability-reproducer.py

agenttransport-mutants: agenttransport-reachability-mutants
agenttransport-reachability-mutants:
	GOWORK=off python3 -I protocol/scripts/agenttransport-reachability-mutants.py

.PHONY: relay-v2-store-mutants
relay-v2-store-mutants:
	GOWORK=off python3 -I protocol/scripts/relay-v2-store-mutants.py

.PHONY: relay-v2-policy-vectors-check
spec-check: relay-v2-policy-vectors-check
relay-v2-policy-vectors-check:
	GOWORK=off go run ./protocol/cmd/relay-policy-vectors | cmp - spec/test-vectors/relay-mailbox-policy-v1.json
	python3 -I spec/scripts/reproduce-relay-mailbox-policy-v1.py

.PHONY: relay-v2-http-mutants
relay-v2-http-mutants:
	GOWORK=off python3 -I protocol/scripts/relay-v2-http-mutants.py

.PHONY: relay-v2-directory-vectors-check
spec-check: relay-v2-directory-vectors-check
relay-v2-directory-vectors-check:
	GOWORK=off go run ./protocol/cmd/relay-directory-vectors | cmp - spec/test-vectors/relay-directory-v2.json
	python3 -I spec/scripts/reproduce-relay-directory-v2.py

.PHONY: relay-v2-directory-mutants
relay-v2-directory-mutants:
	python3 -I protocol/scripts/relay-v2-directory-mutants.py

.PHONY: agentcarrier-mutants
agentcarrier-mutants:
	GOWORK=off python3 -I protocol/scripts/agentcarrier-mutants.py

.PHONY: agentcarrier-routing-mutants
agentcarrier-routing-mutants:
	GOWORK=off python3 -I protocol/scripts/agentcarrier-routing-mutants.py

.PHONY: v2-removal-mutants
v2-removal-mutants:
	GOWORK=off python3 -I protocol/scripts/v2-removal-mutants.py

# Overlay controls for custody-preserving V2 transport adoption and preflight.
.PHONY: cutover-tools-mutants
cutover-tools-mutants:
	GOWORK=off python3 -I protocol/scripts/cutover-tools-mutants.py
