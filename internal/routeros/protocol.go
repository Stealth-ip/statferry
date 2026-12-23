package routeros

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"slices"
	"strings"

	"statferry/internal/telemetry"
)

const (
	maxWordBytes = 32 << 10
	maxWords     = 32
	maxSentences = 4096
)

var errProtocol = errors.New("unexpected RouterOS protocol reply")

type session struct {
	conn   io.Writer
	reader *bufio.Reader
	failed *bool
}

func (s session) login(username, password string) error {
	if err := writeSentence(s.conn, "/login", "=name="+username, "=password="+password); err != nil {
		return err
	}
	words, err := readSentence(s.reader)
	if err != nil {
		return err
	}
	// RouterOS 7 acknowledges password authentication with a bare !done.
	if len(words) != 1 || words[0] != "!done" {
		return errProtocol
	}
	return nil
}

func (s session) resources(includeBoard bool) (*telemetry.Resources, string, error) {
	return s.readResources(includeBoard, false)
}

func (s session) readResources(includeBoard, rejectMalformed bool) (*telemetry.Resources, string, error) {
	projection := "=.proplist=cpu-load,total-memory,free-memory,uptime"
	if includeBoard {
		projection += ",board-name"
	}
	if err := writeSentence(s.conn, "/system/resource/print", projection); err != nil {
		return nil, "", err
	}
	var result *telemetry.Resources
	var board string
	var rows int
	err := s.readTelemetryRows(func(fields map[string]string) {
		rows++
		if rows == 1 {
			result = parseResources(fields)
			board = fields["board-name"]
		}
	}, rejectMalformed)
	if err != nil || rows != 1 {
		return nil, "", err
	}
	return result, board, nil
}

func (s session) interfaces() ([]telemetry.Interface, map[string]int, error) {
	return s.readInterfaces(false)
}

func (s session) readInterfaces(rejectMalformed bool) ([]telemetry.Interface, map[string]int, error) {
	var result []telemetry.Interface
	// An incomplete row still identifies its source for ambiguity checks.
	counts := make(map[string]int)
	err := s.readInterfaceRowsStrict(func(fields map[string]string) {
		counts[fields["name"]]++
		if row, ok := parseInterface(fields); ok {
			result = append(result, row)
		}
	}, rejectMalformed)
	if err != nil {
		return nil, nil, err
	}
	return slices.DeleteFunc(result, func(row telemetry.Interface) bool {
		return counts[row.Name] > 1
	}), counts, nil
}

func (s session) readInterfaceRows(accept func(map[string]string)) error {
	return s.readInterfaceRowsStrict(accept, false)
}

func (s session) readInterfaceRowsStrict(accept func(map[string]string), rejectMalformed bool) error {
	if err := writeSentence(s.conn, "/interface/print", "=stats=", "=.proplist=name,running,disabled,rx-byte,tx-byte,rx-packet,tx-packet,rx-error,tx-error,rx-drop,tx-drop"); err != nil {
		return err
	}
	return s.readTelemetryRows(accept, rejectMalformed)
}

func (s session) readRows(accept func(map[string]string)) error {
	return s.readTelemetryRows(accept, false)
}

func (s session) readTelemetryRows(accept func(map[string]string), rejectMalformed bool) (result error) {
	defer func() {
		if result != nil && !errors.Is(result, errReject) && s.failed != nil {
			*s.failed = true
		}
	}()
	rejected := false
	for range maxSentences {
		words, err := readSentence(s.reader)
		if err != nil {
			return err
		}
		switch words[0] {
		case "!done":
			if rejected {
				return errReject
			}
			return nil
		case "!empty":
		case "!trap":
			// Consume !done before issuing another query on the session.
			rejected = true
		case "!re":
			if fields, valid := properties(words[1:]); valid {
				accept(fields)
			} else if rejectMalformed {
				rejected = true
			}
		default:
			return errProtocol
		}
	}
	return errProtocol
}

func properties(words []string) (map[string]string, bool) {
	fields := make(map[string]string, len(words))
	for _, word := range words {
		if !strings.HasPrefix(word, "=") {
			return nil, false
		}
		key, value, ok := strings.Cut(word[1:], "=")
		if _, duplicate := fields[key]; !ok || key == "" || duplicate {
			return nil, false
		}
		fields[key] = value
	}
	return fields, true
}

// The length prefixes and terminator follow MikroTik's RouterOS API manual.
// Three-byte prefixes cover the complete supported 32 KiB word range.
func writeSentence(writer io.Writer, words ...string) error {
	var sentence []byte
	for _, word := range words {
		size := len(word)
		switch {
		case size == 0 || size > maxWordBytes:
			return errProtocol
		case size < 1<<7:
			sentence = append(sentence, byte(size))
		case size < 1<<14:
			sentence = binary.BigEndian.AppendUint16(sentence, uint16(size)|0x8000)
		default:
			sentence = append(sentence, 0xc0|byte(size>>16), byte(size>>8), byte(size))
		}
		sentence = append(sentence, word...)
	}
	sentence = append(sentence, 0)
	written, err := writer.Write(sentence)
	if written != len(sentence) && err == nil {
		return io.ErrShortWrite
	}
	return err
}

func readSentence(reader *bufio.Reader) ([]string, error) {
	var words []string
	for {
		size, err := readWordLength(reader)
		if err != nil {
			return nil, err
		}
		if size == 0 && len(words) > 0 {
			return words, nil
		}
		if size == 0 || size > maxWordBytes || len(words) >= maxWords {
			return nil, errProtocol
		}
		word := make([]byte, size)
		if _, err := io.ReadFull(reader, word); err != nil {
			return nil, err
		}
		words = append(words, string(word))
	}
}

func readWordLength(reader *bufio.Reader) (int, error) {
	first, err := reader.ReadByte()
	if err != nil {
		return 0, err
	}
	switch {
	case first < 0x80:
		return int(first), nil
	case first < 0xc0:
		second, err := reader.ReadByte()
		return int(first&0x3f)<<8 | int(second), err
	case first == 0xc0:
		var remaining [2]byte
		_, err := io.ReadFull(reader, remaining[:])
		return int(binary.BigEndian.Uint16(remaining[:])), err
	default:
		return 0, errProtocol
	}
}
