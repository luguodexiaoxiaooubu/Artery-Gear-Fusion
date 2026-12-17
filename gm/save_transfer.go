package gm

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"server/config"
	"server/storage"
)

const (
	maxSaveTransferRequestBytes = 24 << 20 // 24 MiB cap for base64/text/binary transfer uploads
	maxSaveTransferCodeBytes    = 16 << 20
)

type gmSaveTransferExportRequest struct {
	Format string `json:"format"`
}

type gmSaveTransferPreviewRequest struct {
	Code       string `json:"code"`
	FileBase64 string `json:"fileBase64"`
}

type gmSaveTransferImportRequest struct {
	Code       string `json:"code"`
	FileBase64 string `json:"fileBase64"`
	Confirm    bool   `json:"confirm"`
	Reason     string `json:"reason"`
}

type gmSaveTransferExportResponse struct {
	UID     int32                   `json:"uid"`
	Format  string                  `json:"format"`
	Code    string                  `json:"code"`
	Summary storage.TransferSummary `json:"summary"`
}

type gmSaveTransferPreviewResponse struct {
	Valid    bool                    `json:"valid"`
	Summary  storage.TransferSummary `json:"summary"`
	Warnings []string                `json:"warnings"`
}

type gmSaveTransferImportResponse struct {
	Accepted      bool                    `json:"accepted"`
	TargetUID     int32                   `json:"targetUid"`
	TargetAccount string                  `json:"targetAccount"`
	BackupPath    string                  `json:"backupPath"`
	BackupName    string                  `json:"backupName"`
	Summary       storage.TransferSummary `json:"summary"`
	Warnings      []string                `json:"warnings"`
}

func (s *Server) registerSaveTransfer(mux *http.ServeMux) {
	mux.HandleFunc("/api/v2/players/{uid}/transfer/export", s.handleSaveTransferExport)
	mux.HandleFunc("/api/v2/players/transfer/preview", s.handleSaveTransferPreview)
	mux.HandleFunc("/api/v2/players/{uid}/transfer/import", s.handleSaveTransferImport)
}

func (s *Server) handleSaveTransferExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if s == nil || s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "玩家存储不可用")
		return
	}
	uid, ok := parseTransferPathUID(r, "/export")
	if !ok {
		writeError(w, http.StatusBadRequest, "玩家 UID 无效")
		return
	}

	var req gmSaveTransferExportRequest
	if err := readOptionalSaveTransferExportJSON(w, r, &req); err != nil {
		writeReadJSONError(w, err)
		return
	}
	format := storage.TransferFormat(strings.ToLower(strings.TrimSpace(req.Format)))
	if format == "" {
		format = storage.TransferFormatASCII
	}
	if format != storage.TransferFormatASCII && format != storage.TransferFormatFile {
		writeError(w, http.StatusBadRequest, "format 必须为 ascii 或 file")
		return
	}

	res, err := s.store.ExportPlayerTransfer(uid, format)
	if err != nil {
		details := map[string]any{
			"format": string(format),
			"error":  err.Error(),
		}
		_ = s.auditAction("transfer.export", uid, "failure", details)
		writeSaveTransferError(w, err)
		return
	}

	details := map[string]any{
		"format":          res.Summary.Format,
		"rawBytes":        res.Summary.RawBytes,
		"compressedBytes": res.Summary.CompressedBytes,
		"encodedChars":    res.Summary.EncodedChars,
		"encodedBytes":    res.Summary.EncodedBytes,
		"armorGirlCount":  res.Summary.ArmorGirlCount,
		"equipCount":      res.Summary.EquipCount,
	}
	if auditErr := s.auditAction("transfer.export", uid, "success", details); auditErr != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}

	if format == storage.TransferFormatFile {
		filename := fmt.Sprintf("agf_save_%d_%s.agfsave", uid, config.NowCST().Format("20060102"))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(res.Binary)
		return
	}

	writeJSON(w, http.StatusOK, gmSaveTransferExportResponse{
		UID:     uid,
		Format:  res.Summary.Format,
		Code:    res.Code,
		Summary: res.Summary,
	})
}

func (s *Server) handleSaveTransferPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if s == nil || s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "玩家存储不可用")
		return
	}

	raw, _, _, err := extractSaveTransferPayload(w, r, false)
	if err != nil {
		writeSaveTransferInputError(w, err)
		return
	}

	res, err := s.store.PreviewPlayerTransfer(raw)
	if err != nil {
		writeSaveTransferError(w, err)
		return
	}
	warnings := res.Warnings
	if warnings == nil {
		warnings = []string{}
	}

	writeJSON(w, http.StatusOK, gmSaveTransferPreviewResponse{
		Valid:    res.Valid,
		Summary:  res.Summary,
		Warnings: warnings,
	})
}

