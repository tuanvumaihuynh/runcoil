package runcoil

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/durationpb"

	runcoilv1 "github.com/runcoil/runcoil/proto/gen/go/runcoil/v1"
	"github.com/runcoil/runcoil/proto/gen/go/runcoil/v1/runcoilv1connect"
)

// InvokeOption configures one call of Client.Invoke.
type InvokeOption func(*invokeCfg)

// invokeCfg holds what the options of one Invoke set.
type invokeCfg struct {
	idempotencyKey string
	delay          time.Duration
}

// Invoke starts a Run of the Task named task, which the workers of app declare, and
// returns the Run's ID. input is encoded as JSON and passed to the handler; nil sends no
// input. The server refuses a Task no worker has registered yet.
func (c *Client) Invoke(ctx context.Context, app, task string, input any, opts ...InvokeOption) (string, error) {
	var cfg invokeCfg
	for _, opt := range opts {
		opt(&cfg)
	}

	if err := cfg.validate(); err != nil {
		return "", fmt.Errorf("invoke: %w", err)
	}

	req := &runcoilv1.InvokeRequest{App: app, Task: task, IdempotencyKey: cfg.idempotencyKey}
	if input != nil {
		encoded, err := json.Marshal(input)
		if err != nil {
			return "", fmt.Errorf("invoke: encode input: %w", err)
		}

		req.Input = string(encoded)
	}

	if cfg.delay > 0 {
		req.Delay = durationpb.New(cfg.delay)
	}

	res, err := c.invoker.Invoke(ctx, req)
	if err != nil {
		return "", fmt.Errorf("invoke: %w", err)
	}

	return res.GetRunId(), nil
}

// validate checks the options. Its errors do not name the function; Invoke adds that
// prefix.
func (cfg *invokeCfg) validate() error {
	if cfg.delay < 0 {
		return errors.New("delay must not be negative")
	}

	return nil
}

// IdempotencyKey makes Invoke safe to call again: within the server's idempotency window,
// a call with a key already used returns the Run that key started, whatever its other
// arguments, and starts no other.
func IdempotencyKey(key string) InvokeOption {
	return func(cfg *invokeCfg) { cfg.idempotencyKey = key }
}

// Delay makes the Run wait d before a worker may start it.
func Delay(d time.Duration) InvokeOption {
	return func(cfg *invokeCfg) { cfg.delay = d }
}

// newInvoker returns the client of the client API. Every call sends the API key.
func newInvoker(transport connect.Transport, apiKey string) runcoilv1connect.ClientServiceClient {
	authenticate := func(next connect.ClientFunc) connect.ClientFunc {
		return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
			ctx, info := connect.NewClientContext(ctx)
			info.RequestHeader().Set("Authorization", "Bearer "+apiKey)

			return next(ctx, spec)
		}
	}

	return runcoilv1connect.NewClientServiceClient(connect.NewClient(transport, authenticate))
}
