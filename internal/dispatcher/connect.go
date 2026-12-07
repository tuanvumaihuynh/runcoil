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

// readMaxBytes is the largest message a worker may send: an output at its limit, with
// room for the rest of the message. A larger one is refused with resource_exhausted.
const readMaxBytes = domain.MaxOutputBytes + 1<<20 // 2 MiB

// newHTTPServer returns the server of the worker protocol. The dispatcher holds the
// workers' streams, so it serves their calls too.
func (s *Service) newHTTPServer() *http.Server {
	server := connect.NewServer(
		connectutil.ErrorInterceptor(s.logger),
		validate.NewServerInterceptor(),
	)
	runcoilv1connect.RegisterWorkerServiceHandler(server, workerHandler{s: s})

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
