package main

// SSE pass-through.
//
// Three upstream endpoints are text/event-stream: POST /reports/stream,
// POST /reports/{id}/verify and POST /monitoring/tasks/{id}/analyze. They must
// be relayed frame by frame — the report stream emits report.output_text.delta
// increments the caller has to accumulate itself, so buffering (or caching)
// would both delay the stream and hand back a body that is not a valid SSE
// sequence. Nothing here is retried: these are writes.

import (
	"io"
	"net/http"
	"strings"
)

// proxyStream relays an SSE response byte-for-byte, flushing after every read.
func (s *server) proxyStream(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(w, r)
	if err != nil {
		return // readBody already answered
	}

	// r.Context() ties the upstream call to this client: a disconnect cancels it
	// rather than leaving an orphaned report generation streaming into nowhere.
	res, err := s.up.openStream(r.Context(), r.Method, r.URL.Path, r.URL.RawQuery,
		r.Header.Get("Content-Type"), r.Header.Get("Authorization"), body)
	if err != nil {
		s.writeUpstreamError(w, err)
		return
	}
	defer res.Body.Close()

	ct := res.Header.Get("Content-Type")
	if ct == "" {
		ct = "text/event-stream"
	}

	// A streaming endpoint that answers with 4xx/5xx returns JSON ({"detail":...}),
	// not SSE. Forward it whole so the caller sees the platform's own message
	// instead of an empty stream.
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(ct, "text/event-stream") {
		payload, _ := io.ReadAll(io.LimitReader(res.Body, maxUpstreamBody))
		w.Header().Set("Content-Type", ct)
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(payload)
		return
	}

	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-store")
	// Tells an nginx/ingress in front of the pod not to buffer the stream.
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}

	buf := make([]byte, 4096)
	for {
		n, rerr := res.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return // client went away; stop the upstream stream too
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if rerr != nil {
			return
		}
	}
}
