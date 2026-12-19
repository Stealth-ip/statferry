package routeros

import (
	"bufio"
	"bytes"
	"testing"
)

func TestWANLeaseSelectsOnlyUnambiguousBoundInterface(t *testing.T) {
	for _, tc := range []struct {
		name string
		rows [][]string
		want bool
	}{
		{"bound", [][]string{{"wan", "bound", "false"}, {"other", "bound", "false"}}, true},
		{"wrong interface", [][]string{{"other", "bound", "false"}}, false},
		{"searching", [][]string{{"wan", "searching", "false"}}, false},
		{"disabled", [][]string{{"wan", "bound", "true"}}, false},
		{"ambiguous", [][]string{{"wan", "bound", "false"}, {"wan", "bound", "false"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reply, command bytes.Buffer
			for _, row := range tc.rows {
				if err := writeSentence(&reply, "!re", "=interface="+row[0], "=status="+row[1], "=disabled="+row[2], "=address=192.0.2.5/24"); err != nil {
					t.Fatal(err)
				}
			}
			if err := writeSentence(&reply, "!done"); err != nil {
				t.Fatal(err)
			}
			s := session{conn: &command, reader: bufio.NewReader(&reply)}
			if lease := s.wanLease("wan"); lease.IsValid() != tc.want {
				t.Fatal("unexpected WAN lease selection")
			}
		})
	}
}
