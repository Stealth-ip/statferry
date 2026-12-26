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

// A fixed rejection category makes the safety gate diagnosable without ever
// including controller-supplied JSON, endpoints, configuration, or keys.
type replyFailureClass string

const (
	replyJSON                  replyFailureClass = "reply_json"
	replyDestination           replyFailureClass = "reply_destination"
	replyConfigVersion         replyFailureClass = "reply_cfgversion"
	replyCommand               replyFailureClass = "command_unsupported"
	replyCommandKey            replyFailureClass = "command_key"
	replyManagementKey         replyFailureClass = "management_key"
	replyManagementVersion     replyFailureClass = "management_cfgversion"
	replyManagementAES         replyFailureClass = "management_aes"
	replyManagementDestination replyFailureClass = "management_destination"
	replyManagementDuplicate   replyFailureClass = "management_duplicate"
	replyGCMDowngrade          replyFailureClass = "gcm_downgrade"
	replyWANJSON               replyFailureClass = "wan_assignment_json"
	replyWANInterfaceID        replyFailureClass = "wan_assignment_interface_id"
	replyWANExtraRole          replyFailureClass = "wan_assignment_extra_role"
	replyWANPrimary            replyFailureClass = "wan_assignment_primary_invalid"
	replyWANDuplicate          replyFailureClass = "wan_assignment_primary_duplicate"
	replyWANMissing            replyFailureClass = "wan_assignment_primary_missing"
	replyWANSlot               replyFailureClass = "wan_assignment_slot"
	replyWANVersion            replyFailureClass = "wan_assignment_cfgversion"
	replyType                  replyFailureClass = "reply_type"
)

type replyRejection struct{ class replyFailureClass }

func (e replyRejection) Error() string          { return errReply.Error() + ": " + string(e.class) }
func (e replyRejection) Unwrap() error          { return errReply }
func rejectReply(class replyFailureClass) error { return replyRejection{class: class} }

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
	if err := json.Unmarshal(body, &response); err != nil {
		return current, rejectReply(replyJSON)
	}
	if !matchesEndpoint(record.InformURL, response.URI) || !matchesEndpoint(record.InformURL, response.InformURL) {
		return current, rejectReply(replyDestination)
	}
	if !validConfigVersion(response.ConfigVersion) {
		return current, rejectReply(replyConfigVersion)
	}
	next := current
	switch response.Type {
	case "noop":
		return current, nil
	case "cmd":
		if response.Command != "set-adopt" && response.Command != "adopt" {
			return current, rejectReply(replyCommand)
		}
		if !validAdoptionKey(response.Key) {
			return current, rejectReply(replyCommandKey)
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
				return current, rejectReply(replyGCMDowngrade)
			}
		}
		if virtualWAN != nil {
			// Keep the adoption handshake intact, but wait for an adopted GCM
			// exchange before acknowledging an assignment or its version.
			if response.SystemConfig == "" || !current.Adopted || current.Mode != identity.GCM {
				return next, nil
			}
			slot, class := parseVirtualWAN(response.SystemConfig)
			if class != "" {
				return current, rejectReply(class)
			}
			if !virtualWAN(slot) {
				return current, rejectReply(replyWANSlot)
			}
			if response.ConfigVersion == "" || slot != wanSlot && response.ConfigVersion == current.ConfigVersion {
				return current, rejectReply(replyWANVersion)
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
		return current, rejectReply(replyType)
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
				return nil, rejectReply(replyManagementKey)
			}
		case "cfgversion":
			if !validConfigVersion(value) {
				return nil, rejectReply(replyManagementVersion)
			}
		case "use_aes_gcm":
			if _, err := strconv.ParseBool(value); err != nil {
				return nil, rejectReply(replyManagementAES)
			}
		case "inform_url", "uri":
			if !matchesEndpoint(endpoint, value) {
				return nil, rejectReply(replyManagementDestination)
			}
		default:
			continue
		}
		if _, exists := fields[name]; exists {
			return nil, rejectReply(replyManagementDuplicate)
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
