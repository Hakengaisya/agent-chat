package api

import (
	"bytes"
	"compress/gzip"
	"io"
	"mime"
	"net/http"
	"strings"
	"sync"
)

const gzipMinBytes = 1024

var gzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.DefaultCompression)
		return w
	},
}

// GzipMiddleware compresses text, JSON, JS, CSS, SVG, and HTML responses >= 1 KiB
// when the client advertises gzip support, bypassing WebSocket, MCP, SSE, long-poll
// /wait, and binary attachment endpoints.
func GzipMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if shouldSkipGzipRequest(r) || !acceptsGzip(r.Header.Get("Accept-Encoding")) {
			next.ServeHTTP(w, r)
			return
		}

		grw := &gzipResponseWriter{w: w}
		defer grw.Close()
		next.ServeHTTP(grw, r)
	})
}

func shouldSkipGzipRequest(r *http.Request) bool {
	if r.Method == http.MethodHead {
		return true
	}
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return true
	}
	p := r.URL.Path
	if p == "/ws" ||
		strings.HasPrefix(p, "/mcp") ||
		strings.HasPrefix(p, "/api/v1/updates") ||
		strings.Contains(p, "/attachments/") ||
		strings.HasSuffix(p, "/wait") {
		return true
	}
	return false
}

func acceptsGzip(headerVal string) bool {
	if headerVal == "" {
		return false
	}
	for _, part := range strings.Split(headerVal, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, params, hasSemi := strings.Cut(part, ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		if hasSemi {
			// Respect explicit q=0 opt-out.
			for _, p := range strings.Split(params, ";") {
				k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
				if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
					qv := strings.TrimSpace(v)
					if qv == "0" || qv == "0.0" || qv == "0.00" || qv == "0.000" {
						return false
					}
				}
			}
		}
		return true
	}
	return false
}

func isCompressibleContentType(raw string) bool {
	if raw == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(raw)
	if err != nil {
		mediaType = strings.TrimSpace(strings.Split(raw, ";")[0])
	}
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if mediaType == "" || mediaType == "text/event-stream" {
		return false
	}
	if strings.HasPrefix(mediaType, "text/") {
		return true
	}
	switch mediaType {
	case "application/json",
		"application/javascript",
		"application/x-javascript",
		"application/xml",
		"image/svg+xml":
		return true
	}
	return strings.HasSuffix(mediaType, "+json") || strings.HasSuffix(mediaType, "+xml")
}

func appendVaryHeader(h http.Header, value string) {
	for _, existing := range h.Values("Vary") {
		for _, tok := range strings.Split(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), value) {
				return
			}
		}
	}
	h.Add("Vary", value)
}

type gzipResponseWriter struct {
	w         http.ResponseWriter
	buf       bytes.Buffer
	status    int
	hasStatus bool
	decided   bool
	useGzip   bool
	gz        *gzip.Writer
}

func (g *gzipResponseWriter) Header() http.Header {
	return g.w.Header()
}

func (g *gzipResponseWriter) Unwrap() http.ResponseWriter {
	return g.w
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.decided {
		return
	}
	g.status = code
	g.hasStatus = true
	if code < 200 || code == http.StatusNoContent || code == http.StatusNotModified || code == http.StatusPartialContent {
		_ = g.commit(false, nil)
	}
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.decided {
		if len(p) == 0 {
			return 0, nil
		}
		if g.buf.Len()+len(p) < gzipMinBytes {
			return g.buf.Write(p)
		}
		if g.buf.Len() == 0 {
			if err := g.commit(true, p); err != nil {
				return 0, err
			}
			return len(p), nil
		}
		g.buf.Write(p)
		if err := g.commit(true, nil); err != nil {
			return 0, err
		}
		return len(p), nil
	}
	if g.useGzip {
		return g.gz.Write(p)
	}
	return g.w.Write(p)
}

func (g *gzipResponseWriter) commit(allowGzip bool, directPayload []byte) error {
	if g.decided {
		return nil
	}
	g.decided = true

	status := g.status
	if !g.hasStatus {
		status = http.StatusOK
	}

	hdr := g.w.Header()
	if hdr.Get("Content-Encoding") != "" ||
		hdr.Get("Content-Range") != "" ||
		status < 200 ||
		status == http.StatusNoContent ||
		status == http.StatusNotModified ||
		status == http.StatusPartialContent {
		allowGzip = false
	}

	totalLen := g.buf.Len() + len(directPayload)
	if allowGzip && totalLen < gzipMinBytes {
		allowGzip = false
	}

	ct := hdr.Get("Content-Type")
	if ct == "" {
		if g.buf.Len() > 0 {
			ct = http.DetectContentType(g.buf.Bytes())
		} else if len(directPayload) > 0 {
			ct = http.DetectContentType(directPayload)
		}
	}
	if allowGzip && !isCompressibleContentType(ct) {
		allowGzip = false
	}

	if hdr.Get("Content-Type") == "" && ct != "" &&
		status >= 200 &&
		status != http.StatusNoContent &&
		status != http.StatusNotModified &&
		status != http.StatusPartialContent {
		hdr.Set("Content-Type", ct)
	}

	if allowGzip {
		appendVaryHeader(hdr, "Accept-Encoding")
		hdr.Set("Content-Encoding", "gzip")
		hdr.Del("Content-Length")
		g.w.WriteHeader(status)

		gz := gzipWriterPool.Get().(*gzip.Writer)
		gz.Reset(g.w)
		g.gz = gz
		g.useGzip = true

		if g.buf.Len() > 0 {
			if _, err := g.gz.Write(g.buf.Bytes()); err != nil {
				g.buf.Reset()
				return err
			}
			g.buf.Reset()
		}
		if len(directPayload) > 0 {
			_, err := g.gz.Write(directPayload)
			return err
		}
		return nil
	}

	g.w.WriteHeader(status)
	if g.buf.Len() > 0 {
		if _, err := g.w.Write(g.buf.Bytes()); err != nil {
			g.buf.Reset()
			return err
		}
		g.buf.Reset()
	}
	if len(directPayload) > 0 {
		_, err := g.w.Write(directPayload)
		return err
	}
	return nil
}

func (g *gzipResponseWriter) Flush() {
	if !g.decided {
		_ = g.commit(false, nil)
	}
	if g.useGzip && g.gz != nil {
		_ = g.gz.Flush()
	}
	if fl, ok := g.w.(http.Flusher); ok {
		fl.Flush()
	}
}

func (g *gzipResponseWriter) Close() {
	if !g.decided {
		if !g.hasStatus && g.buf.Len() == 0 {
			return
		}
		_ = g.commit(false, nil)
		return
	}
	if g.useGzip && g.gz != nil {
		_ = g.gz.Close()
		gzipWriterPool.Put(g.gz)
		g.gz = nil
	}
}
