package dispatcher

import (
	"net/http"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/validate"

	"github.com/runcoil/runcoil/internal/connectutil"
	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/proto/gen/go/runcoil/v1/runcoilv1connect"
)

// readMaxBytes is the largest message a worker or a client may send. In JSON an Invoke's
// input is a string, and escaping a control character takes six bytes, so an input at its
// limit may take six times its size; the services check the sizes of inputs and outputs.
// A larger message is refused with resource_exhausted.
const readMaxBytes = 6*max(domain.MaxInputBytes, domain.MaxOutputBytes) + 1<<20

// newHTTPServer returns the server of the worker protocol and the client API. The
// dispatcher holds the workers' streams, so it serves their calls too.
func (s *Service) newHTTPServer() *http.Server {
	server := connect.NewServer(
		connectutil.ErrorInterceptor(s.logger),
		validate.NewServerInterceptor(),
	)
	runcoilv1connect.RegisterWorkerServiceHandler(server, workerHandler{s: s})
	if s.clientHandler != nil {
		runcoilv1connect.RegisterClientServiceHandler(server, s.clientHandler)
	}

	mux := http.NewServeMux()
	connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(readMaxBytes))

	// HTTP/2 only: without TLS locally, and over TLS behind a terminating proxy. HTTP/1.1
	// comes back with the serverless workers.
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)

	return &http.Server{
		Handler:           mux,
		Protocols:         protocols,
		ReadHeaderTimeout: 10 * time.Second,
	}
}
