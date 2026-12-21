package hostinger

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fastGPUTiming shrinks the poll interval, retry backoff and create recovery window so
// tests do not wait in real time.
func fastGPUTiming(t *testing.T) {
	t.Helper()
	interval, delay, recovery := gpuPollInterval, gpuRetryBaseDelay, gpuCreateRecoveryTimeout
	gpuPollInterval, gpuRetryBaseDelay, gpuCreateRecoveryTimeout = time.Millisecond, time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { gpuPollInterval, gpuRetryBaseDelay, gpuCreateRecoveryTimeout = interval, delay, recovery })
}

// gpuReply is one scripted response of fakeGPUAPI.
type gpuReply struct {
	status int
	body   interface{}
}

var (
	gpuAccepted = gpuReply{http.StatusOK, map[string]string{"message": "Request accepted"}}
	gpuNotFound = gpuReply{http.StatusNotFound, map[string]string{"message": "[GPU:1009] Not found", "correlation_id": "c0ffee"}}
	gpuConflict = gpuReply{http.StatusConflict, map[string]string{"message": "Instance is not ready", "correlation_id": "c0ffee"}}
)

// fakeGPUAPI is a scripted stand-in for the GPU API. Every route answers from a function
// that receives how often the route has been called (starting at 1), so a test can
// describe an instance moving through its states request by request.
type fakeGPUAPI struct {
	t      *testing.T
	server *httptest.Server

	mu     sync.Mutex
	calls  map[string]int
	bodies []map[string]interface{}

	routes map[string]func(call int) gpuReply
}

func newFakeGPUAPI(t *testing.T, routes map[string]func(call int) gpuReply) *fakeGPUAPI {
	t.Helper()
	api := &fakeGPUAPI{t: t, calls: map[string]int{}, routes: routes}
	api.server = httptest.NewServer(http.HandlerFunc(api.handle))
	t.Cleanup(api.server.Close)
	return api
}

func (api *fakeGPUAPI) handle(w http.ResponseWriter, r *http.Request) {
	route := r.Method + " " + r.URL.Path

	api.mu.Lock()
	api.calls[route]++
	call := api.calls[route]
	if r.Body != nil && r.Method == http.MethodPost {
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			api.t.Errorf("%s: invalid JSON body: %v", route, err)
		}
		api.bodies = append(api.bodies, body)
	}
	api.mu.Unlock()

	if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
		api.t.Errorf("%s: unexpected Authorization header %q", route, got)
	}

	answer, ok := api.routes[route]
	if !ok {
		api.t.Errorf("unexpected request: %s", route)
		w.WriteHeader(http.StatusNotImplemented)
		return
	}
	reply := answer(call)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(reply.status)
	if err := json.NewEncoder(w).Encode(reply.body); err != nil {
		api.t.Errorf("%s: failed to write response: %v", route, err)
	}
}

func (api *fakeGPUAPI) client() *HostingerClient {
	return newTestClient(api.server)
}

// count returns how often a route such as "GET /api/gpu/v1/instances" was requested.
func (api *fakeGPUAPI) count(route string) int {
	api.mu.Lock()
	defer api.mu.Unlock()
	return api.calls[route]
}

func always(reply gpuReply) func(int) gpuReply {
	return func(int) gpuReply { return reply }
}

// sequence answers with one reply per call and keeps repeating the last one.
func sequence(replies ...gpuReply) func(int) gpuReply {
	return func(call int) gpuReply {
		if call > len(replies) {
			call = len(replies)
		}
		return replies[call-1]
	}
}

