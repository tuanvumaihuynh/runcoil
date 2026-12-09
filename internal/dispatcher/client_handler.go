package dispatcher

import (
	"context"
	"fmt"
	"uuid"

	"github.com/runcoil/runcoil/internal/connectutil"
	"github.com/runcoil/runcoil/internal/services"
	runcoilv1 "github.com/runcoil/runcoil/proto/gen/go/runcoil/v1"
	"github.com/runcoil/runcoil/proto/gen/go/runcoil/v1/runcoilv1connect"
)

var _ runcoilv1connect.ClientServiceHandler = clientHandler{}

// clientHandler serves the ClientService, which application code calls with the project's
// API key, the same key its workers use.
type clientHandler struct {
	runcoilv1connect.UnimplementedClientServiceHandler

	s *Service
}

// Invoke creates a Run of a Task in the project of the API key.
func (h clientHandler) Invoke(ctx context.Context, req *runcoilv1.InvokeRequest) (*runcoilv1.InvokeResponse, error) {
	apiKey, err := connectutil.BearerToken(ctx)
	if err != nil {
		return nil, fmt.Errorf("read api key: %w", err)
	}

	projectID, err := h.s.apiKeyService.AuthenticateAPIKey(ctx, apiKey)
	if err != nil {
		return nil, fmt.Errorf("authenticate api key: %w", err)
	}

	runID, err := h.s.runService.InvokeTask(ctx, invokeTaskFromRequest(projectID, req))
	if err != nil {
		return nil, fmt.Errorf("invoke task: %w", err)
	}

	return &runcoilv1.InvokeResponse{RunId: runID.String()}, nil
}

// SendEvent stores an Event in the project of the API key.
func (h clientHandler) SendEvent(ctx context.Context, req *runcoilv1.SendEventRequest) (*runcoilv1.SendEventResponse, error) {
	apiKey, err := connectutil.BearerToken(ctx)
	if err != nil {
		return nil, fmt.Errorf("read api key: %w", err)
	}

	projectID, err := h.s.apiKeyService.AuthenticateAPIKey(ctx, apiKey)
	if err != nil {
		return nil, fmt.Errorf("authenticate api key: %w", err)
	}

	params := services.SendEventParams{
		ProjectID: projectID,
		Name:      req.GetName(),
		Key:       req.GetKey(),
		Data:      []byte(req.GetData()),
	}
	if key := req.GetIdempotencyKey(); key != "" {
		params.IdempotencyKey = &key
	}

	eventID, err := h.s.eventService.SendEvent(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("send event: %w", err)
	}

	return &runcoilv1.SendEventResponse{EventId: eventID.String()}, nil
}

func invokeTaskFromRequest(projectID uuid.UUID, req *runcoilv1.InvokeRequest) services.InvokeTaskParams {
	params := services.InvokeTaskParams{
		ProjectID: projectID,
		App:       req.GetApp(),
		Task:      req.GetTask(),
		Input:     []byte(req.GetInput()),
	}

	if key := req.GetIdempotencyKey(); key != "" {
		params.IdempotencyKey = &key
	}

	if req.GetDelay() != nil {
		delay := req.GetDelay().AsDuration()
		params.Delay = &delay
	}

	return params
}
