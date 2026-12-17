package service

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/QuantumNous/new-api/model"
)

// ---------------------------------------------------------------------------
// Key management
// ---------------------------------------------------------------------------

// opsBackupKEK decodes the installation key-encryption key OPS_BACKUP_KEK,
// which is never written into an archive. It must be 32 bytes in base64 or hex.
func opsBackupKEK() ([]byte, error) {
	raw := strings.TrimSpace(os.Getenv(opsBackupKEKEnv))
	if raw == "" {
		return nil, ErrOpsBackupKeyNotFound
	}
	if decoded, err := base64.StdEncoding.DecodeString(raw); err == nil && len(decoded) == 32 {
		return decoded, nil
	}
	if decoded, err := hex.DecodeString(raw); err == nil && len(decoded) == 32 {
		return decoded, nil
	}
	return nil, ErrOpsBackupKeyInvalid
}

// OpsBackupKeyConfigured reports whether an archive key material is available
// on this server: the KEK for key-file archives or a backup password for
// password-protected archives. It never reveals key material.
func OpsBackupKeyConfigured() bool {
	if _, err := opsBackupKEK(); err == nil {
		return true
	}
	return strings.TrimSpace(os.Getenv(opsBackupPasswordEnv)) != ""
}

// OpsBackupPassword returns the configured backup password. Self-created
// archives are password protected when it is set and KEK protected otherwise.
func OpsBackupPassword() string {
	return strings.TrimSpace(os.Getenv(opsBackupPasswordEnv))
}

type opsBackupEnvelope struct {
	KeyID           [16]byte
	WrapNonce       [12]byte
	PasswordWrapped []byte
	Password        bool
	StreamNonce     [12]byte
}

func opsBackupWrapAAD(id string, keyID [16]byte, purpose string) []byte {
	return []byte("new-api-ops-backup-key-v2:" + purpose + ":" + id + ":" + hex.EncodeToString(keyID[:]))
}

func opsBackupArchiveAAD(id string, keyID [16]byte) []byte {
	return []byte("new-api-ops-backup-archive-v2:" + id + ":" + hex.EncodeToString(keyID[:]))
}

func opsBackupPasswordKey(password string, keyID [16]byte, nonce [12]byte) ([]byte, error) {
	info := "new-api-ops-backup-password-v2:" + hex.EncodeToString(keyID[:]) + ":" + hex.EncodeToString(nonce[:])
	derived, err := hkdf.Key(sha256.New, []byte(password), nil, info, 32)
	if err != nil {
		return nil, err
	}
	return derived, nil
}

func opsBackupKeyFilePath(id string) (string, error) {
	archivePath, err := model.OpsBackupArchivePath(id)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(archivePath), "keys", id+".key"), nil
}

