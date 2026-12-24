package model

import (
	"errors"
	"fmt"
)

// 业务错误码。MCP 把 Code 原样透出，Agent 可据此分支处理，不要随意改名。
const (
	CodeInvalidTransition    = "INVALID_TRANSITION"
	CodeForbiddenForMCP      = "FORBIDDEN_FOR_MCP"
	CodeAlreadyPendingReview = "ALREADY_PENDING_REVIEW"
	CodeMainNotFound         = "MAIN_NOT_FOUND"
	CodeMainArchived         = "MAIN_ARCHIVED"
	CodeMainFileInvalid      = "MAIN_FILE_INVALID"
	CodeTaskNotFound         = "TASK_NOT_FOUND"
	CodeStaleSHA256          = "STALE_SHA256"
	CodeMissingField         = "MISSING_FIELD"
	CodeInvalidField         = "INVALID_FIELD"
	CodeCheckItemNotFound    = "CHECK_ITEM_NOT_FOUND"
	CodeArtifactRejected     = "ARTIFACT_PATH_REJECTED"
	CodeArtifactNotFound     = "ARTIFACT_NOT_FOUND"
	CodeMissingCWD           = "MISSING_CWD"
	CodeZoneNotFound         = "ZONE_NOT_FOUND"
	CodeZoneAmbiguous        = "ZONE_AMBIGUOUS"
	CodeZoneDenied           = "ZONE_DENIED"
	CodeTaskFileInvalid      = "TASK_FILE_INVALID"
	CodeLockFailed           = "LOCK_FAILED"
	CodeArchiveConflict      = "ARCHIVE_CONFLICT"
	CodeInvalidArgument      = "INVALID_ARGUMENTS"
	// 批量验收的条数边界按 v1.5 协议返回单数，不改变已有入参错误码。
	CodeInvalidBatchSize = "INVALID_ARGUMENT"
)

// Error 是带稳定错误码的业务错误。
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

func (e *Error) Error() string {
	if e.Hint == "" {
		return e.Message
	}
	return e.Message + "。" + e.Hint
}

// E 构造业务错误。
func E(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// WithHint 附加给调用方的下一步建议。
func (e *Error) WithHint(hint string) *Error {
	e.Hint = hint
	return e
}

// AsError 提取业务错误；不是业务错误时返回 false。
func AsError(err error) (*Error, bool) {
	var e *Error
	if errors.As(err, &e) {
		return e, true
	}
	return nil, false
}
