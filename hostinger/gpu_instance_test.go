package hostinger

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

const (
	gpuTestKey         = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA user@laptop"
	gpuTestKeyFromAPI  = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA"
	gpuTestInstanceURL = "/api/gpu/v1/instances/6325"
)

var gpuTestCredentials = gpuReply{http.StatusOK, GPUInstanceCredentials{
	Hostname: "instance1.hstgr.cloud", Port: 32091, Username: "ubuntu", Password: "MExrrK.LEmNS",
}}

// gpuTestInstance returns instance 6325 in the given status, optionally locked by an action.
func gpuTestInstance(status, lockReason string) gpuReply {
	instance := GPUInstance{
		ID:           6325,
		Name:         "train-1",
		Status:       status,
		ActionLock:   "unlocked",
		Pool:         GPUPool{ID: 23},
		PoolInstance: GPUInstanceType{ID: 168},
		OSTemplate:   GPUOSTemplate{ID: 1},
		SSHKeys:      []GPUSSHKey{{ID: 12, PublicKey: gpuTestKeyFromAPI}},
	}
	if lockReason != "" {
		instance.ActionLock = gpuActionLocked
		instance.ActionLockReason = &lockReason
	}
	return gpuReply{http.StatusOK, instance}
}

func gpuInstanceList(instances ...GPUInstance) gpuReply {
	return gpuReply{http.StatusOK, instances}
}

func gpuInstanceResourceData(t *testing.T, values map[string]interface{}) *schema.ResourceData {
	t.Helper()
	d := resourceHostingerGPUInstance().TestResourceData()
	for key, value := range values {
		if err := d.Set(key, value); err != nil {
			t.Fatalf("failed to set %s: %v", key, err)
		}
	}
	return d
}

func TestResourceHostingerGPUInstance_Schema(t *testing.T) {
	res := resourceHostingerGPUInstance()

	if err := res.InternalValidate(res.Schema, true); err != nil {
		t.Fatalf("schema validation failed: %s", err)
	}

	// There is no update endpoint, so every argument has to force a new instance.
	for _, field := range []string{"name", "pool_instance_id", "os_template_id", "public_keys"} {
		if !res.Schema[field].ForceNew {
			t.Errorf("expected %s to be ForceNew", field)
		}
	}
	for _, field := range []string{"status", "pool_id", "ssh_hostname", "ssh_port", "ssh_username", "ssh_password"} {
		if !res.Schema[field].Computed {
			t.Errorf("expected %s to be Computed", field)
		}
	}
	if !res.Schema["ssh_password"].Sensitive {
		t.Errorf("expected ssh_password to be Sensitive")
	}
}

func TestResourceHostingerGPUInstance_Validation(t *testing.T) {
	res := resourceHostingerGPUInstance()
	name := res.Schema["name"].ValidateFunc
	key := res.Schema["public_keys"].Elem.(*schema.Schema).ValidateFunc

	cases := []struct {
		field    string
		validate func(interface{}, string) ([]string, []error)
		value    string
		valid    bool
	}{
		{"name", name, "train-1", true},
		{"name", name, "Train_GPU-01", true},
		{"name", name, "ab", false},
		{"name", name, strings.Repeat("a", 129), false},
		{"name", name, "train 1", false},
		{"name", name, "train.1", false},
		{"public_keys", key, gpuTestKey, true},
		{"public_keys", key, "", false},
		{"public_keys", key, gpuTestKey + "\n", false},
		{"public_keys", key, " " + gpuTestKey, false},
		{"public_keys", key, "ssh-rsa " + strings.Repeat("A", 2048), false},
	}
	for _, tc := range cases {
		_, errs := tc.validate(tc.value, tc.field)
		if valid := len(errs) == 0; valid != tc.valid {
			t.Errorf("%s = %q: expected valid=%t, got errors %v", tc.field, tc.value, tc.valid, errs)
		}
	}
}

