package web

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"host-control/internal/logstream"
	"host-control/internal/memory"
	"host-control/internal/power"
	"host-control/internal/registers"
)

func testServer(t *testing.T) *Server {
	return testServerWithOptions(t, context.Background(), false, nil)
}

func testServerWithContext(t *testing.T, appCtx context.Context) *Server {
	return testServerWithOptions(t, appCtx, false, nil)
}

func testServerWithOptions(t *testing.T, appCtx context.Context, powerEnabled bool, powerController power.Controller) *Server {
	t.Helper()
	regions := []memory.Region{{ID: "r", Name: "R", Start: 0x80000000, Length: 0x100, Readable: true, Writable: true}}
	mem := memory.NewFakeAccessor(regions)
	if err := mem.WriteValue(context.Background(), 0x80000000, 32, 2); err != nil {
		t.Fatal(err)
	}
	regSvc, err := registers.NewService(registers.Catalog{
		SchemaVersion: 1,
		Defaults:      registers.Defaults{WidthBits: 32, Display: "hex"},
		Peripherals: []registers.Peripheral{{
			ID: "receiver", Name: "Receiver",
			Regions: []registers.Region{{
				ID: "control", Name: "Control Registers", BaseAddress: registers.HexUint64(0x80000000), Size: registers.HexUint64(0x100),
				Registers: []registers.Register{{Name: "STATUS", Offset: registers.HexUint64(0)}},
			}},
		}},
	}, mem)
	if err != nil {
		t.Fatal(err)
	}
	b := logstream.NewBroker(10, 2, []logstream.Source{{ID: "mission", Name: "Mission", SystemdUnit: "mission.service", Enabled: true}})
	s, err := New(Options{AppContext: appCtx, Logs: b, Memory: mem, Registers: regSvc, Power: powerController, PowerEnabled: powerEnabled, Regions: regions, MaxDump: 64, MemoryBackend: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestMemoryHandler(t *testing.T) {
	s := testServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/memory?start=0x80000000&end=0x8000000f&width=32", nil)
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["byte_count"].(float64) != 16 {
		t.Fatalf("bad response %v", got)
	}
}

func TestMemoryHandlerFailure(t *testing.T) {
	s := testServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/memory?start=0x80000001&end=0x80000004&width=32", nil)
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "invalid_address") {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestRegisterReadOnlyCatalogEndpoints(t *testing.T) {
	s := testServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/peripherals", nil)
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "receiver.control.status") {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/registers/receiver.control.status", nil)
	rr = httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"address":"0x80000000"`) || !strings.Contains(rr.Body.String(), `"value":"0x00000002"`) {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/regions/receiver.control/registers", nil)
	rr = httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "STATUS") {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestRegisterEndpointsRejectWritesAndUnknownPaths(t *testing.T) {
	s := testServer(t)
	for _, method := range []string{http.MethodPut, http.MethodPost, http.MethodPatch, http.MethodDelete} {
		req := httptest.NewRequest(method, "/api/v1/registers/receiver.control.status", strings.NewReader(`{"value":"0x1"}`))
		rr := httptest.NewRecorder()
		s.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s status=%d body=%s", method, rr.Code, rr.Body.String())
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/registers/receiver.control.missing", nil)
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestRenderedHTMLHasNoRegisterWriteControls(t *testing.T) {
	s := testServer(t)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	body := rr.Body.String()
	for _, forbidden := range []string{"Apply", "Save", "Write", "confirm_write", "Register Control"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("rendered HTML contains write/control text %q", forbidden)
		}
	}
}

func TestPowerButtonsHiddenWhenDisabledAndShownWhenEnabled(t *testing.T) {
	disabled := testServer(t)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rr := httptest.NewRecorder()
	disabled.Handler().ServeHTTP(rr, req)
	if strings.Contains(rr.Body.String(), "rebootHost") || strings.Contains(rr.Body.String(), "powerModal") {
		t.Fatal("power controls rendered while disabled")
	}
	enabled := testServerWithOptions(t, context.Background(), true, &power.FakeController{})
	rr = httptest.NewRecorder()
	enabled.Handler().ServeHTTP(rr, req)
	body := rr.Body.String()
	for _, want := range []string{"rebootHost", "poweroffHost", "powerModal", "All applications on this host will stop"} {
		if !strings.Contains(body, want) {
			t.Fatalf("enabled UI missing %q", want)
		}
	}
	if strings.Contains(body, "command") {
		t.Fatal("rendered UI contains arbitrary command input")
	}
}

func TestPowerPostSuccess(t *testing.T) {
	fake := &power.FakeController{}
	s := testServerWithOptions(t, context.Background(), true, fake)
	for _, tc := range []struct{ path, action string }{
		{"/api/v1/system/reboot", power.ActionReboot},
		{"/api/v1/system/poweroff", power.ActionPowerOff},
	} {
		req := powerRequest(http.MethodPost, tc.path, `{"confirm":true}`)
		rr := httptest.NewRecorder()
		s.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusAccepted {
			t.Fatalf("%s status=%d body=%s", tc.path, rr.Code, rr.Body.String())
		}
		if !strings.Contains(rr.Body.String(), tc.action) {
			t.Fatalf("response missing action: %s", rr.Body.String())
		}
	}
	if got := strings.Join(fake.Actions, ","); got != "reboot,poweroff" {
		t.Fatalf("actions=%s", got)
	}
}

func TestPowerRequestValidation(t *testing.T) {
	s := testServerWithOptions(t, context.Background(), true, &power.FakeController{})
	cases := []struct {
		name string
		req  *http.Request
		code int
	}{
		{"get", powerRequest(http.MethodGet, "/api/v1/system/reboot", ""), http.StatusMethodNotAllowed},
		{"missing confirm", powerRequest(http.MethodPost, "/api/v1/system/reboot", `{}`), http.StatusBadRequest},
		{"false confirm", powerRequest(http.MethodPost, "/api/v1/system/reboot", `{"confirm":false}`), http.StatusBadRequest},
		{"unknown field", powerRequest(http.MethodPost, "/api/v1/system/reboot", `{"confirm":true,"command":"x"}`), http.StatusBadRequest},
		{"bad content type", httptest.NewRequest(http.MethodPost, "/api/v1/system/reboot", strings.NewReader(`{"confirm":true}`)), http.StatusUnsupportedMediaType},
		{"missing header", func() *http.Request {
			r := httptest.NewRequest(http.MethodPost, "/api/v1/system/reboot", strings.NewReader(`{"confirm":true}`))
			r.Header.Set("Content-Type", "application/json")
			return r
		}(), http.StatusForbidden},
		{"bad origin", func() *http.Request {
			r := powerRequest(http.MethodPost, "/api/v1/system/reboot", `{"confirm":true}`)
			r.Header.Set("Origin", "http://evil.example")
			return r
		}(), http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr := httptest.NewRecorder()
			s.Handler().ServeHTTP(rr, tc.req)
			if rr.Code != tc.code {
				t.Fatalf("status=%d body=%s want %d", rr.Code, rr.Body.String(), tc.code)
			}
		})
	}
}

func TestPowerDisabledAndControllerErrors(t *testing.T) {
	disabled := testServer(t)
	req := powerRequest(http.MethodPost, "/api/v1/system/reboot", `{"confirm":true}`)
	rr := httptest.NewRecorder()
	disabled.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusNotFound || !strings.Contains(rr.Body.String(), "power_controls_disabled") {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	for _, tc := range []struct {
		err  error
		code int
		text string
	}{
		{power.ErrUnavailable, http.StatusServiceUnavailable, "power_helper_unavailable"},
		{power.ErrInProgress, http.StatusConflict, "power_action_in_progress"},
		{context.DeadlineExceeded, http.StatusBadGateway, "power_request_failed"},
	} {
		s := testServerWithOptions(t, context.Background(), true, &power.FakeController{Err: tc.err})
		req = powerRequest(http.MethodPost, "/api/v1/system/reboot", `{"confirm":true}`)
		rr = httptest.NewRecorder()
		s.Handler().ServeHTTP(rr, req)
		if rr.Code != tc.code || !strings.Contains(rr.Body.String(), tc.text) {
			t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
		}
	}
}

func powerRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Host-Control-Request", "power-action")
	req.Header.Set("Origin", "http://example.com")
	req.Host = "example.com"
	return req
}

func TestSSEHeadersAndStreaming(t *testing.T) {
	s := testServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/api/v1/logs/stream", nil).WithContext(ctx)
	rr := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		s.Handler().ServeHTTP(rr, req)
		close(done)
	}()
	time.Sleep(20 * time.Millisecond)
	s.logs.Publish(logstream.Entry{SourceID: "mission", SourceName: "Mission", Unit: "mission.service", Timestamp: time.Unix(1, 0), Priority: 6, Message: "hello"})
	time.Sleep(20 * time.Millisecond)
	cancel()
	<-done
	if ct := rr.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content-type=%q", ct)
	}
	if !strings.Contains(rr.Body.String(), "event: log") {
		t.Fatalf("body=%s", rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"source_id":"mission"`) {
		t.Fatalf("body=%s", rr.Body.String())
	}
}

func TestSSEExitsWhenApplicationContextCanceled(t *testing.T) {
	appCtx, cancelApp := context.WithCancel(context.Background())
	s := testServerWithContext(t, appCtx)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/logs/stream", nil)
	rr := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		s.Handler().ServeHTTP(rr, req)
		close(done)
	}()
	time.Sleep(20 * time.Millisecond)
	cancelApp()
	select {
	case <-done:
	case <-time.After(250 * time.Millisecond):
		t.Fatal("SSE handler did not return after application context cancellation")
	}
}

func TestHTTPShutdownCompletesWithActiveSSE(t *testing.T) {
	appCtx, cancelApp := context.WithCancel(context.Background())
	s := testServerWithContext(t, appCtx)
	ts := httptest.NewUnstartedServer(s.Handler())
	ts.Config.BaseContext = func(net.Listener) context.Context { return appCtx }
	ts.Start()
	defer ts.Close()

	resp, err := ts.Client().Get(ts.URL + "/api/v1/logs/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	cancelApp()
	s.logs.Close()
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), time.Second)
	defer cancelShutdown()
	if err := ts.Config.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("shutdown failed with active SSE: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
}

func TestLogSourcesAndUnknownFilter(t *testing.T) {
	s := testServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/log-sources", nil)
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "mission.service") {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/logs/recent?source=unknown", nil)
	rr = httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "unknown_source") {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestNoMissionProcessControlRoutes(t *testing.T) {
	s := testServer(t)
	for _, path := range []string{"/api/v1/process/status", "/api/v1/process/start", "/api/v1/process/stop", "/api/v1/process/restart"} {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		rr := httptest.NewRecorder()
		s.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusNotFound && rr.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s returned %d", path, rr.Code)
		}
	}
}
