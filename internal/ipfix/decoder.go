// Package ipfix observes a fixed subset of IPFIX data exported by RouterOS.
package ipfix

import (
	"encoding/binary"
	"maps"
	"time"
)

const (
	headerLength = 16
	maxDatagram  = 8192
	maxTemplates = 64
	maxFields    = 64
	templateTTL  = 15 * time.Minute
	slotCount    = 7
)

type templateKey struct {
	port   uint16
	domain uint32
	id     uint16
}

type field struct {
	offset int
	width  int
}

type layout struct {
	size            int
	octets, packets field
	ingress, egress field
	received        time.Time
	exportTime      uint32
}

type decoder struct {
	templates map[templateKey]layout
	slots     map[uint32]int
}

type totals struct {
	Records uint64
	Packets uint64
	Octets  uint64
}

type observation struct {
	pairs           [slotCount][slotCount]totals
	unmappedRecords uint64
	ignoredSets     uint64
}

// consume reports usable records only when the complete message is structurally
// valid. Templates from a malformed message cannot affect later datagrams.
func (d *decoder) consume(packet []byte, sourcePort uint16, now time.Time) (observation, bool) {
	if len(packet) < headerLength+4 || len(packet) > maxDatagram ||
		binary.BigEndian.Uint16(packet) != 10 || int(binary.BigEndian.Uint16(packet[2:])) != len(packet) {
		return observation{}, false
	}
	templates := d.templates
	edited := false
	exportTime := binary.BigEndian.Uint32(packet[4:])
	key := templateKey{port: sourcePort, domain: binary.BigEndian.Uint32(packet[12:])}
	var batch observation
	for sets := packet[headerLength:]; len(sets) > 0; {
		if len(sets) < 4 {
			return observation{}, false
		}
		key.id = binary.BigEndian.Uint16(sets)
		length := int(binary.BigEndian.Uint16(sets[2:]))
		if length < 4 || length > len(sets) {
			return observation{}, false
		}
		body := sets[4:length]
		sets = sets[length:]
		switch key.id {
		case 2, 3:
			if !edited {
				templates = maps.Clone(templates)
				edited = true
			}
			if !readTemplates(body, templates, key, now, exportTime) {
				return observation{}, false
			}
		default:
			t, known := templates[key]
			if key.id < 256 || !known || t.size == 0 || now.Sub(t.received) >= templateTTL || exportTime < t.exportTime {
				batch.ignoredSets++
				continue
			}
			if !d.readRecords(body, t, &batch) {
				return observation{}, false
			}
		}
	}
	d.templates = templates
	return batch, true
}

func readTemplates(body []byte, templates map[templateKey]layout, key templateKey, now time.Time, exportTime uint32) bool {
	options := key.id == 3
	for len(body) >= 4 {
		key.id = binary.BigEndian.Uint16(body)
		count := int(binary.BigEndian.Uint16(body[2:]))
		body = body[4:]
		if count == 0 {
			// RFC 7011 requires collectors to ignore template withdrawals over UDP.
			continue
		}
		if key.id < 256 {
			return false
		}
		if options {
			if len(body) < 2 {
				return false
			}
			scope := int(binary.BigEndian.Uint16(body))
			if scope == 0 || scope > count {
				return false
			}
			body = body[2:]
		}
		t, supported, rest, valid := readLayout(body, count)
		if !valid {
			return false
		}
		body = rest
		old, known := templates[key]
		if known && now.Sub(old.received) < templateTTL && exportTime < old.exportTime {
			continue
		}
		if options || !supported {
			// An options or unsupported template can replace an existing ID.
			if known {
				templates[key] = layout{received: now, exportTime: exportTime}
			}
			continue
		}
		if !known && len(templates) >= maxTemplates {
			maps.DeleteFunc(templates, func(_ templateKey, item layout) bool {
				return now.Sub(item.received) >= templateTTL
			})
			if len(templates) >= maxTemplates {
				continue
			}
		}
		t.received = now
		t.exportTime = exportTime
		templates[key] = t
	}
	return zeroPadding(body)
}

func readLayout(body []byte, count int) (layout, bool, []byte, bool) {
	var t layout
	supported := count <= maxFields
	for range count {
		if len(body) < 4 {
			return layout{}, false, nil, false
		}
		id := binary.BigEndian.Uint16(body)
		width := int(binary.BigEndian.Uint16(body[2:]))
		body = body[4:]
		if id&0x8000 != 0 {
			if len(body) < 4 {
				return layout{}, false, nil, false
			}
			body = body[4:]
		}
		var target *field
		max := 8
		switch id {
		case 1: // octetDeltaCount
			target = &t.octets
		case 2: // packetDeltaCount
			target = &t.packets
		case 10: // ingressInterface
			target, max = &t.ingress, 4
		case 14: // egressInterface
			target, max = &t.egress, 4
		}
		if width == 0 || width == 65535 {
			supported = false
		}
		if target != nil {
			if width > max || target.width != 0 {
				supported = false
			}
			*target = field{offset: t.size, width: width}
		}
		t.size += width
	}
	return t, supported && t.octets.width > 0 && t.packets.width > 0 &&
		t.ingress.width > 0 && t.egress.width > 0, body, true
}

func (d *decoder) readRecords(body []byte, t layout, batch *observation) bool {
	if !zeroPadding(body[len(body)-len(body)%t.size:]) {
		return false
	}
	for len(body) >= t.size {
		record := body[:t.size]
		body = body[t.size:]
		in := d.slots[uint32(t.ingress.read(record))]
		out := d.slots[uint32(t.egress.read(record))]
		if in == 0 || out == 0 {
			batch.unmappedRecords++
			continue
		}
		item := &batch.pairs[in-1][out-1]
		octets, packets := t.octets.read(record), t.packets.read(record)
		if item.Octets+octets < item.Octets || item.Packets+packets < item.Packets {
			return false
		}
		item.Records++
		item.Octets += octets
		item.Packets += packets
	}
	return true
}

func (f field) read(record []byte) uint64 {
	var value uint64
	for _, b := range record[f.offset : f.offset+f.width] {
		value = value<<8 | uint64(b)
	}
	return value
}

func zeroPadding(body []byte) bool {
	for _, b := range body {
		if b != 0 {
			return false
		}
	}
	return true
}
