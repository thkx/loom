package slot

import (
	"reflect"
	"testing"

	"github.com/thkx/loom/kernel/api"
)

func TestRegistryProvideGetAndRejectDuplicate(t *testing.T) {
	r := NewRegistry()
	first := &struct{ value string }{value: "first"}
	if err := r.Provide(api.SlotTool, "search", first); err != nil {
		t.Fatalf("Provide failed: %v", err)
	}
	got, ok := r.Get(api.SlotTool, "search")
	if !ok || got != first {
		t.Fatalf("Get = (%v, %v), want (%v, true)", got, ok, first)
	}
	if err := r.Provide(api.SlotTool, "search", &struct{ value string }{value: "second"}); err == nil {
		t.Fatal("expected duplicate registration to fail")
	}
	got, ok = r.Get(api.SlotTool, "search")
	if !ok || got != first {
		t.Fatalf("duplicate registration replaced original: (%v, %v)", got, ok)
	}
}

func TestRegistryFirstAndNamesAreDeterministic(t *testing.T) {
	r := NewRegistry()
	for _, name := range []string{"zeta", "alpha", "middle"} {
		if err := r.Provide(api.SlotTool, name, name); err != nil {
			t.Fatalf("Provide(%q) failed: %v", name, err)
		}
	}
	if got, ok := r.First(api.SlotTool); !ok || got != "alpha" {
		t.Fatalf("First = (%v, %v), want (alpha, true)", got, ok)
	}
	if got, want := r.Names(api.SlotTool), []string{"alpha", "middle", "zeta"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Names = %v, want %v", got, want)
	}
	if _, ok := r.First(api.SlotPolicy); ok {
		t.Fatal("First on an empty slot should report no implementation")
	}
}

func TestRegistryAllReturnsIndependentMap(t *testing.T) {
	r := NewRegistry()
	if err := r.Provide(api.SlotTool, "search", "implementation"); err != nil {
		t.Fatalf("Provide failed: %v", err)
	}
	all := r.All(api.SlotTool)
	all["search"] = "mutated"
	all["other"] = "injected"

	if got, ok := r.Get(api.SlotTool, "search"); !ok || got != "implementation" {
		t.Fatalf("All map mutation changed registry value: (%v, %v)", got, ok)
	}
	if _, ok := r.Get(api.SlotTool, "other"); ok {
		t.Fatal("All map mutation changed registry membership")
	}
}
