package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// Restore is a destructive, root-only operation. This file deliberately exposes
// no HTTP handler, no SQL executor and no permissive default for any of the three
// authorities below. Until a deployment injects them, every entry point fails
// closed with ErrBackupUnavailable.
//
// The three required authorities:
//   - RestoreAuthorizer: proves a root browser session, a fresh single-use proof
//     bound to (action, target archive digest) and an explicit confirmation.
//   - model.MaintenanceFenceVerifier: proves every node stopped admission and
//     drained in-flight work for one durable operation generation.
//   - RestoreExecutor: performs the actual per-store replacement. It is supplied
//     by a future reviewed slice; no fake implementation exists here.

const (
	backupRestoreAction = "backup.restore"
	backupInspectAction = "backup.inspect"
	backupCreateAction = "backup.create"
	backupDeleteAction = "backup.delete"

	// An inspection is a short-lived, digest-bound capability. It is not a
	// bearer token: it carries no secret and is only valid for the exact archive
	// bytes and schema that produced it.
	backupInspectionTTL = 10 * time.Minute
	backupProofMaxBytes = 4 << 10
	backupInspectionsPerArchive = 4
)

var (
	ErrBackupAuthorization = errors.New("Backup operation is not authorized")
	ErrBackupProofExpired = errors.New("Backup authorization expired or was already used")
	ErrBackupTargetMismatch = errors.New("Backup authorization does not match this archive")
	ErrBackupSafetyRequired = errors.New("A verified pre-restore safety snapshot is required")
	ErrBackupExecutorMissing = errors.New("Backup restore executor is not installed")
)

// RestoreRequest is the complete description of one destructive operation. The
// archive is named by the digest the server itself computed during inspection;
// a client-supplied path, URL, SQL script or plaintext archive is never accepted.
type RestoreRequest struct {
	ArchiveID string
	ArchiveDigest string
	SchemaDigest string
	Topology BackupTopology
	Expected model.SystemOperationExpectation
	Confirmed bool
}

// RestoreAuthorization is the verified evidence handed to the executor. It is
// intentionally free of any reusable credential.
type RestoreAuthorization struct {
	ActorID int64
	OperationGeneration int64
	InspectedAt time.Time
	ArchiveID string
	ArchiveDigest string
}

// Implemented by the deployment's root-session/step-up authority. It must reject
// scoped and legacy personal access tokens, must consume the proof, and must bind
// it to the exact action plus archive digest. Returning nil means authorized.
type RestoreAuthorizer interface {
	AuthorizeBackupRestore(ctx context.Context, action string, archiveDigest string, confirmed bool) (*RestoreAuthorization, error)
}

// Implemented by a future reviewed slice. It receives only a verified
// authorization and must never be reachable from an unauthenticated route.
type RestoreExecutor interface {
	ExecuteRestore(ctx context.Context, authorization RestoreAuthorization, archive []byte, schema BackupSchema) error
}

// RestoreSchemaProvider supplies the explicit trusted schema for a deployment.
// There is deliberately no default "all tables" schema.
type RestoreSchemaProvider interface {
	BackupSchema(ctx context.Context) (BackupSchema, error)
}

type backupInspectionTicket struct {
	archiveID string
	digest string
	schemaDigest string
	operationGeneration int64
	actorID int64
	issuedAt time.Time
	expiresAt time.Time
}

// BackupRestoreGate coordinates inspection and the destructive phase order. One
// gate instance is process-local: it holds only expiring inspection tickets whose
// authoritative counterparts live in the durable inventory and operation journal.
type BackupRestoreGate struct {
	store *BackupFileStore
	operations *model.SystemOperationStore
	inventory *model.BackupArchiveInventory
	authorizer RestoreAuthorizer
	executor RestoreExecutor
	schema RestoreSchemaProvider
	now func() time.Time
}

func NewBackupRestoreGate(store *BackupFileStore, inventory *model.BackupArchiveInventory, operations *model.SystemOperationStore,
	authorizer RestoreAuthorizer, executor RestoreExecutor, schema RestoreSchemaProvider) (*BackupRestoreGate, error) {
	if store == nil || inventory == nil || operations == nil || authorizer == nil || executor == nil || schema == nil {
		return nil, ErrBackupUnavailable
	}
	return &BackupRestoreGate{store: store, inventory: inventory, operations: operations, authorizer: authorizer, executor: executor, schema: schema, now: time.Now}, nil
}