func opsBackupWriteKeyFile(id string, wrapped []byte) error {
	keyPath, err := opsBackupKeyFilePath(id)
	if err != nil {
		return err
	}
	dir := filepath.Dir(keyPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".key-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.WriteString(base64.StdEncoding.EncodeToString(wrapped) + "\n"); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, keyPath)
}

func opsBackupKeyFileRead(id string) ([]byte, error) {
	keyPath, err := opsBackupKeyFilePath(id)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(keyPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(decoded) == 0 {
		return nil, ErrOpsBackupKeyInvalid
	}
	return decoded, nil
}

// OpsBackupDeleteKeyFile removes the wrapped key of a deleted archive.
func OpsBackupDeleteKeyFile(id string) error {
	keyPath, err := opsBackupKeyFilePath(id)
	if err != nil {
		return err
	}
	if err := os.Remove(keyPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// opsBackupPasswordWrap seals dataKey under a key derived from password. The
// archive id, key id and purpose are authenticated so a wrapped key cannot
// move to a different archive or header.
func opsBackupPasswordWrap(password, id string, keyID [16]byte, nonce [12]byte, dataKey []byte) ([]byte, error) {
	derived, err := opsBackupPasswordKey(password, keyID, nonce)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(derived)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return aead.Seal(nil, nonce[:], dataKey, opsBackupWrapAAD(id, keyID, "p")), nil
}

// OpsBackupPrepareKey creates a random data key and its header for a new
// archive. With a password the data key is wrapped by the password inside the
// header; without it the data key is wrapped by the server KEK in the key
// file. Both use a fresh random key, nonces and key id per archive.
// OpsBackupDiscardKey removes the key material of an archive that failed to
// create.
func OpsBackupDiscardKey(id string) {
	_ = OpsBackupDeleteKeyFile(id)
}

func OpsBackupPrepareKey(id, password string) (dataKey []byte, header []byte, err error) {
	env := opsBackupEnvelope{PasswordWrapped: make([]byte, opsBackupKeyWrapSize)}
	dataKey = make([]byte, 32)
	if _, err := rand.Read(dataKey); err != nil {
		return nil, nil, err
	}
	if _, err := rand.Read(env.KeyID[:]); err != nil {
		return nil, nil, err
	}
	if _, err := rand.Read(env.WrapNonce[:]); err != nil {
		return nil, nil, err
	}
	if _, err := rand.Read(env.StreamNonce[:]); err != nil {
		return nil, nil, err
	}
	if password != "" {
		wrapped, err := opsBackupPasswordWrap(password, id, env.KeyID, env.WrapNonce, dataKey)
		if err != nil {
			return nil, nil, err
		}
		env.PasswordWrapped = wrapped
		env.Password = true
	} else {
		kek, err := opsBackupKEK()
		if err != nil {
			return nil, nil, err
		}
		kekBlock, err := aes.NewCipher(kek)
		if err != nil {
			return nil, nil, err
		}
		kekAEAD, err := cipher.NewGCM(kekBlock)
		if err != nil {
			return nil, nil, err
		}
		// The KEK wrap authenticates the key id, the wrap nonce and the archive
		// id: a wrapped key file cannot be moved to another archive record.
		kekWrapped := kekAEAD.Seal(nil, env.WrapNonce[:], dataKey, opsBackupWrapAAD(id, env.KeyID, "k"))
		if err := opsBackupWriteKeyFile(id, kekWrapped); err != nil {
			return nil, nil, err
		}
	}
	return dataKey, env.header(), nil
}

func (e *opsBackupEnvelope) header() []byte {
	out := make([]byte, 0, opsBackupHeaderSize)
	out = append(out, opsBackupEnvelopeMagic...)
	out = append(out, opsBackupEnvelopeVersion)
	out = append(out, e.KeyID[:]...)
	out = append(out, e.WrapNonce[:]...)
	if e.Password {
		out = append(out, 1)
	} else {
		out = append(out, 0)
	}
	out = append(out, e.PasswordWrapped...)
	out = append(out, e.StreamNonce[:]...)
	if len(out) != opsBackupHeaderSize {
		panic("ops backup header size mismatch")
	}
	return out
}

func opsBackupParseHeader(head []byte) (*opsBackupEnvelope, error) {
	if len(head) < opsBackupHeaderSize {
		return nil, ErrOpsBackupArchiveInvalid
	}
	if !bytes.Equal(head[:len(opsBackupEnvelopeMagic)], []byte(opsBackupEnvelopeMagic)) {
		if head[0] == 0x1f && head[1] == 0x8b {
			return nil, ErrOpsBackupArchiveVersion
		}
		return nil, ErrOpsBackupArchiveCorrupt
	}
	pos := len(opsBackupEnvelopeMagic)
	if head[pos] != opsBackupEnvelopeVersion {
		return nil, ErrOpsBackupArchiveVersion
	}
	pos++
	env := &opsBackupEnvelope{}
	copy(env.KeyID[:], head[pos:pos+16])
	pos += 16
	copy(env.WrapNonce[:], head[pos:pos+12])
	pos += 12
	switch head[pos] {
	case 0:
	case 1:
		env.Password = true
	default:
		return nil, ErrOpsBackupArchiveCorrupt
	}
	pos++
	env.PasswordWrapped = append([]byte(nil), head[pos:pos+opsBackupKeyWrapSize]...)
	pos += opsBackupKeyWrapSize
	copy(env.StreamNonce[:], head[pos:pos+12])
	return env, nil
}

// opsBackupUnwrapPasswordKey authenticates the password wrap in the header.
func opsBackupUnwrapPasswordKey(id string, env *opsBackupEnvelope, password string) ([]byte, bool) {
	if !env.Password || password == "" {
		return nil, false
	}
	derived, err := opsBackupPasswordKey(password, env.KeyID, env.WrapNonce)
	if err != nil {
		return nil, false
	}
	block, err := aes.NewCipher(derived)
	if err != nil {
		return nil, false
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, false
	}
	plain, err := aead.Open(nil, env.WrapNonce[:], env.PasswordWrapped, opsBackupWrapAAD(id, env.KeyID, "p"))
	if err != nil || len(plain) != 32 {
		return nil, false
	}
	return plain, true
}

// OpsBackupKeyState describes whether an archive can be decrypted on this
// server with the supplied password: "ready" or a fixed reason code. It is
// used by the read-only precheck before any database resource is closed.
func OpsBackupKeyState(id string, head []byte, password string) (dataKey []byte, env *opsBackupEnvelope, state string, err error) {
	env, err = opsBackupParseHeader(head)
	if err != nil {
		if errors.Is(err, ErrOpsBackupArchiveVersion) {
			return nil, nil, "unsupported_version", err
		}
		return nil, nil, "corrupt", err
	}
	if env.Password {
		if password == "" {
			return nil, nil, "password_required", ErrOpsBackupPasswordRequired
		}
		if key, ok := opsBackupUnwrapPasswordKey(id, env, password); ok {
			return key, env, "ready", nil
		}
		return nil, nil, "password_wrong", ErrOpsBackupPasswordRequired
	}
	kek, kekErr := opsBackupKEK()
	if kekErr != nil {
		return nil, nil, "key_not_configured", ErrOpsBackupKeyNotFound
	}
	wrapped, readErr := opsBackupKeyFileRead(id)
	if readErr != nil {
		return nil, nil, "key_file_invalid", ErrOpsBackupKeyInvalid
	}
	if len(wrapped) == 0 {
		return nil, nil, "key_file_missing", ErrOpsBackupKeyMissing
	}
	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, nil, "key_invalid", ErrOpsBackupKeyInvalid
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, "key_invalid", ErrOpsBackupKeyInvalid
	}
	plain, err := aead.Open(nil, env.WrapNonce[:], wrapped, opsBackupWrapAAD(id, env.KeyID, "k"))
	if err != nil || len(plain) != 32 {
		return nil, nil, "key_mismatch", ErrOpsBackupKeyInvalid
	}
	return plain, env, "ready", nil
}

func opsBackupArchiveAEAD(dataKey []byte) (cipher.AEAD, error) {
	if len(dataKey) != 32 {
		return nil, ErrOpsBackupKeyInvalid
	}
	block, err := aes.NewCipher(dataKey)
	if err != nil {
		return nil, ErrOpsBackupKeyInvalid
	}
	return cipher.NewGCM(block)
}

// opsBackupSealWriter streams plaintext into AES-GCM chunks on w. It never
// holds more than one chunk of plaintext in memory, so archive size does not
// affect memory use.
type opsBackupSealWriter struct {
	w       io.Writer
	aead    cipher.AEAD
	nonce   []byte
	aadPref []byte
	seq     int64
	plain   []byte
	closed  bool
}

func newOpsBackupSealWriter(w io.Writer, id string, env *opsBackupEnvelope, aead cipher.AEAD) *opsBackupSealWriter {
	return &opsBackupSealWriter{w: w, aead: aead, nonce: env.StreamNonce[:], aadPref: opsBackupArchiveAAD(id, env.KeyID), plain: make([]byte, 0, opsBackupStreamChunk)}
}

func (s *opsBackupSealWriter) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		space := opsBackupStreamChunk - len(s.plain)
		n := min(space, len(p))
		s.plain = append(s.plain, p[:n]...)
		p = p[n:]
		written += n
		if len(s.plain) == opsBackupStreamChunk {
			if err := s.writeChunk(0); err != nil {
				return written, err
			}
		}
	}
	return written, nil
}

// opsBackupChunkAAD binds a chunk to the archive identity, the final-chunk
// flag and its position so chunks cannot be reordered or moved to another
// archive.
func opsBackupChunkAAD(archiveAAD []byte, final byte, seq int64) []byte {
	aad := make([]byte, 0, len(archiveAAD)+1+8)
	aad = append(aad, archiveAAD...)
	aad = append(aad, final)
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(seq))
	return append(aad, counter[:]...)
}

