package ipfix

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net"
	"net/netip"
	"os"
	"time"

	"statferry/internal/config"
)

const reportInterval = 30 * time.Second

// Receiver accepts messages only from the configured IP and retains no raw
// records. The caller owns the receiver and starts Run once.
type Receiver struct {
	socket   *net.UDPConn
	exporter netip.Addr
	decoder  decoder
}

func Open(settings config.IPFIX) (*Receiver, error) {
	listen, exporter, err := settings.Endpoints()
	if err != nil {
		return nil, err
	}
	slots := make(map[uint32]int, len(settings.InterfaceIndices))
	for slot, index := range settings.InterfaceIndices {
		if slot < 1 || slot > slotCount || index == 0 || slots[index] != 0 {
			return nil, errors.New("invalid IPFIX interface mapping")
		}
		slots[index] = slot
	}
	if len(slots) < 2 {
		return nil, errors.New("IPFIX requires at least two mapped interfaces")
	}
	socket, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(listen))
	if err != nil {
		return nil, errors.New("could not bind IPFIX UDP listener")
	}
	return &Receiver{socket: socket, exporter: exporter,
		decoder: decoder{slots: slots, templates: make(map[templateKey]layout)}}, nil
}

// Run releases the local UDP listener on cancellation and reports any remaining
// aggregates. Transport errors contain no addresses.
func (r *Receiver) Run(ctx context.Context, logger *slog.Logger) error {
	stop := context.AfterFunc(ctx, func() { _ = r.socket.Close() })
	defer stop()
	defer r.socket.Close()
	window := report{started: time.Now()}
	defer func() { window.log(logger, time.Now()) }()
	logger.Info("IPFIX receiver started")

	var buffer [maxDatagram + 1]byte
	for {
		if ctx.Err() != nil {
			return nil
		}
		deadline := window.started.Add(reportInterval)
		if err := r.socket.SetReadDeadline(deadline); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return errors.New("could not set IPFIX listener deadline")
		}
		size, from, err := r.socket.ReadFromUDPAddrPort(buffer[:])
		now := time.Now()
		if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			if ctx.Err() != nil {
				return nil
			}
			return errors.New("could not receive IPFIX datagram")
		}
		if !now.Before(deadline) {
			window.log(logger, now)
			window = report{started: now}
		}
		if err != nil {
			continue
		}
		if from.Addr().Unmap() != r.exporter {
			continue
		}
		batch, valid := r.decoder.consume(buffer[:size], from.Port(), now)
		if !valid {
			window.rejectedDatagrams++
			continue
		}
		window.datagrams++
		window.add(batch)
	}
}

type report struct {
	started           time.Time
	datagrams         uint64
	rejectedDatagrams uint64
	saturated         bool
	observation
}

type direction struct {
	IngressSlot int    `json:"ingress_slot"`
	EgressSlot  int    `json:"egress_slot"`
	Records     uint64 `json:"records"`
	Packets     uint64 `json:"packets"`
	IPOctets    uint64 `json:"ip_octets"`
}

func (r *report) add(batch observation) {
	r.unmappedRecords += batch.unmappedRecords
	r.ignoredSets += batch.ignoredSets
	for in, row := range batch.pairs {
		for out, value := range row {
			item := &r.pairs[in][out]
			item.Records += value.Records
			item.Packets = r.addCounter(item.Packets, value.Packets)
			item.Octets = r.addCounter(item.Octets, value.Octets)
		}
	}
}

func (r *report) addCounter(a, b uint64) uint64 {
	if a+b < a {
		r.saturated = true
		return math.MaxUint64
	}
	return a + b
}

func (r *report) log(logger *slog.Logger, end time.Time) {
	if r.datagrams == 0 && r.rejectedDatagrams == 0 {
		return
	}
	pairs := make([]direction, 0)
	for in, row := range r.pairs {
		for out, value := range row {
			if value.Records != 0 {
				pairs = append(pairs, direction{
					IngressSlot: in + 1, EgressSlot: out + 1, Records: value.Records, Packets: value.Packets, IPOctets: value.Octets,
				})
			}
		}
	}
	logger.Info("IPFIX observed flow totals", "window_start", r.started, "window_end", end,
		"datagrams", r.datagrams, "rejected_datagrams", r.rejectedDatagrams,
		"ignored_sets", r.ignoredSets, "unmapped_records", r.unmappedRecords,
		"counter_saturated", r.saturated, "slot_pairs", pairs)
}
