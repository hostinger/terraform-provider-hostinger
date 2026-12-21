package hostinger

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
)

// gpuPollInterval is how often the API is polled while waiting for an instance to change.
// At 10s a waiting resource uses 6 of the 90 requests per minute the API allows.
var gpuPollInterval = 10 * time.Second

// gpuCreateRecoveryTimeout is how long a new instance is looked for after a create request
// whose outcome is unknown. Against the live API such an instance was listed within 15s.
var gpuCreateRecoveryTimeout = 2 * time.Minute

// errGPUTimeout reports that a wait ran into the resource timeout.
var errGPUTimeout = errors.New("timed out")

var (
	gpuInstanceNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	gpuPublicKeyPattern    = regexp.MustCompile(`^\S(.*\S)?$`)
)

func resourceHostingerGPUInstance() *schema.Resource {
	return &schema.Resource{
		CreateContext: resourceHostingerGPUInstanceCreate,
		ReadContext:   resourceHostingerGPUInstanceRead,
		DeleteContext: resourceHostingerGPUInstanceDelete,
		Importer: &schema.ResourceImporter{
			StateContext: resourceHostingerGPUInstanceImport,
		},
		Timeouts: &schema.ResourceTimeout{
			Create: schema.DefaultTimeout(30 * time.Minute),
			Delete: schema.DefaultTimeout(15 * time.Minute),
		},
		// The GPU API has no update endpoint, so every argument forces a new instance.
		Schema: map[string]*schema.Schema{
			"name": {
				Type:        schema.TypeString,
				Required:    true,
				ForceNew:    true,
				Description: "Name of the instance, unique among the GPU instances of the account. 3-128 letters, numbers, dashes and underscores.",
				ValidateFunc: validation.All(
					validation.StringLenBetween(3, 128),
					validation.StringMatch(gpuInstanceNamePattern, "may only contain letters, numbers, dashes and underscores"),
				),
			},
			"pool_instance_id": {
				Type:         schema.TypeInt,
				Required:     true,
				ForceNew:     true,
				Description:  "ID of the instance type to run, from the `hostinger_gpu_instance_types` data source.",
				ValidateFunc: validation.IntAtLeast(1),
			},
			"os_template_id": {
				Type:         schema.TypeInt,
				Required:     true,
				ForceNew:     true,
				Description:  "ID of the OS template to install, from the `hostinger_gpu_os_templates` data source.",
				ValidateFunc: validation.IntAtLeast(1),
			},
			"public_keys": {
				Type:        schema.TypeSet,
				Optional:    true,
				Computed:    true,
				ForceNew:    true,
				MaxItems:    10,
				Description: "SSH public keys (OpenSSH format) to add to the instance when it is created. If omitted, the keys found on the instance are recorded.",
				Elem: &schema.Schema{
					Type: schema.TypeString,
					ValidateFunc: validation.All(
						validation.StringLenBetween(1, 2048),
						validation.StringMatch(gpuPublicKeyPattern, "must not have leading or trailing whitespace; wrap file() in trimspace()"),
					),
				},
			},
			// Output attributes:
			"status": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "Current status of the instance (e.g. running, insufficient_funds, error).",
			},
			"pool_id": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "ID of the GPU pool the instance runs in.",
			},
			"ssh_hostname": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "Hostname to connect to over SSH. Empty while the instance is not provisioned.",
			},
			"ssh_port": {
				Type:        schema.TypeInt,
				Computed:    true,
				Description: "Port to connect to over SSH. 0 while the instance is not provisioned.",
			},
			"ssh_username": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "Username to connect with over SSH. Empty while the instance is not provisioned.",
			},
			"ssh_password": {
				Type:        schema.TypeString,
				Computed:    true,
				Sensitive:   true,
				Description: "Password of the SSH user. Empty while the instance is not provisioned.",
			},
		},
	}
}