func (s *Server) handleSaveTransferImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if s == nil || s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "玩家存储不可用")
		return
	}
	uid, ok := parseTransferPathUID(r, "/import")
	if !ok {
		writeError(w, http.StatusBadRequest, "玩家 UID 无效")
		return
	}

	raw, confirm, reason, err := extractSaveTransferPayload(w, r, true)
	if err != nil {
		writeSaveTransferInputError(w, err)
		return
	}
	if !confirm {
		_ = s.auditAction("transfer.import", uid, "denied", map[string]any{
			"reason": "missing explicit confirm",
		})
		writeError(w, http.StatusBadRequest, "导入覆盖必须显式确认 confirm=true")
		return
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "GM 存档迁移导入"
	}
	if len(reason) > gmReasonLimit {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("reason 不得超过 %d 字节", gmReasonLimit))
		return
	}
	if !s.store.GMPlayerExists(uid) {
		writeError(w, http.StatusNotFound, "玩家不存在")
		return
	}

	const action = "transfer.import"
	details := map[string]any{
		"targetUid":    uid,
		"reason":       reason,
		"payloadBytes": len(raw),
	}
	if err := s.auditAction(action, uid, "attempt", details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}

	var (
		res          *storage.TransferImportResult
		importErr    error
		kickedOnline bool
	)
	s.operationMu.Lock()
	if _, previewErr := s.store.PreviewPlayerTransfer(raw); previewErr != nil {
		importErr = previewErr
	} else if strings.TrimSpace(s.options.BackupDir) == "" {
		importErr = fmt.Errorf("%w: backup directory is required", storage.ErrSaveTransferInvalid)
	} else if !s.store.GMPlayerExists(uid) {
		importErr = storage.ErrGMPlayerNotFound
	} else {
		if kicked, ok := callKickPlayer(s.options.KickPlayer, uid, "gm_save_transfer_import"); ok && kicked {
			kickedOnline = true
		}
		res, importErr = s.store.ImportPlayerTransfer(uid, raw, s.options.BackupDir)
		if importErr == nil {
			// 兜底踢断导入备份/写盘窗口内重连的旧会话，避免客户端以旧内存状态继续交互。
			if kickedAfter, ok := callKickPlayer(s.options.KickPlayer, uid, "gm_save_transfer_import"); ok && kickedAfter {
				kickedOnline = true
			}
		}
	}
	s.operationMu.Unlock()

	details["kickedOnline"] = kickedOnline
	if importErr != nil {
		details["error"] = importErr.Error()
		if auditErr := s.auditAction(action, uid, "failure", details); auditErr != nil {
			writeError(w, http.StatusInternalServerError, "审计写入失败")
			return
		}
		writeSaveTransferError(w, importErr)
		return
	}

	summary := res.Summary
	if detail, ok := s.store.GMPlayerSnapshot(uid); ok {
		summary.Nickname = detail.Player.Nickname
	}
	warnings := res.Warnings
	if warnings == nil {
		warnings = []string{}
	}
	backupName := ""
	if res.BackupPath != "" {
		backupName = filepath.Base(filepath.Clean(res.BackupPath))
	}

	details["sourceUid"] = summary.SourceUID
	details["targetAccount"] = res.TargetAccount
	details["format"] = summary.Format
	details["armorGirlCount"] = summary.ArmorGirlCount
	details["equipCount"] = summary.EquipCount
	details["itemCount"] = summary.ItemCount
	details["moduleCount"] = summary.ModuleCount
	details["backupName"] = backupName
	details["backupPath"] = res.BackupPath
	details["warnings"] = warnings
	if err := s.auditAction(action, uid, "success", details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}

	writeJSON(w, http.StatusOK, gmSaveTransferImportResponse{
		Accepted:      true,
		TargetUID:     res.TargetUID,
		TargetAccount: res.TargetAccount,
		BackupPath:    res.BackupPath,
		BackupName:    backupName,
		Summary:       summary,
		Warnings:      warnings,
	})
}

func parseTransferPathUID(r *http.Request, suffix string) (int32, bool) {
	rawUID := r.PathValue("uid")
	if rawUID == "" {
		rawUID = strings.TrimPrefix(r.URL.Path, "/api/v2/players/")
		rawUID = strings.TrimSuffix(rawUID, "/transfer"+suffix)
	}
	uid64, err := strconv.ParseInt(strings.TrimSpace(rawUID), 10, 32)
	if err != nil || uid64 <= 0 {
		return 0, false
	}
	return int32(uid64), true
}

func readOptionalSaveTransferExportJSON(w http.ResponseWriter, r *http.Request, v *gmSaveTransferExportRequest) error {
	if r.Body == nil || r.ContentLength == 0 {
		return nil
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return errJSONBodyTooLarge
		}
		return fmt.Errorf("%w: %v", errInvalidJSON, err)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%w: %v", errInvalidJSON, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errInvalidJSON
	}
	return nil
}

func readSaveTransferJSON(w http.ResponseWriter, r *http.Request, v any, maxBytes int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(v); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return errJSONBodyTooLarge
		}
		return fmt.Errorf("%w: %v", errInvalidJSON, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return errJSONBodyTooLarge
		}
		return errInvalidJSON
	}
	return nil
}

