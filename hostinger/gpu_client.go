package hostinger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// GPU instance statuses and action lock values, as defined by GPU.V1.Instance.InstanceResource.
const (
	gpuStatusCreated    = "created"
	gpuStatusCreating   = "creating"
	gpuStatusRunning    = "running"
	gpuStatusDestroying = "destroying"
	gpuStatusDestroyed  = "destroyed"

	gpuActionLocked = "locked"
)

// errGPUConflict matches a 409 response: the instance is in a state that does not allow the operation.
var errGPUConflict = errors.New("conflict")

// gpuMaxAttempts bounds how often a single GPU API request is sent when it keeps failing transiently.
const gpuMaxAttempts = 4

// gpuRetryBaseDelay is the first backoff step between attempts; it doubles on every retry.
var gpuRetryBaseDelay = time.Second

// gpuRetryMaxDelay caps how long a Retry-After header can make a single retry wait.
const gpuRetryMaxDelay = time.Minute

// GPURegion mirrors GPU.V1.Region.RegionResource.
type GPURegion struct {
	ID      int     `json:"id"`
	Name    *string `json:"name"`
	City    string  `json:"city"`
	Country string  `json:"country"`
}

// GPUPool mirrors GPU.V1.Pool.PoolResource. VRAM is in bytes and exceeds 32 bits.
type GPUPool struct {
	ID          int        `json:"id"`
	Name        string     `json:"name"`
	GPUs        int        `json:"gpus"`
	VRAM        int64      `json:"vram"`
	IsAvailable bool       `json:"is_available"`
	Region      *GPURegion `json:"region"`
}

// GPUInstanceType mirrors GPU.V1.Pool.PoolInstanceResource. RAM and storage are in bytes and exceed 32 bits.
type GPUInstanceType struct {
	ID           int     `json:"id"`
	Name         string  `json:"name"`
	Description  *string `json:"description"`
	CPUCores     int     `json:"cpu_cores"`
	RAM          int64   `json:"ram"`
	Storage      int64   `json:"storage"`
	PricePerHour int     `json:"price_per_hour"`
}

// GPUOSTemplate mirrors GPU.V1.OsTemplate.OsTemplateResource.
type GPUOSTemplate struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	KBURL string `json:"kb_url"`
}

// GPUSSHKey mirrors GPU.V1.SshKey.SshKeyResource.
type GPUSSHKey struct {
	ID        int     `json:"id"`
	Name      *string `json:"name"`
	PublicKey string  `json:"public_key"`
}

// GPUInstance mirrors GPU.V1.Instance.InstanceResource. The list endpoint returns the
// same object without SSHKeys.
type GPUInstance struct {
	ID               int             `json:"id"`
	Name             string          `json:"name"`
	Status           string          `json:"status"`
	ActionLock       string          `json:"action_lock"`
	ActionLockReason *string         `json:"action_lock_reason"`
	Pool             GPUPool         `json:"pool"`
	PoolInstance     GPUInstanceType `json:"pool_instance"`
	OSTemplate       GPUOSTemplate   `json:"os_template"`
	SSHKeys          []GPUSSHKey     `json:"ssh_keys"`
}

