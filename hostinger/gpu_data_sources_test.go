package hostinger

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

func TestGPUDataSources_Schema(t *testing.T) {
	for name, res := range map[string]*schema.Resource{
		"hostinger_gpu_pools":          dataSourceHostingerGPUPools(),
		"hostinger_gpu_instance_types": dataSourceHostingerGPUInstanceTypes(),
		"hostinger_gpu_os_templates":   dataSourceHostingerGPUOSTemplates(),
	} {
		if err := res.InternalValidate(nil, false); err != nil {
			t.Errorf("%s: schema validation failed: %s", name, err)
		}
	}
}

func TestDataSourceHostingerGPUPoolsRead(t *testing.T) {
	api := newFakeGPUAPI(t, map[string]func(int) gpuReply{
		"GET /api/gpu/v1/pools": always(gpuReply{http.StatusOK, json.RawMessage(`[
			{"id":23,"name":"NVIDIA GeForce RTX 4090 (NL1)","gpus":1,"vram":25769803776,"is_available":true,
			 "region":{"id":9,"name":null,"city":"Amsterdam","country":"NL"}},
			{"id":99,"name":"No region","gpus":2,"vram":206158430208,"is_available":false,"region":null}
		]`)}),
	})

	d := dataSourceHostingerGPUPools().TestResourceData()
	if diags := dataSourceHostingerGPUPoolsRead(context.Background(), d, api.client()); diags.HasError() {
		t.Fatalf("read failed: %v", diags)
	}

	want := []interface{}{
		map[string]interface{}{
			"id": 23, "name": "NVIDIA GeForce RTX 4090 (NL1)", "gpus": 1, "vram": float64(25769803776), "is_available": true,
			"region_id": 9, "region_name": "", "city": "Amsterdam", "country": "NL",
		},
		map[string]interface{}{
			"id": 99, "name": "No region", "gpus": 2, "vram": float64(206158430208), "is_available": false,
			"region_id": 0, "region_name": "", "city": "", "country": "",
		},
	}
	if got := d.Get("pools"); !reflect.DeepEqual(got, want) {
		t.Errorf("unexpected pools:\n got: %v\nwant: %v", got, want)
	}
	if d.Id() == "" {
		t.Errorf("expected the data source ID to be set")
	}
}

func TestDataSourceHostingerGPUInstanceTypesRead(t *testing.T) {
	api := newFakeGPUAPI(t, map[string]func(int) gpuReply{
		"GET /api/gpu/v1/pools/23/instances": always(gpuReply{http.StatusOK, json.RawMessage(`[
			{"id":168,"name":"Medium","description":"General purpose.","cpu_cores":4,"ram":8589934592,"storage":107374182400,"price_per_hour":42},
			{"id":169,"name":"Large","description":null,"cpu_cores":8,"ram":17179869184,"storage":214748364800,"price_per_hour":45}
		]`)}),
	})

	d := dataSourceHostingerGPUInstanceTypes().TestResourceData()
	if err := d.Set("pool_id", 23); err != nil {
		t.Fatalf("failed to set pool_id: %v", err)
	}
	if diags := dataSourceHostingerGPUInstanceTypesRead(context.Background(), d, api.client()); diags.HasError() {
		t.Fatalf("read failed: %v", diags)
	}

	want := []interface{}{
		map[string]interface{}{
			"id": 168, "name": "Medium", "description": "General purpose.", "cpu_cores": 4,
			"ram": float64(8589934592), "storage": float64(107374182400), "price_per_hour": 42,
		},
		map[string]interface{}{
			"id": 169, "name": "Large", "description": "", "cpu_cores": 8,
			"ram": float64(17179869184), "storage": float64(214748364800), "price_per_hour": 45,
		},
	}
	if got := d.Get("instance_types"); !reflect.DeepEqual(got, want) {
		t.Errorf("unexpected instance types:\n got: %v\nwant: %v", got, want)
	}
	if d.Id() != "23" {
		t.Errorf("expected ID 23, got %q", d.Id())
	}
}

func TestDataSourceHostingerGPUOSTemplatesRead(t *testing.T) {
	api := newFakeGPUAPI(t, map[string]func(int) gpuReply{
		"GET /api/gpu/v1/pools/23/instances/168/os-templates": always(gpuReply{http.StatusOK, json.RawMessage(`[
			{"id":1,"name":"Ubuntu 24.04","kb_url":"http://www.ubuntu.com"},
			{"id":2,"name":"Ollama","kb_url":"http://www.ubuntu.com"}
		]`)}),
	})

	d := dataSourceHostingerGPUOSTemplates().TestResourceData()
	for key, value := range map[string]int{"pool_id": 23, "pool_instance_id": 168} {
		if err := d.Set(key, value); err != nil {
			t.Fatalf("failed to set %s: %v", key, err)
		}
	}
	if diags := dataSourceHostingerGPUOSTemplatesRead(context.Background(), d, api.client()); diags.HasError() {
		t.Fatalf("read failed: %v", diags)
	}

	want := []interface{}{
		map[string]interface{}{"id": 1, "name": "Ubuntu 24.04", "kb_url": "http://www.ubuntu.com"},
		map[string]interface{}{"id": 2, "name": "Ollama", "kb_url": "http://www.ubuntu.com"},
	}
	if got := d.Get("os_templates"); !reflect.DeepEqual(got, want) {
		t.Errorf("unexpected OS templates:\n got: %v\nwant: %v", got, want)
	}
	if d.Id() != "23/168" {
		t.Errorf("expected ID 23/168, got %q", d.Id())
	}
}

func TestDataSourceHostingerGPUInstanceTypesRead_UnknownPool(t *testing.T) {
	api := newFakeGPUAPI(t, map[string]func(int) gpuReply{
		"GET /api/gpu/v1/pools/999/instances": always(gpuNotFound),
	})

	d := dataSourceHostingerGPUInstanceTypes().TestResourceData()
	if err := d.Set("pool_id", 999); err != nil {
		t.Fatalf("failed to set pool_id: %v", err)
	}
	diags := dataSourceHostingerGPUInstanceTypesRead(context.Background(), d, api.client())
	if !diags.HasError() {
		t.Fatalf("expected an error for an unknown pool")
	}
}