func TestGPUClient_DecodesCatalog(t *testing.T) {
	// Shapes taken from live responses: region.name is null, byte counts exceed 32 bits.
	api := newFakeGPUAPI(t, map[string]func(int) gpuReply{
		"GET /api/gpu/v1/pools": always(gpuReply{http.StatusOK, json.RawMessage(`[
			{"id":23,"name":"NVIDIA GeForce RTX 4090 (NL1)","gpus":1,"vram":25769803776,"is_available":true,
			 "region":{"id":9,"name":null,"city":"Amsterdam","country":"NL"}},
			{"id":99,"name":"No region","gpus":2,"vram":206158430208,"is_available":false,"region":null}
		]`)}),
		"GET /api/gpu/v1/pools/23/instances": always(gpuReply{http.StatusOK, json.RawMessage(`[
			{"id":168,"name":"Medium","description":null,"cpu_cores":4,"ram":8589934592,"storage":107374182400,"price_per_hour":42}
		]`)}),
		"GET /api/gpu/v1/pools/23/instances/168/os-templates": always(gpuReply{http.StatusOK, json.RawMessage(`[
			{"id":1,"name":"Ubuntu 24.04","kb_url":"http://www.ubuntu.com"}
		]`)}),
	})
	client := api.client()
	ctx := context.Background()

	pools, err := client.ListGPUPools(ctx)
	if err != nil {
		t.Fatalf("ListGPUPools failed: %v", err)
	}
	if len(pools) != 2 || pools[0].VRAM != 25769803776 || pools[0].Region.Name != nil || pools[0].Region.Country != "NL" || pools[1].Region != nil {
		t.Errorf("unexpected pools: %+v", pools)
	}

	types, err := client.ListGPUInstanceTypes(ctx, 23)
	if err != nil {
		t.Fatalf("ListGPUInstanceTypes failed: %v", err)
	}
	if len(types) != 1 || types[0].ID != 168 || types[0].Storage != 107374182400 || types[0].Description != nil {
		t.Errorf("unexpected instance types: %+v", types)
	}

	templates, err := client.ListGPUOSTemplates(ctx, 23, 168)
	if err != nil {
		t.Fatalf("ListGPUOSTemplates failed: %v", err)
	}
	if len(templates) != 1 || templates[0].ID != 1 || templates[0].Name != "Ubuntu 24.04" {
		t.Errorf("unexpected OS templates: %+v", templates)
	}
}

func TestGPUClient_ErrorCarriesMessageFieldsAndCorrelationID(t *testing.T) {
	api := newFakeGPUAPI(t, map[string]func(int) gpuReply{
		"POST /api/gpu/v1/instances": always(gpuReply{http.StatusUnprocessableEntity, json.RawMessage(`{
			"message": "The name has already been taken. (and 1 more error)",
			"errors": {"os_template_id": ["The selected os template id is invalid."], "name": ["The name has already been taken."]},
			"correlation_id": "26a91bd9"
		}`)}),
	})

	err := api.client().CreateGPUInstance(context.Background(), GPUCreateInstanceRequest{Name: "train-1"})
	if err == nil {
		t.Fatal("expected an error")
	}
	want := "POST /api/gpu/v1/instances failed (HTTP 422): The name has already been taken. (and 1 more error)" +
		"; name: The name has already been taken.; os_template_id: The selected os template id is invalid. (correlation ID 26a91bd9)"
	if err.Error() != want {
		t.Errorf("unexpected error message:\n got: %s\nwant: %s", err, want)
	}
	if errors.Is(err, ErrNotFound) || errors.Is(err, errGPUConflict) {
		t.Errorf("a 422 must match neither ErrNotFound nor errGPUConflict")
	}
	if api.count("POST /api/gpu/v1/instances") != 1 {
		t.Errorf("a rejected POST must not be retried")
	}
}

