package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"statferry/internal/config"
	"statferry/internal/routeros"
)

func inspectPorts(ctx context.Context, path string, output io.Writer) error {
	router, polling, err := config.LoadRouterOS(path)
	if err != nil {
		return err
	}
	collector, err := routeros.New(router, polling)
	if err != nil {
		return err
	}
	report, err := collector.InspectPorts(ctx)
	if !report.ObservedAt.IsZero() {
		if writeErr := json.NewEncoder(output).Encode(report); writeErr != nil {
			return errors.New("could not write port inventory")
		}
	}
	return err
}
