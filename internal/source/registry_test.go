package source

import (
	"context"
	"errors"
	"testing"
)

type fixtureAdapter struct {
	kind   Kind
	closed bool
}

func (a *fixtureAdapter) Kind() Kind { return a.kind }
func (a *fixtureAdapter) Close()     { a.closed = true }

// An independent source can expose its own typed read capability without
// a legacy router sample, a controller, or a fixed number of port slots.
func (a *fixtureAdapter) Poll(ctx context.Context) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return []string{"fixture-node", "fixture-guest"}, nil
}

var _ Poller[[]string] = (*fixtureAdapter)(nil)

func TestRegistryExplicitSelection(t *testing.T) {
	const other Kind = "fixture-other"
	counts := map[Kind]int{}
	registration := func(kind Kind) Registration {
		return Registration{Kind: kind, Open: func() (Adapter, error) {
			counts[kind]++
			return &fixtureAdapter{kind: kind}, nil
		}}
	}
	registry, err := New(registration(RouterOS), registration(other))
	if err != nil || len(counts) != 0 {
		t.Fatal("registration must not construct an adapter")
	}
	if adapter, err := registry.Open("unsupported"); adapter != nil || !errors.Is(err, ErrUnsupportedSource) || len(counts) != 0 {
		t.Fatal("unsupported source must not construct or fall back")
	}
	first, err := registry.Open(other)
	if err != nil || first.Kind() != other || counts[RouterOS] != 0 || counts[other] != 1 {
		t.Fatal("did not select only the requested factory")
	}
	reader, ok := first.(Poller[[]string])
	if !ok {
		t.Fatal("independent read capability missing")
	}
	if rows, err := reader.Poll(t.Context()); err != nil || len(rows) != 2 {
		t.Fatal("independent read capability failed")
	}
	second, err := registry.Open(other)
	if err != nil || first == second || counts[other] != 2 {
		t.Fatal("factory did not create an independent adapter")
	}
	first.Close()
	second.Close()
}

func TestRegistryRejectsInvalidRegistration(t *testing.T) {
	if _, err := New(Registration{}); !errors.Is(err, ErrInvalidRegistration) {
		t.Fatal("accepted empty registration")
	}
	registration := Registration{Kind: RouterOS, Open: func() (Adapter, error) { return nil, nil }}
	if _, err := New(registration, registration); !errors.Is(err, ErrDuplicateSource) {
		t.Fatal("accepted duplicate source")
	}
}

func TestRegistryDoesNotFallbackAfterConstructorFailure(t *testing.T) {
	want := errors.New("fixture constructor failure")
	otherCalls := 0
	registry, err := New(
		Registration{Kind: RouterOS, Open: func() (Adapter, error) { return nil, want }},
		Registration{Kind: "fixture-other", Open: func() (Adapter, error) {
			otherCalls++
			return nil, nil
		}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if adapter, err := registry.Open(RouterOS); adapter != nil || !errors.Is(err, want) || otherCalls != 0 {
		t.Fatal("constructor error was replaced or another adapter was opened")
	}
}

func TestRegistryRejectsWrongAdapter(t *testing.T) {
	wrong := &fixtureAdapter{kind: "fixture-other"}
	for _, tc := range []Adapter{nil, wrong} {
		registry, err := New(Registration{Kind: RouterOS, Open: func() (Adapter, error) { return tc, nil }})
		if err != nil {
			t.Fatal(err)
		}
		if adapter, err := registry.Open(RouterOS); adapter != nil || !errors.Is(err, ErrInvalidAdapter) {
			t.Fatal("accepted an invalid adapter")
		}
	}
	if !wrong.closed {
		t.Fatal("did not close wrongly registered adapter")
	}
}