func TestGPUClient_NotFoundAndConflict(t *testing.T) {
	api := newFakeGPUAPI(t, map[string]func(int) gpuReply{
		"GET /api/gpu/v1/instances/1":             always(gpuNotFound),
		"GET /api/gpu/v1/instances/1/credentials": always(gpuConflict),
	})
	client := api.client()

	if _, err := client.GetGPUInstance(context.Background(), 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
	_, err := client.GetGPUInstanceCredentials(context.Background(), 1)
	if !errors.Is(err, errGPUConflict) {
		t.Errorf("expected errGPUConflict, got %v", err)
	}
	if !strings.Contains(err.Error(), "Instance is not ready") {
		t.Errorf("expected the API message in %q", err)
	}
}

func TestGPUClient_RetriesTransientFailures(t *testing.T) {
	fastGPUTiming(t)
	rateLimited := gpuReply{http.StatusTooManyRequests, map[string]string{"message": "Too Many Attempts."}}
	serverError := gpuReply{http.StatusInternalServerError, map[string]string{"message": "Error message"}}

	api := newFakeGPUAPI(t, map[string]func(int) gpuReply{
		// A rate-limited request was not processed, so even a POST is sent again.
		"POST /api/gpu/v1/instances": sequence(rateLimited, gpuAccepted),
		// Reads are repeated on server errors.
		"GET /api/gpu/v1/instances": sequence(serverError, serverError, gpuReply{http.StatusOK, []GPUInstance{}}),
		// A delete that failed on the server may have taken effect and is not repeated.
		"DELETE /api/gpu/v1/instances/7": always(serverError),
		// A read that keeps failing gives up after gpuMaxAttempts.
		"GET /api/gpu/v1/pools": always(serverError),
	})
	client := api.client()
	ctx := context.Background()

	if err := client.CreateGPUInstance(ctx, GPUCreateInstanceRequest{Name: "train-1"}); err != nil {
		t.Errorf("expected the rate-limited create to succeed on retry, got %v", err)
	}
	if got := api.count("POST /api/gpu/v1/instances"); got != 2 {
		t.Errorf("expected 2 create requests, got %d", got)
	}

	if _, err := client.ListGPUInstances(ctx); err != nil {
		t.Errorf("expected the list to succeed on retry, got %v", err)
	}
	if got := api.count("GET /api/gpu/v1/instances"); got != 3 {
		t.Errorf("expected 3 list requests, got %d", got)
	}

	if err := client.DeleteGPUInstance(ctx, 7); err == nil {
		t.Errorf("expected the failed delete to be reported")
	}
	if got := api.count("DELETE /api/gpu/v1/instances/7"); got != 1 {
		t.Errorf("expected exactly 1 delete request, got %d", got)
	}

	if _, err := client.ListGPUPools(ctx); err == nil {
		t.Errorf("expected the persistent failure to be reported")
	}
	if got := api.count("GET /api/gpu/v1/pools"); got != gpuMaxAttempts {
		t.Errorf("expected %d attempts, got %d", gpuMaxAttempts, got)
	}
}

func TestNewGPUAPIError_RetryAfterAndFallbacks(t *testing.T) {
	response := func(retryAfter string) *http.Response {
		resp := &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{}}
		resp.Header.Set("Retry-After", retryAfter)
		resp.Header.Set("X-Correlation-Id", "from-header")
		return resp
	}

	if got := newGPUAPIError("GET", "/x", response("7"), nil).retryAfter; got != 7*time.Second {
		t.Errorf("expected Retry-After of 7s, got %s", got)
	}
	if got := newGPUAPIError("GET", "/x", response("86400"), nil).retryAfter; got != gpuRetryMaxDelay {
		t.Errorf("expected Retry-After to be capped at %s, got %s", gpuRetryMaxDelay, got)
	}

	// A body that is not the documented JSON shape is reported as-is, and the correlation
	// ID is taken from the response header.
	err := newGPUAPIError("GET", "/x", response(""), []byte("<html>Bad Gateway</html>\n"))
	if want := "GET /x failed (HTTP 429): <html>Bad Gateway</html> (correlation ID from-header)"; err.Error() != want {
		t.Errorf("unexpected error message:\n got: %s\nwant: %s", err, want)
	}
}
