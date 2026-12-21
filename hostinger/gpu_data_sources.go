package hostinger

import (
	"context"
	"fmt"
	"strconv"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
)

// Byte counts (vram, ram, storage) use TypeFloat: TypeInt is a Go int, which is only 32
// bits wide on the 386 and arm builds the provider is released for, and these values
// need more. A float64 holds them exactly on every platform.

func dataSourceHostingerGPUPools() *schema.Resource {
	return &schema.Resource{
		ReadContext: dataSourceHostingerGPUPoolsRead,
		Schema: map[string]*schema.Schema{
			"pools": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "List of GPU pools, ordered by name. A pool serves GPUs of one model from a single region.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"id":           {Type: schema.TypeInt, Computed: true, Description: "ID of the pool."},
						"name":         {Type: schema.TypeString, Computed: true, Description: "Name of the pool."},
						"gpus":         {Type: schema.TypeInt, Computed: true, Description: "Number of GPUs per instance."},
						"vram":         {Type: schema.TypeFloat, Computed: true, Description: "Total VRAM in bytes."},
						"is_available": {Type: schema.TypeBool, Computed: true, Description: "Whether the pool currently has capacity for new instances."},
						"region_id":    {Type: schema.TypeInt, Computed: true, Description: "ID of the region the pool is served from (0 if unknown)."},
						"region_name":  {Type: schema.TypeString, Computed: true, Description: "Name of the region (may be empty)."},
						"city":         {Type: schema.TypeString, Computed: true, Description: "City the pool is served from."},
						"country":      {Type: schema.TypeString, Computed: true, Description: "ISO 3166-1 alpha-2 country code of the region."},
					},
				},
			},
		},
	}
}

func dataSourceHostingerGPUPoolsRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	client := m.(*HostingerClient)

	pools, err := client.ListGPUPools(ctx)
	if err != nil {
		return diag.FromErr(fmt.Errorf("failed to list GPU pools: %w", err))
	}

	result := make([]map[string]interface{}, len(pools))
	for i, pool := range pools {
		region := GPURegion{}
		if pool.Region != nil {
			region = *pool.Region
		}
		result[i] = map[string]interface{}{
			"id":           pool.ID,
			"name":         pool.Name,
			"gpus":         pool.GPUs,
			"vram":         float64(pool.VRAM),
			"is_available": pool.IsAvailable,
			"region_id":    region.ID,
			"region_name":  stringOrEmpty(region.Name),
			"city":         region.City,
			"country":      region.Country,
		}
	}

	if err := d.Set("pools", result); err != nil {
		return diag.FromErr(fmt.Errorf("failed to set pools: %w", err))
	}
	d.SetId("gpu_pools")
	return nil
}

func dataSourceHostingerGPUInstanceTypes() *schema.Resource {
	return &schema.Resource{
		ReadContext: dataSourceHostingerGPUInstanceTypesRead,
		Schema: map[string]*schema.Schema{
			"pool_id": {
				Type:         schema.TypeInt,
				Required:     true,
				Description:  "ID of the GPU pool to list instance types for.",
				ValidateFunc: validation.IntAtLeast(1),
			},
			"instance_types": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "List of instance types the pool currently offers, ordered by CPU core count.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"id":             {Type: schema.TypeInt, Computed: true, Description: "ID of the instance type, used as `pool_instance_id`."},
						"name":           {Type: schema.TypeString, Computed: true, Description: "Name of the instance type."},
						"description":    {Type: schema.TypeString, Computed: true, Description: "Description of the instance type."},
						"cpu_cores":      {Type: schema.TypeInt, Computed: true, Description: "Number of CPU cores."},
						"ram":            {Type: schema.TypeFloat, Computed: true, Description: "Total RAM in bytes."},
						"storage":        {Type: schema.TypeFloat, Computed: true, Description: "Total storage in bytes."},
						"price_per_hour": {Type: schema.TypeInt, Computed: true, Description: "Hourly price in credits."},
					},
				},
			},
		},
	}
}

func dataSourceHostingerGPUInstanceTypesRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	client := m.(*HostingerClient)
	poolID := d.Get("pool_id").(int)

	types, err := client.ListGPUInstanceTypes(ctx, poolID)
	if err != nil {
		return diag.FromErr(fmt.Errorf("failed to list instance types of GPU pool %d: %w", poolID, err))
	}

	result := make([]map[string]interface{}, len(types))
	for i, t := range types {
		result[i] = map[string]interface{}{
			"id":             t.ID,
			"name":           t.Name,
			"description":    stringOrEmpty(t.Description),
			"cpu_cores":      t.CPUCores,
			"ram":            float64(t.RAM),
			"storage":        float64(t.Storage),
			"price_per_hour": t.PricePerHour,
		}
	}

	if err := d.Set("instance_types", result); err != nil {
		return diag.FromErr(fmt.Errorf("failed to set instance_types: %w", err))
	}
	d.SetId(strconv.Itoa(poolID))
	return nil
}

func dataSourceHostingerGPUOSTemplates() *schema.Resource {
	return &schema.Resource{
		ReadContext: dataSourceHostingerGPUOSTemplatesRead,
		Schema: map[string]*schema.Schema{
			"pool_id": {
				Type:         schema.TypeInt,
				Required:     true,
				Description:  "ID of the GPU pool the instance type belongs to.",
				ValidateFunc: validation.IntAtLeast(1),
			},
			"pool_instance_id": {
				Type:         schema.TypeInt,
				Required:     true,
				Description:  "ID of the instance type to list OS templates for.",
				ValidateFunc: validation.IntAtLeast(1),
			},
			"os_templates": {
				Type:        schema.TypeList,
				Computed:    true,
				Description: "List of OS templates that can be installed on the instance type.",
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"id":     {Type: schema.TypeInt, Computed: true, Description: "ID of the OS template, used as `os_template_id`."},
						"name":   {Type: schema.TypeString, Computed: true, Description: "Name of the OS template."},
						"kb_url": {Type: schema.TypeString, Computed: true, Description: "Link to documentation about the template."},
					},
				},
			},
		},
	}
}

func dataSourceHostingerGPUOSTemplatesRead(ctx context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	client := m.(*HostingerClient)
	poolID := d.Get("pool_id").(int)
	poolInstanceID := d.Get("pool_instance_id").(int)

	templates, err := client.ListGPUOSTemplates(ctx, poolID, poolInstanceID)
	if err != nil {
		return diag.FromErr(fmt.Errorf("failed to list OS templates of GPU instance type %d in pool %d: %w", poolInstanceID, poolID, err))
	}

	result := make([]map[string]interface{}, len(templates))
	for i, t := range templates {
		result[i] = map[string]interface{}{
			"id":     t.ID,
			"name":   t.Name,
			"kb_url": t.KBURL,
		}
	}

	if err := d.Set("os_templates", result); err != nil {
		return diag.FromErr(fmt.Errorf("failed to set os_templates: %w", err))
	}
	d.SetId(fmt.Sprintf("%d/%d", poolID, poolInstanceID))
	return nil
}

func stringOrEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
