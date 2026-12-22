package routeros

import (
	"bufio"
	"bytes"
	"testing"
)

func TestPoEBudgetRequiresConfirmedInputAndLimit(t *testing.T) {
	legacyWatts := uint32(71)
	health := [][]string{
		{"!re", "=name=jack-voltage", "=value=48.2", "=type=V"},
		{"!re", "=name=2pin-voltage", "=value=0", "=type=V"},
		{"!re", "=name=poe-in-voltage", "=value=0", "=type=V"},
	}
	for _, tc := range []struct {
		name     string
		readings [][]string
		settings [][]string
		want     *uint32
	}{
		{"legacy watts", health, [][]string{{"!re", "=psu1-poe-out-max-power=71"}}, &legacyWatts},
		{"modern and legacy disagree", health, [][]string{{"!re", "=jack-poe-out-max-power=71W", "=psu1-poe-out-max-power=70W"}}, nil},
		{"only supply and global limits", health, [][]string{{"!re", "=jack-max-power=96W", "=poe-out-limit-power=130W"}}, nil},
		{"unexpected unit", health, [][]string{{"!re", "=jack-poe-out-max-power=71000mW"}}, nil},
		{"unavailable settings", health, [][]string{{"!trap"}}, nil},
		{"malformed settings", health, [][]string{{"!re", "=jack-poe-out-max-power=71W"}, {"!re", "=jack-poe-out-max-power=70W", "=jack-poe-out-max-power=72W"}}, nil},
		{"partial health", health[:2], nil, nil},
		{"duplicate voltage", append(health[:3:3], health[0]), nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var replies, commands bytes.Buffer
			for _, rows := range [][][]string{tc.readings, tc.settings} {
				for _, row := range rows {
					if err := writeSentence(&replies, row...); err != nil {
						t.Fatal(err)
					}
				}
				if err := writeSentence(&replies, "!done"); err != nil {
					t.Fatal(err)
				}
			}
			s := session{conn: &commands, reader: bufio.NewReader(&replies)}
			got := s.poeBudgetWatts(s.systemHealth().voltages)
			if tc.want == nil {
				if got != nil {
					t.Errorf("unexpected budget of %d W", *got)
				}
			} else if got == nil || *got != *tc.want {
				t.Errorf("expected budget of %d W", *tc.want)
			}
		})
	}
}