func resourceHostingerGPUInstanceCreate(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	client := m.(*HostingerClient)
	deadline := time.Now().Add(d.Timeout(schema.TimeoutCreate))

	req := GPUCreateInstanceRequest{
		PoolInstanceID: d.Get("pool_instance_id").(int),
		OSTemplateID:   d.Get("os_template_id").(int),
		Name:           d.Get("name").(string),
	}
	for _, key := range d.Get("public_keys").(*schema.Set).List() {
		req.PublicKeys = append(req.PublicKeys, key.(string))
	}
	sort.Strings(req.PublicKeys)

	// The create endpoint returns no instance ID. Remember which instances exist now, so
	// that the new one can be told apart from an older instance that had the same name.
	existing, err := client.ListGPUInstances(ctx)
	if err != nil {
		return diag.FromErr(fmt.Errorf("failed to list GPU instances: %w", err))
	}
	known := make(map[int]bool, len(existing))
	for _, instance := range existing {
		known[instance.ID] = true
	}

	var diags diag.Diagnostics
	listTimeout := time.Until(deadline)
	createErr := client.CreateGPUInstance(ctx, req)
	if createErr != nil {
		if !gpuCreateOutcomeUnknown(createErr) {
			return diag.FromErr(fmt.Errorf("failed to create GPU instance: %w", createErr))
		}
		// A server error or a broken connection does not say whether the request took
		// effect: the API has been observed to answer 500 and create the instance anyway.
		// Look for the instance for a moment instead of leaving it running untracked.
		listTimeout = min(listTimeout, gpuCreateRecoveryTimeout)
	}

	id, err := waitForGPUInstanceListed(ctx, client, req.Name, known, listTimeout)
	if err != nil && createErr != nil {
		return diag.Errorf("failed to create GPU instance: %s. No instance named %q showed up afterwards; "+
			"should one appear later it is billed hourly, so delete it or import it", createErr, req.Name)
	}
	if err != nil {
		return diag.Errorf("the API accepted GPU instance %q, but it did not show up in the instance list, so it is not tracked in state. "+
			"If it was created it is billed hourly: check your GPU instances, then delete it or import it. Cause: %s", req.Name, err)
	}
	// Track the instance from here on, so that a failure below leaves it tainted in state
	// rather than running unnoticed.
	d.SetId(strconv.Itoa(id))
	if createErr != nil {
		diags = append(diags, diag.Diagnostic{
			Severity: diag.Warning,
			Summary:  "GPU instance was created although the API reported an error",
			Detail:   fmt.Sprintf("The create request failed (%s), but instance %d named %q was created and is now tracked.", createErr, id, req.Name),
		})
	}

	if _, err := waitForGPUInstance(ctx, client, id, time.Until(deadline), gpuInstanceReady(ctx, client)); err != nil {
		return append(diags, diag.FromErr(fmt.Errorf("GPU instance %d did not become ready: %w", id, err))...)
	}

	return append(diags, resourceHostingerGPUInstanceRead(ctx, d, m)...)
}

func resourceHostingerGPUInstanceRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	client := m.(*HostingerClient)

	id, err := strconv.Atoi(d.Id())
	if err != nil {
		return diag.FromErr(fmt.Errorf("invalid GPU instance ID %q: %w", d.Id(), err))
	}

	instance, err := client.GetGPUInstance(ctx, id)
	if errors.Is(err, ErrNotFound) || (err == nil && instance.Status == gpuStatusDestroyed) {
		// Deleted outside Terraform, or destroyed by Hostinger (e.g. the account ran out of credits).
		d.SetId("")
		return nil
	}
	if err != nil {
		return diag.FromErr(fmt.Errorf("failed to read GPU instance %d: %w", id, err))
	}

	credentials, err := client.GetGPUInstanceCredentials(ctx, id)
	if errors.Is(err, errGPUConflict) || errors.Is(err, ErrNotFound) {
		// Not provisioned, so there is nothing to connect to.
		credentials = &GPUInstanceCredentials{}
	} else if err != nil {
		return diag.FromErr(fmt.Errorf("failed to read credentials of GPU instance %d: %w", id, err))
	}

	values := map[string]interface{}{
		"name":             instance.Name,
		"pool_instance_id": instance.PoolInstance.ID,
		"os_template_id":   instance.OSTemplate.ID,
		"status":           instance.Status,
		"pool_id":          instance.Pool.ID,
		"ssh_hostname":     credentials.Hostname,
		"ssh_port":         credentials.Port,
		"ssh_username":     credentials.Username,
		"ssh_password":     credentials.Password,
	}
	// public_keys is only filled in while state holds none (an import, or an instance
	// created without keys). Keys that were configured are kept as written: they cannot be
	// changed after creation, and a difference in how the API echoes them back must never
	// plan the replacement of a running instance.
	if d.Get("public_keys").(*schema.Set).Len() == 0 {
		keys := make([]interface{}, 0, len(instance.SSHKeys))
		for _, key := range instance.SSHKeys {
			keys = append(keys, key.PublicKey)
		}
		values["public_keys"] = keys
	}
	for key, value := range values {
		if err := d.Set(key, value); err != nil {
			return diag.FromErr(fmt.Errorf("failed to set %s: %w", key, err))
		}
	}

	return nil
}

func resourceHostingerGPUInstanceDelete(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	client := m.(*HostingerClient)
	deadline := time.Now().Add(d.Timeout(schema.TimeoutDelete))

	id, err := strconv.Atoi(d.Id())
	if err != nil {
		return diag.FromErr(fmt.Errorf("invalid GPU instance ID %q: %w", d.Id(), err))
	}

	// The API rejects a delete while the instance is still `created` or while another
	// action holds the lock, so wait for that to pass first.
	instance, err := waitForGPUInstance(ctx, client, id, time.Until(deadline), func(instance *GPUInstance) (bool, error) {
		return gpuInstanceGoing(instance) || (instance.Status != gpuStatusCreated && instance.ActionLock != gpuActionLocked), nil
	})
	if err != nil {
		return diag.FromErr(fmt.Errorf("GPU instance %d did not become deletable: %w", id, err))
	}

	if !gpuInstanceGoing(instance) {
		if err := client.DeleteGPUInstance(ctx, id); err != nil && !errors.Is(err, ErrNotFound) {
			return diag.FromErr(fmt.Errorf("failed to delete GPU instance %d: %w", id, err))
		}
	}

	// The instance is destroyed asynchronously. Only report success once it is gone, so
	// that a finished destroy means billing has stopped and the name can be used again.
	_, err = waitForGPUInstance(ctx, client, id, time.Until(deadline), func(instance *GPUInstance) (bool, error) {
		return instance.Status == gpuStatusDestroyed, nil
	})
	if err != nil {
		return diag.FromErr(fmt.Errorf("GPU instance %d was not destroyed: %w", id, err))
	}

	d.SetId("")
	return nil
}