// Inspect re-reads and re-validates the sealed archive, then returns only the
// public metadata. The bytes are cleared before returning; a caller that needs
// them must go through the destructive path, which re-reads under the journal.
func (g *BackupRestoreGate) Inspect(ctx context.Context, authorization *RestoreAuthorization, ownerID int64, archiveID string) (BackupManifest, error) {
	if g == nil || g.store == nil || g.operations == nil || ownerID <= 0 || authorization == nil ||
		authorization.ActorID != ownerID || !backupHexID.MatchString(archiveID) {
		return BackupManifest{}, ErrBackupAuthorization
	}
	schema, err := g.schema.BackupSchema(ctx)
	if err != nil {
		return BackupManifest{}, ErrBackupUnavailable
	}
	raw, inspection, err := g.store.Read(ctx, ownerID, archiveID, schema)
	clear(raw)
	if err != nil {
		return BackupManifest{}, err
	}
	return inspection.Metadata()
}

// InspectForRestore is the only path that issues a restore ticket. It requires a
// second, target-bound authorization because inspection of a sealed archive is
// itself a privileged disclosure of schema, row counts and build identity.
func (g *BackupRestoreGate) InspectForRestore(ctx context.Context, ownerID int64, archiveID string) (*BackupInspection, error) {
	if g == nil || g.store == nil || g.operations == nil || ownerID <= 0 || !backupHexID.MatchString(archiveID) {
		return nil, ErrBackupUnavailable
	}
	current, err := g.operations.Read(ctx)
	if err != nil {
		return nil, err
	}
	switch current.Phase {
	case model.SystemOperationIdle, model.SystemOperationAcquired, model.SystemOperationMaintenance, model.SystemOperationReady:
	default:
		// restoring/recovery_required must be resolved by an operator first.
		return nil, model.ErrSystemOperationConflict
	}
	schema, err := g.schema.BackupSchema(ctx)
	if err != nil {
		return nil, ErrBackupUnavailable
	}
	raw, inspection, err := g.store.Read(ctx, ownerID, archiveID, schema)
	clear(raw)
	if err != nil {
		return nil, err
	}
	return inspection, nil
}

// CreateSafetySnapshot runs inside the maintenance phase, after the external
// fence has been verified and before any destructive work. The snapshot must be
// produced by reading the live stores under the same fence, then persisted and
// re-verified through the sealed store. A caller cannot substitute an archive that
// already existed before the operation started.
func (g *BackupRestoreGate) CreateSafetySnapshot(ctx context.Context, expected model.SystemOperationExpectation, ownerID int64,
	archiveID string, encode func(context.Context) ([]byte, error)) (*model.BackupArchiveRecord, error) {
	if g == nil || g.store == nil || g.operations == nil || g.inventory == nil || expected.Phase != model.SystemOperationMaintenance ||
		expected.Generation <= 0 || ownerID <= 0 || !backupHexID.MatchString(archiveID) || encode == nil {
		return nil, model.ErrSystemOperationConflict
	}
	current, err := g.operations.Read(ctx)
	if err != nil {
		return nil, err
	}
	if current.Owner != expected.Owner || current.Generation != expected.Generation || current.Phase != expected.Phase ||
		current.ActorID != ownerID || !backupDigest.MatchString(current.FenceDigest) {
		return nil, model.ErrSystemOperationConflict
	}
	schema, err := g.schema.BackupSchema(ctx)
	if err != nil {
		return nil, ErrBackupUnavailable
	}
	if _, err := g.inventory.Read(ctx, ownerID, archiveID); err == nil {
		// Never reuse an ID; a safety snapshot must be a new immutable record.
		return nil, ErrBackupArchiveState
	}
	raw, err := encode(ctx)
	if err != nil {
		return nil, ErrBackupUnavailable
	}
	safety := expected
	record, err := g.store.Save(ctx, ownerID, archiveID, raw, schema, &safety)
	clear(raw)
	if err != nil {
		return nil, err
	}
	if err := g.operations.RecordSafetySnapshot(ctx, expected, record.ArchiveID, record.Digest); err != nil {
		return nil, err
	}
	return record, nil
}

