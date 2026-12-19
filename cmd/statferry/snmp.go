package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"statferry/internal/config"
	"statferry/internal/routeros"
	"statferry/internal/snmp"
	"statferry/internal/telemetry"
)

type counterComparison struct {
	APIBeforeAt time.Time        `json:"api_before_at"`
	SNMPAt      time.Time        `json:"snmp_at"`
	APIAfterAt  time.Time        `json:"api_after_at"`
	Ports       []portComparison `json:"ports"`
}

type portComparison struct {
	Slot        int           `json:"slot"`
	APIBefore   snmp.Counters `json:"api_before"`
	SNMP        snmp.Counters `json:"snmp"`
	APIAfter    snmp.Counters `json:"api_after"`
	RXInBracket bool          `json:"rx_in_api_bracket"`
	TXInBracket bool          `json:"tx_in_api_bracket"`
}

func compareSNMPOnce(ctx context.Context, settings config.Config, output io.Writer) (int, error) {
	if settings.SNMP == nil {
		return 1, errors.New("-compare-snmp requires an snmp configuration section")
	}
	api, err := routeros.New(settings.RouterOS, settings.Polling)
	if err != nil {
		return 1, err
	}
	defer api.Close()
	optional, err := snmp.New(*settings.SNMP, settings.Polling.Timeout)
	if err != nil {
		return 1, err
	}
	before, err := api.Poll(ctx)
	if err != nil {
		return 1, fmt.Errorf("initial RouterOS API read: %w", err)
	}
	between, err := optional.Poll(ctx)
	if err != nil {
		return 1, fmt.Errorf("SNMPv3 read: %w", err)
	}
	after, err := api.Poll(ctx)
	if err != nil {
		return 1, fmt.Errorf("final RouterOS API read: %w", err)
	}
	result, allInBracket, err := compareCounters(settings.Ports, before, between, after)
	if err != nil {
		return 1, err
	}
	if err := json.NewEncoder(output).Encode(result); err != nil {
		return 1, errors.New("could not write SNMP comparison")
	}
	if !allInBracket {
		return 1, errors.New("SNMP comparison did not match the API counter bracket")
	}
	return 0, nil
}

func compareCounters(ports []config.Port, before telemetry.Sample, between snmp.Observation, after telemetry.Sample) (counterComparison, bool, error) {
	result := counterComparison{APIBeforeAt: before.ObservedAt, SNMPAt: between.ObservedAt, APIAfterAt: after.ObservedAt}
	if before.ObservedAt.IsZero() || !before.ObservedAt.Before(between.ObservedAt) || !between.ObservedAt.Before(after.ObservedAt) ||
		before.Resources == nil || after.Resources == nil || after.Resources.Uptime < before.Resources.Uptime {
		return counterComparison{}, false, errors.New("SNMP comparison requires ordered API samples with nondecreasing uptime")
	}
	allInBracket := true
	for _, port := range ports {
		name := port.CounterSource
		value, selected := between.Interfaces[name]
		if !selected {
			continue
		}
		lower, lowerOK := findCounters(before, name)
		upper, upperOK := findCounters(after, name)
		if !lowerOK || !upperOK {
			return counterComparison{}, false, errors.New("SNMP comparison requires both API observations for each selected counter source")
		}
		rxMatches := lower.RXBytes <= value.RXBytes && value.RXBytes <= upper.RXBytes
		txMatches := lower.TXBytes <= value.TXBytes && value.TXBytes <= upper.TXBytes
		result.Ports = append(result.Ports, portComparison{
			Slot: port.Slot, APIBefore: lower, SNMP: value, APIAfter: upper, RXInBracket: rxMatches, TXInBracket: txMatches,
		})
		allInBracket = allInBracket && rxMatches && txMatches
	}
	if len(result.Ports) == 0 || len(result.Ports) != len(between.Interfaces) {
		return counterComparison{}, false, errors.New("SNMP comparison requires observations for mapped counter sources")
	}
	return result, allInBracket, nil
}

func findCounters(sample telemetry.Sample, name string) (snmp.Counters, bool) {
	var result snmp.Counters
	found := false
	for _, iface := range sample.Interfaces {
		if iface.Name == name {
			if found {
				return snmp.Counters{}, false
			}
			result = snmp.Counters{RXBytes: iface.RXBytes, TXBytes: iface.TXBytes}
			found = true
		}
	}
	return result, found
}
