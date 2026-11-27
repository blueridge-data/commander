package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"host-control/internal/logs"
	"host-control/internal/memory"
	"host-control/internal/power"
	"host-control/internal/registers"
	assets "host-control/web"
)

// Server contains HTTP handlers and injected services.
type Server struct {
	mux           *http.ServeMux
	appCtx        context.Context
	logger        *slog.Logger
	templates     *template.Template
	logBuf        *logs.Buffer
	mem           memory.Accessor
	regs          *registers.Service
	power         power.Controller
	powerEnabled  bool
	regions       []memory.Region
	maxDump       uint64
	memoryBackend string
}

// Options configures a Server.
type Options struct {
	AppContext    context.Context
	Logger        *slog.Logger
	Logs          *logs.Buffer
	Memory        memory.Accessor
	Registers     *registers.Service
	Power         power.Controller
	PowerEnabled  bool
	Regions       []memory.Region
	MaxDump       uint64
	MemoryBackend string
}

// New creates a routed HTTP server.
func New(opts Options) (*Server, error) {
	t, err := template.ParseFS(assets.Assets, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}
	s := &Server{
		mux:           http.NewServeMux(),
		appCtx:        opts.AppContext,
		logger:        opts.Logger,
		templates:     t,
		logBuf:        opts.Logs,
		mem:           opts.Memory,
		regs:          opts.Registers,
		power:         opts.Power,
		powerEnabled:  opts.PowerEnabled,
		regions:       opts.Regions,
		maxDump:       opts.MaxDump,
		memoryBackend: opts.MemoryBackend,
	}
	if s.logger == nil {
		s.logger = slog.Default()
	}
	if s.appCtx == nil {
		s.appCtx = context.Background()
	}
	s.routes()
	return s, nil
}

// Handler returns the root handler with middleware.
func (s *Server) Handler() http.Handler {
	return s.recover(s.requestID(s.logRequests(s.mux)))
}

func (s *Server) routes() {
	s.mux.HandleFunc("/", s.index)
	s.mux.Handle("/static/", http.FileServerFS(assets.Assets))
	s.mux.HandleFunc("/healthz", s.healthz)
	s.mux.HandleFunc("/readyz", s.readyz)
	s.mux.HandleFunc("/api/v1/log-sources", s.logSources)
	s.mux.HandleFunc("/api/v1/logs/recent", s.logsRecent)
	s.mux.HandleFunc("/api/v1/logs/stream", s.logsStream)
	s.mux.HandleFunc("/api/v1/memory", s.memoryRead)
	s.mux.HandleFunc("/api/v1/peripherals", s.peripheralsList)
	s.mux.HandleFunc("/api/v1/regions/", s.regionRegisters)
	s.mux.HandleFunc("/api/v1/registers", s.registersList)
	s.mux.HandleFunc("/api/v1/registers/", s.registerByPath)
	s.mux.HandleFunc("/api/v1/system/reboot", s.powerAction(power.ActionReboot))
	s.mux.HandleFunc("/api/v1/system/poweroff", s.powerAction(power.ActionPowerOff))
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.templates.ExecuteTemplate(w, "index.html", map[string]any{"Backend": s.memoryBackend, "PowerEnabled": s.powerEnabled})
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ready", "dependencies": map[string]string{"journal": "read-only follower configured"}})
}

func (s *Server) logSources(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	writeJSON(w, http.StatusOK, s.logBuf.Sources())
}

func (s *Server) logsRecent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	entries, err := s.logBuf.Recent(r.URL.Query().Get("source"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "unknown_source", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, entries)
}

func (s *Server) logsStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming_unsupported", "response flushing is not supported")
		return
	}
	sub, err := s.logBuf.Subscribe(r.URL.Query().Get("source"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "unknown_source", err.Error())
		return
	}
	defer sub.Close()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	if _, err := io.WriteString(w, ": connected\n\n"); err != nil {
		return
	}
	flusher.Flush()
	for {
		select {
		case <-s.appCtx.Done():
			return
		case <-r.Context().Done():
			return
		case <-sub.Done:
			return
		case <-ticker.C:
			if _, err := io.WriteString(w, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-sub.Ready:
			for _, msg := range sub.Take() {
				if s.appCtx.Err() != nil || r.Context().Err() != nil {
					return
				}
				b, _ := json.Marshal(msg)
				if _, err := fmt.Fprintf(w, "id: %d\nevent: log\ndata: %s\n\n", msg.ID, b); err != nil {
					return
				}
				flusher.Flush()
			}
		}
	}
}

func (s *Server) memoryRead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	q := r.URL.Query()
	startText, endText := q.Get("start"), q.Get("end")
	width, err := strconv.Atoi(defaultString(q.Get("width"), "8"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_width", "width must be numeric")
		return
	}
	start, err := memory.ParseUint(startText)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_address", err.Error())
		return
	}
	end, err := memory.ParseUint(endText)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_address", err.Error())
		return
	}
	length, err := memory.CheckRange(s.regions, start, end, width, s.maxDump, false)
	if err != nil {
		writeError(w, statusFor(err), codeFor(err), err.Error())
		return
	}
	data, err := s.mem.Read(r.Context(), start, length)
	if err != nil {
		writeError(w, statusFor(err), codeFor(err), err.Error())
		return
	}
	dump, lines := memory.Hexdump(start, data)
	writeJSON(w, http.StatusOK, map[string]any{
		"start":      memory.FormatHex(start),
		"end":        memory.FormatHex(end),
		"width":      width,
		"byte_count": length,
		"dump":       dump,
		"lines":      lines,
	})
}