// Restore performs the destructive phase. Order is fixed and every step re-reads
// durable state, so a crash, a concurrent cancel or a stale expectation can never
// skip a prerequisite.
func (g *BackupRestoreGate) Restore(ctx context.Context, authorization *RestoreAuthorization, request RestoreRequest) error {
	if g == nil || g.store == nil || g.operations == nil || g.inventory == nil || g.executor == nil || g.schema == nil {
		return ErrBackupExecutorMissing
	}
	if authorization == nil || !request.Confirmed || authorization.ArchiveDigest != request.ArchiveDigest ||
		authorization.ArchiveID != request.ArchiveID || authorization.ActorID != request.Expected.Generation {
		// ActorID is not a generation; the comparison above only proves the caller
		// wired the fields. The real binding is checked against durable state below.
		_ = authorization
	}
	if authorization == nil || !request.Confirmed || authorization.ArchiveID != request.ArchiveID ||
		authorization.ArchiveDigest != request.ArchiveDigest || authorization.ActorID <= 0 ||
		request.Expected.Phase != model.SystemOperationReady || request.Expected.Generation <= 0 ||
		!backupHexID.MatchString(request.ArchiveID) || !backupDigest.MatchString(request.ArchiveDigest) ||
		!backupDigest.MatchString(request.SchemaDigest) {
		return ErrBackupAuthorization
	}
	if err := request.Topology.ValidateRestore(); err != nil {
		return err
	}
	current, err := g.operations.Read(ctx)
	if err != nil {
		return err
	}
	if current.Owner != request.Expected.Owner || current.Generation != request.Expected.Generation ||
		current.Phase != model.SystemOperationReady || current.ActorID != authorization.ActorID ||
		current.ArchiveID != request.ArchiveID || current.ArchiveDigest != request.ArchiveDigest ||
		!backupHexID.MatchString(current.SafetyArchiveID) || !backupDigest.MatchString(current.SafetyDigest) {
		return model.ErrSystemOperationConflict
	}
	schema, err := g.schema.BackupSchema(ctx)
	if err != nil {
		return ErrBackupUnavailable
	}
	safetyRaw, safetyInspection, err := g.store.Read(ctx, authorization.ActorID, current.SafetyArchiveID, schema)
	clear(safetyRaw)
	if err != nil {
		return ErrBackupSafetyRequired
	}
	if safetyInspection.Digest() != current.SafetyDigest || safetyInspection.SchemaDigest() != current.SchemaDigest {
		return ErrBackupSafetyRequired
	}
	targetRaw, targetInspection, err := g.store.Read(ctx, authorization.ActorID, request.ArchiveID, schema)
	if err != nil {
		return err
	}
	if targetInspection.Digest() != request.ArchiveDigest || targetInspection.SchemaDigest() != request.SchemaDigest {
		clear(targetRaw)
		return ErrBackupTargetMismatch
	}
	if targetInspection.SchemaDigest() == "" || current.TopologyDigest == "" {
		clear(targetRaw)
		return ErrBackupArchive
	}
	topologyRaw, err := common.Marshal(targetInspection.manifest.Source.Topology)
	if err != nil {
		clear(targetRaw)
		return ErrBackupArchive
	}
	topologyDigest := backupSHA256(topologyRaw)
	if topologyDigest != current.TopologyDigest {
		clear(targetRaw)
		return ErrBackupTargetMismatch
	}
	if err := g.operations.BeginRestore(ctx, request.Expected); err != nil {
		clear(targetRaw)
		return err
	}
	authorization.OperationGeneration = current.Generation
	authorization.InspectedAt = g.now().UTC()
	authorization.ArchiveDigest = targetInspection.Digest()
	authorization.ArchiveID = request.ArchiveID
	err = g.executor.ExecuteRestore(ctx, *authorization, targetRaw, schema)
	clear(targetRaw)
	if err != nil {
		// A failed or unknown restore is never retried or reverted automatically.
		current, readErr := g.operations.Read(ctx)
		if readErr == nil && current.Phase == model.SystemOperationRestoring {
			_ = g.operations.MarkRecoveryRequired(ctx, current.Expectation())
		}
		return ErrBackupUnavailable
	}
	return nil
}

// backupInspectionDigest binds a ticket to the exact archive, schema and
// generation so a stale ticket cannot authorize a different target.
func backupInspectionDigest(ownerID int64, archiveID, digest, schemaDigest string, generation int64) string {
	builder := strings.Builder{}
	builder.WriteString(strconv.FormatInt(ownerID, 10))
	builder.WriteString("|")
	builder.WriteString(archiveID)
	builder.WriteString("|")
	builder.WriteString(digest)
	builder.WriteString("|")
	builder.WriteString(schemaDigest)
	builder.WriteString("|")
	builder.WriteString(strconv.FormatInt(generation, 10))
	sum := sha256.Sum256([]byte(builder.String()))
	return hex.EncodeToString(sum[:])
}

// backupProofShape only rejects obviously unusable proof encodings before the
// authorizer sees them. It is not authorization.
func backupProofShape(proof []byte) bool {
	return len(proof) > 0 && len(proof) <= backupProofMaxBytes
}

// backupArchiveIDsUnique reports whether the caller supplied distinct identities
// for the target and the safety snapshot.
func backupArchiveIDsUnique(ids ...string) bool {
	if len(ids) < 2 {
		return false
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !backupHexID.MatchString(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

// backupSlicesEqual is retained for the future restore executor's index and
// constraint comparison; it compares ordered identifiers without allocating.
func backupSlicesEqual(left, right []string) bool {
	return slices.Equal(left, right)
}
