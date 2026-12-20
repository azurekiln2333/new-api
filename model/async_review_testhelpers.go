package model

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// WriteLogRequestForTest persists one complete request capture (detail row,
// replayed usage-log link, session-bound raw manifest) through the same R10
// path a real request uses. It exists only for cross-package end-to-end tests in
// which the internal model helpers are not reachable; the saved snapshot is the
// one a live capture would leave behind.
func WriteLogRequestForTest(ctx context.Context, snapshot *common.RequestContentSnapshot, userID, tokenID int) error {
	if snapshot == nil || snapshot.Raw == nil {
		return fmt.Errorf("request snapshot is required")
	}
	raw := snapshot.Raw
	if raw.Container == "" {
		if scan, err := common.GetRequestMessageScan(nil, snapshot.Payload); err == nil {
			raw.Container, raw.Kind = scan.Container, uint8(scan.ContainerKind)
			for _, segment := range scan.Segments {
				raw.Segments = append(raw.Segments, common.RequestContentSegment{
					Index: segment.Index, Start: segment.Start, End: segment.End, Role: segment.Role,
					RawSHA256: hex.EncodeToString(segment.RawSHA256[:]), CanonSHA256: hex.EncodeToString(segment.CanonSHA256[:]), Canonical: segment.Canonical,
				})
			}
		}
	}
	raw.UserID, raw.TokenID = userID, tokenID
	err := WithLogRequestDetail(ctx, snapshot, func(logDB *gorm.DB, detailErr error) error {
		if detailErr != nil {
			return detailErr
		}
		linkID, _ := logDB.Statement.Context.Value(requestContentLinkKey{}).(string)
		other := NewLogOther()
		other.SetAdmin("request_content", requestContentLogLink{
			RequestContentMetadata: common.RequestContentMetadata{Ref: raw.Ref, Status: snapshot.Status}, LinkID: linkID,
		})
		return logDB.Create(&Log{UserId: userID, TokenId: tokenID, RequestId: raw.RequestID, CreatedAt: raw.CreatedAt,
			Type: LogTypeConsume, Other: other.JSONString()}).Error
	})
	if err != nil {
		return err
	}
	return storeRequestRaw(ctx, raw, bytes.NewReader(snapshot.Payload))
}

// LoadRequestContentManifestForTest returns the stored raw manifest of one ref
// so a cross-package test can read the session/turn identity R10 assigned.
func LoadRequestContentManifestForTest(ctx context.Context, ref string) (*LogRequestManifest, error) {
	return loadRequestContentManifest(requestContentStore(LOG_DB, ctx), ref)
}