func (s *opsBackupSealWriter) writeChunk(final byte) error {
	plaintext := s.plain
	var length [4]byte
	if final == 1 {
		plaintext = nil
	} else {
		binary.BigEndian.PutUint32(length[:], uint32(len(plaintext)+16))
	}
	sealed := s.aead.Seal(nil, s.nonce, plaintext, opsBackupChunkAAD(s.aadPref, final, s.seq))
	s.seq++
	s.plain = s.plain[:0]
	if _, err := s.w.Write(length[:]); err != nil {
		return err
	}
	_, err := s.w.Write(sealed)
	return err
}

// Close writes the final authenticated chunk. A seal failure aborts the
// archive before the container is renamed into place.
func (s *opsBackupSealWriter) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	if len(s.plain) > 0 {
		if err := s.writeChunk(0); err != nil {
			return err
		}
	}
	return s.writeChunk(1)
}

// opsBackupOpenReader authenticates and decrypts the chunk stream. A tampered
// chunk, a reordered chunk, a truncated file or trailing data fails with
// ErrOpsBackupArchiveCorrupt.
type opsBackupOpenReader struct {
	r     io.Reader
	aead  cipher.AEAD
	nonce []byte
	aad   []byte
	seq   int64
	buf   []byte
	eof   bool
}

