package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/runcoil/runcoil/internal/apperr"
	"github.com/runcoil/runcoil/internal/services"
	runcoilv1 "github.com/runcoil/runcoil/proto/gen/go/runcoil/v1"
	"github.com/runcoil/runcoil/proto/gen/go/runcoil/v1/runcoilv1connect"
)

func newClient(t *testing.T, apiKeyService *fakeAPIKeyService, runService *fakeRunService, key string) runcoilv1connect.ClientServiceClient {
	t.Helper()

	server := httptest.NewServer(newTestServer(t, Config{Port: 8080}, testServices{apiKey: apiKeyService, run: runService}))
	t.Cleanup(server.Close)

	return runcoilv1connect.NewClientServiceClient(
		connect.NewClient(connecthttp.NewTransport(server.Client(), server.URL), bearer(key)),
	)
}

// bearer sends key as the bearer token of every call.
func bearer(key string) func(connect.ClientFunc) connect.ClientFunc {
	return func(next connect.ClientFunc) connect.ClientFunc {
		return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
			if key != "" {
				ctx, info := connect.NewClientContext(ctx)
				info.RequestHeader().Set("Authorization", "Bearer "+key)

				return next(ctx, spec)
			}

			return next(ctx, spec)
		}
	}
}

func TestInvoke(t *testing.T) {
	apiKeyService := &fakeAPIKeyService{}
	runService := &fakeRunService{}
	client := newClient(t, apiKeyService, runService, testLiveKey)

	res, err := client.Invoke(context.Background(), &runcoilv1.InvokeRequest{
		App:            "shop",
		Task:           "charge",
		Input:          `{"orderId": 42}`,
		IdempotencyKey: "order-42",
		Delay:          durationpb.New(time.Minute),
	})
	require.NoError(t, err)

	assert.Equal(t, testRunID.String(), res.GetRunId())
	assert.Equal(t, testLiveKey, apiKeyService.gotKey)

	key := "order-42"
	delay := time.Minute
	assert.Equal(t, services.InvokeTaskParams{
		ProjectID:      testProjectID,
		App:            "shop",
		Task:           "charge",
		Input:          []byte(`{"orderId": 42}`),
		IdempotencyKey: &key,
		Delay:          &delay,
	}, runService.invoked)
}

func TestInvokeLeavesOptionalFieldsUnset(t *testing.T) {
	runService := &fakeRunService{}
	client := newClient(t, &fakeAPIKeyService{}, runService, testLiveKey)

	_, err := client.Invoke(context.Background(), &runcoilv1.InvokeRequest{App: "shop", Task: "charge"})
	require.NoError(t, err)

	assert.Nil(t, runService.invoked.IdempotencyKey)
	assert.Nil(t, runService.invoked.Delay)
	assert.Empty(t, runService.invoked.Input)
}

func TestInvokeRefused(t *testing.T) {
	tests := []struct {
		name     string
		key      string
		req      *runcoilv1.InvokeRequest
		err      error
		wantCode connect.Code
		wantErr  runcoilv1.ErrorCode
		wantRun  string
	}{
		{
			name:     "no api key",
			req:      &runcoilv1.InvokeRequest{App: "shop", Task: "charge"},
			wantCode: connect.CodeUnauthenticated,
			wantErr:  runcoilv1.ErrorCode_ERROR_CODE_UNAUTHENTICATED,
		},
		{
			name:     "an unknown api key",
			key:      "rc_api_unknown",
			req:      &runcoilv1.InvokeRequest{App: "shop", Task: "charge"},
			wantCode: connect.CodeUnauthenticated,
			wantErr:  runcoilv1.ErrorCode_ERROR_CODE_UNAUTHENTICATED,
		},
		{
			name:     "a request that breaks a rule",
			key:      testLiveKey,
			req:      &runcoilv1.InvokeRequest{App: "shop"},
			wantCode: connect.CodeInvalidArgument,
		},
		{
			name:     "an unknown task",
			key:      testLiveKey,
			req:      &runcoilv1.InvokeRequest{App: "shop", Task: "charge"},
			err:      apperr.NotFound(apperr.CodeTaskNotFound, "task not found"),
			wantCode: connect.CodeNotFound,
		},
		{
			name:     "a key sent with another request",
			key:      testLiveKey,
			req:      &runcoilv1.InvokeRequest{App: "shop", Task: "charge", IdempotencyKey: "k"},
			err:      apperr.Conflict(apperr.CodeIdempotencyConflict, "key in use").WithDetail("run_id", testRunID.String()),
			wantCode: connect.CodeAlreadyExists,
			wantErr:  runcoilv1.ErrorCode_ERROR_CODE_IDEMPOTENCY_CONFLICT,
			wantRun:  testRunID.String(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newClient(t, &fakeAPIKeyService{}, &fakeRunService{err: tt.err}, tt.key)

			_, err := client.Invoke(context.Background(), tt.req)

			var connectErr *connect.Error
			require.True(t, errors.As(err, &connectErr), err)
			assert.Equal(t, tt.wantCode, connectErr.Code())

			if tt.wantErr == runcoilv1.ErrorCode_ERROR_CODE_UNSPECIFIED {
				return
			}

			detail := errorDetail(t, connectErr)
			assert.Equal(t, tt.wantErr, detail.GetCode())
			assert.Equal(t, tt.wantRun, detail.GetRunId())
		})
	}
}

func TestInvokeRefusesAnInputOverTheLimit(t *testing.T) {
	client := newClient(t, &fakeAPIKeyService{}, &fakeRunService{}, testLiveKey)

	_, err := client.Invoke(context.Background(), &runcoilv1.InvokeRequest{
		App:   "shop",
		Task:  "charge",
		Input: string(make([]byte, clientReadMaxBytes+1)),
	})

	var connectErr *connect.Error
	require.True(t, errors.As(err, &connectErr), err)
	assert.Equal(t, connect.CodeResourceExhausted, connectErr.Code())
}

func TestClientAPILeavesTheDashboardRoutes(t *testing.T) {
	h := newTestServer(t, Config{Port: 8080}, testServices{})

	rec := do(t, h, call{method: http.MethodGet, path: "/livez"})
	assert.Equal(t, http.StatusOK, rec.Code)

	rec = do(t, h, call{method: http.MethodGet, path: "/api/v1/me", token: testToken})
	assert.Equal(t, http.StatusOK, rec.Code)
}

func errorDetail(t *testing.T, err *connect.Error) *runcoilv1.ErrorDetail {
	t.Helper()

	for _, d := range err.Details() {
		value, unmarshalErr := connectproto.UnmarshalErrorDetail(d)
		require.NoError(t, unmarshalErr)

		if detail, ok := value.(*runcoilv1.ErrorDetail); ok {
			return detail
		}
	}

	require.Fail(t, "no error detail")

	return nil
}
