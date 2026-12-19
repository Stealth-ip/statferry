package ipfix

import (
	"encoding/binary"
	"math"
	"testing"
	"time"
)

func ipfixMessage(exportTime, domain uint32, sets ...[]byte) []byte {
	header := binary.BigEndian.AppendUint16(nil, 10)
	header = binary.BigEndian.AppendUint16(header, 0)
	for _, value := range []uint32{exportTime, 0, domain} {
		header = binary.BigEndian.AppendUint32(header, value)
	}
	for _, set := range sets {
		header = append(header, set...)
	}
	binary.BigEndian.PutUint16(header[2:], uint16(len(header)))
	return header
}

func ipfixSet(id uint16, body []byte) []byte {
	set := binary.BigEndian.AppendUint16(nil, id)
	set = binary.BigEndian.AppendUint16(set, uint16(4+len(body)))
	return append(set, body...)
}

func fixtureTemplate(id uint16, fields ...uint16) []byte {
	body := binary.BigEndian.AppendUint16(nil, id)
	body = binary.BigEndian.AppendUint16(body, uint16(len(fields)/2))
	for _, word := range fields {
		body = binary.BigEndian.AppendUint16(body, word)
	}
	return ipfixSet(2, body)
}

func TestFixedLayoutAcrossTemplateAndDataSets(t *testing.T) {
	d := decoder{templates: make(map[templateKey]layout), slots: map[uint32]int{19: 1, 23: 5}}
	now := time.Now()
	// Include an opaque address field and reduced-size counters. Only the
	// four standard accounting fields contribute to the output.
	definition := fixtureTemplate(256, 8, 4, 2, 1, 14, 4, 1, 8, 10, 4)
	body := []byte{192, 0, 2, 8, 7}
	body = binary.BigEndian.AppendUint32(body, 23)
	body = binary.BigEndian.AppendUint64(body, math.MaxUint64)
	body = binary.BigEndian.AppendUint32(body, 19)
	measurement := ipfixSet(256, append(body, 0, 0, 0))
	batch, ok := d.consume(ipfixMessage(120, 3, definition, measurement), 2055, now)
	if !ok || batch.pairs[0][4] != (totals{Records: 1, Packets: 7, Octets: math.MaxUint64}) || batch.ignoredSets != 0 {
		t.Fatalf("unexpected attributed batch: %+v, valid %v", batch.pairs[0][4], ok)
	}
	for _, tc := range []struct {
		name       string
		ts, domain uint32
		port       uint16
		at         time.Time
	}{
		{"another export port", 120, 3, 2056, now},
		{"another observation domain", 120, 4, 2055, now},
		{"before received definition", 119, 3, 2055, now},
		{"expired", 120, 3, 2055, now.Add(templateTTL)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, valid := d.consume(ipfixMessage(tc.ts, tc.domain, measurement), tc.port, tc.at)
			if !valid || v.ignoredSets != 1 || v.pairs[0][4] != (totals{}) {
				t.Fatal("used a definition from the wrong IPFIX session or time")
			}
		})
	}
}

func TestMalformedMessagesDoNotInstallTemplates(t *testing.T) {
	d := decoder{templates: make(map[templateKey]layout)}
	now := time.Now()
	definition := fixtureTemplate(256, 1, 8, 2, 8, 10, 4, 14, 4)
	badSet := []byte{1, 0, 0, 5}
	batch, valid := d.consume(ipfixMessage(3, 1, definition, badSet), 2055, now)
	if valid || batch != (observation{}) || len(d.templates) != 0 {
		t.Fatal("malformed message changed state")
	}
	batch, valid = d.consume(ipfixMessage(3, 1, definition, ipfixSet(256, []byte{1})), 2055, now)
	if valid || batch != (observation{}) || len(d.templates) != 0 {
		t.Fatal("nonzero Data Set padding changed state")
	}
}

func TestUnsupportedReplacementAndTemplateCap(t *testing.T) {
	d := decoder{templates: make(map[templateKey]layout)}
	now := time.Now()
	for id := 256; id < 256+maxTemplates+6; id++ {
		if _, valid := d.consume(ipfixMessage(1, 2, fixtureTemplate(uint16(id), 1, 8, 2, 8, 10, 4, 14, 4)), 2055, now); !valid {
			t.Fatal("failed to drain a template at its limit")
		}
	}
	if len(d.templates) != maxTemplates {
		t.Fatalf("unexpected template count %d", len(d.templates))
	}
	unsupported := fixtureTemplate(256, 1, 8, 2, 8, 10, 4, 14, 4, 8, 65535)
	msg := ipfixMessage(2, 2, unsupported, ipfixSet(256, make([]byte, 24)))
	batch, valid := d.consume(msg, 2055, now)
	if !valid || batch.ignoredSets != 1 || len(d.templates) != maxTemplates {
		t.Fatal("continued decoding with the replaced template")
	}
	reordered := fixtureTemplate(256, 1, 8, 2, 8, 10, 4, 14, 4)
	if _, valid := d.consume(ipfixMessage(1, 2, reordered), 2055, now); !valid {
		t.Fatal("could not skip reordered definition")
	}
	batch, valid = d.consume(ipfixMessage(3, 2, ipfixSet(256, make([]byte, 24))), 2055, now)
	if !valid || batch.ignoredSets != 1 {
		t.Fatal("a delayed definition displaced the unsupported replacement")
	}
}