func newOpsBackupOpenReader(r io.Reader, id string, env *opsBackupEnvelope, aead cipher.AEAD) *opsBackupOpenReader {
	return &opsBackupOpenReader{r: r, aead: aead, nonce: env.StreamNonce[:], aad: opsBackupArchiveAAD(id, env.KeyID)}
}

func (o *opsBackupOpenReader) Read(p []byte) (int, error) {
	for len(o.buf) == 0 {
		if o.eof {
			return 0, io.EOF
		}
		var length [4]byte
		if _, err := io.ReadFull(o.r, length[:]); err != nil {
			return 0, ErrOpsBackupArchiveCorrupt
		}
		size := binary.BigEndian.Uint32(length[:])
		if size == 0 {
			var tag [16]byte
			if _, err := io.ReadFull(o.r, tag[:]); err != nil {
				return 0, ErrOpsBackupArchiveCorrupt
			}
			if _, err := o.aead.Open(nil, o.nonce, tag[:], opsBackupChunkAAD(o.aad, 1, o.seq)); err != nil {
				return 0, ErrOpsBackupArchiveCorrupt
			}
			o.seq++
			var extra [1]byte
			if n, _ := o.r.Read(extra[:]); n != 0 {
				return 0, ErrOpsBackupArchiveCorrupt
			}
			o.eof = true
			return 0, io.EOF
		}
		if size < 16 || size > opsBackupStreamChunk+16 {
			return 0, ErrOpsBackupArchiveCorrupt
		}
		chunk := make([]byte, size)
		if _, err := io.ReadFull(o.r, chunk); err != nil {
			return 0, ErrOpsBackupArchiveCorrupt
		}
		plain, err := o.aead.Open(chunk[:0], o.nonce, chunk, opsBackupChunkAAD(o.aad, 0, o.seq))
		if err != nil {
			return 0, ErrOpsBackupArchiveCorrupt
		}
		o.seq++
		o.buf = plain
	}
	n := copy(p, o.buf)
	o.buf = o.buf[n:]
	return n, nil
}

