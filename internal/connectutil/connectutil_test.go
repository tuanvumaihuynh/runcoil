package connectutil

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/internal/apperr"
	runcoilv1 "github.com/runcoil/runcoil/proto/gen/go/runcoil/v1"
)

func TestErrorCodesMatchTheSchema(t *testing.T) {
	for _, code := range apperr.Codes {
		want, inSchema := runcoilv1.ErrorCode_value["ERROR_CODE_"+strings.ToUpper(string(code))]
		got, mapped := errorCodes[code]

		assert.Equal(t, inSchema, mapped, code)

		if inSchema {
			assert.Equal(t, runcoilv1.ErrorCode(want), got, code)
		}
	}
}

func TestTranslate(t *testing.T) {
	i := errorInterceptor{logger: slog.New(slog.DiscardHandler)}
	spec := connect.Spec{Procedure: "/runcoil.v1.WorkerService/Heartbeat"}

	t.Run("an internal error hides its text", func(t *testing.T) {
		err := i.translate(context.Background(), spec, errors.New("dial tcp 10.0.0.1:5432: refused"))

		var connectErr *connect.Error
		require.True(t, errors.As(err, &connectErr))
		assert.Equal(t, connect.CodeInternal, connectErr.Code())
		assert.Equal(t, internalMessage, connectErr.Message())
	})

	t.Run("an app error keeps its code through a wrap", func(t *testing.T) {
		err := i.translate(context.Background(), spec, fmt.Errorf("complete run: %w", apperr.FailedPrecondition(apperr.CodeStaleLease, "lease is no longer this attempt's")))

		var connectErr *connect.Error
		require.True(t, errors.As(err, &connectErr))
		assert.Equal(t, connect.CodeFailedPrecondition, connectErr.Code())
		assert.Equal(t, "lease is no longer this attempt's", connectErr.Message())
	})

	t.Run("a connect error passes through", func(t *testing.T) {
		in := connect.NewError(connect.CodeNotFound, "no such route")

		assert.Same(t, in, i.translate(context.Background(), spec, in))
	})
}

func TestToConnectError(t *testing.T) {
	converted, err := toConnectError(apperr.Invalid(apperr.CodeInvalidRegistration, "task is declared twice").WithDetail("task_name", "a"))
	require.NoError(t, err)

	assert.Equal(t, connect.CodeInvalidArgument, converted.Code())

	var detail *runcoilv1.ErrorDetail
	for _, d := range converted.Details() {
		value, err := connectproto.UnmarshalErrorDetail(d)
		require.NoError(t, err)

		if msg, ok := value.(*runcoilv1.ErrorDetail); ok {
			detail = msg
		}
	}

	require.NotNil(t, detail)
	assert.Equal(t, runcoilv1.ErrorCode_ERROR_CODE_INVALID_REGISTRATION, detail.GetCode())
	assert.Equal(t, "a", detail.GetTaskName())
}

func TestToConnectErrorCarriesTheRunOfAConflict(t *testing.T) {
	converted, err := toConnectError(apperr.Conflict(apperr.CodeIdempotencyConflict, "key in use").WithDetail("run_id", "r1"))
	require.NoError(t, err)

	assert.Equal(t, connect.CodeAlreadyExists, converted.Code())
	require.Len(t, converted.Details(), 1)

	value, err := connectproto.UnmarshalErrorDetail(converted.Details()[0])
	require.NoError(t, err)

	detail, ok := value.(*runcoilv1.ErrorDetail)
	require.True(t, ok)
	assert.Equal(t, runcoilv1.ErrorCode_ERROR_CODE_IDEMPOTENCY_CONFLICT, detail.GetCode())
	assert.Equal(t, "r1", detail.GetRunId())
}

func TestToConnectErrorLeavesOutACodeTheProtosLack(t *testing.T) {
	converted, err := toConnectError(apperr.NotFound(apperr.CodeTaskNotFound, "task not found"))
	require.NoError(t, err)

	assert.Equal(t, connect.CodeNotFound, converted.Code())
	assert.Empty(t, converted.Details())
}
