package runcoil

import (
	"context"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	runcoilv1 "github.com/runcoil/runcoil/proto/gen/go/runcoil/v1"
	"github.com/runcoil/runcoil/proto/gen/go/runcoil/v1/runcoilv1connect"
)

// fakeClientService is an in-process ClientService that records each Invoke.
type fakeClientService struct {
	runcoilv1connect.UnimplementedClientServiceHandler

	mu   sync.Mutex
	reqs []*runcoilv1.InvokeRequest
	keys []string
	err  error
}

func (f *fakeClientService) Invoke(ctx context.Context, req *runcoilv1.InvokeRequest) (*runcoilv1.InvokeResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.reqs = append(f.reqs, req)
	f.keys = append(f.keys, bearer(ctx))

	if f.err != nil {
		return nil, f.err
	}

	return &runcoilv1.InvokeResponse{RunId: "run-1"}, nil
}

func newInvokeClient(t *testing.T, f *fakeClientService) *Client {
	t.Helper()

	server := connect.NewServer()
	runcoilv1connect.RegisterClientServiceHandler(server, f)

	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)

	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	srv := &http.Server{Handler: mux, Protocols: protocols, ReadHeaderTimeout: time.Second}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(func() { _ = srv.Close() })

	client, err := NewClient(URL("http://"+listener.Addr().String()), APIKey(testAPIKey))
	require.NoError(t, err)

	return client
}

func TestInvoke(t *testing.T) {
	f := &fakeClientService{}
	client := newInvokeClient(t, f)

	runID, err := client.Invoke(context.Background(), "shop", "charge", map[string]int{"order_id": 42},
		IdempotencyKey("order-42"),
		Delay(time.Minute),
	)
	require.NoError(t, err)

	assert.Equal(t, "run-1", runID)
	require.Len(t, f.reqs, 1)
	assert.Equal(t, testAPIKey, f.keys[0])
	assert.Equal(t, "shop", f.reqs[0].GetApp())
	assert.Equal(t, "charge", f.reqs[0].GetTask())
	assert.JSONEq(t, `{"order_id": 42}`, f.reqs[0].GetInput())
	assert.Equal(t, "order-42", f.reqs[0].GetIdempotencyKey())
	assert.Equal(t, time.Minute, f.reqs[0].GetDelay().AsDuration())
}

func TestInvokeWithNoInputOrOptions(t *testing.T) {
	f := &fakeClientService{}
	client := newInvokeClient(t, f)

	_, err := client.Invoke(context.Background(), "shop", "charge", nil)
	require.NoError(t, err)

	assert.Empty(t, f.reqs[0].GetInput())
	assert.Empty(t, f.reqs[0].GetIdempotencyKey())
	assert.Nil(t, f.reqs[0].GetDelay())
}

func TestInvokeRefused(t *testing.T) {
	t.Run("a negative delay", func(t *testing.T) {
		f := &fakeClientService{}

		_, err := newInvokeClient(t, f).Invoke(context.Background(), "shop", "charge", nil, Delay(-time.Second))

		require.ErrorContains(t, err, "delay must not be negative")
		assert.Empty(t, f.reqs, "nothing is sent")
	})

	t.Run("input that cannot be encoded", func(t *testing.T) {
		f := &fakeClientService{}

		_, err := newInvokeClient(t, f).Invoke(context.Background(), "shop", "charge", make(chan int))

		require.ErrorContains(t, err, "encode input")
		assert.Empty(t, f.reqs, "nothing is sent")
	})

	t.Run("the server's refusal", func(t *testing.T) {
		f := &fakeClientService{err: connect.NewError(connect.CodeNotFound, "task not found")}

		_, err := newInvokeClient(t, f).Invoke(context.Background(), "shop", "charge", nil)

		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	})
}