// GPUInstanceCredentials mirrors GPU.V1.Instance.CredentialsResource.
type GPUInstanceCredentials struct {
	Hostname string `json:"hostname"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// GPUCreateInstanceRequest mirrors GPU.V1.Instance.StoreRequest.
type GPUCreateInstanceRequest struct {
	PoolInstanceID int      `json:"pool_instance_id"`
	OSTemplateID   int      `json:"os_template_id"`
	Name           string   `json:"name"`
	PublicKeys     []string `json:"public_keys,omitempty"`
}

// gpuAPIError is a failed GPU API response. It keeps the correlation ID, which Hostinger
// support needs to trace a request, and the per-field messages of a validation error.
type gpuAPIError struct {
	Method        string
	Path          string
	StatusCode    int
	Message       string
	FieldErrors   map[string][]interface{}
	CorrelationID string
	retryAfter    time.Duration
}

func (e *gpuAPIError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s failed (HTTP %d)", e.Method, e.Path, e.StatusCode)
	if e.Message != "" {
		fmt.Fprintf(&b, ": %s", e.Message)
	}
	if len(e.FieldErrors) > 0 {
		fields := make([]string, 0, len(e.FieldErrors))
		for field := range e.FieldErrors {
			fields = append(fields, field)
		}
		sort.Strings(fields)
		for _, field := range fields {
			for _, msg := range e.FieldErrors[field] {
				fmt.Fprintf(&b, "; %s: %v", field, msg)
			}
		}
	}
	if e.CorrelationID != "" {
		fmt.Fprintf(&b, " (correlation ID %s)", e.CorrelationID)
	}
	return b.String()
}

// Is lets callers match the status with errors.Is while keeping the full API message.
func (e *gpuAPIError) Is(target error) bool {
	switch target {
	case ErrNotFound:
		return e.StatusCode == http.StatusNotFound
	case errGPUConflict:
		return e.StatusCode == http.StatusConflict
	}
	return false
}

// gpuRequest sends one GPU API request and decodes a successful response into out.
//
// Transient failures are retried with exponential backoff, following the API's retry
// guidance: a 429 is retried for every method because a rate-limited request was not
// processed, while 5xx responses and transport errors are retried for GET only, as
// repeating a POST or DELETE that may have taken effect is not safe.
func (c *HostingerClient) gpuRequest(ctx context.Context, method, path string, body, out interface{}) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return fmt.Errorf("failed to encode %s %s request: %w", method, path, err)
		}
	}

	delay := gpuRetryBaseDelay
	for attempt := 1; ; attempt++ {
		err := c.gpuRequestOnce(ctx, method, path, payload, out)
		if err == nil || attempt == gpuMaxAttempts || ctx.Err() != nil || !gpuRetryable(method, err) {
			return err
		}

		wait := delay
		var apiErr *gpuAPIError
		if errors.As(err, &apiErr) && apiErr.retryAfter > 0 {
			wait = apiErr.retryAfter
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		delay *= 2
	}
}

func gpuRetryable(method string, err error) bool {
	var apiErr *gpuAPIError
	if !errors.As(err, &apiErr) {
		// Transport error: the request may or may not have reached the API.
		return method == http.MethodGet
	}
	switch apiErr.StatusCode {
	case http.StatusTooManyRequests:
		return true
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return method == http.MethodGet
	}
	return false
}

func (c *HostingerClient) gpuRequestOnce(ctx context.Context, method, path string, payload []byte, out interface{}) error {
	var reqBody io.Reader
	if payload != nil {
		reqBody = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reqBody)
	if err != nil {
		return err
	}
	c.addStandardHeaders(req)

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s failed: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("%s %s failed: could not read response: %w", method, path, err)
	}

	if resp.StatusCode != http.StatusOK {
		return newGPUAPIError(method, path, resp, respBody)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(respBody, out); err != nil {
		return fmt.Errorf("%s %s returned an unexpected response: %w", method, path, err)
	}
	return nil
}

func newGPUAPIError(method, path string, resp *http.Response, body []byte) *gpuAPIError {
	apiErr := &gpuAPIError{Method: method, Path: path, StatusCode: resp.StatusCode}

	var parsed struct {
		Message       string                   `json:"message"`
		Errors        map[string][]interface{} `json:"errors"`
		CorrelationID string                   `json:"correlation_id"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil {
		apiErr.Message = parsed.Message
		apiErr.FieldErrors = parsed.Errors
		apiErr.CorrelationID = parsed.CorrelationID
	} else {
		// Not the documented error shape (for example an HTML page from a gateway).
		apiErr.Message = strings.TrimSpace(string(body))
	}
	if apiErr.CorrelationID == "" {
		apiErr.CorrelationID = resp.Header.Get("X-Correlation-Id")
	}

	if seconds, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && seconds > 0 {
		apiErr.retryAfter = time.Duration(seconds) * time.Second
		if apiErr.retryAfter > gpuRetryMaxDelay {
			apiErr.retryAfter = gpuRetryMaxDelay
		}
	}
	return apiErr
}

