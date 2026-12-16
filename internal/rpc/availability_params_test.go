package rpc

import (
	"encoding/json"
	"testing"

	"github.com/mimiry-com/mimiry-sdk/mimiry"
)

// The Python binding sends gpus.availability's keyword arguments as params, and
// they decode into AvailabilityOptions. The lists must be JSON arrays (the
// binding typed gpu_family and form_factor as strings, which this decode
// refused), and a zero GPU ceiling must arrive as 0, not as unset (API 1.4).
func TestAvailabilityParamsFromThePythonBinding(t *testing.T) {
	cl := &call{params: json.RawMessage(`{"gpu_family":["H100"],"form_factor":["SXM"],` +
		`"max_gpu_count":0,"cpu_generation":["TURIN"],"include_cpu":true}`)}
	var o mimiry.AvailabilityOptions
	if err := cl.decode(&o); err != nil {
		t.Fatal(err)
	}
	if o.MaxGPUCount == nil || *o.MaxGPUCount != 0 {
		t.Errorf("max_gpu_count %v, want 0", o.MaxGPUCount)
	}
	if len(o.CPUGenerations) != 1 || o.CPUGenerations[0] != "TURIN" || len(o.Families) != 1 || !o.IncludeCPU {
		t.Errorf("decoded %+v", o)
	}
}