// ---------------------------------------------------------------------------
// Per-value encryption
// ---------------------------------------------------------------------------

// Reversible credential columns are encrypted one value at a time with the
// archive data key, so a restored backup carries its working credentials
// (channel keys, API tokens, 2FA secrets, ...) without ever writing them in
// clear text.
//
// Envelope: "enc:v2:" | nonce 12 | AES-256-GCM ciphertext+tag, base64 raw URL.
// The additional data binds the archive id, the key id, the table and the
// column: a ciphertext copied into another column, table or archive is
// rejected rather than restored.

// opsBackupKeyWrapSize is the wrapped data key length: 32 bytes of key plus the
// 16-byte GCM tag.
const opsBackupKeyWrapSize = 32 + 16

const opsBackupEncryptedPrefix = "enc:v2:"

func opsBackupValueAAD(archiveAAD []byte, table, column string) []byte {
	out := make([]byte, 0, len(archiveAAD)+len(table)+len(column)+2)
	out = append(out, archiveAAD...)
	out = append(out, 0)
	out = append(out, table...)
	out = append(out, 0)
	out = append(out, column...)
	return out
}

func opsBackupEncryptValue(aead cipher.AEAD, archiveAAD []byte, table, column, plaintext string) (string, error) {
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	sealed := aead.Seal(nil, nonce[:], []byte(plaintext), opsBackupValueAAD(archiveAAD, table, column))
	out := make([]byte, 0, len(opsBackupEncryptedPrefix)+12+len(sealed))
	out = append(out, opsBackupEncryptedPrefix...)
	out = append(out, nonce[:]...)
	out = append(out, sealed...)
	return base64.RawURLEncoding.EncodeToString(out), nil
}

func opsBackupDecryptValue(aead cipher.AEAD, archiveAAD []byte, table, column, stored string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(stored)
	if err != nil || len(raw) < len(opsBackupEncryptedPrefix)+12+16 {
		return "", ErrOpsBackupArchiveCorrupt
	}
	body := string(raw[:len(opsBackupEncryptedPrefix)])
	if body != opsBackupEncryptedPrefix {
		return "", ErrOpsBackupArchiveCorrupt
	}
	rest := raw[len(opsBackupEncryptedPrefix):]
	nonce := rest[:12]
	plain, err := aead.Open(nil, nonce, rest[12:], opsBackupValueAAD(archiveAAD, table, column))
	if err != nil {
		return "", ErrOpsBackupArchiveCorrupt
	}
	return string(plain), nil
}

// ---------------------------------------------------------------------------
// Snapshot handle plumbing
// ---------------------------------------------------------------------------

// queryTableRows streams every row of one table from the snapshot connection.
// The SQL runs inside the snapshot's read view; rows are ordered by primary
// key when the model declares one so exports are deterministic.
func (s *opsBackupSnapshot) queryTableRows(ctx context.Context, info *opsBackupModelInfo) (*sql.Rows, error) {
	query := "SELECT * FROM " + quoteBackupIdent(s.dbType, info.Table)
	if len(info.PrimaryKey) > 0 {
		order := make([]string, 0, len(info.PrimaryKey))
		for _, column := range info.PrimaryKey {
			order = append(order, quoteBackupIdent(s.dbType, column)+" ASC")
		}
		query += " ORDER BY " + strings.Join(order, ", ")
	}
	if s.tx != nil {
		return s.tx.QueryContext(ctx, query)
	}
	return s.sqlDB.QueryContext(ctx, query)
}
