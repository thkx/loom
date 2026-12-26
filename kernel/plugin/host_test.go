package plugin

import (
	"errors"
	"reflect"
	"testing"

	"github.com/thkx/loom/kernel/api"
)

type lifecyclePlugin struct {
	name        string
	setupErr    error
	teardownErr error
	calls       *[]string
}

func (p *lifecyclePlugin) Manifest() api.Manifest {
	return api.Manifest{Name: p.name, Version: "test", API: "test", Kind: "inprocess"}
}

func (p *lifecyclePlugin) Setup(api.Context) error {
	*p.calls = append(*p.calls, "setup:"+p.name)
	return p.setupErr
}

func (p *lifecyclePlugin) Teardown() error {
	*p.calls = append(*p.calls, "teardown:"+p.name)
	return p.teardownErr
}

func TestHostBootFailureRollsBackInReverseOrder(t *testing.T) {
	var calls []string
	host := NewHost()
	host.Register(&lifecyclePlugin{name: "first", calls: &calls})
	host.Register(&lifecyclePlugin{name: "second", setupErr: errors.New("setup failed"), calls: &calls})
	host.Register(&lifecyclePlugin{name: "never", calls: &calls})

	if err := host.Boot(); err == nil {
		t.Fatal("expected Boot error")
	}
	want := []string{
		"setup:first",
		"setup:second",
		"teardown:second",
		"teardown:first",
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("lifecycle calls = %v, want %v", calls, want)
	}
	if err := host.Shutdown(); err != nil {
		t.Fatalf("Shutdown after failed Boot should be idempotent: %v", err)
	}
}

func TestHostShutdownIsReverseOrderAndIdempotent(t *testing.T) {
	var calls []string
	host := NewHost()
	host.Register(&lifecyclePlugin{name: "first", calls: &calls})
	host.Register(&lifecyclePlugin{name: "second", calls: &calls})
	if err := host.Boot(); err != nil {
		t.Fatalf("Boot failed: %v", err)
	}
	if err := host.Shutdown(); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if err := host.Shutdown(); err != nil {
		t.Fatalf("second Shutdown failed: %v", err)
	}
	want := []string{
		"setup:first",
		"setup:second",
		"teardown:second",
		"teardown:first",
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("lifecycle calls = %v, want %v", calls, want)
	}
}

func TestHostShutdownContinuesAfterTeardownError(t *testing.T) {
	var calls []string
	host := NewHost()
	host.Register(&lifecyclePlugin{name: "first", calls: &calls})
	host.Register(&lifecyclePlugin{name: "second", teardownErr: errors.New("teardown failed"), calls: &calls})
	if err := host.Boot(); err != nil {
		t.Fatalf("Boot failed: %v", err)
	}
	if err := host.Shutdown(); err == nil {
		t.Fatal("expected aggregated Teardown error")
	}
	want := []string{
		"setup:first",
		"setup:second",
		"teardown:second",
		"teardown:first",
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("lifecycle calls = %v, want %v", calls, want)
	}
}

func TestHostBootCanOnlyBeCalledOnce(t *testing.T) {
	var calls []string
	host := NewHost()
	host.Register(&lifecyclePlugin{name: "first", calls: &calls})
	if err := host.Boot(); err != nil {
		t.Fatalf("first Boot failed: %v", err)
	}
	if err := host.Boot(); err == nil {
		t.Fatal("expected second Boot to fail")
	}
	if err := host.Shutdown(); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
}

func TestHostCannotBootAfterShutdown(t *testing.T) {
	var calls []string
	host := NewHost()
	host.Register(&lifecyclePlugin{name: "first", calls: &calls})
	if err := host.Shutdown(); err != nil {
		t.Fatalf("Shutdown before Boot failed: %v", err)
	}
	if err := host.Boot(); err == nil {
		t.Fatal("expected Boot after Shutdown to fail")
	}
	if len(calls) != 0 {
		t.Fatalf("plugin lifecycle calls = %v, want none", calls)
	}
}

func TestHostRegisterAfterBootPanics(t *testing.T) {
	var calls []string
	host := NewHost()
	host.Register(&lifecyclePlugin{name: "first", calls: &calls})
	if err := host.Boot(); err != nil {
		t.Fatalf("Boot failed: %v", err)
	}

	defer func() {
		if recover() == nil {
			t.Fatal("expected Register after Boot to panic")
		}
		if err := host.Shutdown(); err != nil {
			t.Fatalf("Shutdown failed: %v", err)
		}
		want := []string{"setup:first", "teardown:first"}
		if !reflect.DeepEqual(calls, want) {
			t.Fatalf("lifecycle calls = %v, want %v", calls, want)
		}
	}()
	host.Register(&lifecyclePlugin{name: "late", calls: &calls})
}

func TestHostRegisterAfterShutdownPanics(t *testing.T) {
	host := NewHost()
	if err := host.Shutdown(); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("expected Register after Shutdown to panic")
		}
	}()
	host.Register(&lifecyclePlugin{name: "late", calls: new([]string)})
}