func resourceHostingerGPUInstanceImport(ctx context.Context, d *schema.ResourceData, m interface{}) ([]*schema.ResourceData, error) {
	if _, err := strconv.Atoi(d.Id()); err != nil {
		return nil, fmt.Errorf("invalid GPU instance import ID %q: expected a numeric instance ID", d.Id())
	}
	return []*schema.ResourceData{d}, nil
}

// gpuCreateOutcomeUnknown reports whether a failed create request may have taken effect.
// A 4xx response is a definite rejection; a 5xx response or an error without a response
// (timeout, broken connection) is not.
func gpuCreateOutcomeUnknown(err error) bool {
	var apiErr *gpuAPIError
	return !errors.As(err, &apiErr) || apiErr.StatusCode >= http.StatusInternalServerError
}

// gpuInstanceGoing reports whether the instance is already being destroyed or is gone.
func gpuInstanceGoing(instance *GPUInstance) bool {
	return instance.Status == gpuStatusDestroying || instance.Status == gpuStatusDestroyed
}

// gpuInstanceReady returns the check that a new instance has finished provisioning: it is
// running, no action holds the lock and its credentials are available. Any status other
// than the ones on the way to running ends the wait with an error.
func gpuInstanceReady(ctx context.Context, client *HostingerClient) func(*GPUInstance) (bool, error) {
	return func(instance *GPUInstance) (bool, error) {
		switch instance.Status {
		case gpuStatusCreated, gpuStatusCreating:
			return false, nil
		case gpuStatusRunning:
			if instance.ActionLock == gpuActionLocked {
				return false, nil
			}
			// The credentials endpoint answers 409 until the instance is provisioned.
			_, err := client.GetGPUInstanceCredentials(ctx, instance.ID)
			if errors.Is(err, errGPUConflict) {
				return false, nil
			}
			return err == nil, err
		}
		return false, fmt.Errorf("instance entered status %q", instance.Status)
	}
}

// waitForGPUInstanceListed polls the instance list until an instance with the given name
// appears that is not in known, and returns its ID.
func waitForGPUInstanceListed(ctx context.Context, client *HostingerClient, name string, known map[int]bool, timeout time.Duration) (int, error) {
	var id int
	err := gpuPoll(ctx, timeout, func(ctx context.Context) (bool, error) {
		instances, err := client.ListGPUInstances(ctx)
		if err != nil {
			return false, err
		}
		for _, instance := range instances {
			if instance.Name == name && !known[instance.ID] {
				id = instance.ID
				return true, nil
			}
		}
		return false, nil
	})
	return id, err
}

// waitForGPUInstance polls an instance until done reports true and returns the instance as
// last seen. An instance the API no longer knows is passed to done as destroyed. A failed
// wait names the last status seen.
func waitForGPUInstance(ctx context.Context, client *HostingerClient, id int, timeout time.Duration, done func(*GPUInstance) (bool, error)) (*GPUInstance, error) {
	var last *GPUInstance
	err := gpuPoll(ctx, timeout, func(ctx context.Context) (bool, error) {
		instance, err := client.GetGPUInstance(ctx, id)
		if errors.Is(err, ErrNotFound) {
			instance, err = &GPUInstance{ID: id, Status: gpuStatusDestroyed}, nil
		}
		if err != nil {
			return false, err
		}
		last = instance
		return done(instance)
	})
	if err != nil && last != nil {
		status := last.Status
		if last.ActionLock == gpuActionLocked && last.ActionLockReason != nil {
			status = fmt.Sprintf("%s, %s in progress", status, *last.ActionLockReason)
		}
		err = fmt.Errorf("%w (last status: %s)", err, status)
	}
	return last, err
}

// gpuPoll calls check every gpuPollInterval until it reports done, fails, or the timeout expires.
func gpuPoll(ctx context.Context, timeout time.Duration, check func(ctx context.Context) (bool, error)) error {
	pollCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	for {
		done, err := check(pollCtx)
		if err == nil && done {
			return nil
		}
		if err == nil {
			select {
			case <-time.After(gpuPollInterval):
				continue
			case <-pollCtx.Done():
				err = pollCtx.Err()
			}
		}
		// Report an expired wait as such, whether it ran out between two checks or cut one short.
		if ctx.Err() == nil && pollCtx.Err() != nil {
			return errGPUTimeout
		}
		return err
	}
}
