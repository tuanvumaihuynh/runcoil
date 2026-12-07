package api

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

// clientHandler serves the client API, which application code calls with the project's API
// key, the same key its workers use.
type clientHandler struct {
	runcoilv1connect.UnimplementedClientServiceHandler

	apiKeyService services.APIKeyService
	runService    services.RunService
}

// NewClientHandler returns the handler of the client API. The dispatcher serves it beside
// the worker protocol, so the SDK calls one address.
func NewClientHandler(apiKeyService services.APIKeyService, runService services.RunService) runcoilv1connect.ClientServiceHandler {
	return clientHandler{apiKeyService: apiKeyService, runService: runService}
}

// Invoke creates a Run of a Task in the project of the API key.
func (h clientHandler) Invoke(ctx context.Context, req *runcoilv1.InvokeRequest) (*runcoilv1.InvokeResponse, error) {
	apiKey, err := connectutil.BearerToken(ctx)
	if err != nil {
		return nil, fmt.Errorf("read api key: %w", err)
	}

	projectID, err := h.apiKeyService.AuthenticateAPIKey(ctx, apiKey)
	if err != nil {
		return nil, fmt.Errorf("authenticate api key: %w", err)
	}

	runID, err := h.runService.InvokeTask(ctx, invokeTaskFromRequest(projectID, req))
	if err != nil {
		return nil, fmt.Errorf("invoke task: %w", err)
	}

	return &runcoilv1.InvokeResponse{RunId: runID.String()}, nil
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
