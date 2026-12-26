// Package httpserver provides shared net/http server construction with
// shutdown-channel propagation, standard middleware (recovery, trailing-slash
// normalization, body limits, logging, error exchange logging, CORS), redacted
// HTTP diagnostic logging, and SSE writers with per-write deadlines. Stdlib only.
package httpserver