func TestGPUInstanceCreate_FindsInstanceByNameAndWaitsUntilReady(t *testing.T) {
	fastGPUTiming(t)

	// An earlier instance with the same name must not be mistaken for the new one.
	old := GPUInstance{ID: 5, Name: "train-1", Status: gpuStatusDestroyed}
	created := GPUInstance{ID: 6325, Name: "train-1", Status: gpuStatusCreated}

	api := newFakeGPUAPI(t, map[string]func(int) gpuReply{
		"GET /api/gpu/v1/instances": sequence(
			gpuInstanceList(old),          // before the create request
			gpuInstanceList(old),          // accepted, but not listed yet
			gpuInstanceList(old, created), // listed
		),
		"POST /api/gpu/v1/instances": always(gpuAccepted),
		"GET " + gpuTestInstanceURL: sequence(
			gpuTestInstance(gpuStatusCreated, ""),
			gpuTestInstance(gpuStatusCreating, "creating"),
			gpuTestInstance(gpuStatusRunning, "installing_template"),
			gpuTestInstance(gpuStatusRunning, ""),
		),
		"GET " + gpuTestInstanceURL + "/credentials": sequence(gpuConflict, gpuTestCredentials),
	})

	d := gpuInstanceResourceData(t, map[string]interface{}{
		"name":             "train-1",
		"pool_instance_id": 168,
		"os_template_id":   1,
		"public_keys":      []interface{}{gpuTestKey},
	})

	if diags := resourceHostingerGPUInstanceCreate(context.Background(), d, api.client()); diags.HasError() {
		t.Fatalf("create failed: %v", diags)
	}

	if d.Id() != "6325" {
		t.Errorf("expected ID 6325, got %q", d.Id())
	}
	if got := api.count("POST /api/gpu/v1/instances"); got != 1 {
		t.Errorf("expected exactly 1 create request, got %d", got)
	}
	wantBody := map[string]interface{}{
		"name":             "train-1",
		"pool_instance_id": float64(168),
		"os_template_id":   float64(1),
		"public_keys":      []interface{}{gpuTestKey},
	}
	if !reflect.DeepEqual(api.bodies[0], wantBody) {
		t.Errorf("unexpected create request body:\n got: %v\nwant: %v", api.bodies[0], wantBody)
	}

	want := map[string]interface{}{
		"status":       gpuStatusRunning,
		"pool_id":      23,
		"ssh_hostname": "instance1.hstgr.cloud",
		"ssh_port":     32091,
		"ssh_username": "ubuntu",
		"ssh_password": "MExrrK.LEmNS",
	}
	for key, value := range want {
		if got := d.Get(key); got != value {
			t.Errorf("expected %s = %v, got %v", key, value, got)
		}
	}
	// The API echoes the key back without its comment; the configured value must stay.
	if got := d.Get("public_keys").(*schema.Set).List(); !reflect.DeepEqual(got, []interface{}{gpuTestKey}) {
		t.Errorf("expected public_keys to stay as configured, got %v", got)
	}
}

func TestGPUInstanceCreate_FailedInstanceStaysTracked(t *testing.T) {
	fastGPUTiming(t)

	api := newFakeGPUAPI(t, map[string]func(int) gpuReply{
		"GET /api/gpu/v1/instances": sequence(
			gpuInstanceList(),
			gpuInstanceList(GPUInstance{ID: 6325, Name: "train-1", Status: gpuStatusCreating}),
		),
		"POST /api/gpu/v1/instances": always(gpuAccepted),
		"GET " + gpuTestInstanceURL: sequence(
			gpuTestInstance(gpuStatusCreating, "creating"),
			gpuTestInstance("error", ""),
		),
	})

	d := gpuInstanceResourceData(t, map[string]interface{}{"name": "train-1", "pool_instance_id": 168, "os_template_id": 1})
	diags := resourceHostingerGPUInstanceCreate(context.Background(), d, api.client())

	if !diags.HasError() || !strings.Contains(diags[0].Summary, `instance entered status "error"`) {
		t.Fatalf("expected the failed status to be reported, got %v", diags)
	}
	// The ID must be kept so that Terraform taints the instance and destroys it on the
	// next apply, instead of leaving it running and billed.
	if d.Id() != "6325" {
		t.Errorf("expected the failed instance to stay tracked, got ID %q", d.Id())
	}
}

// Observed against the live API: the create request was answered with HTTP 500
// "[GPU:9999] Request failed" and the instance was created all the same.
func TestGPUInstanceCreate_AdoptsInstanceCreatedDespiteServerError(t *testing.T) {
	fastGPUTiming(t)

	serverError := gpuReply{http.StatusInternalServerError, map[string]string{"message": "[GPU:9999] Request failed", "correlation_id": "36d1df99"}}
	api := newFakeGPUAPI(t, map[string]func(int) gpuReply{
		"GET /api/gpu/v1/instances": sequence(
			gpuInstanceList(),
			gpuInstanceList(GPUInstance{ID: 6325, Name: "train-1", Status: gpuStatusCreating}),
		),
		"POST /api/gpu/v1/instances":                 always(serverError),
		"GET " + gpuTestInstanceURL:                  always(gpuTestInstance(gpuStatusRunning, "")),
		"GET " + gpuTestInstanceURL + "/credentials": always(gpuTestCredentials),
	})

	d := gpuInstanceResourceData(t, map[string]interface{}{"name": "train-1", "pool_instance_id": 168, "os_template_id": 1})
	diags := resourceHostingerGPUInstanceCreate(context.Background(), d, api.client())

	if diags.HasError() {
		t.Fatalf("expected the instance to be adopted, got %v", diags)
	}
	if len(diags) != 1 || diags[0].Severity != diag.Warning || !strings.Contains(diags[0].Detail, "[GPU:9999] Request failed (correlation ID 36d1df99)") {
		t.Errorf("expected one warning that carries the API error, got %v", diags)
	}
	if d.Id() != "6325" {
		t.Errorf("expected ID 6325, got %q", d.Id())
	}
	if got := api.count("POST /api/gpu/v1/instances"); got != 1 {
		t.Errorf("a create request must never be repeated, got %d requests", got)
	}
}

