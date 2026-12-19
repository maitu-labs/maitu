package datasource

import (
	"context"
	"slices"
	"testing"
)

// v5 W4：停用的插件仍挂在注册表里，但按“没有在运行”处理。

type fakeMarket struct {
	MarketSource // 只用到 Name / Markets，其余方法不会被调用
	name         string
	markets      []string
	disabled     bool
}

func (f fakeMarket) Name() string      { return f.name }
func (f fakeMarket) Markets() []string { return f.markets }
func (f fakeMarket) Disabled() bool    { return f.disabled }

type fakeDataset struct {
	name     string
	disabled bool
}

func (f fakeDataset) Name() string { return f.name }
func (f fakeDataset) Datasets(context.Context) ([]DatasetInfo, error) {
	return nil, nil
}
func (f fakeDataset) Fetch(context.Context, DatasetRequest) (DatasetPage, error) {
	return DatasetPage{}, nil
}
func (f fakeDataset) Disabled() bool { return f.disabled }

func mountMarket(t *testing.T, f fakeMarket) {
	t.Helper()
	UpsertMarket(f.name, func(Env) (MarketSource, error) { return f, nil })
	t.Cleanup(func() { UnregisterMarket(f.name) })
}

func TestMarketSourceForSkipsDisabledPlugins(t *testing.T) {
	if _, state := MarketSourceState("ZZ", Env{}); state != MarketSourceMissing {
		t.Fatalf("no plugin: state %q", state)
	}
	mountMarket(t, fakeMarket{name: "w4-a-off", markets: []string{"ZZ"}, disabled: true})
	if _, _, ok := MarketSourceFor("ZZ", Env{}); ok {
		t.Fatal("a disabled plugin must not be picked as the market source")
	}
	if name, state := MarketSourceState("zz", Env{}); state != MarketSourceDisabled || name != "w4-a-off" {
		t.Fatalf("disabled only: %q %q", name, state)
	}
	mountMarket(t, fakeMarket{name: "w4-b-on", markets: []string{"ZZ"}})
	if _, name, ok := MarketSourceFor("ZZ", Env{}); !ok || name != "w4-b-on" {
		t.Fatalf("the enabled plugin should be picked: %q %v", name, ok)
	}
	if name, state := MarketSourceState("ZZ", Env{}); state != MarketSourceReady || name != "w4-b-on" {
		t.Fatalf("enabled wins: %q %q", name, state)
	}
	if _, state := MarketSourceState("YY", Env{}); state != MarketSourceMissing {
		t.Fatalf("other market: %q", state)
	}
	if IsDisabled(struct{}{}) {
		t.Fatal("sources without Disabler are always enabled")
	}
}

func TestEnabledDatasetsSkipsDisabledPlugins(t *testing.T) {
	for _, f := range []fakeDataset{{name: "w4-ds-on"}, {name: "w4-ds-off", disabled: true}} {
		UpsertDataset(f.name, func(Env) (DatasetSource, error) { return f, nil })
		t.Cleanup(func() { UnregisterDataset(f.name) })
	}
	UpsertDataset("w4-ds-broken", func(Env) (DatasetSource, error) { return nil, context.Canceled })
	t.Cleanup(func() { UnregisterDataset("w4-ds-broken") })
	got := EnabledDatasets()
	if !slices.Contains(got, "w4-ds-on") || slices.Contains(got, "w4-ds-off") || !slices.Contains(got, "w4-ds-broken") {
		t.Fatalf("EnabledDatasets = %v", got)
	}
	if !slices.Contains(RegisteredDatasets(), "w4-ds-off") {
		t.Fatal("a disabled plugin stays registered (re-enabling does not need a reinstall)")
	}
}
