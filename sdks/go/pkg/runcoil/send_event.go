package runcoil

import (
	"context"
	"encoding/json"
	"fmt"

	runcoilv1 "github.com/runcoil/runcoil/proto/gen/go/runcoil/v1"
)

// SendEventRequest is an Event to send from outside a Run. Data is encoded as JSON; nil
// sends none. An Event with no Key resumes no wait. With an IdempotencyKey, a call within
// the server's idempotency window with a key already used returns the Event that key sent,
// and sends no other.
type SendEventRequest struct {
	Name           string
	Key            string
	Data           any
	IdempotencyKey string
}

// SendEvent sends an Event, which starts a Run of each Task triggered by its name and
// resumes the Runs waiting for its name and key, and returns its ID.
func (c *Client) SendEvent(ctx context.Context, req SendEventRequest) (string, error) {
	msg := &runcoilv1.SendEventRequest{Name: req.Name, Key: req.Key, IdempotencyKey: req.IdempotencyKey}
	if req.Data != nil {
		encoded, err := json.Marshal(req.Data)
		if err != nil {
			return "", fmt.Errorf("send event: encode data: %w", err)
		}

		msg.Data = string(encoded)
	}

	res, err := c.invoker.SendEvent(ctx, msg)
	if err != nil {
		return "", fmt.Errorf("send event: %w", err)
	}

	return res.GetEventId(), nil
}