func TestGPUInstanceCreate_ReportsFailedCreate(t *testing.T) {
	fastGPUTiming(t)

	cases := map[string]struct {
		reply            gpuReply
		looksForInstance bool
	}{
		"rejected": {
			gpuReply{http.StatusUnprocessableEntity, map[string]string{"message": "The name has already been taken."}}, false,
		},
		"server error and no instance appears": {
			gpuReply{http.StatusInternalServerError, map[string]string{"message": "[GPU:9999] Request failed"}}, true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			api := newFakeGPUAPI(t, map[string]func(int) gpuReply{
				"GET /api/gpu/v1/instances":  always(gpuInstanceList()),
				"POST /api/gpu/v1/instances": always(tc.reply),
			})

			d := gpuInstanceResourceData(t, map[string]interface{}{"name": "train-1", "pool_instance_id": 168, "os_template_id": 1})
			diags := resourceHostingerGPUInstanceCreate(context.Background(), d, api.client())

			if !diags.HasError() || !strings.Contains(diags[0].Summary, "failed to create GPU instance: POST /api/gpu/v1/instances failed") {
				t.Fatalf("expected the create error to be reported, got %v", diags)
			}
			if d.Id() != "" {
				t.Errorf("expected no instance to be tracked, got ID %q", d.Id())
			}
			// The list is read once before the request. It is read again only when the
			// request may have taken effect.
			if looked := api.count("GET /api/gpu/v1/instances") > 1; looked != tc.looksForInstance {
				t.Errorf("expected looking for the instance afterwards = %t, got %t", tc.looksForInstance, looked)
			}
		})
	}
}

func TestWaitForGPUInstanceListed_TimesOutWhenOnlyKnownInstancesMatch(t *testing.T) {
	fastGPUTiming(t)

	api := newFakeGPUAPI(t, map[string]func(int) gpuReply{
		"GET /api/gpu/v1/instances": always(gpuInstanceList(GPUInstance{ID: 5, Name: "train-1", Status: gpuStatusRunning})),
	})

	_, err := waitForGPUInstanceListed(context.Background(), api.client(), "train-1", map[int]bool{5: true}, 20*time.Millisecond)
	if !errors.Is(err, errGPUTimeout) {
		t.Fatalf("expected a timeout, got %v", err)
	}
}

func TestGPUInstanceRead_RemovesGoneInstanceFromState(t *testing.T) {
	cases := map[string]gpuReply{
		"not found": gpuNotFound,
		"destroyed": gpuTestInstance(gpuStatusDestroyed, ""),
	}
	for name, reply := range cases {
		t.Run(name, func(t *testing.T) {
			api := newFakeGPUAPI(t, map[string]func(int) gpuReply{"GET " + gpuTestInstanceURL: always(reply)})

			d := gpuInstanceResourceData(t, map[string]interface{}{"name": "train-1"})
			d.SetId("6325")

			if diags := resourceHostingerGPUInstanceRead(context.Background(), d, api.client()); diags.HasError() {
				t.Fatalf("read failed: %v", diags)
			}
			if d.Id() != "" {
				t.Errorf("expected the instance to be removed from state, got ID %q", d.Id())
			}
		})
	}
}

func TestGPUInstanceRead_ImportsArgumentsAndToleratesMissingCredentials(t *testing.T) {
	api := newFakeGPUAPI(t, map[string]func(int) gpuReply{
		"GET " + gpuTestInstanceURL:                  always(gpuTestInstance("insufficient_funds", "")),
		"GET " + gpuTestInstanceURL + "/credentials": always(gpuConflict),
	})

	// State as it is right after `terraform import`: only the ID is known.
	d := gpuInstanceResourceData(t, nil)
	d.SetId("6325")

	if diags := resourceHostingerGPUInstanceRead(context.Background(), d, api.client()); diags.HasError() {
		t.Fatalf("read failed: %v", diags)
	}

	want := map[string]interface{}{
		"name":             "train-1",
		"pool_instance_id": 168,
		"os_template_id":   1,
		"status":           "insufficient_funds",
		"ssh_hostname":     "",
		"ssh_port":         0,
		"ssh_password":     "",
	}
	for key, value := range want {
		if got := d.Get(key); got != value {
			t.Errorf("expected %s = %v, got %v", key, value, got)
		}
	}
	if got := d.Get("public_keys").(*schema.Set).List(); !reflect.DeepEqual(got, []interface{}{gpuTestKeyFromAPI}) {
		t.Errorf("expected public_keys to be taken from the instance, got %v", got)
	}
}