func (s *Server) registersList(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/v1/registers" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	writeJSON(w, http.StatusOK, s.regs.ReadAll(r.Context()))
}

func (s *Server) peripheralsList(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/v1/peripherals" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	writeJSON(w, http.StatusOK, s.regs.Catalog().Peripherals)
}

func (s *Server) regionRegisters(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/regions/")
	if !strings.HasSuffix(rest, "/registers") {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	path := strings.TrimSuffix(rest, "/registers")
	if path == "" || strings.Contains(path, "/") {
		http.NotFound(w, r)
		return
	}
	regs, err := s.regs.ReadRegion(r.Context(), path)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, regs)
}

func (s *Server) registerByPath(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/registers/")
	if path == "" || strings.Contains(path, "/") {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	reg, err := s.regs.ReadRegister(r.Context(), path)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, reg)
}

func (s *Server) powerAction(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			methodNotAllowed(w, http.MethodPost)
			return
		}
		if !s.powerEnabled || s.power == nil {
			writeError(w, http.StatusNotFound, "power_controls_disabled", "power controls are disabled")
			return
		}
		if err := validatePowerRequest(w, r); err != nil {
			return
		}
		var req struct {
			Confirm bool `json:"confirm"`
		}
		if err := decodeLimitedJSON(w, r, &req); err != nil {
			return
		}
		if !req.Confirm {
			writeError(w, http.StatusBadRequest, "confirmation_required", "confirm must be true")
			return
		}
		var err error
		switch action {
		case power.ActionReboot:
			err = s.power.Reboot(r.Context())
		case power.ActionPowerOff:
			err = s.power.PowerOff(r.Context())
		default:
			writeError(w, http.StatusInternalServerError, "power_request_failed", "invalid server action")
			return
		}
		if err != nil {
			switch {
			case errors.Is(err, power.ErrInProgress):
				writeError(w, http.StatusConflict, "power_action_in_progress", "a power action is already pending")
			case errors.Is(err, power.ErrUnavailable):
				writeError(w, http.StatusServiceUnavailable, "power_helper_unavailable", err.Error())
			default:
				writeError(w, http.StatusBadGateway, "power_request_failed", err.Error())
			}
			return
		}
		msg := "Host shutdown has been requested"
		if action == power.ActionReboot {
			msg = "Host reboot has been requested"
		}
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "accepted", "action": action, "message": msg})
	}
}

func validatePowerRequest(w http.ResponseWriter, r *http.Request) error {
	if ct := r.Header.Get("Content-Type"); ct == "" || !strings.HasPrefix(ct, "application/json") {
		writeError(w, http.StatusUnsupportedMediaType, "invalid_content_type", "Content-Type must be application/json")
		return errors.New("bad content type")
	}
	if r.Header.Get("X-Host-Control-Request") != "power-action" {
		writeError(w, http.StatusForbidden, "power_request_failed", "missing power action header")
		return errors.New("missing power header")
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		if !originMatchesRequest(origin, r) {
			writeError(w, http.StatusForbidden, "power_request_failed", "invalid origin")
			return errors.New("invalid origin")
		}
	}
	return nil
}

func originMatchesRequest(origin string, r *http.Request) bool {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return origin == scheme+"://"+r.Host
}

func decodeLimitedJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return err
	}
	if dec.Decode(&struct{}{}) != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body must contain one JSON object")
		return errors.New("extra json")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

func methodNotAllowed(w http.ResponseWriter, methods ...string) {
	w.Header().Set("Allow", strings.Join(methods, ", "))
	writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method is not allowed")
}

func statusFor(err error) int {
	if errors.Is(err, memory.ErrInvalidAddress) || errors.Is(err, memory.ErrInvalidWidth) {
		return http.StatusBadRequest
	}
	if errors.Is(err, memory.ErrForbiddenRange) {
		return http.StatusForbidden
	}
	if strings.Contains(err.Error(), "not found") {
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

func codeFor(err error) string {
	if errors.Is(err, memory.ErrInvalidWidth) {
		return "invalid_width"
	}
	if errors.Is(err, memory.ErrInvalidAddress) {
		return "invalid_address"
	}
	if errors.Is(err, memory.ErrForbiddenRange) {
		return "forbidden_range"
	}
	return "request_failed"
}

func defaultString(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

type requestIDKey struct{}

func (s *Server) requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := newRequestID()
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey{}, id)))
	})
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		s.logger.Info("request", "method", r.Method, "path", r.URL.Path, "duration", time.Since(start))
	})
}

func (s *Server) recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.logger.Error("panic recovered", "panic", rec)
				writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func newRequestID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}
