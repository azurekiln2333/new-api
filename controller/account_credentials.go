package controller

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func accountCredentialSource(c *gin.Context) (string, url.Values, bool) {
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	sources := query["source"]
	if err != nil || len(sources) != 1 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid credential file"))
		return "", nil, false
	}
	source := sources[0]
	if source == "platform2api-snapshot" {
		common.ApiErrorStatus(c, http.StatusNotImplemented, common.NewMessage("Account import source is not implemented"))
		return "", nil, false
	}
	if !slices.Contains([]string{"native-account-json", "cliproxy-auth-files", "cnb2api-panel", "codearts2api", "codebuddy2api", "zcode2api", service.AccountGatewayCheckinSource}, source) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid credential file"))
		return "", nil, false
	}
	return source, query, true
}

// Credential archives stay in bounded memory; no upload is written to disk.
func ImportAccountCredentials(c *gin.Context) {
	if !accountSession(c) {
		return
	}
	source, _, ok := accountCredentialSource(c)
	if !ok {
		return
	}
	if c.Request.ContentLength > 32<<20 {
		common.ApiErrorStatus(c, http.StatusRequestEntityTooLarge, common.NewMessage("Invalid credential file"))
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32<<20)
	reader, err := c.Request.MultipartReader()
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid credential file"))
		return
	}
	files := make([]service.AccountCredentialFile, 0)
	defer func() {
		for _, file := range files {
			clear(file.Data)
		}
	}()
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		var limit *http.MaxBytesError
		if errors.As(err, &limit) || len(files) >= 100 {
			common.ApiErrorStatus(c, http.StatusRequestEntityTooLarge, common.NewMessage("Invalid credential file"))
			return
		}
		if err != nil {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid credential file"))
			return
		}
		_, parameters, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		name := parameters["filename"]
		if err != nil || part.FormName() != "files" || name == "" || strings.ContainsAny(name, "/\\:"+string(rune(0))) {
			_ = part.Close()
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid credential file"))
			return
		}
		maxSize := int64(1 << 20)
		if strings.HasSuffix(name, ".zip") {
			maxSize = 16 << 20
		}
		data, readErr := io.ReadAll(io.LimitReader(part, maxSize+1))
		closeErr := part.Close()
		if int64(len(data)) > maxSize || errors.As(readErr, &limit) || errors.As(closeErr, &limit) {
			clear(data)
			common.ApiErrorStatus(c, http.StatusRequestEntityTooLarge, common.NewMessage("Invalid credential file"))
			return
		}
		if readErr != nil || closeErr != nil || len(data) == 0 {
			clear(data)
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid credential file"))
			return
		}
		files = append(files, service.AccountCredentialFile{Name: name, Data: data})
	}
	// Multipart EOF ends the final boundary, not the complete request. Count any
	// epilogue against the same bound before import can create an account.
	if _, err := io.Copy(io.Discard, c.Request.Body); err != nil {
		status := http.StatusBadRequest
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			status = http.StatusRequestEntityTooLarge
		}
		common.ApiErrorStatus(c, status, common.NewMessage("Invalid credential file"))
		return
	}
	// Authorize the source and upload count durably before the service can write.
	err = model.RecordAuditLogDurable(c, model.AuditLog{
		EventId: common.NewRequestId(), UserId: c.GetInt("id"), Username: c.GetString("username"), ActorRole: c.GetInt("role"),
		Category: model.AuditCategorySecurity, Action: "account.import_credentials.authorization", AuthMethod: "session", Status: http.StatusOK, Success: true,
		Content: "Upstream account credential import authorized", Other: model.AuditOther{Op: &model.AuditOperation{
			Action: "account.import_credentials.authorization", Params: map[string]any{"source": source, "count": len(files)},
		}},
	})
	if err != nil || c.Request.Context().Err() != nil {
		accountError(c, model.ErrAccountStorage)
		return
	}
	result, err := service.ImportAccountCredentialFiles(c.Request.Context(), source, files)
	if errors.Is(err, service.ErrAccountCredentialFileInvalid) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid credential file"))
		return
	}
	if err != nil {
		accountError(c, err)
		return
	}
	service.RequestAccountUsageRefresh(c.Request.Context())
	common.ApiSuccess(c, result)
}

func ExportAccountCredentials(c *gin.Context) {
	if !accountSession(c) || !accountProof(c, "export-credentials", []int{}) {
		return
	}
	source, query, ok := accountCredentialSource(c)
	if !ok {
		return
	}
	queries := query["ids"]
	ids := make([]int, 0)
	if len(queries) != 1 || len(queries[0]) > 20000 {
		accountError(c, model.ErrAccountInvalid)
		return
	}
	for part := range strings.SplitSeq(queries[0], ",") {
		id, err := strconv.Atoi(part)
		if err != nil || id <= 0 || len(ids) >= 1000 {
			accountError(c, model.ErrAccountInvalid)
			return
		}
		ids = append(ids, id)
	}
	files, err := service.ExportAccountCredentialFiles(c.Request.Context(), source, ids)
	defer func() {
		for _, file := range files {
			clear(file.Data)
		}
	}()
	if errors.Is(err, service.ErrAccountCredentialFileInvalid) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid credential file"))
		return
	}
	if err != nil {
		accountError(c, err)
		return
	}
	name, contentType := files[0].Name, "application/json; charset=utf-8"
	encoded := files[0].Data
	if len(files) > 1 {
		var buffer bytes.Buffer
		defer func() { clear(buffer.Bytes()) }()
		writer := zip.NewWriter(&buffer)
		for _, file := range files {
			entry, writeErr := writer.CreateHeader(&zip.FileHeader{Name: file.Name, Method: zip.Store})
			if writeErr == nil {
				_, writeErr = entry.Write(file.Data)
			}
			if writeErr != nil {
				_ = writer.Close()
				accountError(c, model.ErrAccountStorage)
				return
			}
		}
		if writer.Close() != nil || buffer.Len() > 16<<20 {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid credential file"))
			return
		}
		name, contentType, encoded = "account-credentials.zip", "application/zip", buffer.Bytes()
	}
	err = model.RecordAuditLogDurable(c, model.AuditLog{
		EventId: common.NewRequestId(), UserId: c.GetInt("id"), Username: c.GetString("username"), ActorRole: c.GetInt("role"),
		Category: model.AuditCategorySecurity, Action: "account.export_credentials", AuthMethod: "session", Status: http.StatusOK, Success: true,
		Content: "Upstream account credentials exported", Other: model.AuditOther{Op: &model.AuditOperation{
			Action: "account.export_credentials", Params: map[string]any{"source": source, "count": len(slices.Compact(slices.Sorted(slices.Values(ids))))},
		}},
	})
	if err != nil || c.Request.Context().Err() != nil {
		accountError(c, model.ErrAccountStorage)
		return
	}
	common.SetContextKey(c, constant.ContextKeyAuditLogged, true)
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, contentType, encoded)
}
