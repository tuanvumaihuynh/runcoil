// Package connectutil holds what every Connect service of the server shares: the error
// translation and the bearer token.
package connectutil

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"

	"github.com/runcoil/runcoil/internal/apperr"
	runcoilv1 "github.com/runcoil/runcoil/proto/gen/go/runcoil/v1"
)

// internalMessage is the only text a client sees for an unexpected failure.
const internalMessage = "internal error"

// errorCodes maps the codes the Connect services return to the proto ErrorCode.
var errorCodes = map[apperr.Code]runcoilv1.ErrorCode{
	apperr.CodeInvalidRequest:      runcoilv1.ErrorCode_ERROR_CODE_INVALID_REQUEST,
	apperr.CodeUnauthenticated:     runcoilv1.ErrorCode_ERROR_CODE_UNAUTHENTICATED,
	apperr.CodeInvalidRegistration: runcoilv1.ErrorCode_ERROR_CODE_INVALID_REGISTRATION,
	apperr.CodeStaleLease:          runcoilv1.ErrorCode_ERROR_CODE_STALE_LEASE,
	apperr.CodeOutputTooLarge:      runcoilv1.ErrorCode_ERROR_CODE_OUTPUT_TOO_LARGE,
	apperr.CodeInputTooLarge:       runcoilv1.ErrorCode_ERROR_CODE_INPUT_TOO_LARGE,
	apperr.CodeIdempotencyConflict: runcoilv1.ErrorCode_ERROR_CODE_IDEMPOTENCY_CONFLICT,
}

// errorInterceptor is the one place that translates errors for a Connect client. A
// Connect error passes through. An apperr.Error becomes its code and detail. Any other
// error is logged, and the client gets an internal error with a fixed text.
type errorInterceptor struct {
	logger *slog.Logger
}

// ErrorInterceptor returns the server interceptor that translates every error for the
// client, logging the unexpected ones.
func ErrorInterceptor(logger *slog.Logger) func(connect.ServerFunc) connect.ServerFunc {
	return errorInterceptor{logger: logger}.wrap
}

func (i errorInterceptor) wrap(next connect.ServerFunc) connect.ServerFunc {
	return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
		if err := next(ctx, spec, stream); err != nil {
			return i.translate(ctx, spec, err)
		}

		return nil
	}
}

func (i errorInterceptor) translate(ctx context.Context, spec connect.Spec, err error) error {
	var connectErr *connect.Error
	if errors.As(err, &connectErr) {
		return connectErr
	}

	var appErr *apperr.Error
	if errors.As(err, &appErr) {
		converted, convErr := toConnectError(appErr)
		if convErr != nil {
			i.logger.ErrorContext(ctx, "convert app error failed", slog.Any("error", convErr))
			return connect.NewError(connect.CodeInternal, internalMessage)
		}

		i.logger.WarnContext(ctx, "request refused",
			slog.String("procedure", spec.Procedure),
			slog.String("code", string(appErr.Code)),
			slog.String("message", appErr.Message),
		)

		return converted
	}

	i.logger.ErrorContext(ctx, "request failed",
		slog.String("procedure", spec.Procedure),
		slog.Any("error", err),
	)

	return connect.NewError(connect.CodeInternal, internalMessage)
}

func toConnectError(e *apperr.Error) (*connect.Error, error) {
	connectErr := connect.NewError(connectCodeOf(e.Kind), e.Message)

	// A code the protos do not declare, such as task_not_found, has the Connect code alone.
	code, ok := errorCodes[e.Code]
	if !ok {
		return connectErr, nil
	}

	detail, err := connectproto.NewErrorDetail(&runcoilv1.ErrorDetail{
		Code:     code,
		TaskName: e.Details["task_name"],
		RunId:    e.Details["run_id"],
	})
	if err != nil {
		return nil, fmt.Errorf("new error detail: %w", err)
	}

	return connectErr.WithDetail(detail), nil
}

// connectCodeOf maps a Kind to a Connect code.
func connectCodeOf(kind apperr.Kind) connect.Code {
	switch kind {
	case apperr.KindInvalid:
		return connect.CodeInvalidArgument
	case apperr.KindUnauthenticated:
		return connect.CodeUnauthenticated
	case apperr.KindPermissionDenied:
		return connect.CodePermissionDenied
	case apperr.KindNotFound:
		return connect.CodeNotFound
	case apperr.KindConflict:
		return connect.CodeAlreadyExists
	case apperr.KindFailedPrecondition:
		return connect.CodeFailedPrecondition
	case apperr.KindUnavailable:
		return connect.CodeUnavailable
	case apperr.KindCanceled:
		return connect.CodeCanceled
	case apperr.KindDeadlineExceeded:
		return connect.CodeDeadlineExceeded
	default:
		return connect.CodeInternal
	}
}

var errMissingBearer = apperr.Unauthenticated(apperr.CodeUnauthenticated, "missing bearer token")

// BearerToken returns the token of the request's Authorization header.
func BearerToken(ctx context.Context) (string, error) {
	info, ok := connect.CallInfoForServerContext(ctx)
	if !ok {
		return "", errMissingBearer
	}

	token, ok := strings.CutPrefix(info.RequestHeader().Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		return "", errMissingBearer
	}

	return token, nil
}
