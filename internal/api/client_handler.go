package api

import (
	"context"
	"fmt"
	"net/http"
	"uuid"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/validate"

	"github.com/runcoil/runcoil/internal/connectutil"
	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/services"
	runcoilv1 "github.com/runcoil/runcoil/proto/gen/go/runcoil/v1"
	"github.com/runcoil/runcoil/proto/gen/go/runcoil/v1/runcoilv1connect"
)

// clientReadMaxBytes is the largest message a client may send. In JSON the input is a
// string, and escaping a control character takes six bytes, so an input at its limit may
// take six times its size; the service checks the input's own size.
const clientReadMaxBytes = 6*domain.MaxInputBytes + 64<<10

var _ runcoilv1connect.ClientServiceHandler = clientHandler{}

// clientHandler serves the client API, which application code calls with the project's API
// key, the same key its workers use.
type clientHandler struct {
	runcoilv1connect.UnimplementedClientServiceHandler

	apiKeyService services.APIKeyService
	runService    services.RunService
}

// mountClientAPI serves the client API on mux, beside the dashboard API.
func (s *Service) mountClientAPI(mux *http.ServeMux) {
	server := connect.NewServer(
		connectutil.ErrorInterceptor(s.logger),
		validate.NewServerInterceptor(),
	)
	runcoilv1connect.RegisterClientServiceHandler(server, clientHandler{
		apiKeyService: s.apiKeyService,
		runService:    s.runService,
	})

	connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(clientReadMaxBytes))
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