func extractSaveTransferPayload(w http.ResponseWriter, r *http.Request, forImport bool) ([]byte, bool, string, error) {
	mediaType := ""
	if ct := strings.TrimSpace(r.Header.Get("Content-Type")); ct != "" {
		if parsed, _, err := mime.ParseMediaType(ct); err == nil {
			mediaType = strings.ToLower(parsed)
		}
	}

	switch {
	case mediaType == "multipart/form-data":
		r.Body = http.MaxBytesReader(w, r.Body, maxSaveTransferRequestBytes)
		if err := r.ParseMultipartForm(maxSaveTransferRequestBytes); err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				return nil, false, "", errJSONBodyTooLarge
			}
			return nil, false, "", fmt.Errorf("%w: invalid multipart form", errInvalidJSON)
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
		confirm := parseBoolParam(r.FormValue("confirm"))
		reason := r.FormValue("reason")
		code := strings.TrimSpace(r.FormValue("code"))
		file, _, fileErr := r.FormFile("file")
		if fileErr == nil {
			defer file.Close()
			if code != "" {
				return nil, false, "", fmt.Errorf("%w: 不能同时提交 code 与 file", errInvalidJSON)
			}
			data, err := readLimitedBytes(file, maxSaveTransferCodeBytes)
			if err != nil {
				return nil, false, "", err
			}
			if len(data) == 0 {
				return nil, false, "", fmt.Errorf("%w: 上传的 .agfsave 文件为空", errInvalidJSON)
			}
			return data, confirm, reason, nil
		}
		if code == "" {
			return nil, false, "", fmt.Errorf("%w: 必须提供 code 或 file", errInvalidJSON)
		}
		return []byte(code), confirm, reason, nil

	case mediaType == "application/octet-stream":
		r.Body = http.MaxBytesReader(w, r.Body, maxSaveTransferCodeBytes)
		data, err := readLimitedBytes(r.Body, maxSaveTransferCodeBytes)
		if err != nil {
			return nil, false, "", err
		}
		if len(data) == 0 {
			return nil, false, "", fmt.Errorf("%w: 请求体不能为空", errInvalidJSON)
		}
		confirm := false
		reason := ""
		if forImport {
			confirm = parseBoolParam(r.URL.Query().Get("confirm")) || parseBoolParam(r.Header.Get("X-GM-Confirm"))
			reason = r.URL.Query().Get("reason")
		}
		return data, confirm, reason, nil

	default:
		if forImport {
			var req gmSaveTransferImportRequest
			if err := readSaveTransferJSON(w, r, &req, maxSaveTransferRequestBytes); err != nil {
				return nil, false, "", err
			}
			raw, err := resolveJSONTransferCarrier(req.Code, req.FileBase64)
			if err != nil {
				return nil, false, "", err
			}
			return raw, req.Confirm, req.Reason, nil
		}
		var req gmSaveTransferPreviewRequest
		if err := readSaveTransferJSON(w, r, &req, maxSaveTransferRequestBytes); err != nil {
			return nil, false, "", err
		}
		raw, err := resolveJSONTransferCarrier(req.Code, req.FileBase64)
		if err != nil {
			return nil, false, "", err
		}
		return raw, false, "", nil
	}
}

func resolveJSONTransferCarrier(code, fileBase64 string) ([]byte, error) {
	trimmedCode := strings.TrimSpace(code)
	trimmedB64 := strings.TrimSpace(fileBase64)
	if trimmedCode != "" && trimmedB64 != "" {
		return nil, fmt.Errorf("%w: 不能同时提交 code 与 fileBase64", errInvalidJSON)
	}
	if trimmedCode != "" {
		if len(trimmedCode) > maxSaveTransferCodeBytes {
			return nil, errJSONBodyTooLarge
		}
		return []byte(trimmedCode), nil
	}
	if trimmedB64 != "" {
		decoded, err := base64.StdEncoding.DecodeString(trimmedB64)
		if err != nil {
			return nil, fmt.Errorf("%w: fileBase64 编码无效", errInvalidJSON)
		}
		if len(decoded) == 0 {
			return nil, fmt.Errorf("%w: .agfsave 文件内容为空", errInvalidJSON)
		}
		if len(decoded) > maxSaveTransferCodeBytes {
			return nil, errJSONBodyTooLarge
		}
		return decoded, nil
	}
	return nil, fmt.Errorf("%w: 必须提供 code 或 fileBase64", errInvalidJSON)
}

func readLimitedBytes(reader io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, errJSONBodyTooLarge
		}
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errJSONBodyTooLarge
	}
	return data, nil
}

func parseBoolParam(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func writeSaveTransferInputError(w http.ResponseWriter, err error) {
	if errors.Is(err, errJSONBodyTooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "存档数据超出请求大小限制")
		return
	}
	if errors.Is(err, errInvalidJSON) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeError(w, http.StatusBadRequest, "请求参数无效")
}

func writeSaveTransferError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrGMPlayerNotFound):
		writeError(w, http.StatusNotFound, "玩家不存在")
	case errors.Is(err, storage.ErrSaveTransferTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "存档体积超出安全上限")
	case errors.Is(err, storage.ErrSaveTransferInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "存档迁移操作失败，请查看审计日志")
	}
}
