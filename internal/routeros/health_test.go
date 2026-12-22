package routeros

import (
	"bufio"
	"bytes"
	"slices"
	"strconv"
	"testing"
)

func TestSystemHealthTemperatureEvidence(t *testing.T) {
	row := func(name, value, unit string) []string {
		return []string{"!re", "=name=" + name, "=value=" + value, "=type=" + unit}
	}
	cpu := row("cpu-temperature", "53", "C")
	board := row("board-temperature1", "42.5", "C")
	for _, tc := range []struct {
		name string
		rows [][]string
		want string
	}{
		{"board priority", [][]string{cpu, board}, "42.5"},
		{"board priority reversed", [][]string{board, cpu}, "42.5"},
		{"CPU fallback", [][]string{row("temperature", "97", "C"), row("sfp-temperature", "87", "C"), cpu}, "53"},
		{"zero board Celsius", [][]string{row("board-temperature", "0", "C"), cpu}, "0"},
		{"negative board Celsius", [][]string{row("board-temperature", "-12", "C")}, "-12"},
		{"no sensor", [][]string{row("temperature", "40", "C"), row("jack-voltage", "48", "V")}, ""},
		{"duplicate board", [][]string{board, board, cpu}, ""},
		{"conflicting board sensors", [][]string{board, row("board-temperature2", "44", "C"), cpu}, ""},
		{"duplicate CPU", [][]string{cpu, row("cpu-temperature", "52", "C")}, ""},
		{"wrong unit", [][]string{row("board-temperature", "42", "V"), cpu}, ""},
		{"invalid preferred row", [][]string{row("board-temperature1", "", "C"), cpu}, ""},
		{"not finite", [][]string{row("cpu-temperature", "NaN", "C")}, ""},
		{"not decimal", [][]string{row("cpu-temperature", "0x1p5", "C")}, ""},
		{"unscaled raw value", [][]string{row("cpu-temperature", "42000", "C")}, ""},
		{"malformed reply", [][]string{cpu, {"!re", "=name=voltage", "=value=5", "=value=6"}}, ""},
		{"trap after partial reply", [][]string{cpu, {"!trap", "=message=fixture query rejected"}}, ""},
		{"no rows", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var replies, commands bytes.Buffer
			for _, reply := range append(tc.rows, []string{"!done"}) {
				if err := writeSentence(&replies, reply...); err != nil {
					t.Fatal(err)
				}
			}
			s := session{conn: &commands, reader: bufio.NewReader(&replies)}
			value := s.systemHealth().temperatureC
			got := ""
			if value != nil {
				got = strconv.FormatFloat(*value, 'f', -1, 64)
			}
			if got != tc.want {
				t.Errorf("temperature = %q, want %q", got, tc.want)
			}
			command, err := readSentence(bufio.NewReader(&commands))
			if err != nil || !slices.Equal(command, []string{"/system/health/print", "=.proplist=name,value,type"}) {
				t.Errorf("unexpected health query %v, %v", command, err)
			}
		})
	}
}