func TestGPUInstanceDelete_WaitsForLockAndUntilGone(t *testing.T) {
	fastGPUTiming(t)

	api := newFakeGPUAPI(t, map[string]func(int) gpuReply{
		"GET " + gpuTestInstanceURL: sequence(
			gpuTestInstance(gpuStatusRunning, "installing_template"), // not deletable yet
			gpuTestInstance(gpuStatusRunning, ""),                    // deletable
			gpuTestInstance(gpuStatusDestroying, "destroying"),       // delete accepted
			gpuNotFound, // gone
		),
		"DELETE " + gpuTestInstanceURL: always(gpuAccepted),
	})

	d := gpuInstanceResourceData(t, map[string]interface{}{"name": "train-1"})
	d.SetId("6325")

	if diags := resourceHostingerGPUInstanceDelete(context.Background(), d, api.client()); diags.HasError() {
		t.Fatalf("delete failed: %v", diags)
	}
	if got := api.count("DELETE " + gpuTestInstanceURL); got != 1 {
		t.Errorf("expected exactly 1 delete request, got %d", got)
	}
	if got := api.count("GET " + gpuTestInstanceURL); got != 4 {
		t.Errorf("expected the instance to be polled until it was gone (4 reads), got %d", got)
	}
	if d.Id() != "" {
		t.Errorf("expected the ID to be cleared, got %q", d.Id())
	}
}

func TestGPUInstanceDelete_DoesNotDeleteTwice(t *testing.T) {
	fastGPUTiming(t)

	// No DELETE route: the fake fails the test if a delete request is sent.
	api := newFakeGPUAPI(t, map[string]func(int) gpuReply{
		"GET " + gpuTestInstanceURL: sequence(gpuTestInstance(gpuStatusDestroying, "destroying"), gpuNotFound),
	})

	d := gpuInstanceResourceData(t, map[string]interface{}{"name": "train-1"})
	d.SetId("6325")

	if diags := resourceHostingerGPUInstanceDelete(context.Background(), d, api.client()); diags.HasError() {
		t.Fatalf("delete failed: %v", diags)
	}
	if d.Id() != "" {
		t.Errorf("expected the ID to be cleared, got %q", d.Id())
	}
}

func TestGPUInstanceDelete_ReportsRejectedDelete(t *testing.T) {
	fastGPUTiming(t)

	api := newFakeGPUAPI(t, map[string]func(int) gpuReply{
		"GET " + gpuTestInstanceURL:    always(gpuTestInstance("abuse", "")),
		"DELETE " + gpuTestInstanceURL: always(gpuConflict),
	})

	d := gpuInstanceResourceData(t, map[string]interface{}{"name": "train-1"})
	d.SetId("6325")

	diags := resourceHostingerGPUInstanceDelete(context.Background(), d, api.client())
	if !diags.HasError() || !strings.Contains(diags[0].Summary, "Instance is not ready") {
		t.Fatalf("expected the API's reason to be reported, got %v", diags)
	}
	if d.Id() != "6325" {
		t.Errorf("expected the instance to stay in state, got ID %q", d.Id())
	}
}

func TestWaitForGPUInstance_TimeoutNamesLastStatus(t *testing.T) {
	fastGPUTiming(t)

	api := newFakeGPUAPI(t, map[string]func(int) gpuReply{
		"GET " + gpuTestInstanceURL: always(gpuTestInstance(gpuStatusRunning, "installing_template")),
	})
	client := api.client()

	_, err := waitForGPUInstance(context.Background(), client, 6325, 20*time.Millisecond, gpuInstanceReady(context.Background(), client))
	want := "timed out (last status: running, installing_template in progress)"
	if err == nil || err.Error() != want {
		t.Fatalf("unexpected error:\n got: %v\nwant: %s", err, want)
	}
}

func TestResourceHostingerGPUInstanceImport(t *testing.T) {
	d := gpuInstanceResourceData(t, nil)

	d.SetId("6325")
	if _, err := resourceHostingerGPUInstanceImport(context.Background(), d, nil); err != nil {
		t.Errorf("expected a numeric ID to be accepted, got %v", err)
	}

	d.SetId("train-1")
	if _, err := resourceHostingerGPUInstanceImport(context.Background(), d, nil); err == nil {
		t.Errorf("expected a non-numeric ID to be rejected")
	}
}
