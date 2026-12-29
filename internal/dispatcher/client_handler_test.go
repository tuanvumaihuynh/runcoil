package dispatcher

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/runcoil/runcoil/internal/apperr"
	"github.com/runcoil/runcoil/internal/notifier/inprocess"
	"github.com/runcoil/runcoil/internal/services"
	runcoilv1 "github.com/runcoil/runcoil/proto/gen/go/runcoil/v1"
	"github.com/runcoil/runcoil/proto/gen/go/runcoil/v1/runcoilv1connect"
)

const testLiveKey = "rc_api_live" //nolint:gosec // A test value, not a credential.

var (
	testProjectID = uuid.MustParse("019a5b1e-7c2d-7000-8000-4b1d2c3e4f51")
	testRunID     = uuid.MustParse("019a5b1e-7c2d-7000-8000-4b1d2c3e4f52")
	testEventID   = uuid.MustParse("019a5b1e-7c2d-7000-8000-4b1d2c3e4f53")
)

// fakeAPIKeyService accepts testLiveKey alone, for testProjectID.
type fakeAPIKeyService struct {
	services.APIKeyService

	gotKey string
}

func (f *fakeAPIKeyService) AuthenticateAPIKey(_ context.Context, key string) (uuid.UUID, error) {
	f.gotKey = key
	if key != testLiveKey {
		return uuid.Nil(), apperr.Unauthenticated(apperr.CodeUnauthenticated, "invalid api key")
	}

	return testProjectID, nil
}

// fakeRunService serves Invoke and SendEvent.
type fakeRunService struct {
	services.RunService

	err     error
	invoked services.InvokeTaskParams
	sent    services.SendEventParams
}

func (f *fakeRunService) SendEvent(_ context.Context, params services.SendEventParams) (uuid.UUID, error) {
	f.sent = params
	if f.err != nil {
		return uuid.Nil(), f.err
	}

	return testEventID, nil
}

func (f *fakeRunService) InvokeTask(_ context.Context, params services.InvokeTaskParams) (uuid.UUID, error) {
	f.invoked = params
	if f.err != nil {
		return uuid.Nil(), f.err
	}

	return testRunID, nil
}

// newClient serves a dispatcher with the fake services and returns a client of its client
// API that sends key.
func newClient(t *testing.T, apiKeyService *fakeAPIKeyService, runService *fakeRunService, key string) runcoilv1connect.ClientServiceClient {
	t.Helper()

	cfg := Config{Port: 7070, ClaimInterval: time.Hour, HeartbeatInterval: time.Hour, WorkerTTL: 2 * time.Hour}
	s := New(cfg, slog.New(slog.DiscardHandler), fakeWorkerStore{}, nil, nil, inprocess.NewNotifier(), apiKeyService, runService, runService)
	base, done := start(t, s)
	t.Cleanup(func() {
		s.Stop()
		assert.NoError(t, wait(t, done))
	})

	return runcoilv1connect.NewClientServiceClient(
		connect.NewClient(connecthttp.NewTransport(h2Client(), base), bearer(key)),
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
		})
	}
}

func TestInvokeRefusesAMessageOverTheReadLimit(t *testing.T) {
	client := newClient(t, &fakeAPIKeyService{}, &fakeRunService{}, testLiveKey)

	_, err := client.Invoke(context.Background(), &runcoilv1.InvokeRequest{
		App:   "shop",
		Task:  "charge",
		Input: string(make([]byte, readMaxBytes+1)),
	})

	assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(err))
}

func TestSendEvent(t *testing.T) {
	runService := &fakeRunService{}
	client := newClient(t, &fakeAPIKeyService{}, runService, testLiveKey)

	res, err := client.SendEvent(context.Background(), &runcoilv1.SendEventRequest{
		Name:           "payment.settled",
		Key:            "42",
		Data:           `{"bankRef": 12345678901234567890}`,
		IdempotencyKey: "bank/BR-7",
	})
	require.NoError(t, err)

	assert.Equal(t, testEventID.String(), res.GetEventId())
	key := "bank/BR-7"
	assert.Equal(t, services.SendEventParams{
		ProjectID:      testProjectID,
		Name:           "payment.settled",
		Key:            "42",
		Data:           []byte(`{"bankRef": 12345678901234567890}`),
		IdempotencyKey: &key,
	}, runService.sent)
}

func TestSendEventRefused(t *testing.T) {
	tests := []struct {
		name     string
		key      string
		req      *runcoilv1.SendEventRequest
		wantCode connect.Code
	}{
		{name: "no api key", req: &runcoilv1.SendEventRequest{Name: "paid"}, wantCode: connect.CodeUnauthenticated},
		{name: "no name", key: testLiveKey, req: &runcoilv1.SendEventRequest{}, wantCode: connect.CodeInvalidArgument},
		{
			name:     "a key over its limit",
			key:      testLiveKey,
			req:      &runcoilv1.SendEventRequest{Name: "paid", Key: string(make([]byte, 1025))},
			wantCode: connect.CodeInvalidArgument,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newClient(t, &fakeAPIKeyService{}, &fakeRunService{}, tt.key)

			_, err := client.SendEvent(context.Background(), tt.req)

			assert.Equal(t, tt.wantCode, connect.CodeOf(err))
		})
	}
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