// ListGPUPools returns every GPU pool.
func (c *HostingerClient) ListGPUPools(ctx context.Context) ([]GPUPool, error) {
	var pools []GPUPool
	if err := c.gpuRequest(ctx, http.MethodGet, "/api/gpu/v1/pools", nil, &pools); err != nil {
		return nil, err
	}
	return pools, nil
}

// ListGPUInstanceTypes returns the instance types a pool currently offers.
func (c *HostingerClient) ListGPUInstanceTypes(ctx context.Context, poolID int) ([]GPUInstanceType, error) {
	var types []GPUInstanceType
	path := fmt.Sprintf("/api/gpu/v1/pools/%d/instances", poolID)
	if err := c.gpuRequest(ctx, http.MethodGet, path, nil, &types); err != nil {
		return nil, err
	}
	return types, nil
}

// ListGPUOSTemplates returns the OS templates that can be installed on an instance type.
func (c *HostingerClient) ListGPUOSTemplates(ctx context.Context, poolID, poolInstanceID int) ([]GPUOSTemplate, error) {
	var templates []GPUOSTemplate
	path := fmt.Sprintf("/api/gpu/v1/pools/%d/instances/%d/os-templates", poolID, poolInstanceID)
	if err := c.gpuRequest(ctx, http.MethodGet, path, nil, &templates); err != nil {
		return nil, err
	}
	return templates, nil
}

// ListGPUInstances returns every GPU instance of the account.
func (c *HostingerClient) ListGPUInstances(ctx context.Context) ([]GPUInstance, error) {
	var instances []GPUInstance
	if err := c.gpuRequest(ctx, http.MethodGet, "/api/gpu/v1/instances", nil, &instances); err != nil {
		return nil, err
	}
	return instances, nil
}

// GetGPUInstance returns one GPU instance. A missing instance matches ErrNotFound.
func (c *HostingerClient) GetGPUInstance(ctx context.Context, id int) (*GPUInstance, error) {
	var instance GPUInstance
	path := fmt.Sprintf("/api/gpu/v1/instances/%d", id)
	if err := c.gpuRequest(ctx, http.MethodGet, path, nil, &instance); err != nil {
		return nil, err
	}
	return &instance, nil
}

// CreateGPUInstance requests a new GPU instance. The API accepts the request without
// returning the instance or its ID; the instance shows up in ListGPUInstances afterwards.
func (c *HostingerClient) CreateGPUInstance(ctx context.Context, req GPUCreateInstanceRequest) error {
	return c.gpuRequest(ctx, http.MethodPost, "/api/gpu/v1/instances", req, nil)
}

// DeleteGPUInstance requests the deletion of a GPU instance. The instance is destroyed
// asynchronously. The request matches errGPUConflict while the instance cannot be deleted.
func (c *HostingerClient) DeleteGPUInstance(ctx context.Context, id int) error {
	path := fmt.Sprintf("/api/gpu/v1/instances/%d", id)
	return c.gpuRequest(ctx, http.MethodDelete, path, nil, nil)
}

// GetGPUInstanceCredentials returns the SSH credentials of a GPU instance. The request
// matches errGPUConflict until the instance is provisioned.
func (c *HostingerClient) GetGPUInstanceCredentials(ctx context.Context, id int) (*GPUInstanceCredentials, error) {
	var credentials GPUInstanceCredentials
	path := fmt.Sprintf("/api/gpu/v1/instances/%d/credentials", id)
	if err := c.gpuRequest(ctx, http.MethodGet, path, nil, &credentials); err != nil {
		return nil, err
	}
	return &credentials, nil
}
