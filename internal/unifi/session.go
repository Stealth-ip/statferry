package unifi

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode"

	wire "github.com/jamesbraid/unifi-emu/inform"

	"statferry/internal/identity"
)

var errReply = errors.New("unsupported or invalid inform reply")

type reply struct {
	Type          string `json:"_type"`
	Command       string `json:"cmd"`
	Key           string `json:"key"`
	URI           string `json:"uri"`
	InformURL     string `json:"inform_url"`
	Management    string `json:"mgmt_cfg"`
	SystemConfig  string `json:"system_cfg"`
	ConfigVersion string `json:"cfgversion"`
}

// nextSession proposes an update without changing the current record. Other
// provisioning fields are ignored and never become part of the payload.
func nextSession(record identity.Record, body []byte) (identity.Session, error) {
	return nextSessionWithWAN(record, body, 0, nil)
}

func nextSessionWithWAN(record identity.Record, body []byte, wanSlot int, virtualWAN func(int) bool) (identity.Session, error) {
	current := record.Session
	var response reply
	if err := json.Unmarshal(body, &response); err != nil ||
		!matchesEndpoint(record.InformURL, response.URI) ||
		!matchesEndpoint(record.InformURL, response.InformURL) ||
		!validConfigVersion(response.ConfigVersion) {
		return current, errReply
	}
	next := current
	switch response.Type {
	case "noop":
		return current, nil
	case "cmd":
		if response.Command != "set-adopt" && response.Command != "adopt" || !validAdoptionKey(response.Key) {
			return current, errReply
		}
		next.Adopted = true
		next.Key = strings.ToLower(response.Key)
	case "setparam":
		management, err := managementFields(response.Management, record.InformURL)
		if err != nil {
			return current, err
		}
		if key := management["authkey"]; key != "" && !next.Adopted && !strings.EqualFold(key, wire.DefaultKey) {
			next.Adopted = true
			next.Key = strings.ToLower(key)
		}
		if !next.Adopted {
			return current, nil
		}
		if version := management["cfgversion"]; version != "" {
			response.ConfigVersion = version
		}
		if value, ok := management["use_aes_gcm"]; ok {
			enabled, _ := strconv.ParseBool(value)
			if enabled {
				next.Mode = identity.GCM
			} else if current.Mode == identity.GCM {
				return current, errReply
			}
		}
		if virtualWAN != nil {
			// Keep the adoption handshake intact, but wait for an adopted GCM
			// exchange before acknowledging an assignment or its version.
			if response.SystemConfig == "" || !current.Adopted || current.Mode != identity.GCM {
				return next, nil
			}
			slot, ok := parseVirtualWAN(response.SystemConfig)
			if !ok || !virtualWAN(slot) ||
				response.ConfigVersion == "" || slot != wanSlot && response.ConfigVersion == current.ConfigVersion {
				return current, errReply
			}
			if slot != wanSlot {
				next.VirtualWANSlot = slot
			}
		}
	case "setstate":
		if virtualWAN != nil {
			return current, nil
		}
		if !next.Adopted {
			return current, nil
		}
	default:
		return current, errReply
	}
	if response.ConfigVersion != "" {
		next.ConfigVersion = response.ConfigVersion
	}
	return next, nil
}

func managementFields(config, endpoint string) (map[string]string, error) {
	fields := make(map[string]string)
	for line := range strings.SplitSeq(config, "\n") {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch name {
		case "authkey":
			if _, err := wire.ParseKey(value); err != nil {
				return nil, errReply
			}
		case "cfgversion":
			if !validConfigVersion(value) {
				return nil, errReply
			}
		case "use_aes_gcm":
			if _, err := strconv.ParseBool(value); err != nil {
				return nil, errReply
			}
		case "inform_url", "uri":
			if !matchesEndpoint(endpoint, value) {
				return nil, errReply
			}
		default:
			continue
		}
		if _, exists := fields[name]; exists {
			return nil, errReply
		}
		fields[name] = value
	}
	return fields, nil
}

func matchesEndpoint(endpoint, candidate string) bool {
	return candidate == "" || candidate == endpoint
}

func validAdoptionKey(key string) bool {
	_, err := wire.ParseKey(key)
	return err == nil && !strings.EqualFold(key, wire.DefaultKey)
}

func validConfigVersion(version string) bool {
	return len(version) <= 128 && !strings.ContainsFunc(version, unicode.IsControl)
}
