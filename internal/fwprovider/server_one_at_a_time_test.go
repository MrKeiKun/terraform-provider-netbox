package fwprovider

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// Terraform applies cables side by side, and the provider sends their writes to NetBox one after another.
func TestCablesAreWrittenOneAtATime(t *testing.T) {
	fake, inner := newFakeNetBox()
	defer inner.Close()

	var mu sync.Mutex
	active, peak, writes := 0, 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/dcim/cables/") {
			mu.Lock()
			active++
			writes++
			peak = max(peak, active)
			mu.Unlock()
			// NetBox takes a moment to answer, so writes that do not wait overlap.
			time.Sleep(20 * time.Millisecond)
			defer func() {
				mu.Lock()
				active--
				mu.Unlock()
			}()
		}
		fake.ServeHTTP(w, r)
	}))
	defer srv.Close()
	h := newHarness(t, srv.URL)

	const name, count = "netbox_cable", 4
	typ := h.schemas.ResourceSchemas[name].ValueType()
	cable := func(i int, label string) map[string]tftypes.Value {
		end := func(attr string, id int) tftypes.Value {
			set := typ.(tftypes.Object).AttributeTypes[attr].(tftypes.Set)
			return setOf(set.ElementType, tftypes.NewValue(set.ElementType, map[string]tftypes.Value{
				"object_id":   num(int64(id)),
				"object_type": str("dcim.interface"),
			}))
		}
		return map[string]tftypes.Value{
			"a_termination": end("a_termination", 2*i+1),
			"b_termination": end("b_termination", 2*i+2),
			"status":        str("connected"),
			"label":         str(label),
		}
	}

	states := make([]tftypes.Value, count)
	for i := range states {
		states[i] = tftypes.NewValue(typ, nil)
	}
	steps := []struct {
		name string
		run  func(i int) []*tfprotov6.Diagnostic
	}{
		{"create", func(i int) (diags []*tfprotov6.Diagnostic) {
			diags, states[i] = h.tryApply(name, states[i], cable(i, fmt.Sprintf("cable %d", i)))
			return diags
		}},
		{"update", func(i int) (diags []*tfprotov6.Diagnostic) {
			diags, states[i] = h.tryApply(name, states[i], cable(i, fmt.Sprintf("new label %d", i)))
			return diags
		}},
		{"delete", func(i int) []*tfprotov6.Diagnostic { return h.destroy(name, states[i]) }},
	}
	for _, step := range steps {
		mu.Lock()
		peak, writes = 0, 0
		mu.Unlock()

		diags := make([][]*tfprotov6.Diagnostic, count)
		var wg sync.WaitGroup
		for i := range count {
			wg.Add(1)
			go func() {
				defer wg.Done()
				diags[i] = step.run(i)
			}()
		}
		wg.Wait()

		for _, d := range diags {
			h.noErrors(step.name, d)
		}
		mu.Lock()
		if writes != count {
			t.Errorf("%s: NetBox got %d writes, want %d", step.name, writes, count)
		}
		if peak != 1 {
			t.Errorf("%s: %d cables were written at the same moment, want 1", step.name, peak)
		}
		mu.Unlock()
	}
}
