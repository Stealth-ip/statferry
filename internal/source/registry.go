// Package source registers built-in, read-only acquisition adapters. It
// deliberately does not import configuration, telemetry, or presentation code.
package source

import (
	"context"
	"errors"
)

// Kind is a built-in adapter identifier, not a network or device identifier.
type Kind string

const (
	RouterOS Kind = "routeros"
	Proxmox  Kind = "proxmox"
)

var (
	ErrInvalidRegistration = errors.New("invalid source registration")
	ErrDuplicateSource     = errors.New("duplicate source registration")
	ErrUnsupportedSource   = errors.New("unsupported source")
	ErrInvalidAdapter      = errors.New("source constructor returned an invalid adapter")
)

// Adapter is the common source ownership boundary. Adapters own their
// connections and expose acquisition capabilities separately.
type Adapter interface {
	Kind() Kind
	Close()
}

// Poller is a typed, context-bound read capability. The observation type is
// supplied by the capability, not by the registry. In particular this package
// does not define a projection-sized sample or a UniFi model as its contract.
type Poller[T any] interface {
	Adapter
	Poll(context.Context) (T, error)
}

// Factory closes over the adapter's typed settings at the composition root.
// It must not perform network I/O before Open is called.
type Factory func() (Adapter, error)

type Registration struct {
	Kind Kind
	Open Factory
}

// Registry is immutable after construction. There is no runtime loading,
// init-time global registration, fallback, or implicit adapter selection.
type Registry struct {
	factories map[Kind]Factory
}

func New(registrations ...Registration) (Registry, error) {
	result := Registry{factories: make(map[Kind]Factory, len(registrations))}
	for _, registration := range registrations {
		if registration.Kind == "" || registration.Open == nil {
			return Registry{}, ErrInvalidRegistration
		}
		if _, exists := result.factories[registration.Kind]; exists {
			return Registry{}, ErrDuplicateSource
		}
		result.factories[registration.Kind] = registration.Open
	}
	return result, nil
}

// Open invokes only the selected factory. Constructor errors retain their
// existing semantics; neither errors nor unsupported kinds trigger fallback.
func (r Registry) Open(kind Kind) (Adapter, error) {
	factory, exists := r.factories[kind]
	if !exists {
		return nil, ErrUnsupportedSource
	}
	adapter, err := factory()
	if err != nil {
		return nil, err
	}
	if adapter == nil {
		return nil, ErrInvalidAdapter
	}
	if adapter.Kind() != kind {
		adapter.Close()
		return nil, ErrInvalidAdapter
	}
	return adapter, nil
}
